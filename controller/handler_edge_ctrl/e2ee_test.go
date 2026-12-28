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

package handler_edge_ctrl

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/openziti/sdk-golang/v2/ziti/edge"
	"github.com/openziti/ziti/v2/common"
	"github.com/openziti/ziti/v2/common/capabilities"
	"github.com/openziti/ziti/v2/common/netsettings"
	"github.com/openziti/ziti/v2/controller/db"
	"github.com/openziti/ziti/v2/controller/jwtsigner"
	"github.com/openziti/ziti/v2/controller/model"
	"github.com/openziti/ziti/v2/controller/models"
	"github.com/openziti/ziti/v2/controller/storage/boltz"
	"github.com/stretchr/testify/require"
)

func e2eePeerData(supportedModes string) map[uint32][]byte {
	return map[uint32][]byte{uint32(edge.E2EESupportedModesHeader): []byte(supportedModes)}
}

func Test_PickE2EEMode_Picks(t *testing.T) {
	builtIn := []netsettings.E2EEMode{netsettings.E2EEModeTLS13, netsettings.E2EEModeLibsodium}
	noHeader := map[uint32][]byte{uint32(edge.PublicKeyHeader): []byte("key")}

	tests := []struct {
		name        string
		allowed     []netsettings.E2EEMode
		allowLegacy bool
		dialer      map[uint32][]byte
		host        map[uint32][]byte
		expected    netsettings.E2EEMode
	}{
		{"both support every allowed mode", builtIn, true, e2eePeerData("tls13,libsodium"), e2eePeerData("tls13,libsodium"), netsettings.E2EEModeTLS13},
		{"the order of the allowed modes decides", []netsettings.E2EEMode{"libsodium", "tls13"}, true, e2eePeerData("tls13,libsodium"), e2eePeerData("tls13,libsodium"), netsettings.E2EEModeLibsodium},
		{"the order in the headers decides nothing", builtIn, true, e2eePeerData("libsodium,tls13"), e2eePeerData("libsodium,tls13"), netsettings.E2EEModeTLS13},
		{"the first allowed mode both support", builtIn, true, e2eePeerData("tls13,libsodium"), e2eePeerData("libsodium"), netsettings.E2EEModeLibsodium},
		{"a custom mode", []netsettings.E2EEMode{"my-mode", "tls13"}, false, e2eePeerData("tls13,my-mode"), e2eePeerData("my-mode,tls13"), "my-mode"},
		{"a name that is not allowed is skipped", []netsettings.E2EEMode{"tls13"}, false, e2eePeerData("libsodium,tls13"), e2eePeerData("tls13,my-mode"), netsettings.E2EEModeTLS13},
		{"a new mode is preferred when legacy is allowed", builtIn, true, e2eePeerData("libsodium"), e2eePeerData("libsodium"), netsettings.E2EEModeLibsodium},
		{"legacy when the dialer sent no modes", builtIn, true, noHeader, e2eePeerData("tls13"), netsettings.E2EEModeLegacy},
		{"legacy when the host sent no modes", builtIn, true, e2eePeerData("tls13"), noHeader, netsettings.E2EEModeLegacy},
		{"legacy when neither sent modes", builtIn, true, noHeader, nil, netsettings.E2EEModeLegacy},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			mode, err := pickE2EEMode(test.allowed, test.allowLegacy, test.dialer, test.host)

			require.Nil(t, err)
			require.Equal(t, test.expected, mode)
		})
	}
}

func Test_PickE2EEMode_Denies(t *testing.T) {
	builtIn := []netsettings.E2EEMode{netsettings.E2EEModeTLS13, netsettings.E2EEModeLibsodium}
	onlyTLS13 := []netsettings.E2EEMode{netsettings.E2EEModeTLS13}

	tests := []struct {
		name        string
		allowed     []netsettings.E2EEMode
		allowLegacy bool
		dialer      map[uint32][]byte
		host        map[uint32][]byte
		code        uint32
		contains    string
	}{
		{"the dialer supports no allowed mode", onlyTLS13, true, e2eePeerData("libsodium"), e2eePeerData("tls13"), edge.ErrorCodeE2eeNoSupportedMode, "dialer"},
		{"the host supports no allowed mode", onlyTLS13, true, e2eePeerData("tls13"), e2eePeerData("libsodium"), edge.ErrorCodeE2eeNoSupportedMode, "host"},
		{"no allowed mode outranks legacy", onlyTLS13, true, e2eePeerData("libsodium"), nil, edge.ErrorCodeE2eeNoSupportedMode, "dialer"},
		{"an empty header", builtIn, true, e2eePeerData(""), e2eePeerData("tls13"), edge.ErrorCodeE2eeNoSupportedMode, "dialer"},
		{"a header with a space", builtIn, true, e2eePeerData("tls13, libsodium"), e2eePeerData("tls13"), edge.ErrorCodeE2eeNoSupportedMode, "dialer"},
		{"a header with an empty name", builtIn, true, e2eePeerData("tls13"), e2eePeerData("tls13,,libsodium"), edge.ErrorCodeE2eeNoSupportedMode, "host"},
		{"a header that names legacy", builtIn, true, e2eePeerData("legacy"), e2eePeerData("tls13"), edge.ErrorCodeE2eeNoSupportedMode, "dialer"},
		{"a header that names legacy beside an allowed mode", builtIn, true, e2eePeerData("tls13,legacy"), e2eePeerData("tls13"), edge.ErrorCodeE2eeNoSupportedMode, "dialer"},
		{"a header that is not UTF-8", builtIn, true, map[uint32][]byte{uint32(edge.E2EESupportedModesHeader): {0xff, 0xfe}}, e2eePeerData("tls13"), edge.ErrorCodeE2eeNoSupportedMode, "dialer"},
		{"no mode in common and legacy not allowed", builtIn, false, e2eePeerData("tls13"), e2eePeerData("libsodium"), edge.ErrorCodeE2eeNoCommonMode, "tls13"},
		{"no mode in common and legacy allowed", builtIn, true, e2eePeerData("tls13"), e2eePeerData("libsodium"), edge.ErrorCodeE2eeNoCommonMode, "libsodium"},
		{"the dialer sent no modes and legacy not allowed", builtIn, false, nil, e2eePeerData("tls13"), edge.ErrorCodeE2eeLegacyNotAllowed, "dialer"},
		{"the host sent no modes and legacy not allowed", builtIn, false, e2eePeerData("tls13"), nil, edge.ErrorCodeE2eeLegacyNotAllowed, "host"},
		{"neither sent modes and legacy not allowed", builtIn, false, nil, nil, edge.ErrorCodeE2eeLegacyNotAllowed, "dialer"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			mode, err := pickE2EEMode(test.allowed, test.allowLegacy, test.dialer, test.host)

			require.NotNil(t, err)
			require.Empty(t, mode, "a denial picks no mode")
			require.Equal(t, test.code, err.ErrorCode())
			require.Equal(t, edge.RetryNotRetriable, err.GetRetryHint())
			require.Contains(t, err.Error(), test.contains)
		})
	}
}

