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
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net/url"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/openziti/identity"
	"github.com/openziti/sdk-golang/v2/ziti/edge"
	"github.com/openziti/sdk-golang/v2/ziti/edge/e2ee"
	"github.com/openziti/ziti/v2/common/netsettings"
	"github.com/stretchr/testify/require"
)

const (
	e2eeTestRouterId    = "test-router"
	e2eeTestTrustDomain = "test.trust.domain"
	e2eeTestServiceId   = "test-service-id"
	e2eeTestCircuitId   = "test-circuit-id"
	e2eeTestKeyId       = "test-kid"
)

// e2eeTestIdentity supplies the router's client cert and server cert.
type e2eeTestIdentity struct {
	identity.Identity
	cert       *tls.Certificate
	serverCert *tls.Certificate
}

func (self *e2eeTestIdentity) Cert() *tls.Certificate {
	return self.cert
}

func (self *e2eeTestIdentity) ServerCert() []*tls.Certificate {
	return []*tls.Certificate{self.serverCert}
}

func (self *e2eeTestIdentity) CA() *x509.CertPool {
	return x509.NewCertPool()
}

// e2eeTestKeys returns key for every Circuit JWT.
type e2eeTestKeys struct {
	key *ecdsa.PublicKey
}

func (self *e2eeTestKeys) lookup(*jwt.Token) (any, error) {
	return self.key, nil
}

// newE2EETestCert returns a self-signed certificate with the SPIFFE ID
// spiffe://test.trust.domain/router/<routerId>, or without a URI SAN when routerId is empty.
func newE2EETestCert(routerId string) (*tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}

	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "test"},
		NotBefore:    time.Now().Add(-time.Minute),
		NotAfter:     time.Now().Add(time.Hour),
	}
	if routerId != "" {
		template.URIs = []*url.URL{{Scheme: "spiffe", Host: e2eeTestTrustDomain, Path: "/router/" + routerId}}
	}

	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}

	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}

	return &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, nil
}

// newE2EETestRouterId returns the id of the test router with the given client cert and server
// cert.
func newE2EETestRouterId(cert *tls.Certificate, serverCert *tls.Certificate) *identity.TokenId {
	return &identity.TokenId{
		Identity: &e2eeTestIdentity{cert: cert, serverCert: serverCert},
		Token:    e2eeTestRouterId,
	}
}

// signE2EETestCircuitJwt returns a Circuit JWT for a circuit the test router dials, signed by key.
func signE2EETestCircuitJwt(key *ecdsa.PrivateKey, mode string, dialNonce string) (string, error) {
	dialer := "router/" + e2eeTestRouterId
	host := "identity/test-host"

	token := jwt.NewWithClaims(jwt.SigningMethodES256, &e2ee.CircuitClaims{
		RegisteredClaims: jwt.RegisteredClaims{
			Audience:  jwt.ClaimStrings{dialer, host},
			IssuedAt:  jwt.NewNumericDate(time.Now()),
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Minute)),
		},
		InitiatingIdentity:  dialer,
		TerminatingIdentity: host,
		ServiceId:           e2eeTestServiceId,
		CircuitId:           e2eeTestCircuitId,
		DialNonce:           dialNonce,
		Mode:                mode,
	})
	token.Header["kid"] = e2eeTestKeyId

	return token.SignedString(key)
}

