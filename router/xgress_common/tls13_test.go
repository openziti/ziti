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
	"crypto/x509"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/openziti/sdk-golang/v2/xgress"
	"github.com/openziti/sdk-golang/v2/ziti/edge"
	"github.com/openziti/sdk-golang/v2/ziti/edge/e2ee"
	"github.com/stretchr/testify/require"
)

const (
	tls13TestRecordTypeHandshake = 0x16
	tls13TestClientHello         = 0x01
)

// newTls13Negotiation returns the e2ee.Negotiation of endpoint for the tls13 mode. The endpoint
// presents a certificate that names certEndpoint.
func (self *libsodiumTestNetwork) newTls13Negotiation(endpoint string, certEndpoint string, handshakeTimeout time.Duration) (*e2ee.Negotiation, error) {
	certificate, err := self.newCertificate(certEndpoint)
	if err != nil {
		return nil, err
	}

	roots := x509.NewCertPool()
	roots.AddCert(self.root)

	return &e2ee.Negotiation{
		SupportedModes:   []string{e2ee.ModeTls13},
		Endpoint:         endpoint,
		ServiceId:        libsodiumTestServiceId,
		Certificate:      certificate,
		Roots:            roots,
		TrustDomains:     []string{libsodiumTestTrustDomain},
		HandshakeTimeout: handshakeTimeout,
		Keyfunc:          self.controllerPublicKey,
	}, nil
}

// newTls13Circuit returns a tls13 circuit with id circuitId between libsodiumTestDialer and
// libsodiumTestHost. The dialer presents a certificate that names dialerCertEndpoint. Each end
// waits handshakeTimeout for the handshake.
func (self *libsodiumTestNetwork) newTls13Circuit(circuitId string, dialerCertEndpoint string, handshakeTimeout time.Duration) (*libsodiumTestCircuit, error) {
	dialerNegotiation, err := self.newTls13Negotiation(libsodiumTestDialer, dialerCertEndpoint, handshakeTimeout)
	if err != nil {
		return nil, err
	}
	hostNegotiation, err := self.newTls13Negotiation(libsodiumTestHost, libsodiumTestHost, handshakeTimeout)
	if err != nil {
		return nil, err
	}

	dialerOffer, err := dialerNegotiation.NewOffer(e2ee.RoleDialer, true)
	if err != nil {
		return nil, err
	}
	hostOffer, err := hostNegotiation.NewOffer(e2ee.RoleHost, true)
	if err != nil {
		return nil, err
	}

	now := time.Now()
	circuitJwt, err := jwt.NewWithClaims(jwt.SigningMethodES256, &e2ee.CircuitClaims{
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    "https://controller.test.example.com",
			Audience:  jwt.ClaimStrings{libsodiumTestDialer, libsodiumTestHost},
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(3 * time.Minute)),
		},
		InitiatingIdentity:  libsodiumTestDialer,
		TerminatingIdentity: libsodiumTestHost,
		ServiceId:           libsodiumTestServiceId,
		CircuitId:           circuitId,
		DialNonce:           dialerOffer.DialNonce(),
		Mode:                e2ee.ModeTls13,
	}).SignedString(self.controllerKey)
	if err != nil {
		return nil, err
	}

	headers := map[int32][]byte{
		edge.E2EEDeterminedModeHeader: []byte(e2ee.ModeTls13),
		edge.E2EECircuitJWTHeader:     []byte(circuitJwt),
	}

	dialerCircuit, err := dialerOffer.Check(headers, circuitId)
	if err != nil {
		return nil, err
	}
	hostCircuit, err := hostOffer.Check(headers, circuitId)
	if err != nil {
		return nil, err
	}

	return &libsodiumTestCircuit{dialerCircuit: dialerCircuit, hostCircuit: hostCircuit}, nil
}

// tls13TestConn is the conn under an XgressConn. Read returns the queued chunks, then blocks
// until endRead or Close. Write records each call.
type tls13TestConn struct {
	net.Conn
	toRead    chan []byte
	readEnded chan struct{}
	endOnce   sync.Once

	lock   sync.Mutex
	writes []string
}

func newTls13TestConn(toRead ...string) *tls13TestConn {
	conn := &tls13TestConn{
		toRead:    make(chan []byte, len(toRead)),
		readEnded: make(chan struct{}),
	}
	for _, chunk := range toRead {
		conn.toRead <- []byte(chunk)
	}
	return conn
}