func newTestCircuitJWTSigner(kid string) (jwtsigner.Signer, *ecdsa.PrivateKey, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	return jwtsigner.New(jwt.SigningMethodES256, key, kid), key, nil
}

func Test_NewE2EECircuitJWT(t *testing.T) {
	issuedAt := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	nonce := "aaaaaaaaaaaaaaaa"
	dialer := "identity/d"
	host := "identity/h"

	t.Run("an identity dials an identity", func(t *testing.T) {
		signer, key, err := newTestCircuitJWTSigner("kid-1")
		require.NoError(t, err)
		circuit := &e2eeCircuit{
			issuer:    "https://ctrl1.example.com:1280",
			dialer:    "identity/dialer-id",
			host:      "identity/host-id",
			serviceId: "service-id",
			circuitId: "circuit-id",
			dialNonce: "0190b3a2-7c1e-7f3a-9d2b-5e6f7a8b9c0d",
			mode:      netsettings.E2EEModeTLS13,
		}

		signed, err := newE2EECircuitJWT(signer, circuit, issuedAt)

		require.NoError(t, err)
		claims := &common.CircuitClaims{}
		token, err := jwt.ParseWithClaims(signed, claims, func(*jwt.Token) (any, error) { return &key.PublicKey, nil },
			jwt.WithValidMethods([]string{"ES256"}), jwt.WithTimeFunc(func() time.Time { return issuedAt }))
		require.NoError(t, err)
		require.True(t, token.Valid)
		require.Equal(t, "kid-1", token.Header["kid"])
		require.Equal(t, "https://ctrl1.example.com:1280", claims.Issuer)
		require.Equal(t, "identity/dialer-id", claims.InitiatingIdentity)
		require.Equal(t, "identity/host-id", claims.TerminatingIdentity)
		require.Equal(t, jwt.ClaimStrings{"identity/dialer-id", "identity/host-id"}, claims.Audience)
		require.Equal(t, "service-id", claims.ServiceId)
		require.Equal(t, "circuit-id", claims.CircuitId)
		require.Equal(t, "0190b3a2-7c1e-7f3a-9d2b-5e6f7a8b9c0d", claims.DialNonce)
		require.Equal(t, "tls13", claims.E2EEMode)
		require.True(t, claims.IssuedAt.Time.Equal(issuedAt))
		require.True(t, claims.ExpiresAt.Time.Equal(issuedAt.Add(180*time.Second)), "exp is 180 seconds after iat")
	})

	t.Run("the payload holds exactly the Circuit JWT claims", func(t *testing.T) {
		signer, _, err := newTestCircuitJWTSigner("kid-1")
		require.NoError(t, err)
		circuit := &e2eeCircuit{
			issuer:    "https://ctrl1.example.com:1280",
			dialer:    "identity/dialer-id",
			host:      "identity/host-id",
			serviceId: "service-id",
			circuitId: "circuit-id",
			dialNonce: "aaaaaaaaaaaaaaaa",
			mode:      netsettings.E2EEModeLibsodium,
		}

		signed, err := newE2EECircuitJWT(signer, circuit, issuedAt)

		require.NoError(t, err)
		parts := strings.Split(signed, ".")
		require.Len(t, parts, 3)
		payload, err := base64.RawURLEncoding.DecodeString(parts[1])
		require.NoError(t, err)
		require.JSONEq(t, fmt.Sprintf(`{
			"iss": "https://ctrl1.example.com:1280",
			"aud": ["identity/dialer-id", "identity/host-id"],
			"iat": %d,
			"exp": %d,
			"z_ii": "identity/dialer-id",
			"z_ti": "identity/host-id",
			"z_sid": "service-id",
			"z_cid": "circuit-id",
			"z_dn": "aaaaaaaaaaaaaaaa",
			"z_e2eem": "libsodium"
		}`, issuedAt.Unix(), issuedAt.Unix()+180), string(payload))
	})

	t.Run("a Router dials a Router", func(t *testing.T) {
		signer, key, err := newTestCircuitJWTSigner("kid-1")
		require.NoError(t, err)
		circuit := &e2eeCircuit{
			issuer:    "https://ctrl1.example.com:1280",
			dialer:    "router/router-1",
			host:      "router/router-2",
			serviceId: "service-id",
			circuitId: "circuit-id",
			dialNonce: "aaaaaaaaaaaaaaaa",
			mode:      netsettings.E2EEModeTLS13,
		}

		signed, err := newE2EECircuitJWT(signer, circuit, issuedAt)

		require.NoError(t, err)
		claims := &common.CircuitClaims{}
		_, err = jwt.ParseWithClaims(signed, claims, func(*jwt.Token) (any, error) { return &key.PublicKey, nil },
			jwt.WithTimeFunc(func() time.Time { return issuedAt }))
		require.NoError(t, err)
		require.Equal(t, "router/router-1", claims.InitiatingIdentity)
		require.Equal(t, "router/router-2", claims.TerminatingIdentity)
		require.Equal(t, jwt.ClaimStrings{"router/router-1", "router/router-2"}, claims.Audience)
	})

	t.Run("a legacy circuit with no dial nonce omits z_dn", func(t *testing.T) {
		signer, _, err := newTestCircuitJWTSigner("kid-1")
		require.NoError(t, err)
		circuit := &e2eeCircuit{
			issuer:    "https://ctrl1.example.com:1280",
			dialer:    "identity/dialer-id",
			host:      "identity/host-id",
			serviceId: "service-id",
			circuitId: "circuit-id",
			mode:      netsettings.E2EEModeLegacy,
		}

		signed, err := newE2EECircuitJWT(signer, circuit, issuedAt)

		require.NoError(t, err)
		payload, err := base64.RawURLEncoding.DecodeString(strings.Split(signed, ".")[1])
		require.NoError(t, err)
		require.NotContains(t, string(payload), "z_dn")
		require.Contains(t, string(payload), `"z_e2eem":"legacy"`)
	})

	t.Run("the JWT is expired 180 seconds after it is issued", func(t *testing.T) {
		signer, key, err := newTestCircuitJWTSigner("kid-1")
		require.NoError(t, err)
		circuit := &e2eeCircuit{
			issuer:    "https://ctrl1.example.com:1280",
			dialer:    "identity/dialer-id",
			host:      "identity/host-id",
			serviceId: "service-id",
			circuitId: "circuit-id",
			dialNonce: "aaaaaaaaaaaaaaaa",
			mode:      netsettings.E2EEModeTLS13,
		}
		signed, err := newE2EECircuitJWT(signer, circuit, issuedAt)
		require.NoError(t, err)

		_, err = jwt.ParseWithClaims(signed, &common.CircuitClaims{}, func(*jwt.Token) (any, error) { return &key.PublicKey, nil },
			jwt.WithTimeFunc(func() time.Time { return issuedAt.Add(181 * time.Second) }))

		require.ErrorIs(t, err, jwt.ErrTokenExpired)
	})

	t.Run("a different key does not verify it", func(t *testing.T) {
		signer, _, err := newTestCircuitJWTSigner("kid-1")
		require.NoError(t, err)
		_, otherKey, err := newTestCircuitJWTSigner("kid-2")
		require.NoError(t, err)
		circuit := &e2eeCircuit{
			issuer:    "https://ctrl1.example.com:1280",
			dialer:    "identity/dialer-id",
			host:      "identity/host-id",
			serviceId: "service-id",
			circuitId: "circuit-id",
			dialNonce: "aaaaaaaaaaaaaaaa",
			mode:      netsettings.E2EEModeTLS13,
		}
		signed, err := newE2EECircuitJWT(signer, circuit, issuedAt)
		require.NoError(t, err)

		_, err = jwt.ParseWithClaims(signed, &common.CircuitClaims{}, func(*jwt.Token) (any, error) { return &otherKey.PublicKey, nil },
			jwt.WithTimeFunc(func() time.Time { return issuedAt }))

		require.ErrorIs(t, err, jwt.ErrTokenSignatureInvalid)
	})

	incomplete := map[string]e2eeCircuit{
		"no issuer":                    {dialer: dialer, host: host, serviceId: "s", circuitId: "c", dialNonce: nonce, mode: "tls13"},
		"no dialer":                    {issuer: "i", host: host, serviceId: "s", circuitId: "c", dialNonce: nonce, mode: "tls13"},
		"no host":                      {issuer: "i", dialer: dialer, serviceId: "s", circuitId: "c", dialNonce: nonce, mode: "tls13"},
		"no service id":                {issuer: "i", dialer: dialer, host: host, circuitId: "c", dialNonce: nonce, mode: "tls13"},
		"no circuit id":                {issuer: "i", dialer: dialer, host: host, serviceId: "s", dialNonce: nonce, mode: "tls13"},
		"no mode":                      {issuer: "i", dialer: dialer, host: host, serviceId: "s", circuitId: "c", dialNonce: nonce},
		"a new mode and no dial nonce": {issuer: "i", dialer: dialer, host: host, serviceId: "s", circuitId: "c", mode: "tls13"},
	}
	for name, circuit := range incomplete {
		t.Run("refuses a circuit with "+name, func(t *testing.T) {
			signer, _, err := newTestCircuitJWTSigner("kid-1")
			require.NoError(t, err)

			signed, err := newE2EECircuitJWT(signer, &circuit, issuedAt)

			require.Error(t, err)
			require.Empty(t, signed)
		})
	}
}

