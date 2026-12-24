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

	"github.com/golang-jwt/jwt/v5"
	"github.com/openziti/ziti/v2/common"
	"github.com/stretchr/testify/require"
	"github.com/zitadel/oidc/v3/pkg/oidc"
)

func TestApiSessionTokenUpdateToken(t *testing.T) {
	req := require.New(t)

	initialClaims := &common.AccessClaims{
		AccessTokenClaims: oidc.AccessTokenClaims{
			TokenClaims: oidc.TokenClaims{
				Subject: "identity-1",
				JWTID:   "jti-initial",
			},
		},
		CustomClaims: common.CustomClaims{
			ApiSessionId:     "api-session-1",
			CertFingerprints: []string{"fp-1"},
		},
	}
	initialToken, err := NewApiSessionTokenFromJwt(&jwt.Token{Raw: "initial-jwt-raw"}, initialClaims)
	req.NoError(err)

	refreshedClaims := &common.AccessClaims{
		AccessTokenClaims: oidc.AccessTokenClaims{
			TokenClaims: oidc.TokenClaims{
				Subject: "identity-1",
				JWTID:   "jti-refreshed",
			},
		},
		CustomClaims: common.CustomClaims{
			ApiSessionId:     "api-session-1",
			CertFingerprints: []string{"fp-1"},
		},
	}
	refreshedToken, err := NewApiSessionTokenFromJwt(&jwt.Token{Raw: "refreshed-jwt-raw"}, refreshedClaims)
	req.NoError(err)

	initialToken.UpdateToken(refreshedToken)

	req.Equal("refreshed-jwt-raw", initialToken.Token())
	req.Equal("refreshed-jwt-raw", initialToken.GetToken())
	req.Equal("refreshed-jwt-raw", initialToken.ApiSession.Token)
	req.Equal("jti-refreshed", initialToken.Hash)
	req.Equal("jti-refreshed", initialToken.TokenId())
	req.Same(refreshedToken.JwtToken, initialToken.JwtToken)
	req.Same(refreshedToken.Claims, initialToken.Claims)
	req.Equal("api-session-1", initialToken.Id)
	req.Equal("identity-1", initialToken.IdentityId)
}

func TestApiSessionTokenUpdateTokenNilApiSession(t *testing.T) {
	req := require.New(t)

	initial := &ApiSessionToken{
		JwtToken: &jwt.Token{Raw: "initial-jwt-raw"},
		Claims: &common.AccessClaims{
			AccessTokenClaims: oidc.AccessTokenClaims{
				TokenClaims: oidc.TokenClaims{JWTID: "jti-initial"},
			},
		},
		Hash: "jti-initial",
		Type: ApiSessionTokenJwt,
	}
	refreshed := &ApiSessionToken{
		JwtToken: &jwt.Token{Raw: "refreshed-jwt-raw"},
		Claims: &common.AccessClaims{
			AccessTokenClaims: oidc.AccessTokenClaims{
				TokenClaims: oidc.TokenClaims{JWTID: "jti-refreshed"},
			},
		},
		Hash: "jti-refreshed",
		Type: ApiSessionTokenJwt,
	}

	req.NotPanics(func() {
		initial.UpdateToken(refreshed)
	})
	req.Equal("refreshed-jwt-raw", initial.Token())
	req.Equal("jti-refreshed", initial.Hash)
}
