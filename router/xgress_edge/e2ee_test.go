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

package xgress_edge

import (
	"errors"
	"testing"

	"github.com/openziti/channel/v5"
	sdkedge "github.com/openziti/sdk-golang/v2/ziti/edge"
	"github.com/openziti/ziti/v2/common"
	"github.com/openziti/ziti/v2/common/netsettings"
	"github.com/stretchr/testify/require"
)

func Test_CheckE2EEHeaderSizes(t *testing.T) {
	t.Run("headers outside the E2EE range are not limited", func(t *testing.T) {
		headers := channel.Headers{
			sdkedge.AppDataHeader: make([]byte, e2eeReservedHeaderLimit+1),
			2999:                  make([]byte, e2eeReservedHeaderLimit+1),
			4000:                  make([]byte, e2eeReservedHeaderLimit+1),
		}

		err := checkE2EEHeaderSizes(headers)

		require.Nil(t, err, "a header outside 3000-3999 must not be limited")
	})

	t.Run("every header at its limit is accepted", func(t *testing.T) {
		headers := channel.Headers{
			sdkedge.E2EESupportedModesHeader: make([]byte, e2eeReservedHeaderLimit),
			sdkedge.E2EEDialNonceHeader:      make([]byte, e2eeReservedHeaderLimit),
			3099:                             make([]byte, e2eeReservedHeaderLimit),
			sdkedge.E2EEPeerDataHeaderMin:    make([]byte, e2eePeerDataLimit/2),
			sdkedge.E2EEPeerDataHeaderMax:    make([]byte, e2eePeerDataLimit/2),
		}

		err := checkE2EEHeaderSizes(headers)

		require.Nil(t, err, "headers at their limits must be accepted")
	})

	t.Run("a named header over its limit is rejected", func(t *testing.T) {
		headers := channel.Headers{
			sdkedge.E2EESupportedModesHeader: make([]byte, e2eeReservedHeaderLimit+1),
		}

		err := checkE2EEHeaderSizes(headers)

		require.NotNil(t, err)
		require.Equal(t, sdkedge.ErrorCodeE2eeHeaderTooLarge, err.Code)
		require.Equal(t, sdkedge.RetryNotRetriable, err.RetryHint)
		require.Equal(t, "header 3000 (E2EE Supported Modes) holds 262145 bytes, the limit is 262144 bytes", err.Message)
	})

	t.Run("an unnamed reserved header over its limit is rejected", func(t *testing.T) {
		headers := channel.Headers{
			3099: make([]byte, e2eeReservedHeaderLimit+1),
		}

		err := checkE2EEHeaderSizes(headers)

		require.NotNil(t, err)
		require.Equal(t, sdkedge.ErrorCodeE2eeHeaderTooLarge, err.Code)
		require.Equal(t, "header 3099 holds 262145 bytes, the limit is 262144 bytes", err.Message)
	})

	t.Run("a header the router strips is still limited", func(t *testing.T) {
		headers := channel.Headers{
			sdkedge.E2EECircuitJWTHeader: make([]byte, e2eeReservedHeaderLimit+1),
		}

		err := checkE2EEHeaderSizes(headers)

		require.NotNil(t, err)
		require.Equal(t, sdkedge.ErrorCodeE2eeHeaderTooLarge, err.Code)
	})

	t.Run("peer data headers over their shared limit are rejected", func(t *testing.T) {
		headers := channel.Headers{
			3100: make([]byte, e2eePeerDataLimit/2),
			3500: make([]byte, e2eePeerDataLimit/2),
			3999: make([]byte, 1),
		}

		err := checkE2EEHeaderSizes(headers)

		require.NotNil(t, err)
		require.Equal(t, sdkedge.ErrorCodeE2eeHeaderTooLarge, err.Code)
		require.Equal(t, sdkedge.RetryNotRetriable, err.RetryHint)
		require.Equal(t, "headers 3100 to 3999 hold 262145 bytes together, the limit is 262144 bytes: "+
			"header 3100 holds 131072 bytes, header 3500 holds 131072 bytes, header 3999 holds 1 bytes", err.Message)
	})

	t.Run("reserved headers do not count toward the peer data limit", func(t *testing.T) {
		headers := channel.Headers{
			sdkedge.E2EESupportedModesHeader: make([]byte, e2eeReservedHeaderLimit),
			3100:                             make([]byte, e2eePeerDataLimit),
		}

		err := checkE2EEHeaderSizes(headers)

		require.Nil(t, err, "the 3000-3099 headers have their own limits")
	})
}