func e2eeDialerPeerData(supportedModes string, dialNonce string) map[uint32][]byte {
	return map[uint32][]byte{
		uint32(edge.E2EESupportedModesHeader): []byte(supportedModes),
		uint32(edge.E2EEDialNonceHeader):      []byte(dialNonce),
	}
}

func Test_DecideE2EE(t *testing.T) {
	builtIn := []netsettings.E2EEMode{netsettings.E2EEModeTLS13, netsettings.E2EEModeLibsodium}
	nonce := "aaaaaaaaaaaaaaaa"

	t.Run("both sides sent modes", func(t *testing.T) {
		decision, err := decideE2EE(builtIn, true, e2eeDialerPeerData("tls13,libsodium", nonce), e2eePeerData("libsodium"))

		require.Nil(t, err)
		require.Equal(t, netsettings.E2EEModeLibsodium, decision.mode)
		require.True(t, decision.issueJWT)
		require.Equal(t, nonce, decision.dialNonce)
	})

	t.Run("neither side sent modes", func(t *testing.T) {
		decision, err := decideE2EE(builtIn, true, map[uint32][]byte{uint32(edge.PublicKeyHeader): []byte("key")}, nil)

		require.Nil(t, err)
		require.Equal(t, netsettings.E2EEModeLegacy, decision.mode)
		require.False(t, decision.issueJWT, "no Circuit JWT when no side sent modes")
		require.Empty(t, decision.dialNonce)
	})

	t.Run("only the dialer sent modes", func(t *testing.T) {
		decision, err := decideE2EE(builtIn, true, e2eeDialerPeerData("tls13", nonce), nil)

		require.Nil(t, err)
		require.Equal(t, netsettings.E2EEModeLegacy, decision.mode)
		require.True(t, decision.issueJWT)
		require.Equal(t, nonce, decision.dialNonce)
	})

	t.Run("only the host sent modes", func(t *testing.T) {
		decision, err := decideE2EE(builtIn, true, nil, e2eePeerData("tls13"))

		require.Nil(t, err)
		require.Equal(t, netsettings.E2EEModeLegacy, decision.mode)
		require.True(t, decision.issueJWT)
		require.Empty(t, decision.dialNonce)
	})

	t.Run("a new mode with no dial nonce is denied", func(t *testing.T) {
		decision, err := decideE2EE(builtIn, true, e2eePeerData("tls13"), e2eePeerData("tls13"))

		require.NotNil(t, err)
		require.Nil(t, decision)
		require.Equal(t, edge.ErrorCodeE2eeInvalidDialNonce, err.ErrorCode())
	})

	t.Run("a new mode with an invalid dial nonce is denied", func(t *testing.T) {
		decision, err := decideE2EE(builtIn, true, e2eeDialerPeerData("tls13", "too-short"), e2eePeerData("tls13"))

		require.NotNil(t, err)
		require.Nil(t, decision)
		require.Equal(t, edge.ErrorCodeE2eeInvalidDialNonce, err.ErrorCode())
	})

	t.Run("a legacy circuit with an invalid dial nonce is denied", func(t *testing.T) {
		decision, err := decideE2EE(builtIn, true, e2eeDialerPeerData("tls13", "has/a/slash/in/it/"), nil)

		require.NotNil(t, err)
		require.Nil(t, decision)
		require.Equal(t, edge.ErrorCodeE2eeInvalidDialNonce, err.ErrorCode())
	})

	t.Run("a dial nonce sent without modes is still checked", func(t *testing.T) {
		dialer := map[uint32][]byte{uint32(edge.E2EEDialNonceHeader): []byte(strings.Repeat("a", 65))}

		decision, err := decideE2EE(builtIn, true, dialer, nil)

		require.NotNil(t, err)
		require.Nil(t, decision)
		require.Equal(t, edge.ErrorCodeE2eeInvalidDialNonce, err.ErrorCode())
	})

	t.Run("a denial from the mode pick is returned", func(t *testing.T) {
		decision, err := decideE2EE(builtIn, false, e2eeDialerPeerData("tls13", nonce), nil)

		require.NotNil(t, err)
		require.Nil(t, decision)
		require.Equal(t, edge.ErrorCodeE2eeLegacyNotAllowed, err.ErrorCode())
	})
}

