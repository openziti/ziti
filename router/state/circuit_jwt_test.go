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

package state

import (
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"

	"github.com/openziti/ziti/v2/common"
	"github.com/openziti/ziti/v2/common/pb/edge_ctrl_pb"
)

// newTestCircuitClaims returns Circuit JWT claims issued at issuedAt.
func newTestCircuitClaims(issuedAt time.Time) *common.CircuitClaims {
	return &common.CircuitClaims{
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    "https://ctrl.example.com",
			Audience:  jwt.ClaimStrings{"identity/dialer", "identity/host"},
			IssuedAt:  jwt.NewNumericDate(issuedAt),
			ExpiresAt: jwt.NewNumericDate(issuedAt.Add(common.CircuitJWTDuration)),
		},
		InitiatingIdentity:  "identity/dialer",
		TerminatingIdentity: "identity/host",
		ServiceId:           "service",
		CircuitId:           "circuit",
		DialNonce:           "0123456789abcdef",
		E2EEMode:            "tls13",
	}
}

// signTestCircuitJwt signs claims with the CA's key under kid.
func signTestCircuitJwt(ca *testCa, kid string, claims *common.CircuitClaims) (string, error) {
	token := jwt.NewWithClaims(jwt.SigningMethodES256, claims)
	token.Header["kid"] = kid
	return token.SignedString(ca.key)
}

func Test_ParseCircuitJwt(t *testing.T) {
	t.Run("returns the claims of a JWT signed by a published key", func(t *testing.T) {
		signer, err := newTestRootCa("ctrl")
		require.NoError(t, err)
		mgr := newCertOriginTestManager(nil)
		publishPublicKey(mgr, "kid1", signer.cert, []edge_ctrl_pb.DataState_PublicKey_Usage{edge_ctrl_pb.DataState_PublicKey_JWTValidation})
		jwtStr, err := signTestCircuitJwt(signer, "kid1", newTestCircuitClaims(time.Now()))
		require.NoError(t, err)

		claims, err := mgr.ParseCircuitJwt(jwtStr)

		require.NoError(t, err)
		require.Equal(t, "identity/dialer", claims.InitiatingIdentity)
		require.Equal(t, "identity/host", claims.TerminatingIdentity)
		require.Equal(t, "service", claims.ServiceId)
		require.Equal(t, "circuit", claims.CircuitId)
		require.Equal(t, "0123456789abcdef", claims.DialNonce)
		require.Equal(t, "tls13", claims.E2EEMode)
	})

	t.Run("rejects an expired JWT", func(t *testing.T) {
		signer, err := newTestRootCa("ctrl")
		require.NoError(t, err)
		mgr := newCertOriginTestManager(nil)
		publishPublicKey(mgr, "kid1", signer.cert, []edge_ctrl_pb.DataState_PublicKey_Usage{edge_ctrl_pb.DataState_PublicKey_JWTValidation})
		jwtStr, err := signTestCircuitJwt(signer, "kid1", newTestCircuitClaims(time.Now().Add(-time.Hour)))
		require.NoError(t, err)

		_, err = mgr.ParseCircuitJwt(jwtStr)

		require.ErrorIs(t, err, jwt.ErrTokenExpired)
	})

	t.Run("rejects a kid that is not published", func(t *testing.T) {
		signer, err := newTestRootCa("ctrl")
		require.NoError(t, err)
		mgr := newCertOriginTestManager(nil)
		publishPublicKey(mgr, "kid1", signer.cert, []edge_ctrl_pb.DataState_PublicKey_Usage{edge_ctrl_pb.DataState_PublicKey_JWTValidation})
		jwtStr, err := signTestCircuitJwt(signer, "kid2", newTestCircuitClaims(time.Now()))
		require.NoError(t, err)

		_, err = mgr.ParseCircuitJwt(jwtStr)

		require.Error(t, err)
	})

	t.Run("rejects a key that is not published for JWT validation", func(t *testing.T) {
		signer, err := newTestRootCa("ctrl")
		require.NoError(t, err)
		mgr := newCertOriginTestManager(nil)
		publishPublicKey(mgr, "kid1", signer.cert, []edge_ctrl_pb.DataState_PublicKey_Usage{edge_ctrl_pb.DataState_PublicKey_ClientX509CertValidation})
		jwtStr, err := signTestCircuitJwt(signer, "kid1", newTestCircuitClaims(time.Now()))
		require.NoError(t, err)

		_, err = mgr.ParseCircuitJwt(jwtStr)

		require.Error(t, err)
	})

	t.Run("rejects a JWT signed by another key under a published kid", func(t *testing.T) {
		signer, err := newTestRootCa("ctrl")
		require.NoError(t, err)
		forger, err := newTestRootCa("forger")
		require.NoError(t, err)
		mgr := newCertOriginTestManager(nil)
		publishPublicKey(mgr, "kid1", signer.cert, []edge_ctrl_pb.DataState_PublicKey_Usage{edge_ctrl_pb.DataState_PublicKey_JWTValidation})
		jwtStr, err := signTestCircuitJwt(forger, "kid1", newTestCircuitClaims(time.Now()))
		require.NoError(t, err)

		_, err = mgr.ParseCircuitJwt(jwtStr)

		require.Error(t, err)
	})

	t.Run("rejects an unsigned JWT", func(t *testing.T) {
		signer, err := newTestRootCa("ctrl")
		require.NoError(t, err)
		mgr := newCertOriginTestManager(nil)
		publishPublicKey(mgr, "kid1", signer.cert, []edge_ctrl_pb.DataState_PublicKey_Usage{edge_ctrl_pb.DataState_PublicKey_JWTValidation})
		token := jwt.NewWithClaims(jwt.SigningMethodNone, newTestCircuitClaims(time.Now()))
		token.Header["kid"] = "kid1"
		jwtStr, err := token.SignedString(jwt.UnsafeAllowNoneSignatureType)
		require.NoError(t, err)

		_, err = mgr.ParseCircuitJwt(jwtStr)

		require.Error(t, err)
	})

	t.Run("rejects an HMAC JWT keyed with the published certificate", func(t *testing.T) {
		signer, err := newTestRootCa("ctrl")
		require.NoError(t, err)
		mgr := newCertOriginTestManager(nil)
		publishPublicKey(mgr, "kid1", signer.cert, []edge_ctrl_pb.DataState_PublicKey_Usage{edge_ctrl_pb.DataState_PublicKey_JWTValidation})
		token := jwt.NewWithClaims(jwt.SigningMethodHS256, newTestCircuitClaims(time.Now()))
		token.Header["kid"] = "kid1"
		jwtStr, err := token.SignedString(signer.cert.Raw)
		require.NoError(t, err)

		_, err = mgr.ParseCircuitJwt(jwtStr)

		require.Error(t, err)
	})
}