func Test_RouterE2EEModes(t *testing.T) {
	t.Run("returns the implemented modes when both certs have the router's SPIFFE ID", func(t *testing.T) {
		req := require.New(t)
		cert, err := newE2EETestCert(e2eeTestRouterId)
		req.NoError(err)
		serverCert, err := newE2EETestCert(e2eeTestRouterId)
		req.NoError(err)

		modes := RouterE2EEModes(newE2EETestRouterId(cert, serverCert))

		req.Equal([]string{"tls13", "libsodium"}, modes)
	})

	t.Run("does not return modes when the client cert does not have the router's SPIFFE ID", func(t *testing.T) {
		req := require.New(t)
		cert, err := newE2EETestCert("")
		req.NoError(err)
		serverCert, err := newE2EETestCert(e2eeTestRouterId)
		req.NoError(err)

		modes := RouterE2EEModes(newE2EETestRouterId(cert, serverCert))

		req.Empty(modes)
	})

	t.Run("does not return modes when the server cert does not have the router's SPIFFE ID", func(t *testing.T) {
		req := require.New(t)
		cert, err := newE2EETestCert(e2eeTestRouterId)
		req.NoError(err)
		serverCert, err := newE2EETestCert("")
		req.NoError(err)

		modes := RouterE2EEModes(newE2EETestRouterId(cert, serverCert))

		req.Empty(modes)
	})
}

