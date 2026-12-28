/*
	Copyright NetFoundry Inc.

	Licensed under the Apache License, Version 2.0 (the "License");
	you may not use this file except in compliance with the License.
	You may obtain a copy of the License at

	https://www.apache.org/licenses/LICENSE-2.0

	Unless required by applicable law or agreed to in writing, software
	distributed under the License is distributed on an "AS IS" BASIS,
	WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
	See the License for the specific language governing permissions and
	limitations under the License.
*/

package xgress_common

import (
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"sync"
	"time"

	"github.com/michaelquigley/pfxlog"
	"github.com/openziti/sdk-golang/v2/xgress"
	"github.com/openziti/sdk-golang/v2/ziti/edge"
	"github.com/openziti/sdk-golang/v2/ziti/edge/e2ee"
)

// maxTls13ChunkSize is the largest application chunk the tls13 E2EE mode sends in one frame.
const maxTls13ChunkSize = 0xFFFF

// tls13PipeAddr is the address of either end of a tls13Pipe.
type tls13PipeAddr struct{}

var _ net.Addr = tls13PipeAddr{}

func (tls13PipeAddr) Network() string { return "ziti-circuit" }
func (tls13PipeAddr) String() string  { return "ziti-circuit" }

// tls13Pipe is the byte stream that the TLS connection of a tls13 circuit runs over. Read returns
// the payloads WritePayload received from the circuit. Write keeps what ReadPayload then sends
// to the circuit.
type tls13Pipe struct {
	lock sync.Mutex
	cond *sync.Cond

	// in holds payloads of the circuit that TLS has not read.
	in bytes.Buffer

	// out holds what TLS wrote that the circuit has not been sent.
	out []byte

	// outReady has a value when out got data.
	outReady chan struct{}

	// reading is true while Read waits for a payload.
	reading bool

	// readDone is true once the peer has closed its TLS stream.
	readDone bool

	// err is why the pipe ended.
	err error
}

var _ net.Conn = (*tls13Pipe)(nil)

func newTls13Pipe() *tls13Pipe {
	result := &tls13Pipe{outReady: make(chan struct{}, 1)}
	result.cond = sync.NewCond(&result.lock)
	return result
}

// Read returns bytes of the payloads of the circuit. It waits for a payload when it has none.
func (self *tls13Pipe) Read(p []byte) (int, error) {
	self.lock.Lock()
	defer self.lock.Unlock()

	for self.in.Len() == 0 {
		if self.err != nil {
			return 0, self.err
		}
		self.reading = true
		self.cond.Broadcast()
		self.cond.Wait()
		self.reading = false
	}

	return self.in.Read(p)
}

// Write keeps p for takeOut.
func (self *tls13Pipe) Write(p []byte) (int, error) {
	self.lock.Lock()
	if self.err != nil {
		self.lock.Unlock()
		return 0, self.err
	}
	self.out = append(self.out, p...)
	self.lock.Unlock()

	select {
	case self.outReady <- struct{}{}:
	default:
	}

	return len(p), nil
}

func (self *tls13Pipe) Close() error                     { return nil }
func (self *tls13Pipe) LocalAddr() net.Addr              { return tls13PipeAddr{} }
func (self *tls13Pipe) RemoteAddr() net.Addr             { return tls13PipeAddr{} }
func (self *tls13Pipe) SetDeadline(time.Time) error      { return nil }
func (self *tls13Pipe) SetReadDeadline(time.Time) error  { return nil }
func (self *tls13Pipe) SetWriteDeadline(time.Time) error { return nil }

// takeOut returns what TLS wrote since the last call. It returns nil when TLS wrote nothing.
func (self *tls13Pipe) takeOut() []byte {
	self.lock.Lock()
	defer self.lock.Unlock()

	out := self.out
	self.out = nil
	return out
}

// deliver hands payload, a payload of the circuit, to TLS. It returns once TLS has read all of
// it and the chunks in it are written to the conn. This ensures that a slow conn slows the
// circuit down.
func (self *tls13Pipe) deliver(payload []byte) error {
	self.lock.Lock()
	defer self.lock.Unlock()

	if self.err != nil {
		return self.err
	}
	if self.readDone {
		return e2ee.NewError(e2ee.TlsProtocolError, errors.New("the peer sent data after it closed its TLS stream"))
	}

	self.in.Write(payload)
	self.cond.Broadcast()

	for self.err == nil && !self.readDone && (self.in.Len() > 0 || !self.reading) {
		self.cond.Wait()
	}

	return self.err
}

