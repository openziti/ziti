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

package oidc_auth

import (
	"context"
	"testing"

	"github.com/openziti/ziti/v2/common"
	"github.com/stretchr/testify/require"
	"github.com/zitadel/oidc/v3/pkg/oidc"
	"github.com/zitadel/oidc/v3/pkg/op"
)

// testTokenExchangeRequest provides the parts of op.TokenExchangeRequest that
// ValidateTokenExchangeRequest inspects.
type testTokenExchangeRequest struct {
	op.TokenExchangeRequest
	subjectTokenType   oidc.TokenType
	subjectClaims      map[string]any
	requestedTokenType oidc.TokenType
	audience           []string
	scopes             []string
}

func (r *testTokenExchangeRequest) GetExchangeSubjectTokenType() oidc.TokenType {
	return r.subjectTokenType
}

func (r *testTokenExchangeRequest) GetExchangeSubjectTokenClaims() map[string]any {
	return r.subjectClaims
}

func (r *testTokenExchangeRequest) GetRequestedTokenType() oidc.TokenType {
	return r.requestedTokenType
}

func (r *testTokenExchangeRequest) SetRequestedTokenType(tt oidc.TokenType) {
	r.requestedTokenType = tt
}

func (r *testTokenExchangeRequest) GetAudience() []string {
	return r.audience
}

func (r *testTokenExchangeRequest) GetScopes() []string {
	return r.scopes
}

func (r *testTokenExchangeRequest) SetCurrentScopes(scopes []string) {
	r.scopes = scopes
}

func Test_ValidateTokenExchangeRequest_TokenTypes(t *testing.T) {
	tests := []struct {
		name          string
		subjectType   oidc.TokenType
		requestedType oidc.TokenType
		expectedType  oidc.TokenType
		expectErr     bool
	}{
		{name: "access for default", subjectType: oidc.AccessTokenType, expectedType: oidc.AccessTokenType},
		{name: "access for access", subjectType: oidc.AccessTokenType, requestedType: oidc.AccessTokenType, expectedType: oidc.AccessTokenType},
		{name: "access for id", subjectType: oidc.AccessTokenType, requestedType: oidc.IDTokenType, expectedType: oidc.IDTokenType},
		{name: "access for refresh", subjectType: oidc.AccessTokenType, requestedType: oidc.RefreshTokenType, expectErr: true},
		{name: "access for jwt", subjectType: oidc.AccessTokenType, requestedType: oidc.JWTTokenType, expectErr: true},
		{name: "refresh for default", subjectType: oidc.RefreshTokenType, expectedType: oidc.RefreshTokenType},
		{name: "refresh for refresh", subjectType: oidc.RefreshTokenType, requestedType: oidc.RefreshTokenType, expectedType: oidc.RefreshTokenType},
		{name: "refresh for access", subjectType: oidc.RefreshTokenType, requestedType: oidc.AccessTokenType, expectedType: oidc.AccessTokenType},
		{name: "refresh for id", subjectType: oidc.RefreshTokenType, requestedType: oidc.IDTokenType, expectedType: oidc.IDTokenType},
		{name: "refresh for jwt", subjectType: oidc.RefreshTokenType, requestedType: oidc.JWTTokenType, expectErr: true},
		{name: "id for default", subjectType: oidc.IDTokenType, expectErr: true},
		{name: "id for access", subjectType: oidc.IDTokenType, requestedType: oidc.AccessTokenType, expectErr: true},
		{name: "id for refresh", subjectType: oidc.IDTokenType, requestedType: oidc.RefreshTokenType, expectErr: true},
		{name: "id for id", subjectType: oidc.IDTokenType, requestedType: oidc.IDTokenType, expectErr: true},
		{name: "jwt for access", subjectType: oidc.JWTTokenType, requestedType: oidc.AccessTokenType, expectErr: true},
	}

	storage := &HybridStorage{}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			request := &testTokenExchangeRequest{
				subjectTokenType:   tt.subjectType,
				requestedTokenType: tt.requestedType,
				scopes:             []string{oidc.ScopeOpenID, oidc.ScopeOfflineAccess},
			}

			err := storage.ValidateTokenExchangeRequest(context.Background(), request)

			if tt.expectErr {
				require.Error(t, err)
				return
			}

			require.NoError(t, err)
			require.Equal(t, tt.expectedType, request.GetRequestedTokenType())
		})
	}
}