func Test_CheckE2EESupportedModes(t *testing.T) {
	t.Run("no header is left to the controller when Legacy E2EE is allowed", func(t *testing.T) {
		allowed := []netsettings.E2EEMode{netsettings.E2EEModeTLS13, netsettings.E2EEModeLibsodium}
		headers := channel.Headers{}

		err := checkE2EESupportedModes(allowed, true, headers, e2eeSideDialer)

		require.Nil(t, err)
	})

	t.Run("no header is denied when Legacy E2EE is not allowed", func(t *testing.T) {
		allowed := []netsettings.E2EEMode{netsettings.E2EEModeTLS13, netsettings.E2EEModeLibsodium}
		headers := channel.Headers{}

		err := checkE2EESupportedModes(allowed, false, headers, e2eeSideHost)

		require.NotNil(t, err)
		require.Equal(t, sdkedge.ErrorCodeE2eeLegacyNotAllowed, err.Code)
		require.Equal(t, sdkedge.RetryNotRetriable, err.RetryHint)
		require.Equal(t, "the host sent no end-to-end encryption modes and this network does not allow Legacy E2EE", err.Message)
	})

	t.Run("a header naming an allowed mode is accepted", func(t *testing.T) {
		allowed := []netsettings.E2EEMode{netsettings.E2EEModeTLS13}
		headers := channel.Headers{
			sdkedge.E2EESupportedModesHeader: []byte("libsodium,tls13"),
		}

		err := checkE2EESupportedModes(allowed, false, headers, e2eeSideDialer)

		require.Nil(t, err)
	})

	t.Run("a header naming no allowed mode is denied", func(t *testing.T) {
		allowed := []netsettings.E2EEMode{netsettings.E2EEModeTLS13}
		headers := channel.Headers{
			sdkedge.E2EESupportedModesHeader: []byte("libsodium"),
		}

		err := checkE2EESupportedModes(allowed, true, headers, e2eeSideDialer)

		require.NotNil(t, err)
		require.Equal(t, sdkedge.ErrorCodeE2eeNoSupportedMode, err.Code)
		require.Equal(t, sdkedge.RetryNotRetriable, err.RetryHint)
		require.Equal(t, "the dialer supports no end-to-end encryption mode this network allows, allowed modes: [tls13]", err.Message)
	})

	t.Run("a header that cannot be parsed is denied", func(t *testing.T) {
		allowed := []netsettings.E2EEMode{netsettings.E2EEModeTLS13}

		for name, header := range map[string]string{
			"empty":           "",
			"a space":         "tls13, libsodium",
			"an empty name":   "tls13,",
			"the name legacy": "tls13,legacy",
			"upper case":      "TLS13",
		} {
			t.Run(name, func(t *testing.T) {
				headers := channel.Headers{
					sdkedge.E2EESupportedModesHeader: []byte(header),
				}

				err := checkE2EESupportedModes(allowed, true, headers, e2eeSideHost)

				require.NotNil(t, err)
				require.Equal(t, sdkedge.ErrorCodeE2eeNoSupportedMode, err.Code)
			})
		}
	})
}

