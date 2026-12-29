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
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"time"

	"github.com/michaelquigley/pfxlog"
	"github.com/openziti/channel/v5"
	"github.com/openziti/foundation/v2/concurrenz"
	"github.com/openziti/foundation/v2/info"
	"github.com/openziti/sdk-golang/v2/xgress"
	"github.com/openziti/sdk-golang/v2/ziti/edge"
	"github.com/openziti/secretstream"
	"github.com/openziti/secretstream/kx"
)

const (
	closedFlag      = 0
	sentFinFlag     = 1
	recvFinFlag     = 2
	outOfBandTxFlag = 3
	halfCloseFlag   = 4
	writeClosedFlag = 5

	connTypeFlagStart = 6
	connTypeFlagWidth = 2
)

type ConnType byte

const (
	ConnTypeTunnel        ConnType = 0
	ConnTypeTransport     ConnType = 1
	ConnTypeEdgeTransport ConnType = 2
	ConnTypeProxy         ConnType = 3
)

func (t ConnType) String() string {
	switch t {
	case ConnTypeTunnel:
		return "xgress/tunnel"
	case ConnTypeTransport:
		return "xgress/transport"
	case ConnTypeEdgeTransport:
		return "xgress/edge_transport"
	case ConnTypeProxy:
		return "xgress/proxy"
	default:
		return "xgress/unknown"
	}
}

const (
	DefaultBufferSize = 10 * 1024

	// outOfBandTxSize is the number of payloads a conn can queue at once: a peer-signed JWT, a
	// Secretstream header, and a FIN.
	outOfBandTxSize = 3
)

type outOfBand struct {
	data    []byte
	headers map[uint8][]byte
}

var _ xgress.SignalConnection = (*XgressConn)(nil)

type XgressConn struct {
	net.Conn

	rxKey       []byte
	outOfBandTx chan *outOfBand
	receiver    secretstream.Decryptor
	sender      secretstream.Encryptor
	handshake   *libsodiumHandshake
	tls13       *tls13Session

	flags      concurrenz.AtomicBitSet
	bufferSize int
}

func NewXgressConn(conn net.Conn, halfClose bool, connType ConnType) *XgressConn {
	result := &XgressConn{
		Conn:        conn,
		outOfBandTx: make(chan *outOfBand, outOfBandTxSize),
		bufferSize:  DefaultBufferSize,
	}

	if _, isUdpConn := conn.(*net.UDPConn); isUdpConn {
		result.bufferSize = info.MaxUdpPacketSize
	}

	result.flags.Set(halfCloseFlag, halfClose)
	result.flags.SetBits(connTypeFlagStart, connTypeFlagWidth, uint32(connType))
	return result
}

func (self *XgressConn) CloseWrite() error {
	if self.flags.IsSet(halfCloseFlag) {
		if self.flags.CompareAndSet(sentFinFlag, false, true) {
			self.outOfBandTx <- &outOfBand{
				headers: GetFinHeaders(),
			}
			self.flags.Set(outOfBandTxFlag, true)
			if err := self.Conn.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
				return err
			}
		}
		return nil
	}

	return self.Close()
}

func (self *XgressConn) SetupClientCrypto(keyPair *kx.KeyPair, peerKey []byte) error {
	return self.setupCrypto(keyPair, peerKey, true)
}

func (self *XgressConn) SetupServerCrypto(peerKey []byte) ([]byte, error) {
	keyPair, err := kx.NewKeyPair()
	if err != nil {
		return nil, fmt.Errorf("unable to setup encryption for connection (%w)", err)
	}
	if err = self.setupCrypto(keyPair, peerKey, false); err != nil {
		return nil, err
	}
	return keyPair.Public(), nil
}