func Test_E2EEDecision_PeerData(t *testing.T) {
	t.Run("a new mode", func(t *testing.T) {
		decision := &e2eeDecision{mode: netsettings.E2EEModeTLS13, issueJWT: true, circuitJWT: "the.circuit.jwt"}
		in := map[uint32][]byte{
			uint32(edge.PublicKeyHeader):          []byte("key"),
			uint32(edge.E2EESupportedModesHeader): []byte("tls13"),
			uint32(edge.E2EEDialNonceHeader):      []byte("aaaaaaaaaaaaaaaa"),
			3100:                                  []byte("opaque"),
		}

		out := decision.peerData(in)

		require.Equal(t, map[uint32][]byte{
			uint32(edge.E2EESupportedModesHeader): []byte("tls13"),
			uint32(edge.E2EEDialNonceHeader):      []byte("aaaaaaaaaaaaaaaa"),
			uint32(edge.E2EEDeterminedModeHeader): []byte("tls13"),
			uint32(edge.E2EECircuitJWTHeader):     []byte("the.circuit.jwt"),
			3100:                                  []byte("opaque"),
		}, out)
		require.Contains(t, in, uint32(edge.PublicKeyHeader), "the input is not changed")
		require.NotContains(t, in, uint32(edge.E2EEDeterminedModeHeader), "the input is not changed")
	})

	t.Run("legacy with a Circuit JWT keeps the public key", func(t *testing.T) {
		decision := &e2eeDecision{mode: netsettings.E2EEModeLegacy, issueJWT: true, circuitJWT: "the.circuit.jwt"}
		in := map[uint32][]byte{uint32(edge.PublicKeyHeader): []byte("key")}

		out := decision.peerData(in)

		require.Equal(t, map[uint32][]byte{
			uint32(edge.PublicKeyHeader):          []byte("key"),
			uint32(edge.E2EEDeterminedModeHeader): []byte("legacy"),
			uint32(edge.E2EECircuitJWTHeader):     []byte("the.circuit.jwt"),
		}, out)
	})

	t.Run("legacy with no modes sent adds nothing", func(t *testing.T) {
		decision := &e2eeDecision{mode: netsettings.E2EEModeLegacy}
		in := map[uint32][]byte{uint32(edge.PublicKeyHeader): []byte("key"), 1005: []byte("other")}

		out := decision.peerData(in)

		require.Equal(t, in, out)
	})

	t.Run("a determined mode and a Circuit JWT from a peer are replaced", func(t *testing.T) {
		decision := &e2eeDecision{mode: netsettings.E2EEModeLibsodium, issueJWT: true, circuitJWT: "the.circuit.jwt"}
		in := map[uint32][]byte{
			uint32(edge.E2EEDeterminedModeHeader): []byte("legacy"),
			uint32(edge.E2EECircuitJWTHeader):     []byte("a.forged.jwt"),
		}

		out := decision.peerData(in)

		require.Equal(t, []byte("libsodium"), out[uint32(edge.E2EEDeterminedModeHeader)])
		require.Equal(t, []byte("the.circuit.jwt"), out[uint32(edge.E2EECircuitJWTHeader)])
	})

	t.Run("a determined mode and a Circuit JWT from a peer are dropped when no modes were sent", func(t *testing.T) {
		decision := &e2eeDecision{mode: netsettings.E2EEModeLegacy}
		in := map[uint32][]byte{
			uint32(edge.E2EEDeterminedModeHeader): []byte("tls13"),
			uint32(edge.E2EECircuitJWTHeader):     []byte("a.forged.jwt"),
		}

		out := decision.peerData(in)

		require.Empty(t, out)
	})

	t.Run("legacy with no Circuit JWT writes only the determined mode", func(t *testing.T) {
		decision := &e2eeDecision{mode: netsettings.E2EEModeLegacy, issueJWT: true}

		out := decision.peerData(nil)

		require.Equal(t, map[uint32][]byte{uint32(edge.E2EEDeterminedModeHeader): []byte("legacy")}, out)
	})
}