func (self *tls13TestConn) Read(p []byte) (int, error) {
	select {
	case chunk := <-self.toRead:
		return copy(p, chunk), nil
	case <-self.readEnded:
		return 0, io.EOF
	}
}

func (self *tls13TestConn) Write(p []byte) (int, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	self.writes = append(self.writes, string(p))
	return len(p), nil
}

// written returns the data of each Write call.
func (self *tls13TestConn) written() []string {
	self.lock.Lock()
	defer self.lock.Unlock()
	return append([]string(nil), self.writes...)
}

// endRead makes Read return io.EOF once the queued chunks are read.
func (self *tls13TestConn) endRead() {
	self.endOnce.Do(self.closeReadEnded)
}

func (self *tls13TestConn) closeReadEnded() {
	close(self.readEnded)
}

func (self *tls13TestConn) Close() error {
	self.endRead()
	return nil
}

func (self *tls13TestConn) SetReadDeadline(time.Time) error {
	return nil
}

func (self *tls13TestConn) SetWriteDeadline(time.Time) error {
	return nil
}

// tls13TestEnds holds the dialer's and the host's XgressConn of one tls13 circuit, with the
// handshake started on both.
type tls13TestEnds struct {
	dialerConn *tls13TestConn
	hostConn   *tls13TestConn
	dialer     *XgressConn
	host       *XgressConn
}

// newTls13TestEnds returns the two ends of a tls13 circuit with id circuitId. The dialer presents
// a certificate that names dialerCertEndpoint.
func newTls13TestEnds(circuitId string, dialerCertEndpoint string, handshakeTimeout time.Duration, dialerConn *tls13TestConn, hostConn *tls13TestConn) (*tls13TestEnds, error) {
	network, err := newLibsodiumTestNetwork()
	if err != nil {
		return nil, err
	}
	circuit, err := network.newTls13Circuit(circuitId, dialerCertEndpoint, handshakeTimeout)
	if err != nil {
		return nil, err
	}

	dialer := NewXgressConn(dialerConn, false, ConnTypeTunnel)
	if err = dialer.SetupTls13(circuit.dialerCircuit); err != nil {
		return nil, err
	}

	host := NewXgressConn(hostConn, false, ConnTypeTunnel)
	if err = host.SetupTls13(circuit.hostCircuit); err != nil {
		return nil, err
	}

	return &tls13TestEnds{dialerConn: dialerConn, hostConn: hostConn, dialer: dialer, host: host}, nil
}

// close closes both ends.
func (self *tls13TestEnds) close() {
	_ = self.dialer.Close()
	_ = self.host.Close()
}

// handshake relays the three flights of the TLS handshake.
func (self *tls13TestEnds) handshake() error {
	if _, err := relayPayload(self.dialer, self.host); err != nil {
		return err
	}
	if _, err := relayPayload(self.host, self.dialer); err != nil {
		return err
	}
	_, err := relayPayload(self.dialer, self.host)
	return err
}

func Test_Tls13_Handshake(t *testing.T) {
	t.Run("the dialer's first payload is a TLS ClientHello", func(t *testing.T) {
		ends, err := newTls13TestEnds("circuit-1", libsodiumTestDialer, time.Minute, newTls13TestConn("from the dialer"), newTls13TestConn())
		require.NoError(t, err)
		defer ends.close()

		payload, _, err := ends.dialer.ReadPayload()

		require.NoError(t, err)
		require.Greater(t, len(payload), 5)
		require.Equal(t, byte(tls13TestRecordTypeHandshake), payload[0])
		require.Equal(t, byte(tls13TestClientHello), payload[5])
	})

	t.Run("the host answers the ClientHello", func(t *testing.T) {
		ends, err := newTls13TestEnds("circuit-1", libsodiumTestDialer, time.Minute, newTls13TestConn(), newTls13TestConn("from the host"))
		require.NoError(t, err)
		defer ends.close()
		_, err = relayPayload(ends.dialer, ends.host)
		require.NoError(t, err)

		payload, _, err := ends.host.ReadPayload()

		require.NoError(t, err)
		require.NotEmpty(t, payload)
		require.Equal(t, byte(tls13TestRecordTypeHandshake), payload[0])
		require.Len(t, ends.hostConn.toRead, 1, "the conn was not read")
	})

	t.Run("both ends finish the handshake in three payloads", func(t *testing.T) {
		ends, err := newTls13TestEnds("circuit-1", libsodiumTestDialer, time.Minute, newTls13TestConn(), newTls13TestConn())
		require.NoError(t, err)
		defer ends.close()

		err = ends.handshake()

		require.NoError(t, err)
		require.True(t, ends.dialer.tls13.established())
		require.True(t, ends.host.tls13.established())
	})
}

