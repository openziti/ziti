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
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"io"
	"math/big"
	"net"
	"net/url"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/openziti/sdk-golang/v2/xgress"
	"github.com/openziti/sdk-golang/v2/ziti/edge"
	"github.com/openziti/sdk-golang/v2/ziti/edge/e2ee"
	"github.com/openziti/secretstream"
	"github.com/stretchr/testify/require"
)

const (
	libsodiumTestTrustDomain = "test.example.com"
	libsodiumTestServiceId   = "service-1"
	libsodiumTestDialer      = "router/router-1"
	libsodiumTestHost        = "identity/identity-1"
)

// libsodiumTestNetwork is a network root that issues endpoint certificates and a controller key
// that signs Circuit JWTs.
type libsodiumTestNetwork struct {
	rootKey       *ecdsa.PrivateKey
	root          *x509.Certificate
	controllerKey *ecdsa.PrivateKey
	serial        int64
}

func newLibsodiumTestNetwork() (*libsodiumTestNetwork, error) {
	rootKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}

	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "test network root"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &rootKey.PublicKey, rootKey)
	if err != nil {
		return nil, err
	}
	root, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}

	controllerKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}

	return &libsodiumTestNetwork{rootKey: rootKey, root: root, controllerKey: controllerKey, serial: 1}, nil
}

// newCertificate returns a certificate for endpoint, such as router/router-1, with the SPIFFE ID
// of that endpoint and both extended key usages.
func (self *libsodiumTestNetwork) newCertificate(endpoint string) (*tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}

	self.serial++
	template := &x509.Certificate{
		SerialNumber: big.NewInt(self.serial),
		Subject:      pkix.Name{CommonName: endpoint},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth},
		URIs:         []*url.URL{{Scheme: "spiffe", Host: libsodiumTestTrustDomain, Path: "/" + endpoint}},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, self.root, &key.PublicKey, self.rootKey)
	if err != nil {
		return nil, err
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}

	return &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, nil
}

func (self *libsodiumTestNetwork) controllerPublicKey(*jwt.Token) (any, error) {
	return &self.controllerKey.PublicKey, nil
}

// newNegotiation returns the e2ee.Negotiation of endpoint for the libsodium mode.
func (self *libsodiumTestNetwork) newNegotiation(endpoint string, handshakeTimeout time.Duration) (*e2ee.Negotiation, error) {
	certificate, err := self.newCertificate(endpoint)
	if err != nil {
		return nil, err
	}

	roots := x509.NewCertPool()
	roots.AddCert(self.root)

	return &e2ee.Negotiation{
		SupportedModes:   []string{e2ee.ModeLibsodium},
		Endpoint:         endpoint,
		ServiceId:        libsodiumTestServiceId,
		Certificate:      certificate,
		Roots:            roots,
		TrustDomains:     []string{libsodiumTestTrustDomain},
		HandshakeTimeout: handshakeTimeout,
		Keyfunc:          self.controllerPublicKey,
	}, nil
}

// libsodiumTestCircuit holds the two ends of one libsodium circuit, each with the e2ee.Circuit
// it checked against the same Circuit JWT.
type libsodiumTestCircuit struct {
	dialerCircuit *e2ee.Circuit
	hostCircuit   *e2ee.Circuit
}