// endRead records that the peer closed its TLS stream.
func (self *tls13Pipe) endRead() {
	self.lock.Lock()
	defer self.lock.Unlock()

	self.readDone = true
	self.cond.Broadcast()
}

// fail ends the pipe with err. Only the first call has an effect.
func (self *tls13Pipe) fail(err error) {
	self.lock.Lock()
	if self.err == nil {
		self.err = err
	}
	self.cond.Broadcast()
	self.lock.Unlock()

	select {
	case self.outReady <- struct{}{}:
	default:
	}
}

// tls13Session is the TLS connection that the tls13 E2EE mode runs on an XgressConn.
type tls13Session struct {
	circuit *e2ee.Circuit
	pipe    *tls13Pipe
	conn    *tls.Conn
	start   time.Time

	// done is closed when the handshake succeeds or fails. err is set before done is closed.
	done     chan struct{}
	complete sync.Once
	err      error

	// closeNotifySent is true once ReadPayload has sent the TLS close_notify. Only ReadPayload
	// uses it.
	closeNotifySent bool
}

// finish ends the handshake with err, nil for success. Only the first call has an effect. It
// returns the error the handshake ended with.
func (self *tls13Session) finish(err error) error {
	self.complete.Do(func() {
		self.err = err
		close(self.done)
	})
	return self.err
}

// established reports whether the handshake has succeeded.
func (self *tls13Session) established() bool {
	select {
	case <-self.done:
		return self.err == nil
	default:
		return false
	}
}

// SetupTls13 starts the tls13 E2EE mode for circuit: a TLS 1.3 handshake over the circuit, as
// the client for a dialer and as the server for a host. ReadPayload does not read the conn until
// the handshake has verified the peer.
func (self *XgressConn) SetupTls13(circuit *e2ee.Circuit) error {
	config, err := circuit.Tls13Config()
	if err != nil {
		return err
	}

	session := &tls13Session{
		circuit: circuit,
		pipe:    newTls13Pipe(),
		start:   time.Now(),
		done:    make(chan struct{}),
	}

	if circuit.Role() == e2ee.RoleDialer {
		session.conn = tls.Client(session.pipe, config)
	} else {
		session.conn = tls.Server(session.pipe, config)
	}

	self.tls13 = session
	go self.runTls13()

	return nil
}

// runTls13 runs the TLS handshake, then writes each chunk the peer sends to the conn.
func (self *XgressConn) runTls13() {
	session := self.tls13

	timeout := e2ee.NewError(e2ee.TlsHandshakeTimeout, errors.New("the peer did not finish the TLS handshake in time"))
	timer := time.AfterFunc(session.circuit.HandshakeTimeout(), func() {
		session.pipe.fail(timeout)
	})
	err := session.conn.Handshake()
	timer.Stop()

	if err != nil {
		err = session.finish(err)
		session.pipe.fail(err)
		return
	}

	if err = session.finish(nil); err != nil {
		return
	}

	self.logTls13Established()

	for {
		chunk, err := session.readChunk()
		if errors.Is(err, io.EOF) {
			session.pipe.endRead()
			return
		}
		if err != nil {
			session.pipe.fail(err)
			return
		}

		if _, err = self.Write(chunk); err != nil {
			session.pipe.fail(err)
			_ = self.Close()
			return
		}
	}
}

// readChunk returns the next chunk the peer sent. It returns io.EOF when the peer closed its TLS
// stream between chunks.
func (self *tls13Session) readChunk() ([]byte, error) {
	var header [2]byte
	if _, err := io.ReadFull(self.conn, header[:]); err != nil {
		if errors.Is(err, io.ErrUnexpectedEOF) {
			return nil, e2ee.NewError(e2ee.TlsUncleanShutdown, err)
		}
		return nil, err
	}

	chunk := make([]byte, binary.LittleEndian.Uint16(header[:]))
	if _, err := io.ReadFull(self.conn, chunk); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return nil, e2ee.NewError(e2ee.TlsUncleanShutdown, io.ErrUnexpectedEOF)
		}
		return nil, err
	}

	return chunk, nil
}