func Test_ValidateE2EEDialNonce(t *testing.T) {
	valid := map[string]string{
		"the shortest":          strings.Repeat("a", 16),
		"the longest":           strings.Repeat("Z", 64),
		"every kind of allowed": "AZaz09-_AZaz09-_",
		"a UUIDv7":              "0190b3a2-7c1e-7f3a-9d2b-5e6f7a8b9c0d",
		"a ULID":                "01J2ZK4T9W8Q6R5P3N1M0HGFED",
	}
	for name, nonce := range valid {
		t.Run("accepts "+name, func(t *testing.T) {
			err := validateE2EEDialNonce(map[uint32][]byte{uint32(edge.E2EEDialNonceHeader): []byte(nonce)})

			require.Nil(t, err)
		})
	}

	invalid := map[string][]byte{
		"an empty value":      {},
		"too short":           []byte(strings.Repeat("a", 15)),
		"too long":            []byte(strings.Repeat("a", 65)),
		"a slash":             []byte("aaaaaaaa/aaaaaaaa"),
		"a space":             []byte("aaaaaaaa aaaaaaaa"),
		"a plus":              []byte("aaaaaaaa+aaaaaaaa"),
		"a dot":               []byte("aaaaaaaa.aaaaaaaa"),
		"a newline":           []byte("aaaaaaaaaaaaaaaa\n"),
		"a NUL":               append([]byte("aaaaaaaaaaaaaaaa"), 0),
		"a non-ASCII letter":  []byte("aaaaaaaaaaaaaaaé"),
		"bytes not in UTF-8":  append([]byte("aaaaaaaaaaaaaaa"), 0xff),
		"a full-width letter": []byte("aaaaaaaaaaaaaaaＡ"),
	}
	for name, nonce := range invalid {
		t.Run("rejects "+name, func(t *testing.T) {
			err := validateE2EEDialNonce(map[uint32][]byte{uint32(edge.E2EEDialNonceHeader): nonce})

			require.NotNil(t, err)
			require.Equal(t, edge.ErrorCodeE2eeInvalidDialNonce, err.ErrorCode())
			require.Equal(t, edge.RetryNotRetriable, err.GetRetryHint())
		})
	}

	t.Run("rejects a dialer that sent none", func(t *testing.T) {
		err := validateE2EEDialNonce(e2eePeerData("tls13"))

		require.NotNil(t, err)
		require.Equal(t, edge.ErrorCodeE2eeInvalidDialNonce, err.ErrorCode())
	})
}