func Test_Tls13_Data(t *testing.T) {
	t.Run("the host decrypts what the dialer read from its conn", func(t *testing.T) {
		ends, err := newTls13TestEnds("circuit-1", libsodiumTestDialer, time.Minute, newTls13TestConn("from the dialer"), newTls13TestConn())
		require.NoError(t, err)
		defer ends.close()
		require.NoError(t, ends.handshake())

		payload, err := relayPayload(ends.dialer, ends.host)

		require.NoError(t, err)
		require.Equal(t, []string{"from the dialer"}, ends.hostConn.written())
		require.NotContains(t, string(payload), "from the dialer", "the payload on the circuit is encrypted")
	})

	t.Run("the dialer decrypts what the host read from its conn", func(t *testing.T) {
		ends, err := newTls13TestEnds("circuit-1", libsodiumTestDialer, time.Minute, newTls13TestConn(), newTls13TestConn("from the host"))
		require.NoError(t, err)
		defer ends.close()
		require.NoError(t, ends.handshake())

		payload, err := relayPayload(ends.host, ends.dialer)

		require.NoError(t, err)
		require.Equal(t, []string{"from the host"}, ends.dialerConn.written())
		require.NotContains(t, string(payload), "from the host", "the payload on the circuit is encrypted")
	})

	t.Run("two chunks in one payload reach the conn as two writes", func(t *testing.T) {
		ends, err := newTls13TestEnds("circuit-1", libsodiumTestDialer, time.Minute, newTls13TestConn("one", "two"), newTls13TestConn())
		require.NoError(t, err)
		defer ends.close()
		require.NoError(t, ends.handshake())
		first, _, err := ends.dialer.ReadPayload()
		require.NoError(t, err)
		second, _, err := ends.dialer.ReadPayload()
		require.NoError(t, err)

		_, err = ends.host.WritePayload(append(first, second...), nil)

		require.NoError(t, err)
		require.Equal(t, []string{"one", "two"}, ends.hostConn.written())
	})

	t.Run("a chunk split across two payloads reaches the conn as one write", func(t *testing.T) {
		ends, err := newTls13TestEnds("circuit-1", libsodiumTestDialer, time.Minute, newTls13TestConn("from the dialer"), newTls13TestConn())
		require.NoError(t, err)
		defer ends.close()
		require.NoError(t, ends.handshake())
		payload, _, err := ends.dialer.ReadPayload()
		require.NoError(t, err)

		_, firstErr := ends.host.WritePayload(payload[:10], nil)
		writtenAfterFirst := ends.hostConn.written()
		_, secondErr := ends.host.WritePayload(payload[10:], nil)

		require.NoError(t, firstErr)
		require.NoError(t, secondErr)
		require.Empty(t, writtenAfterFirst, "nothing reaches the conn before the whole chunk arrives")
		require.Equal(t, []string{"from the dialer"}, ends.hostConn.written())
	})

	t.Run("an empty chunk reaches the conn as an empty write", func(t *testing.T) {
		ends, err := newTls13TestEnds("circuit-1", libsodiumTestDialer, time.Minute, newTls13TestConn(""), newTls13TestConn())
		require.NoError(t, err)
		defer ends.close()
		require.NoError(t, ends.handshake())

		_, err = relayPayload(ends.dialer, ends.host)

		require.NoError(t, err)
		require.Equal(t, []string{""}, ends.hostConn.written())
	})

	t.Run("a conn that ends sends the TLS close_notify before it reports the close", func(t *testing.T) {
		ends, err := newTls13TestEnds("circuit-1", libsodiumTestDialer, time.Minute, newTls13TestConn(), newTls13TestConn())
		require.NoError(t, err)
		defer ends.close()
		require.NoError(t, ends.handshake())
		ends.dialerConn.endRead()

		closeNotify, err := relayPayload(ends.dialer, ends.host)
		_, _, readErr := ends.dialer.ReadPayload()

		require.NoError(t, err)
		require.NotEmpty(t, closeNotify)
		require.ErrorIs(t, readErr, xgress.ErrPeerClosed)
		require.Empty(t, ends.hostConn.written())
	})
}