// newCircuit returns a libsodium circuit with id circuitId between libsodiumTestDialer and
// libsodiumTestHost. Each end waits handshakeTimeout for its peer.
func (self *libsodiumTestNetwork) newCircuit(circuitId string, handshakeTimeout time.Duration) (*libsodiumTestCircuit, error) {
	dialerNegotiation, err := self.newNegotiation(libsodiumTestDialer, handshakeTimeout)
	if err != nil {
		return nil, err
	}
	hostNegotiation, err := self.newNegotiation(libsodiumTestHost, handshakeTimeout)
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
		Mode:                e2ee.ModeLibsodium,
	}).SignedString(self.controllerKey)
	if err != nil {
		return nil, err
	}

	headers := map[int32][]byte{
		edge.E2EEDeterminedModeHeader: []byte(e2ee.ModeLibsodium),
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

// libsodiumTestConn is the conn under an XgressConn. Read returns the queued chunks, then blocks
// until Close. Write records what it is given.
type libsodiumTestConn struct {
	net.Conn
	toRead  chan []byte
	closed  chan struct{}
	written bytes.Buffer
}

func newLibsodiumTestConn(toRead ...string) *libsodiumTestConn {
	conn := &libsodiumTestConn{
		toRead: make(chan []byte, len(toRead)),
		closed: make(chan struct{}),
	}
	for _, chunk := range toRead {
		conn.toRead <- []byte(chunk)
	}
	return conn
}

func (self *libsodiumTestConn) Read(p []byte) (int, error) {
	select {
	case chunk := <-self.toRead:
		return copy(p, chunk), nil
	case <-self.closed:
		return 0, io.EOF
	}
}

func (self *libsodiumTestConn) Write(p []byte) (int, error) {
	return self.written.Write(p)
}

func (self *libsodiumTestConn) Close() error {
	close(self.closed)
	return nil
}

func (self *libsodiumTestConn) SetReadDeadline(time.Time) error {
	return nil
}

func (self *libsodiumTestConn) SetWriteDeadline(time.Time) error {
	return nil
}

// libsodiumTestEnds holds the dialer's and the host's XgressConn of one libsodium circuit, set
// up and not yet started.
type libsodiumTestEnds struct {
	circuit    *libsodiumTestCircuit
	dialerConn *libsodiumTestConn
	hostConn   *libsodiumTestConn
	dialer     *XgressConn
	host       *XgressConn
}

func newLibsodiumTestEnds(circuitId string, handshakeTimeout time.Duration, dialerConn *libsodiumTestConn, hostConn *libsodiumTestConn) (*libsodiumTestEnds, error) {
	network, err := newLibsodiumTestNetwork()
	if err != nil {
		return nil, err
	}
	circuit, err := network.newCircuit(circuitId, handshakeTimeout)
	if err != nil {
		return nil, err
	}

	dialer := NewXgressConn(dialerConn, false, ConnTypeTunnel)
	if err = dialer.SetupLibsodiumClient(circuit.dialerCircuit); err != nil {
		return nil, err
	}

	host := NewXgressConn(hostConn, false, ConnTypeTunnel)
	host.SetupLibsodiumServer(circuit.hostCircuit)

	return &libsodiumTestEnds{circuit: circuit, dialerConn: dialerConn, hostConn: hostConn, dialer: dialer, host: host}, nil
}

// relayPayload passes the next payload of from to to, as a circuit does. It returns the payload.
func relayPayload(from *XgressConn, to *XgressConn) ([]byte, error) {
	data, headers, err := from.ReadPayload()
	if err != nil {
		return nil, err
	}
	_, err = to.WritePayload(data, headers)
	return data, err
}

// exchangePeerJwts relays the two peer-signed JWTs and the two Secretstream headers.
func (self *libsodiumTestEnds) exchangePeerJwts() error {
	if _, err := relayPayload(self.dialer, self.host); err != nil {
		return err
	}
	if _, err := relayPayload(self.host, self.dialer); err != nil {
		return err
	}
	if _, err := relayPayload(self.host, self.dialer); err != nil {
		return err
	}
	_, err := relayPayload(self.dialer, self.host)
	return err
}

// libsodiumReadResult is what one ReadPayload call returned.
type libsodiumReadResult struct {
	data []byte
	err  error
}

func readPayloadTo(conn *XgressConn, result chan<- libsodiumReadResult) {
	data, _, err := conn.ReadPayload()
	result <- libsodiumReadResult{data: data, err: err}
}

func Test_Libsodium_Handshake(t *testing.T) {
	t.Run("the dialer's first payload is its peer-signed JWT", func(t *testing.T) {
		ends, err := newLibsodiumTestEnds("circuit-1", time.Minute, newLibsodiumTestConn("from the dialer"), newLibsodiumTestConn())
		require.NoError(t, err)

		payload, _, err := ends.dialer.ReadPayload()

		require.NoError(t, err)
		claims, err := ends.circuit.hostCircuit.VerifyPeerJwt(string(payload), nil)
		require.NoError(t, err)
		require.Equal(t, libsodiumTestDialer, claims.Subject)
	})

	t.Run("the host's first payload is its peer-signed JWT", func(t *testing.T) {
		ends, err := newLibsodiumTestEnds("circuit-1", time.Minute, newLibsodiumTestConn(), newLibsodiumTestConn("from the host"))
		require.NoError(t, err)
		_, err = relayPayload(ends.dialer, ends.host)
		require.NoError(t, err)

		payload, _, err := ends.host.ReadPayload()

		require.NoError(t, err)
		claims := &e2ee.PeerClaims{}
		_, _, err = jwt.NewParser().ParseUnverified(string(payload), claims)
		require.NoError(t, err)
		require.Equal(t, libsodiumTestHost, claims.Subject)
		require.NotEmpty(t, claims.PeerPublicKey, "the host returns the dialer's public key")
	})

	t.Run("each end sends its Secretstream header after the peer-signed JWTs", func(t *testing.T) {
		ends, err := newLibsodiumTestEnds("circuit-1", time.Minute, newLibsodiumTestConn(), newLibsodiumTestConn())
		require.NoError(t, err)
		_, err = relayPayload(ends.dialer, ends.host)
		require.NoError(t, err)
		_, err = relayPayload(ends.host, ends.dialer)
		require.NoError(t, err)

		hostHeader, err := relayPayload(ends.host, ends.dialer)
		require.NoError(t, err)
		dialerHeader, err := relayPayload(ends.dialer, ends.host)
		require.NoError(t, err)

		require.Len(t, hostHeader, secretstream.StreamHeaderBytes)
		require.Len(t, dialerHeader, secretstream.StreamHeaderBytes)
	})
}

func Test_Libsodium_Data(t *testing.T) {
	t.Run("the host decrypts what the dialer read from its conn", func(t *testing.T) {
		ends, err := newLibsodiumTestEnds("circuit-1", time.Minute, newLibsodiumTestConn("from the dialer"), newLibsodiumTestConn())
		require.NoError(t, err)
		require.NoError(t, ends.exchangePeerJwts())

		payload, err := relayPayload(ends.dialer, ends.host)

		require.NoError(t, err)
		require.Equal(t, "from the dialer", ends.hostConn.written.String())
		require.NotContains(t, string(payload), "from the dialer", "the payload on the circuit is encrypted")
	})

	t.Run("the dialer decrypts what the host read from its conn", func(t *testing.T) {
		ends, err := newLibsodiumTestEnds("circuit-1", time.Minute, newLibsodiumTestConn(), newLibsodiumTestConn("from the host"))
		require.NoError(t, err)
		require.NoError(t, ends.exchangePeerJwts())

		payload, err := relayPayload(ends.host, ends.dialer)

		require.NoError(t, err)
		require.Equal(t, "from the host", ends.dialerConn.written.String())
		require.NotContains(t, string(payload), "from the host", "the payload on the circuit is encrypted")
	})
}

func Test_Libsodium_Failures(t *testing.T) {
	t.Run("a host does not read its conn before the dialer's peer-signed JWT arrives", func(t *testing.T) {
		ends, err := newLibsodiumTestEnds("circuit-1", 50*time.Millisecond, newLibsodiumTestConn(), newLibsodiumTestConn("from the host"))
		require.NoError(t, err)

		payload, _, err := ends.host.ReadPayload()

		require.Error(t, err)
		require.Equal(t, e2ee.PeerTokenTimeout, e2ee.NameOf(err))
		require.Empty(t, payload)
		require.Len(t, ends.hostConn.toRead, 1, "the conn was not read")
	})

	t.Run("a dialer does not read its conn before the host's peer-signed JWT arrives", func(t *testing.T) {
		ends, err := newLibsodiumTestEnds("circuit-1", 50*time.Millisecond, newLibsodiumTestConn("from the dialer"), newLibsodiumTestConn())
		require.NoError(t, err)
		_, _, err = ends.dialer.ReadPayload()
		require.NoError(t, err)

		payload, _, err := ends.dialer.ReadPayload()

		require.Error(t, err)
		require.Equal(t, e2ee.PeerTokenTimeout, e2ee.NameOf(err))
		require.Empty(t, payload)
		require.Len(t, ends.dialerConn.toRead, 1, "the conn was not read")
	})

	t.Run("a host refuses a first payload that is not a peer-signed JWT", func(t *testing.T) {
		ends, err := newLibsodiumTestEnds("circuit-1", time.Minute, newLibsodiumTestConn(), newLibsodiumTestConn("from the host"))
		require.NoError(t, err)

		_, writeErr := ends.host.WritePayload([]byte("not a peer-signed JWT"), nil)
		_, _, readErr := ends.host.ReadPayload()

		require.Error(t, writeErr)
		require.Error(t, readErr)
		require.Empty(t, ends.hostConn.written.Bytes(), "nothing reached the conn")
		require.Len(t, ends.hostConn.toRead, 1, "the conn was not read")
	})

	t.Run("a host refuses the peer-signed JWT of another circuit", func(t *testing.T) {
		ends, err := newLibsodiumTestEnds("circuit-1", time.Minute, newLibsodiumTestConn(), newLibsodiumTestConn())
		require.NoError(t, err)
		other, err := newLibsodiumTestEnds("circuit-2", time.Minute, newLibsodiumTestConn(), newLibsodiumTestConn())
		require.NoError(t, err)

		_, err = relayPayload(other.dialer, ends.host)

		require.Error(t, err)
	})

	t.Run("a dialer refuses the peer-signed JWT of another circuit", func(t *testing.T) {
		ends, err := newLibsodiumTestEnds("circuit-1", time.Minute, newLibsodiumTestConn(), newLibsodiumTestConn())
		require.NoError(t, err)
		other, err := newLibsodiumTestEnds("circuit-2", time.Minute, newLibsodiumTestConn(), newLibsodiumTestConn())
		require.NoError(t, err)
		_, err = relayPayload(other.dialer, other.host)
		require.NoError(t, err)

		_, err = relayPayload(other.host, ends.dialer)

		require.Error(t, err)
		require.Empty(t, ends.dialerConn.written.Bytes(), "nothing reached the conn")
	})

	t.Run("closing the conn ends a handshake that is waiting for the peer", func(t *testing.T) {
		ends, err := newLibsodiumTestEnds("circuit-1", time.Minute, newLibsodiumTestConn(), newLibsodiumTestConn())
		require.NoError(t, err)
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