func Test_ValidateTokenExchangeRequest_AccessSubjectMustBeAnAccessToken(t *testing.T) {
	tests := []struct {
		name      string
		claims    map[string]any
		expectErr bool
	}{
		{name: "access token claims", claims: map[string]any{common.CustomClaimsTokenType: common.TokenTypeAccess}},
		{name: "opaque token without claims", claims: nil},
		{name: "id token claims", claims: map[string]any{"sub": "identity-id", "name": "identity"}, expectErr: true},
		{name: "refresh token claims", claims: map[string]any{common.CustomClaimsTokenType: common.TokenTypeRefresh}, expectErr: true},
		{name: "service access token claims", claims: map[string]any{common.CustomClaimsTokenType: common.TokenTypeServiceAccess}, expectErr: true},
	}

	storage := &HybridStorage{}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			request := &testTokenExchangeRequest{
				subjectTokenType: oidc.AccessTokenType,
				subjectClaims:    tt.claims,
				scopes:           []string{oidc.ScopeOpenID},
			}

			err := storage.ValidateTokenExchangeRequest(context.Background(), request)

			if !tt.expectErr {
				require.NoError(t, err)
				return
			}

			oidcErr := &oidc.Error{}
			require.ErrorAs(t, err, &oidcErr)
			require.Equal(t, oidc.InvalidRequest, oidcErr.ErrorType)
		})
	}
}

func Test_ValidateTokenExchangeRequest_RefusalsAreClientErrors(t *testing.T) {
	tests := []struct {
		name         string
		request      *testTokenExchangeRequest
		expectedType string
	}{
		{
			name:         "id token subject",
			request:      &testTokenExchangeRequest{subjectTokenType: oidc.IDTokenType, requestedTokenType: oidc.AccessTokenType},
			expectedType: string(oidc.InvalidRequest),
		},
		{
			name:         "unsupported subject type",
			request:      &testTokenExchangeRequest{subjectTokenType: oidc.JWTTokenType, requestedTokenType: oidc.AccessTokenType},
			expectedType: string(oidc.InvalidRequest),
		},
		{
			name:         "unknown audience",
			request:      &testTokenExchangeRequest{subjectTokenType: oidc.RefreshTokenType, audience: []string{"somewhere-else"}},
			expectedType: string(oidc.InvalidTarget),
		},
		{
			name:         "unknown scope",
			request:      &testTokenExchangeRequest{subjectTokenType: oidc.RefreshTokenType, scopes: []string{oidc.ScopeOpenID, "openziti"}},
			expectedType: string(oidc.InvalidScope),
		},
	}

	storage := &HybridStorage{}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := storage.ValidateTokenExchangeRequest(context.Background(), tt.request)

			oidcErr := &oidc.Error{}
			require.ErrorAs(t, err, &oidcErr, "a refusal that isn't an oidc error answers 500")
			require.Equal(t, tt.expectedType, string(oidcErr.ErrorType))
		})
	}
}

func Test_ValidateTokenExchangeRequest_DefaultScopes(t *testing.T) {
	tests := []struct {
		name           string
		claims         map[string]any
		scopes         []string
		expectedScopes []string
	}{
		{
			name:           "no scopes requested keeps the subject token's",
			claims:         map[string]any{common.CustomClaimsTokenType: common.TokenTypeAccess, common.CustomClaimScopes: []any{oidc.ScopeOpenID, oidc.ScopeOfflineAccess}},
			scopes:         []string{""},
			expectedScopes: []string{oidc.ScopeOpenID, oidc.ScopeOfflineAccess},
		},
		{
			name:           "a nil scope list counts as none requested",
			claims:         map[string]any{common.CustomClaimsTokenType: common.TokenTypeAccess, common.CustomClaimScopes: []any{oidc.ScopeOpenID}},
			scopes:         nil,
			expectedScopes: []string{oidc.ScopeOpenID},
		},
		{
			name:           "a subject token without scopes gets openid",
			claims:         map[string]any{common.CustomClaimsTokenType: common.TokenTypeAccess},
			scopes:         []string{""},
			expectedScopes: []string{oidc.ScopeOpenID},
		},
		{
			name:           "a subject token whose scopes are only empty entries gets openid",
			claims:         map[string]any{common.CustomClaimsTokenType: common.TokenTypeAccess, common.CustomClaimScopes: []any{""}},
			scopes:         []string{""},
			expectedScopes: []string{oidc.ScopeOpenID},
		},
		{
			name:           "empty entries are dropped from the subject token's scopes",
			claims:         map[string]any{common.CustomClaimsTokenType: common.TokenTypeAccess, common.CustomClaimScopes: []any{"", oidc.ScopeOfflineAccess}},
			scopes:         []string{""},
			expectedScopes: []string{oidc.ScopeOfflineAccess},
		},
		{
			name:           "requested scopes are kept",
			claims:         map[string]any{common.CustomClaimsTokenType: common.TokenTypeAccess, common.CustomClaimScopes: []any{oidc.ScopeOpenID, oidc.ScopeOfflineAccess}},
			scopes:         []string{oidc.ScopeOpenID},
			expectedScopes: []string{oidc.ScopeOpenID},
		},
	}

	storage := &HybridStorage{}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			request := &testTokenExchangeRequest{
				subjectTokenType:   oidc.AccessTokenType,
				subjectClaims:      tt.claims,
				requestedTokenType: oidc.IDTokenType,
				scopes:             tt.scopes,
			}

			require.NoError(t, storage.ValidateTokenExchangeRequest(context.Background(), request))
			require.Equal(t, tt.expectedScopes, request.GetScopes())
		})
	}
}