func Test_NewE2EENegotiation(t *testing.T) {
	t.Run("sends the implemented modes the Network Settings allow in the order of the Network Settings", func(t *testing.T) {
		req := require.New(t)
		cert, err := newE2EETestCert(e2eeTestRouterId)
		req.NoError(err)
		serverCert, err := newE2EETestCert(e2eeTestRouterId)
		req.NoError(err)
		routerId := newE2EETestRouterId(cert, serverCert)
		settings := netsettings.NewValues()
		req.NoError(settings.Store(netsettings.Lookup(netsettings.E2EEAllowedModes.Path()),
			netsettings.Value{Type: netsettings.TypeStringList, StringList: []string{"libsodium", "tls13"}}, netsettings.SourceStored, time.Now()))
		keys := &e2eeTestKeys{}

		negotiation := NewE2EENegotiation(routerId, settings, keys.lookup, []string{"tls13", "libsodium", "other"}, e2eeTestServiceId, e2ee.RoleDialer)

		req.Equal([]string{"libsodium", "tls13"}, negotiation.SupportedModes)
		req.Equal("router/"+e2eeTestRouterId, negotiation.Endpoint, "the endpoint should be the router")
		req.Equal([]string{e2eeTestTrustDomain}, negotiation.TrustDomains, "the trust domain should be the one in the client cert")
		req.Equal(e2eeTestServiceId, negotiation.ServiceId)
		req.True(negotiation.AllowLegacy)
		req.NotNil(negotiation.Keyfunc)
	})

	t.Run("presents the client cert when it dials", func(t *testing.T) {
		req := require.New(t)
		cert, err := newE2EETestCert(e2eeTestRouterId)
		req.NoError(err)
		serverCert, err := newE2EETestCert(e2eeTestRouterId)
		req.NoError(err)
		routerId := newE2EETestRouterId(cert, serverCert)
		keys := &e2eeTestKeys{}

		negotiation := NewE2EENegotiation(routerId, netsettings.NewValues(), keys.lookup, []string{"libsodium"}, e2eeTestServiceId, e2ee.RoleDialer)

		req.Same(cert, negotiation.Certificate)
	})

	t.Run("presents the server cert when it hosts", func(t *testing.T) {
		req := require.New(t)
		cert, err := newE2EETestCert(e2eeTestRouterId)
		req.NoError(err)
		serverCert, err := newE2EETestCert(e2eeTestRouterId)
		req.NoError(err)
		routerId := newE2EETestRouterId(cert, serverCert)
		keys := &e2eeTestKeys{}

		negotiation := NewE2EENegotiation(routerId, netsettings.NewValues(), keys.lookup, []string{"libsodium"}, e2eeTestServiceId, e2ee.RoleHost)

		req.Same(serverCert, negotiation.Certificate)
	})

	t.Run("does not send supported modes when the client cert does not have the router's SPIFFE ID", func(t *testing.T) {
		req := require.New(t)
		cert, err := newE2EETestCert("")
		req.NoError(err)
		serverCert, err := newE2EETestCert(e2eeTestRouterId)
		req.NoError(err)
		routerId := newE2EETestRouterId(cert, serverCert)
		keys := &e2eeTestKeys{}

		negotiation := NewE2EENegotiation(routerId, netsettings.NewValues(), keys.lookup, []string{"libsodium"}, e2eeTestServiceId, e2ee.RoleDialer)

		req.Empty(negotiation.SupportedModes)
	})

	t.Run("does not send supported modes when the server cert does not have the router's SPIFFE ID", func(t *testing.T) {
		req := require.New(t)
		cert, err := newE2EETestCert(e2eeTestRouterId)
		req.NoError(err)
		serverCert, err := newE2EETestCert("")
		req.NoError(err)
		routerId := newE2EETestRouterId(cert, serverCert)
		keys := &e2eeTestKeys{}

		negotiation := NewE2EENegotiation(routerId, netsettings.NewValues(), keys.lookup, []string{"libsodium"}, e2eeTestServiceId, e2ee.RoleDialer)

		req.Empty(negotiation.SupportedModes)
	})

	t.Run("does not send supported modes when the server cert has another router's SPIFFE ID", func(t *testing.T) {
		req := require.New(t)
		cert, err := newE2EETestCert(e2eeTestRouterId)
		req.NoError(err)
		serverCert, err := newE2EETestCert("other-router")
		req.NoError(err)
		routerId := newE2EETestRouterId(cert, serverCert)
		keys := &e2eeTestKeys{}

		negotiation := NewE2EENegotiation(routerId, netsettings.NewValues(), keys.lookup, []string{"libsodium"}, e2eeTestServiceId, e2ee.RoleDialer)

		req.Empty(negotiation.SupportedModes)
	})

	t.Run("does not send supported modes when the router does not implement a mode", func(t *testing.T) {
		req := require.New(t)
		cert, err := newE2EETestCert(e2eeTestRouterId)
		req.NoError(err)
		serverCert, err := newE2EETestCert(e2eeTestRouterId)
		req.NoError(err)
		routerId := newE2EETestRouterId(cert, serverCert)
		keys := &e2eeTestKeys{}

		negotiation := NewE2EENegotiation(routerId, netsettings.NewValues(), keys.lookup, nil, e2eeTestServiceId, e2ee.RoleDialer)

		req.Empty(negotiation.SupportedModes)
	})

	t.Run("does not allow Legacy E2EE when e2ee.allowLegacy is false", func(t *testing.T) {
		req := require.New(t)
		cert, err := newE2EETestCert(e2eeTestRouterId)
		req.NoError(err)
		serverCert, err := newE2EETestCert(e2eeTestRouterId)
		req.NoError(err)
		routerId := newE2EETestRouterId(cert, serverCert)
		settings := netsettings.NewValues()
		req.NoError(settings.Store(netsettings.Lookup(netsettings.E2EEAllowLegacy.Path()),
			netsettings.Value{Type: netsettings.TypeBool, Bool: false}, netsettings.SourceStored, time.Now()))
		keys := &e2eeTestKeys{}

		negotiation := NewE2EENegotiation(routerId, settings, keys.lookup, []string{"libsodium"}, e2eeTestServiceId, e2ee.RoleDialer)

		req.False(negotiation.AllowLegacy)
	})
}