// awaitTls13 returns what TLS has for the circuit, and waits for the handshake to end when it
// has nothing. It returns nil and no error once the handshake has succeeded and TLS has nothing
// to send.
func (self *XgressConn) awaitTls13() ([]byte, error) {
	session := self.tls13

	for {
		ended := false
		select {
		case <-session.done:
			ended = true
		default:
		}

		if out := session.pipe.takeOut(); len(out) > 0 {
			return out, nil
		}

		if ended {
			if session.err != nil {
				return nil, session.err
			}
			if session.closeNotifySent {
				return nil, xgress.ErrPeerClosed
			}
			return nil, nil
		}

		select {
		case <-session.pipe.outReady:
		case <-session.done:
		}
	}
}

// sealTls13 sends data to the peer as one chunk, framed with its 2-byte little-endian length. It
// returns the TLS records to send to the circuit.
func (self *XgressConn) sealTls13(data []byte) ([]byte, error) {
	session := self.tls13

	for {
		part := data
		if len(part) > maxTls13ChunkSize {
			part = part[:maxTls13ChunkSize]
		}
		data = data[len(part):]

		frame := make([]byte, 2+len(part))
		binary.LittleEndian.PutUint16(frame, uint16(len(part)))
		copy(frame[2:], part)

		if _, err := session.conn.Write(frame); err != nil {
			return nil, err
		}

		if len(data) == 0 {
			return session.pipe.takeOut(), nil
		}
	}
}

// closeTls13Write returns the TLS close_notify to send to the circuit when the conn is closed
// for good. It returns nil on a conn of another mode, before the handshake has succeeded, and
// once the close_notify is sent.
func (self *XgressConn) closeTls13Write() []byte {
	session := self.tls13
	if session == nil || session.closeNotifySent || !session.established() {
		return nil
	}

	session.closeNotifySent = true
	if err := session.conn.CloseWrite(); err != nil {
		pfxlog.Logger().WithError(err).WithField("circuitId", session.circuit.Id).Debug("tls13 E2EE closed without sending close_notify")
		return nil
	}

	return session.pipe.takeOut()
}

// writeTls13Payload hands p, a payload of the circuit, to TLS. The chunks in it are written to
// the conn before it returns. A payload after a FIN is still read, as the peer can send TLS
// records until it closes the circuit.
func (self *XgressConn) writeTls13Payload(p []byte, headers map[uint8][]byte) (int, error) {
	if flags, found := headers[PayloadFlagsHeader]; found {
		if flags[0]&byte(edge.FIN) != 0 {
			defer self.closeWrite()
		}
	}

	if len(p) == 0 {
		return 0, nil
	}

	if err := self.tls13.pipe.deliver(p); err != nil {
		return 0, err
	}

	return len(p), nil
}

// closeTls13 ends the TLS connection of a tls13 conn when the conn closes.
func (self *XgressConn) closeTls13() {
	if self.tls13 != nil {
		self.tls13.pipe.fail(xgress.ErrPeerClosed)
		_ = self.tls13.finish(xgress.ErrPeerClosed)
	}
}

// logTls13Established logs the connection fields of an established tls13 circuit.
func (self *XgressConn) logTls13Established() {
	session := self.tls13
	circuit := session.circuit
	state := session.conn.ConnectionState()

	logger := pfxlog.Logger().
		WithField("circuitId", circuit.Id).
		WithField("tlsVersion", tls.VersionName(state.Version)).
		WithField("cipherSuite", tls.CipherSuiteName(state.CipherSuite)).
		WithField("keyExchangeGroup", state.CurveID.String()).
		WithField("alpn", state.NegotiatedProtocol).
		WithField("peerIdentity", circuit.Claims.Peer(circuit.Role())).
		WithField("handshakeDuration", time.Since(session.start)).
		WithField("dialNonce", circuit.Claims.DialNonce).
		WithField("circuitJwtKid", circuit.Claims.KeyId)

	if len(state.PeerCertificates) > 0 {
		leaf := state.PeerCertificates[0]
		fingerprint := sha256.Sum256(leaf.Raw)
		logger = logger.
			WithField("peerLeafFingerprint", hex.EncodeToString(fingerprint[:])).
			WithField("peerCertificateExpiry", leaf.NotAfter)
	}

	logger.Debug("tls13 E2EE established")
}