func Test_CheckE2EEModesOfBind(t *testing.T) {
	t.Run("a bind with an allowed mode is kept", func(t *testing.T) {
		allowed := []netsettings.E2EEMode{netsettings.E2EEModeTLS13}
		hostData := map[uint32][]byte{uint32(sdkedge.E2EESupportedModesHeader): []byte("libsodium,tls13")}

		err := checkE2EEModesOfBind(allowed, false, hostData)

		require.Nil(t, err)
	})

	t.Run("a bind without an allowed mode gets E2eeModeNoLongerAllowed", func(t *testing.T) {
		allowed := []netsettings.E2EEMode{netsettings.E2EEModeTLS13}
		hostData := map[uint32][]byte{uint32(sdkedge.E2EESupportedModesHeader): []byte("libsodium")}

		err := checkE2EEModesOfBind(allowed, true, hostData)

		require.NotNil(t, err)
		require.Equal(t, sdkedge.ErrorCodeE2eeModeNoLongerAllowed, err.Code)
		require.Equal(t, sdkedge.RetryDefault, err.RetryHint)
		require.Equal(t, "the network settings changed: the host supports no end-to-end encryption mode this network allows, allowed modes: [tls13]", err.Message)
	})

	t.Run("a Legacy E2EE bind is kept when legacy is allowed", func(t *testing.T) {
		allowed := []netsettings.E2EEMode{netsettings.E2EEModeTLS13}
		hostData := map[uint32][]byte{uint32(sdkedge.PublicKeyHeader): []byte("key")}

		err := checkE2EEModesOfBind(allowed, true, hostData)

		require.Nil(t, err)
	})

	t.Run("a Legacy E2EE bind gets E2eeModeNoLongerAllowed when legacy is not allowed", func(t *testing.T) {
		allowed := []netsettings.E2EEMode{netsettings.E2EEModeTLS13}
		hostData := map[uint32][]byte{uint32(sdkedge.PublicKeyHeader): []byte("key")}

		err := checkE2EEModesOfBind(allowed, false, hostData)

		require.NotNil(t, err)
		require.Equal(t, sdkedge.ErrorCodeE2eeModeNoLongerAllowed, err.Code)
		require.Equal(t, "the network settings changed: the host sent no end-to-end encryption modes and this network does not allow Legacy E2EE", err.Message)
	})
}

// stubCircuitJwtParser returns claims or err for any Circuit JWT and records the JWTs it was given.
type stubCircuitJwtParser struct {
	claims *common.CircuitClaims
	err    error
	parsed []string
}

func (self *stubCircuitJwtParser) ParseCircuitJwt(jwtStr string) (*common.CircuitClaims, error) {
	self.parsed = append(self.parsed, jwtStr)
	return self.claims, self.err
}

// newTestCircuitClaims returns the claims of a Circuit JWT for circuit "circuit" of service
// "service" from "identity/dialer" to "identity/host".
func newTestCircuitClaims() *common.CircuitClaims {
	return &common.CircuitClaims{
		InitiatingIdentity:  "identity/dialer",
		TerminatingIdentity: "identity/host",
		ServiceId:           "service",
		CircuitId:           "circuit",
		E2EEMode:            "tls13",
	}
}