func Test_E2EECircuitEndpoint(t *testing.T) {
	t.Run("a Router-type identity is named as a router", func(t *testing.T) {
		identity := &model.Identity{BaseEntity: models.BaseEntity{Id: "router-1"}, IdentityTypeId: db.RouterIdentityType}

		endpoint := e2eeCircuitEndpoint(identity)

		require.Equal(t, "router/router-1", endpoint)
	})

	t.Run("any other identity is named as an identity", func(t *testing.T) {
		identity := &model.Identity{BaseEntity: models.BaseEntity{Id: "identity-1"}, IdentityTypeId: db.DefaultIdentityType}

		endpoint := e2eeCircuitEndpoint(identity)

		require.Equal(t, "identity/identity-1", endpoint)
	})
}

func Test_WithoutE2EEDialHeaders(t *testing.T) {
	t.Run("drops the E2EE Supported Modes header and the E2EE Dial Nonce header", func(t *testing.T) {
		peerData := e2eeDialerPeerData("tls13,libsodium", "aaaaaaaaaaaaaaaa")
		peerData[uint32(edge.PublicKeyHeader)] = []byte("key")

		result := withoutE2EEDialHeaders(peerData)

		require.Equal(t, map[uint32][]byte{uint32(edge.PublicKeyHeader): []byte("key")}, result)
	})

	t.Run("does not change the peer data it is given", func(t *testing.T) {
		peerData := e2eeDialerPeerData("tls13", "aaaaaaaaaaaaaaaa")

		_ = withoutE2EEDialHeaders(peerData)

		require.Equal(t, e2eeDialerPeerData("tls13", "aaaaaaaaaaaaaaaa"), peerData)
	})

	t.Run("a dialer whose headers were dropped gets legacy from a host that sent modes", func(t *testing.T) {
		builtIn := []netsettings.E2EEMode{netsettings.E2EEModeTLS13, netsettings.E2EEModeLibsodium}
		peerData := withoutE2EEDialHeaders(e2eeDialerPeerData("tls13", "aaaaaaaaaaaaaaaa"))

		decision, err := decideE2EE(builtIn, true, peerData, e2eePeerData("tls13"))

		require.Nil(t, err)
		require.Equal(t, netsettings.E2EEModeLegacy, decision.mode)
		require.True(t, decision.issueJWT, "the host sent modes, so it expects a Circuit JWT")
	})
}

// e2eeTestRouters is an e2eeConnectedRouters over a fixed set of connected Routers.
type e2eeTestRouters map[string]*model.Router

func (self e2eeTestRouters) GetConnectedRouter(routerId string) *model.Router {
	return self[routerId]
}

func newE2EETestRouter(id string, reported ...capabilities.RouterCapability) *model.Router {
	return &model.Router{BaseEntity: models.BaseEntity{Id: id}, Capabilities: capabilities.NewMask(reported...)}
}