func Test_Tls13_Failures(t *testing.T) {
	t.Run("a host does not read its conn before the dialer's ClientHello arrives", func(t *testing.T) {
		ends, err := newTls13TestEnds("circuit-1", libsodiumTestDialer, 50*time.Millisecond, newTls13TestConn(), newTls13TestConn("from the host"))
		require.NoError(t, err)
		defer ends.close()

		payload, _, err := ends.host.ReadPayload()

		require.Error(t, err)
		require.Equal(t, e2ee.TlsHandshakeTimeout, e2ee.NameOf(err))
		require.Empty(t, payload)
		require.Len(t, ends.hostConn.toRead, 1, "the conn was not read")
	})

	t.Run("a dialer does not read its conn before the host answers", func(t *testing.T) {
		ends, err := newTls13TestEnds("circuit-1", libsodiumTestDialer, 50*time.Millisecond, newTls13TestConn("from the dialer"), newTls13TestConn())
		require.NoError(t, err)
		defer ends.close()
		_, _, err = ends.dialer.ReadPayload()
		require.NoError(t, err)

		payload, _, err := ends.dialer.ReadPayload()

		require.Error(t, err)
		require.Equal(t, e2ee.TlsHandshakeTimeout, e2ee.NameOf(err))
		require.Empty(t, payload)
		require.Len(t, ends.dialerConn.toRead, 1, "the conn was not read")
	})

	t.Run("a host refuses a first payload that is not a TLS record", func(t *testing.T) {
		ends, err := newTls13TestEnds("circuit-1", libsodiumTestDialer, time.Minute, newTls13TestConn(), newTls13TestConn("from the host"))
		require.NoError(t, err)
		defer ends.close()

		_, err = ends.host.WritePayload([]byte("not a TLS record"), nil)

		require.Error(t, err)
		require.Empty(t, ends.hostConn.written(), "nothing reached the conn")
		require.Len(t, ends.hostConn.toRead, 1, "the conn was not read")
	})

	t.Run("a host refuses the ClientHello of another circuit", func(t *testing.T) {
		ends, err := newTls13TestEnds("circuit-1", libsodiumTestDialer, time.Minute, newTls13TestConn(), newTls13TestConn())
		require.NoError(t, err)
		defer ends.close()
		other, err := newTls13TestEnds("circuit-2", libsodiumTestDialer, time.Minute, newTls13TestConn(), newTls13TestConn())
		require.NoError(t, err)
		defer other.close()

		_, err = relayPayload(other.dialer, ends.host)

		require.Error(t, err)
		require.False(t, ends.host.tls13.established())
	})

	t.Run("a host refuses a dialer whose certificate names another endpoint", func(t *testing.T) {
		ends, err := newTls13TestEnds("circuit-1", "router/router-2", time.Minute, newTls13TestConn(), newTls13TestConn("from the host"))
		require.NoError(t, err)
		defer ends.close()

		err = ends.handshake()

		require.Error(t, err)
		require.Equal(t, e2ee.PeerIdentityMismatch, e2ee.NameOf(err))
		require.False(t, ends.host.tls13.established())
		require.Len(t, ends.hostConn.toRead, 1, "the conn was not read")
	})

	t.Run("a host refuses a payload that was changed on the circuit", func(t *testing.T) {
		ends, err := newTls13TestEnds("circuit-1", libsodiumTestDialer, time.Minute, newTls13TestConn("from the dialer"), newTls13TestConn())
		require.NoError(t, err)
		defer ends.close()
		require.NoError(t, ends.handshake())
		payload, _, err := ends.dialer.ReadPayload()
		require.NoError(t, err)
		payload[len(payload)-1] ^= 0xFF

		_, err = ends.host.WritePayload(payload, nil)

		require.Error(t, err)
		require.Empty(t, ends.hostConn.written(), "nothing reached the conn")
	})

	t.Run("closing the conn ends a handshake that is waiting for the peer", func(t *testing.T) {
		ends, err := newTls13TestEnds("circuit-1", libsodiumTestDialer, time.Minute, newTls13TestConn(), newTls13TestConn())
		require.NoError(t, err)
		defer ends.close()
		result := make(chan libsodiumReadResult, 1)
		go readPayloadTo(ends.host, result)

		require.NoError(t, ends.host.Close())

		select {
		case read := <-result:
			require.ErrorIs(t, read.err, xgress.ErrPeerClosed)
		case <-time.After(5 * time.Second):
			require.Fail(t, "ReadPayload did not return after Close")
		}
	})
}