func (self *XgressConn) setupCrypto(keyPair *kx.KeyPair, peerKey []byte, client bool) error {
	var rx, tx []byte
	var err error

	if client {
		if rx, tx, err = keyPair.ClientSessionKeys(peerKey); err != nil {
			return fmt.Errorf("failed key exchange (%w)", err)
		}
	} else {
		if rx, tx, err = keyPair.ServerSessionKeys(peerKey); err != nil {
			return fmt.Errorf("failed key exchange (%w)", err)
		}
	}

	var txHeader []byte
	if self.sender, txHeader, err = secretstream.NewEncryptor(tx); err != nil {
		return fmt.Errorf("failed to establish crypto stream (%w)", err)
	}

	self.outOfBandTx <- &outOfBand{data: txHeader}
	self.flags.Set(outOfBandTxFlag, true)

	self.rxKey = rx

	pfxlog.Logger().Debug("crypto established")
	return nil
}

func (self *XgressConn) LogContext() string {
	if self == nil {
		return "xgress-conn/nil"
	}
	if self.Conn == nil {
		return "xgress-conn/no-conn"
	}
	if self.Conn.RemoteAddr() == nil {
		return "xgress-conn/no-addr"
	}
	return self.Conn.RemoteAddr().String()
}

func (self *XgressConn) IsClosed() bool {
	return self.flags.IsSet(closedFlag)
}

func (self *XgressConn) ReadPayload() ([]byte, map[uint8][]byte, error) {
	if self.handshake != nil {
		oob, err := self.awaitLibsodium()
		if err != nil {
			return nil, nil, err
		}
		if oob != nil {
			return oob.data, oob.headers, nil
		}
	}

	if self.tls13 != nil {
		out, err := self.awaitTls13()
		if err != nil {
			return nil, nil, err
		}
		if out != nil {
			return out, nil, nil
		}
	}

	// First thing we need to do is send the encryption header, if one exists

	if self.flags.Load() != 0 {
		if self.flags.IsSet(outOfBandTxFlag) {
			var oob *outOfBand
			select {
			case oob = <-self.outOfBandTx:
				return oob.data, oob.headers, nil
			default:
				self.flags.Set(outOfBandTxFlag, false)
			}
		}

		if self.IsClosed() {
			return nil, nil, xgress.ErrPeerClosed
		}
	}

	buffer := make([]byte, self.bufferSize)

	n, err := self.Conn.Read(buffer)

	if err != nil && os.IsTimeout(err) && self.flags.IsSet(outOfBandTxFlag) {
		var oob *outOfBand
		select {
		case oob = <-self.outOfBandTx:
			return oob.data, oob.headers, nil
		default:
			self.flags.Set(outOfBandTxFlag, false)
		}
	}

	buffer = buffer[:n]

	if self.sender != nil && n > 0 {
		var cryptoErr error
		buffer, cryptoErr = self.sender.Push(buffer, secretstream.TagMessage)
		if cryptoErr != nil {
			if err == nil {
				err = cryptoErr
			} else {
				err = errors.Join(err, cryptoErr)
			}
		}
	}

	if self.tls13 != nil && (n > 0 || err == nil) {
		var cryptoErr error
		buffer, cryptoErr = self.sealTls13(buffer)
		if cryptoErr != nil {
			if err == nil {
				err = cryptoErr
			} else {
				err = errors.Join(err, cryptoErr)
			}
		}
	}

	if err != nil && n == 0 && errors.Is(err, io.EOF) {
		if connAliveErr := self.Conn.SetWriteDeadline(time.Time{}); connAliveErr != nil {
			self.flags.Set(closedFlag, true)
			pfxlog.Logger().WithError(connAliveErr).Debug("failed to set write deadline, connection is fully closed")
			return nil, nil, xgress.ErrPeerClosed
		}

		if self.flags.IsSet(halfCloseFlag) {
			// first send the fin headers
			if self.flags.CompareAndSet(sentFinFlag, false, true) {
				return nil, GetFinHeaders(), nil
			}

			// next time return EOF
			return nil, nil, io.EOF
		}

		// This conn has no half-close, so a read EOF means the local side is finished for
		// good and will never signal anything further. Report a full close rather than a bare
		// io.EOF, which Xgress.rx() would treat as a half-close, leaving the xgress waiting on
		// an end-of-circuit that cannot arrive.
		//
		// The liveness probe above cannot catch this: conns without half-close include the
		// datagram ones, and udp_vconn implements deadlines as no-ops that always succeed.
		if closeNotify := self.closeTls13Write(); closeNotify != nil {
			return closeNotify, nil, nil
		}
		return nil, nil, xgress.ErrPeerClosed
	}

	return buffer, nil, err
}