func Test_E2EEHostPeerData(t *testing.T) {
	builtIn := []netsettings.E2EEMode{netsettings.E2EEModeTLS13, netsettings.E2EEModeLibsodium}
	header := uint32(edge.E2EESupportedModesHeader)

	fromRouter := []struct {
		name     string
		binding  string
		allowed  []netsettings.E2EEMode
		reported []capabilities.RouterCapability
		expected string
	}{
		{"a tunnel terminator has the modes its Router reported", "tunnel", builtIn, []capabilities.RouterCapability{capabilities.RouterE2EELibsodium, capabilities.RouterE2EETLS13}, "tls13,libsodium"},
		{"an edge_transport terminator has the modes its Router reported", "edge_transport", builtIn, []capabilities.RouterCapability{capabilities.RouterE2EELibsodium, capabilities.RouterE2EETLS13}, "tls13,libsodium"},
		{"a Router that reported one mode has that mode", "tunnel", builtIn, []capabilities.RouterCapability{capabilities.RouterE2EELibsodium}, "libsodium"},
		{"a mode that is not allowed is left out", "edge_transport", []netsettings.E2EEMode{netsettings.E2EEModeTLS13}, []capabilities.RouterCapability{capabilities.RouterE2EELibsodium, capabilities.RouterE2EETLS13}, "tls13"},
	}
	for _, test := range fromRouter {
		t.Run(test.name, func(t *testing.T) {
			terminator := &model.Terminator{Binding: test.binding, Router: "router-1"}
			routers := e2eeTestRouters{"router-1": newE2EETestRouter("router-1", test.reported...)}

			peerData := e2eeHostPeerData(terminator, test.allowed, routers)

			require.Equal(t, test.expected, string(peerData[header]))
		})
	}

	withoutHeader := []struct {
		name     string
		binding  string
		allowed  []netsettings.E2EEMode
		reported []capabilities.RouterCapability
	}{
		{"a Router that reported the E2EE capability and no mode", "tunnel", builtIn, []capabilities.RouterCapability{capabilities.RouterE2EE}},
		{"a Router whose reported modes are not allowed", "edge_transport", []netsettings.E2EEMode{netsettings.E2EEModeTLS13}, []capabilities.RouterCapability{capabilities.RouterE2EELibsodium}},
		{"a transport terminator on a Router that reported modes", "transport", builtIn, []capabilities.RouterCapability{capabilities.RouterE2EELibsodium, capabilities.RouterE2EETLS13}},
	}
	for _, test := range withoutHeader {
		t.Run("does not add the header for "+test.name, func(t *testing.T) {
			terminator := &model.Terminator{Binding: test.binding, Router: "router-1"}
			routers := e2eeTestRouters{"router-1": newE2EETestRouter("router-1", test.reported...)}

			peerData := e2eeHostPeerData(terminator, test.allowed, routers)

			require.NotContains(t, peerData, header)
		})
	}

	t.Run("does not add the header when the Router is not connected", func(t *testing.T) {
		terminator := &model.Terminator{Binding: "tunnel", Router: "router-1"}

		peerData := e2eeHostPeerData(terminator, builtIn, e2eeTestRouters{})

		require.NotContains(t, peerData, header)
	})

	t.Run("reads the Router that the terminator is on", func(t *testing.T) {
		terminator := &model.Terminator{Binding: "tunnel", Router: "router-2"}
		routers := e2eeTestRouters{
			"router-1": newE2EETestRouter("router-1", capabilities.RouterE2EETLS13),
			"router-2": newE2EETestRouter("router-2", capabilities.RouterE2EELibsodium),
		}

		peerData := e2eeHostPeerData(terminator, builtIn, routers)

		require.Equal(t, "libsodium", string(peerData[header]))
	})

	stored := []string{"tunnel", "edge_transport", "transport"}
	for _, binding := range stored {
		t.Run("replaces the header stored on a "+binding+" terminator", func(t *testing.T) {
			terminator := &model.Terminator{Binding: binding, Router: "router-1", PeerData: map[uint32][]byte{
				header:                       []byte("tls13"),
				uint32(edge.PublicKeyHeader): []byte("key"),
			}}
			routers := e2eeTestRouters{"router-1": newE2EETestRouter("router-1")}

			peerData := e2eeHostPeerData(terminator, builtIn, routers)

			require.Equal(t, map[uint32][]byte{uint32(edge.PublicKeyHeader): []byte("key")}, peerData)
			require.Contains(t, terminator.PeerData, header, "the terminator is not changed")
		})
	}

	t.Run("an edge terminator keeps the header of its bind", func(t *testing.T) {
		terminator := &model.Terminator{Binding: "edge", Router: "router-1", PeerData: e2eePeerData("tls13")}
		routers := e2eeTestRouters{"router-1": newE2EETestRouter("router-1", capabilities.RouterE2EELibsodium)}

		peerData := e2eeHostPeerData(terminator, builtIn, routers)

		require.Equal(t, e2eePeerData("tls13"), peerData)
	})

	t.Run("a Router that reported a mode gets that mode from a dialer that sent it", func(t *testing.T) {
		terminator := &model.Terminator{Binding: "tunnel", Router: "router-1"}
		routers := e2eeTestRouters{"router-1": newE2EETestRouter("router-1", capabilities.RouterE2EELibsodium)}
		hostPeerData := e2eeHostPeerData(terminator, builtIn, routers)

		decision, err := decideE2EE(builtIn, true, e2eeDialerPeerData("tls13,libsodium", "aaaaaaaaaaaaaaaa"), hostPeerData)

		require.Nil(t, err)
		require.Equal(t, netsettings.E2EEModeLibsodium, decision.mode)
	})

	t.Run("a Router that did not report a mode gets legacy from a dialer that sent modes", func(t *testing.T) {
		terminator := &model.Terminator{Binding: "tunnel", Router: "router-1"}
		routers := e2eeTestRouters{"router-1": newE2EETestRouter("router-1")}
		hostPeerData := e2eeHostPeerData(terminator, builtIn, routers)

		decision, err := decideE2EE(builtIn, true, e2eeDialerPeerData("tls13,libsodium", "aaaaaaaaaaaaaaaa"), hostPeerData)

		require.Nil(t, err)
		require.Equal(t, netsettings.E2EEModeLegacy, decision.mode)
	})
}

// e2eeTestIdentities is an e2eeIdentityReader over a fixed set of identities. A read fails with
// err when err is set.
type e2eeTestIdentities struct {
	identities map[string]*model.Identity
	err        error
}

func (self *e2eeTestIdentities) Read(id string) (*model.Identity, error) {
	if self.err != nil {
		return nil, self.err
	}
	identity, found := self.identities[id]
	if !found {
		return nil, boltz.NewNotFoundError("identity", "id", id)
	}
	return identity, nil
}

func newE2EETestIdentities() *e2eeTestIdentities {
	return &e2eeTestIdentities{identities: map[string]*model.Identity{
		"identity-1": {BaseEntity: models.BaseEntity{Id: "identity-1"}, IdentityTypeId: db.DefaultIdentityType},
		"router-1":   {BaseEntity: models.BaseEntity{Id: "router-1"}, IdentityTypeId: db.RouterIdentityType},
	}}
}