func Test_CheckE2EECircuit(t *testing.T) {
	t.Run("returns a legacy circuit for an offer without modes", func(t *testing.T) {
		req := require.New(t)
		negotiation := &e2ee.Negotiation{AllowLegacy: true}
		offer, err := negotiation.NewOffer(e2ee.RoleDialer, true)
		req.NoError(err)

		circuit, err := CheckE2EECircuit(offer, map[uint32][]byte{}, e2eeTestCircuitId)

		req.NoError(err)
		req.Equal(e2ee.ModeLegacy, circuit.Mode)
	})

	t.Run("returns a legacy circuit for an offer without modes when the controller picked legacy", func(t *testing.T) {
		req := require.New(t)
		negotiation := &e2ee.Negotiation{AllowLegacy: true}
		offer, err := negotiation.NewOffer(e2ee.RoleHost, true)
		req.NoError(err)
		peerData := map[uint32][]byte{
			uint32(edge.E2EEDeterminedModeHeader): []byte(e2ee.ModeLegacy),
		}

		circuit, err := CheckE2EECircuit(offer, peerData, e2eeTestCircuitId)

		req.NoError(err)
		req.Equal(e2ee.ModeLegacy, circuit.Mode)
	})

	t.Run("returns an error for an offer without modes when the controller picked libsodium", func(t *testing.T) {
		req := require.New(t)
		negotiation := &e2ee.Negotiation{AllowLegacy: true}
		offer, err := negotiation.NewOffer(e2ee.RoleHost, true)
		req.NoError(err)
		peerData := map[uint32][]byte{
			uint32(edge.E2EEDeterminedModeHeader): []byte("libsodium"),
		}

		_, err = CheckE2EECircuit(offer, peerData, e2eeTestCircuitId)

		req.ErrorContains(err, "sent no modes")
	})

	t.Run("returns a legacy circuit when the Circuit JWT names the legacy mode", func(t *testing.T) {
		req := require.New(t)
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		req.NoError(err)
		keys := &e2eeTestKeys{key: &key.PublicKey}
		negotiation := &e2ee.Negotiation{
			SupportedModes: []string{"libsodium"},
			AllowLegacy:    true,
			Endpoint:       "router/" + e2eeTestRouterId,
			ServiceId:      e2eeTestServiceId,
			Keyfunc:        keys.lookup,
		}
		offer, err := negotiation.NewOffer(e2ee.RoleDialer, true)
		req.NoError(err)
		circuitJwt, err := signE2EETestCircuitJwt(key, e2ee.ModeLegacy, offer.DialNonce())
		req.NoError(err)
		peerData := map[uint32][]byte{
			uint32(edge.E2EEDeterminedModeHeader): []byte(e2ee.ModeLegacy),
			uint32(edge.E2EECircuitJWTHeader):     []byte(circuitJwt),
		}

		circuit, err := CheckE2EECircuit(offer, peerData, e2eeTestCircuitId)

		req.NoError(err)
		req.Equal(e2ee.ModeLegacy, circuit.Mode)
		req.NotNil(circuit.Claims)
	})

	t.Run("returns an error when the offer sent modes and the circuit does not have a Circuit JWT", func(t *testing.T) {
		req := require.New(t)
		negotiation := &e2ee.Negotiation{SupportedModes: []string{"libsodium"}, AllowLegacy: true}
		offer, err := negotiation.NewOffer(e2ee.RoleDialer, true)
		req.NoError(err)
		peerData := map[uint32][]byte{
			uint32(edge.E2EEDeterminedModeHeader): []byte(e2ee.ModeLegacy),
		}

		_, err = CheckE2EECircuit(offer, peerData, e2eeTestCircuitId)

		req.Error(err)
	})

	t.Run("returns an error when the Circuit JWT is signed by another key", func(t *testing.T) {
		req := require.New(t)
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		req.NoError(err)
		otherKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		req.NoError(err)
		keys := &e2eeTestKeys{key: &key.PublicKey}
		negotiation := &e2ee.Negotiation{
			SupportedModes: []string{"libsodium"},
			AllowLegacy:    true,
			Endpoint:       "router/" + e2eeTestRouterId,
			ServiceId:      e2eeTestServiceId,
			Keyfunc:        keys.lookup,
		}
		offer, err := negotiation.NewOffer(e2ee.RoleDialer, true)
		req.NoError(err)
		circuitJwt, err := signE2EETestCircuitJwt(otherKey, e2ee.ModeLegacy, offer.DialNonce())
		req.NoError(err)
		peerData := map[uint32][]byte{
			uint32(edge.E2EEDeterminedModeHeader): []byte(e2ee.ModeLegacy),
			uint32(edge.E2EECircuitJWTHeader):     []byte(circuitJwt),
		}

		_, err = CheckE2EECircuit(offer, peerData, e2eeTestCircuitId)

		req.Error(err)
	})

	t.Run("returns a libsodium circuit when the Circuit JWT names the libsodium mode", func(t *testing.T) {
		req := require.New(t)
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		req.NoError(err)
		keys := &e2eeTestKeys{key: &key.PublicKey}
		negotiation := &e2ee.Negotiation{
			SupportedModes: []string{"libsodium"},
			AllowLegacy:    true,
			Endpoint:       "router/" + e2eeTestRouterId,
			ServiceId:      e2eeTestServiceId,
			Keyfunc:        keys.lookup,
		}
		offer, err := negotiation.NewOffer(e2ee.RoleDialer, true)
		req.NoError(err)
		circuitJwt, err := signE2EETestCircuitJwt(key, "libsodium", offer.DialNonce())
		req.NoError(err)
		peerData := map[uint32][]byte{
			uint32(edge.E2EEDeterminedModeHeader): []byte("libsodium"),
			uint32(edge.E2EECircuitJWTHeader):     []byte(circuitJwt),
		}

		circuit, err := CheckE2EECircuit(offer, peerData, e2eeTestCircuitId)

		req.NoError(err)
		req.Equal(e2ee.ModeLibsodium, circuit.Mode)
		req.NotNil(circuit.Claims)
	})

	t.Run("returns a tls13 circuit when the Circuit JWT names the tls13 mode", func(t *testing.T) {
		req := require.New(t)
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		req.NoError(err)
		keys := &e2eeTestKeys{key: &key.PublicKey}
		negotiation := &e2ee.Negotiation{
			SupportedModes: []string{"tls13"},
			AllowLegacy:    true,
			Endpoint:       "router/" + e2eeTestRouterId,
			ServiceId:      e2eeTestServiceId,
			Keyfunc:        keys.lookup,
		}
		offer, err := negotiation.NewOffer(e2ee.RoleDialer, true)
		req.NoError(err)
		circuitJwt, err := signE2EETestCircuitJwt(key, "tls13", offer.DialNonce())
		req.NoError(err)
		peerData := map[uint32][]byte{
			uint32(edge.E2EEDeterminedModeHeader): []byte("tls13"),
			uint32(edge.E2EECircuitJWTHeader):     []byte(circuitJwt),
		}

		circuit, err := CheckE2EECircuit(offer, peerData, e2eeTestCircuitId)

		req.NoError(err)
		req.Equal(e2ee.ModeTls13, circuit.Mode)
		req.NotNil(circuit.Claims)
	})

	t.Run("returns an error for a mode the router does not implement", func(t *testing.T) {
		req := require.New(t)
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		req.NoError(err)
		keys := &e2eeTestKeys{key: &key.PublicKey}
		negotiation := &e2ee.Negotiation{
			SupportedModes: []string{"other-mode"},
			AllowLegacy:    true,
			Endpoint:       "router/" + e2eeTestRouterId,
			ServiceId:      e2eeTestServiceId,
			Keyfunc:        keys.lookup,
		}
		offer, err := negotiation.NewOffer(e2ee.RoleDialer, true)
		req.NoError(err)
		circuitJwt, err := signE2EETestCircuitJwt(key, "other-mode", offer.DialNonce())
		req.NoError(err)
		peerData := map[uint32][]byte{
			uint32(edge.E2EEDeterminedModeHeader): []byte("other-mode"),
			uint32(edge.E2EECircuitJWTHeader):     []byte(circuitJwt),
		}

		_, err = CheckE2EECircuit(offer, peerData, e2eeTestCircuitId)

		req.ErrorContains(err, "does not implement")
	})
}