func Test_CheckCircuitJwt(t *testing.T) {
	t.Run("no JWT and no mode is accepted", func(t *testing.T) {
		parser := &stubCircuitJwtParser{}
		peerData := map[uint32][]byte{}
		check := circuitJwtCheck{circuitId: "circuit", serviceId: "service", side: e2eeSideDialer, endpoint: "identity/dialer"}

		err := checkCircuitJwt(parser, peerData, check)

		require.NoError(t, err, "a controller without E2EE sends neither header")
		require.Empty(t, parser.parsed)
	})

	t.Run("no JWT is accepted for the legacy mode", func(t *testing.T) {
		parser := &stubCircuitJwtParser{}
		peerData := map[uint32][]byte{3001: []byte("legacy")}
		check := circuitJwtCheck{circuitId: "circuit", serviceId: "service", side: e2eeSideDialer, endpoint: "identity/dialer"}

		err := checkCircuitJwt(parser, peerData, check)

		require.NoError(t, err)
	})

	t.Run("no JWT is rejected for any other mode", func(t *testing.T) {
		parser := &stubCircuitJwtParser{}
		peerData := map[uint32][]byte{3001: []byte("tls13")}
		check := circuitJwtCheck{circuitId: "circuit", serviceId: "service", side: e2eeSideHost, endpoint: "identity/host"}

		err := checkCircuitJwt(parser, peerData, check)

		require.EqualError(t, err, "the controller sent no circuit JWT for end-to-end encryption mode 'tls13'")
	})

	t.Run("a JWT that matches the dial side is accepted", func(t *testing.T) {
		parser := &stubCircuitJwtParser{claims: newTestCircuitClaims()}
		peerData := map[uint32][]byte{3001: []byte("tls13"), 3002: []byte("jwt")}
		check := circuitJwtCheck{circuitId: "circuit", serviceId: "service", side: e2eeSideDialer, endpoint: "identity/dialer"}

		err := checkCircuitJwt(parser, peerData, check)

		require.NoError(t, err)
		require.Equal(t, []string{"jwt"}, parser.parsed)
	})

	t.Run("a JWT that matches the bind side is accepted", func(t *testing.T) {
		parser := &stubCircuitJwtParser{claims: newTestCircuitClaims()}
		peerData := map[uint32][]byte{3001: []byte("tls13"), 3002: []byte("jwt")}
		check := circuitJwtCheck{circuitId: "circuit", serviceId: "service", side: e2eeSideHost, endpoint: "identity/host"}

		err := checkCircuitJwt(parser, peerData, check)

		require.NoError(t, err)
	})

	t.Run("a JWT on a legacy circuit is still checked", func(t *testing.T) {
		parser := &stubCircuitJwtParser{claims: newTestCircuitClaims()}
		peerData := map[uint32][]byte{3001: []byte("legacy"), 3002: []byte("jwt")}
		check := circuitJwtCheck{circuitId: "other", serviceId: "service", side: e2eeSideDialer, endpoint: "identity/dialer"}

		err := checkCircuitJwt(parser, peerData, check)

		require.EqualError(t, err, "the circuit JWT is for circuit 'circuit', expected 'other'")
	})

	t.Run("a JWT that fails verification is rejected", func(t *testing.T) {
		parser := &stubCircuitJwtParser{err: errors.New("public key not found")}
		peerData := map[uint32][]byte{3001: []byte("tls13"), 3002: []byte("jwt")}
		check := circuitJwtCheck{circuitId: "circuit", serviceId: "service", side: e2eeSideDialer, endpoint: "identity/dialer"}

		err := checkCircuitJwt(parser, peerData, check)

		require.EqualError(t, err, "the circuit JWT could not be verified: public key not found")
	})

	t.Run("a JWT for another service is rejected", func(t *testing.T) {
		parser := &stubCircuitJwtParser{claims: newTestCircuitClaims()}
		peerData := map[uint32][]byte{3001: []byte("tls13"), 3002: []byte("jwt")}
		check := circuitJwtCheck{circuitId: "circuit", serviceId: "other", side: e2eeSideHost, endpoint: "identity/host"}

		err := checkCircuitJwt(parser, peerData, check)

		require.EqualError(t, err, "the circuit JWT is for service 'service', expected 'other'")
	})

	t.Run("a JWT naming another dialer is rejected on the dial side", func(t *testing.T) {
		parser := &stubCircuitJwtParser{claims: newTestCircuitClaims()}
		peerData := map[uint32][]byte{3001: []byte("tls13"), 3002: []byte("jwt")}
		check := circuitJwtCheck{circuitId: "circuit", serviceId: "service", side: e2eeSideDialer, endpoint: "identity/host"}

		err := checkCircuitJwt(parser, peerData, check)

		require.EqualError(t, err, "the circuit JWT names the dialer 'identity/dialer', expected 'identity/host'")
	})

	t.Run("a JWT naming another host is rejected on the bind side", func(t *testing.T) {
		parser := &stubCircuitJwtParser{claims: newTestCircuitClaims()}
		peerData := map[uint32][]byte{3001: []byte("tls13"), 3002: []byte("jwt")}
		check := circuitJwtCheck{circuitId: "circuit", serviceId: "service", side: e2eeSideHost, endpoint: "identity/dialer"}

		err := checkCircuitJwt(parser, peerData, check)

		require.EqualError(t, err, "the circuit JWT names the host 'identity/host', expected 'identity/dialer'")
	})

	t.Run("a router endpoint does not match an identity with the same id", func(t *testing.T) {
		claims := newTestCircuitClaims()
		claims.TerminatingIdentity = "router/host"
		parser := &stubCircuitJwtParser{claims: claims}
		peerData := map[uint32][]byte{3001: []byte("tls13"), 3002: []byte("jwt")}
		check := circuitJwtCheck{circuitId: "circuit", serviceId: "service", side: e2eeSideHost, endpoint: "identity/host"}

		err := checkCircuitJwt(parser, peerData, check)

		require.EqualError(t, err, "the circuit JWT names the host 'router/host', expected 'identity/host'")
	})
}

func Test_NewE2eeInvalidCircuitJwtError(t *testing.T) {
	cause := errors.New("the circuit JWT is for circuit 'a', expected 'b'")

	edgeErr := NewE2eeInvalidCircuitJwtError(cause)

	require.Equal(t, sdkedge.ErrorCodeE2eeInvalidCircuitJwt, edgeErr.Code)
	require.Equal(t, "circuit JWT check failed: the circuit JWT is for circuit 'a', expected 'b'", edgeErr.Message)
	require.ErrorIs(t, edgeErr, cause)
}