func Test_E2EECircuitHost(t *testing.T) {
	tests := []struct {
		name     string
		binding  string
		hostId   string
		expected string
	}{
		{"names the Router of a transport terminator", "transport", "", "router/router-2"},
		{"names the Router of an edge_transport terminator", "edge_transport", "", "router/router-2"},
		{"names the Router of a udp terminator", "udp", "", "router/router-2"},
		{"ignores the hostId of a transport terminator", "transport", "identity-1", "router/router-2"},
		{"ignores the hostId of an edge_transport terminator", "edge_transport", "identity-1", "router/router-2"},
		{"names the hosting identity of an edge terminator", "edge", "identity-1", "identity/identity-1"},
		{"names the hosting Router of a tunnel terminator", "tunnel", "router-1", "router/router-1"},
		{"does not name a host for an edge terminator without a hostId", "edge", "", ""},
		{"does not name a host for an edge terminator whose hosting identity does not exist", "edge", "identity-2", ""},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			terminator := &model.Terminator{Binding: test.binding, HostId: test.hostId, Router: "router-2"}

			host, err := e2eeCircuitHost(terminator, newE2EETestIdentities())

			require.NoError(t, err)
			require.Equal(t, test.expected, host)
		})
	}

	t.Run("returns the error of a hosting identity that can't be read", func(t *testing.T) {
		terminator := &model.Terminator{Binding: "edge", HostId: "identity-1", Router: "router-2"}
		identities := newE2EETestIdentities()
		identities.err = errors.New("read failed")

		host, err := e2eeCircuitHost(terminator, identities)

		require.ErrorIs(t, err, identities.err)
		require.Empty(t, host)
	})

	t.Run("does not read the hostId identity of a transport terminator", func(t *testing.T) {
		terminator := &model.Terminator{Binding: "transport", HostId: "identity-1", Router: "router-2"}
		identities := newE2EETestIdentities()
		identities.err = errors.New("read failed")

		host, err := e2eeCircuitHost(terminator, identities)

		require.NoError(t, err)
		require.Equal(t, "router/router-2", host)
	})
}

func Test_E2EEDecision_AddCircuitTag(t *testing.T) {
	t.Run("sets the e2eeMode tag to the mode of the decision", func(t *testing.T) {
		decision := &e2eeDecision{mode: netsettings.E2EEModeTLS13}

		tags := decision.addCircuitTag(map[string]string{"serviceId": "service-1"})

		require.Equal(t, map[string]string{"serviceId": "service-1", "e2eeMode": "tls13"}, tags)
	})

	t.Run("does not set the e2eeMode tag when there is no decision", func(t *testing.T) {
		var decision *e2eeDecision

		tags := decision.addCircuitTag(map[string]string{"serviceId": "service-1"})

		require.Equal(t, map[string]string{"serviceId": "service-1"}, tags)
	})
}

// e2eeTestCircuit returns a circuit with id that has mode as its e2eeMode tag. It does not have
// the e2eeMode tag when mode is empty.
func e2eeTestCircuit(id string, mode string) *model.Circuit {
	circuit := &model.Circuit{Id: id, Tags: map[string]string{"serviceId": "service-1"}}
	if mode != "" {
		circuit.Tags[e2eeModeCircuitTag] = mode
	}
	return circuit
}

func Test_CircuitsWithE2EEModeNotAllowed(t *testing.T) {
	t.Run("returns the circuits whose mode is not an allowed mode", func(t *testing.T) {
		tls13 := e2eeTestCircuit("circuit-1", "tls13")
		libsodium := e2eeTestCircuit("circuit-2", "libsodium")
		allowed := []netsettings.E2EEMode{netsettings.E2EEModeTLS13}

		result := circuitsWithE2EEModeNotAllowed([]*model.Circuit{tls13, libsodium}, allowed, true)

		require.Equal(t, []*model.Circuit{libsodium}, result)
	})

	t.Run("returns a legacy circuit when legacy is not allowed", func(t *testing.T) {
		legacy := e2eeTestCircuit("circuit-1", "legacy")
		tls13 := e2eeTestCircuit("circuit-2", "tls13")
		allowed := []netsettings.E2EEMode{netsettings.E2EEModeTLS13}

		result := circuitsWithE2EEModeNotAllowed([]*model.Circuit{legacy, tls13}, allowed, false)

		require.Equal(t, []*model.Circuit{legacy}, result)
	})

	t.Run("does not return a legacy circuit when legacy is allowed", func(t *testing.T) {
		legacy := e2eeTestCircuit("circuit-1", "legacy")
		allowed := []netsettings.E2EEMode{netsettings.E2EEModeTLS13}

		result := circuitsWithE2EEModeNotAllowed([]*model.Circuit{legacy}, allowed, true)

		require.Empty(t, result)
	})

	t.Run("does not return a circuit that does not have the e2eeMode tag", func(t *testing.T) {
		untagged := e2eeTestCircuit("circuit-1", "")
		allowed := []netsettings.E2EEMode{netsettings.E2EEModeTLS13}

		result := circuitsWithE2EEModeNotAllowed([]*model.Circuit{untagged}, allowed, false)

		require.Empty(t, result)
	})
}