func (self *XgressConn) WritePayload(p []byte, headers map[uint8][]byte) (int, error) {
	if self.tls13 != nil {
		return self.writeTls13Payload(p, headers)
	}

	if self.flags.IsSet(recvFinFlag) {
		return 0, errors.New("calling WritePayload() after CloseWrite()")
	}

	if flags, found := headers[PayloadFlagsHeader]; found {
		if flags[0]&byte(edge.FIN) != 0 {
			defer self.closeWrite()
		}
	}

	if self.handshake != nil && !self.handshake.verified {
		if len(p) == 0 {
			return 0, nil
		}
		if err := self.receivePeerJwt(p); err != nil {
			return 0, self.handshake.finish(err)
		}
		return len(p), nil
	}

	var err error

	// first data message should contain crypto header
	if self.rxKey != nil {
		if len(p) != secretstream.StreamHeaderBytes {
			return 0, fmt.Errorf("failed to receive crypto header bytes: read[%d]", len(p))
		}
		self.receiver, err = secretstream.NewDecryptor(self.rxKey, p)
		self.rxKey = nil
		return len(p), err
	}

	if len(p) > 0 {
		buf := p
		if self.receiver != nil {
			buf, _, err = self.receiver.Pull(p)
			if err != nil {
				pfxlog.Logger().WithError(err).Errorf("crypto failed on msg of size=%v, headers=%+v", len(p), headers)
				return 0, err
			}
		}

		_, err = self.Write(buf)
		if err != nil {
			_ = self.Close()
		}
		return len(p), err
	}
	return 0, nil
}

// FlowFromFabricToXgressClosed implements xgress.SignalConnection. It half-closes the
// underlying conn so the local reader sees EOF while the other direction stays open; an
// underlying conn that cannot half-close is closed via Close instead. It is idempotent and a
// no-op after Close.
func (self *XgressConn) FlowFromFabricToXgressClosed() {
	self.closeWrite()
}

// closeWrite ends the write side once, whether triggered by a FIN header or by the
// xgress tx loop ending.
func (self *XgressConn) closeWrite() {
	if !self.flags.CompareAndSet(writeClosedFlag, false, true) {
		return
	}
	if conn, ok := self.Conn.(edge.CloseWriter); ok {
		_ = conn.CloseWrite()
	} else {
		_ = self.Close()
	}
	self.flags.Set(recvFinFlag, true)
}

func (self *XgressConn) Close() error {
	if self.flags.CompareAndSet(closedFlag, false, true) {
		self.flags.Set(writeClosedFlag, true)
		self.flags.Set(recvFinFlag, true)
		self.closeLibsodium()
		self.closeTls13()
		return self.Conn.Close()
	}
	return nil
}

func (self *XgressConn) HandleControlMsg(controlType xgress.ControlType, headers channel.Headers, responder xgress.ControlReceiver) error {
	if controlType == xgress.ControlTypeTraceRoute {
		connType := ConnType(self.flags.GetBits(connTypeFlagStart, connTypeFlagWidth))
		// TODO: find a way to get terminator id for hopId
		xgress.RespondToTraceRequest(headers, connType.String(), "", responder)
		return nil
	}
	return fmt.Errorf("unhandled control type: %v", controlType)
}