func Test_AddE2EEPeerDataFromSdk(t *testing.T) {
	t.Run("relays the E2EE range", func(t *testing.T) {
		headers := channel.Headers{
			sdkedge.E2EESupportedModesHeader: []byte("tls13,libsodium"),
			sdkedge.E2EEDialNonceHeader:      []byte("0123456789abcdef"),
			3099:                             []byte("reserved"),
			sdkedge.E2EEPeerDataHeaderMin:    []byte("first"),
			sdkedge.E2EEPeerDataHeaderMax:    []byte("last"),
		}
		peerData := map[uint32][]byte{}

		addE2EEPeerDataFromSdk(peerData, headers)

		require.Equal(t, map[uint32][]byte{
			3000: []byte("tls13,libsodium"),
			3003: []byte("0123456789abcdef"),
			3099: []byte("reserved"),
			3100: []byte("first"),
			3999: []byte("last"),
		}, peerData)
	})

	t.Run("strips the headers only the controller writes", func(t *testing.T) {
		headers := channel.Headers{
			sdkedge.E2EEDeterminedModeHeader: []byte("tls13"),
			sdkedge.E2EECircuitJWTHeader:     []byte("forged"),
		}
		peerData := map[uint32][]byte{}

		addE2EEPeerDataFromSdk(peerData, headers)

		require.Empty(t, peerData, "an SDK must not be able to set the determined mode or the Circuit JWT")
	})

	t.Run("leaves headers outside the E2EE range alone", func(t *testing.T) {
		headers := channel.Headers{
			sdkedge.PublicKeyHeader: []byte("key"),
			2999:                    []byte("below"),
			4000:                    []byte("above"),
		}
		peerData := map[uint32][]byte{7: []byte("kept")}

		addE2EEPeerDataFromSdk(peerData, headers)

		require.Equal(t, map[uint32][]byte{7: []byte("kept")}, peerData)
	})
}

func Test_AddE2EEHeadersForSdk(t *testing.T) {
	t.Run("copies the E2EE range", func(t *testing.T) {
		peerData := map[uint32][]byte{
			3000: []byte("tls13"),
			3001: []byte("tls13"),
			3002: []byte("jwt"),
			3003: []byte("0123456789abcdef"),
			3100: []byte("first"),
			3999: []byte("last"),
		}
		headers := channel.Headers{}

		addE2EEHeadersForSdk(headers, peerData)

		require.Equal(t, channel.Headers{
			sdkedge.E2EESupportedModesHeader: []byte("tls13"),
			sdkedge.E2EEDeterminedModeHeader: []byte("tls13"),
			sdkedge.E2EECircuitJWTHeader:     []byte("jwt"),
			sdkedge.E2EEDialNonceHeader:      []byte("0123456789abcdef"),
			sdkedge.E2EEPeerDataHeaderMin:    []byte("first"),
			sdkedge.E2EEPeerDataHeaderMax:    []byte("last"),
		}, headers)
	})

	t.Run("does not copy peer data outside the E2EE range", func(t *testing.T) {
		peerData := map[uint32][]byte{
			uint32(sdkedge.PublicKeyHeader): []byte("key"),
			2999:                            []byte("below"),
			4000:                            []byte("above"),
			4294967295:                      []byte("largest"),
		}
		headers := channel.Headers{}

		addE2EEHeadersForSdk(headers, peerData)

		require.Empty(t, headers)
	})
}

func Test_NewDialReplyPeerData(t *testing.T) {
	t.Run("returns the public key and the relayed E2EE headers", func(t *testing.T) {
		reply := channel.NewMessage(sdkedge.ContentTypeDialSuccess, nil)
		reply.Headers[sdkedge.PublicKeyHeader] = []byte("key")
		reply.Headers[sdkedge.E2EEPeerDataHeaderMin] = []byte("peer data")
		reply.Headers[sdkedge.E2EEDeterminedModeHeader] = []byte("legacy")
		reply.Headers[sdkedge.E2EECircuitJWTHeader] = []byte("forged")
		reply.Headers[sdkedge.AppDataHeader] = []byte("app data")

		peerData := newDialReplyPeerData(reply)

		require.Equal(t, map[uint32][]byte{
			uint32(sdkedge.PublicKeyHeader): []byte("key"),
			3100:                            []byte("peer data"),
		}, map[uint32][]byte(peerData))
	})
}
