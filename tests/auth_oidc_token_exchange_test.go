//go:build apitests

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

package tests

import (
	"encoding/json"
	"net/http"
	"net/url"
	"testing"

	"github.com/golang-jwt/jwt/v5"
	edge_apis "github.com/openziti/sdk-golang/edge-apis"
	"github.com/openziti/ziti/common"
	"github.com/openziti/ziti/controller/oidc_auth"
	"github.com/zitadel/oidc/v3/pkg/oidc"
)

// Test_OIDC_TokenExchange_RequestedTokenType verifies which token types the token-exchange grant
// issues for a given subject token type. An access token is a bearer credential that is also
// presented to edge routers, so it must never be exchangeable for a refresh token, either by
// asking for one or by omitting requested_token_type.
func Test_OIDC_TokenExchange_RequestedTokenType(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Teardown()
	ctx.StartServer()

	accessToken, refreshToken, _, clientID := oidcAdminTokens(ctx)
	ctx.Req.NotEmpty(accessToken)
	ctx.Req.NotEmpty(refreshToken)

	exchange := func(subjectToken string, subjectTokenType, requestedTokenType oidc.TokenType) (*oidc.TokenExchangeResponse, int) {
		dst := map[string][]string{
			"grant_type":         {string(oidc.GrantTypeTokenExchange)},
			"subject_token":      {subjectToken},
			"subject_token_type": {string(subjectTokenType)},
			"client_id":          {clientID},
		}

		if requestedTokenType != "" {
			dst["requested_token_type"] = []string{string(requestedTokenType)}
		}

		result := &oidc.TokenExchangeResponse{}
		resp, err := ctx.newAnonymousClientApiRequest().
			SetHeader("content-type", oidc_auth.FormContentType).
			SetMultiValueFormData(dst).
			SetResult(result).
			Post("https://" + ctx.ApiHost + "/oidc/oauth/token")
		ctx.Req.NoError(err)

		return result, resp.StatusCode()
	}

	t.Run("access token without a requested type yields an access token only", func(t *testing.T) {
		ctx.NextTest(t)

		result, statusCode := exchange(accessToken, oidc.AccessTokenType, "")
		ctx.Req.Equal(http.StatusOK, statusCode)
		ctx.Req.NotEmpty(result.AccessToken)
		ctx.Req.Equal(oidc.AccessTokenType, result.IssuedTokenType)
		ctx.Req.Empty(result.RefreshToken, "an access token must not be exchangeable for a refresh token")
	})

	t.Run("access token for an access token yields an access token only", func(t *testing.T) {
		ctx.NextTest(t)

		result, statusCode := exchange(accessToken, oidc.AccessTokenType, oidc.AccessTokenType)
		ctx.Req.Equal(http.StatusOK, statusCode)
		ctx.Req.NotEmpty(result.AccessToken)
		ctx.Req.Empty(result.RefreshToken, "an access token must not be exchangeable for a refresh token")
	})

	t.Run("access token for a refresh token is rejected", func(t *testing.T) {
		ctx.NextTest(t)

		result, statusCode := exchange(accessToken, oidc.AccessTokenType, oidc.RefreshTokenType)
		ctx.Req.Equal(http.StatusBadRequest, statusCode)
		ctx.Req.Empty(result.AccessToken)
		ctx.Req.Empty(result.RefreshToken, "an access token must not be exchangeable for a refresh token")
	})

	t.Run("access token for an id token succeeds", func(t *testing.T) {
		ctx.NextTest(t)

		result, statusCode := exchange(accessToken, oidc.AccessTokenType, oidc.IDTokenType)
		ctx.Req.Equal(http.StatusOK, statusCode)
		ctx.Req.NotEmpty(result.AccessToken, "the id token is returned in the access_token field")
		ctx.Req.Empty(result.RefreshToken)
	})

	t.Run("refresh token for an access token yields an access token only", func(t *testing.T) {
		ctx.NextTest(t)

		result, statusCode := exchange(refreshToken, oidc.RefreshTokenType, oidc.AccessTokenType)
		ctx.Req.Equal(http.StatusOK, statusCode)
		ctx.Req.NotEmpty(result.AccessToken)
		ctx.Req.Empty(result.RefreshToken)
	})

	t.Run("refresh token for an id token succeeds", func(t *testing.T) {
		ctx.NextTest(t)

		result, statusCode := exchange(refreshToken, oidc.RefreshTokenType, oidc.IDTokenType)
		ctx.Req.Equal(http.StatusOK, statusCode)
		ctx.Req.NotEmpty(result.AccessToken, "the id token is returned in the access_token field")
		ctx.Req.Empty(result.RefreshToken)
	})

	t.Run("refresh token without a requested type yields access and refresh tokens", func(t *testing.T) {
		ctx.NextTest(t)

		result, statusCode := exchange(refreshToken, oidc.RefreshTokenType, "")
		ctx.Req.Equal(http.StatusOK, statusCode)
		ctx.Req.NotEmpty(result.AccessToken)
		ctx.Req.NotEmpty(result.RefreshToken)
	})
}

// oidcAdminTokens authenticates the default admin over OIDC and returns its access, refresh and id
// tokens and the client id they were issued to.
func oidcAdminTokens(ctx *TestContext) (accessToken, refreshToken, idToken, clientID string) {
	clientApiUrl, err := url.Parse("https://" + ctx.ApiHost + EdgeClientApiPath)
	ctx.Req.NoError(err)

	client := edge_apis.NewClientApiClient([]*url.URL{clientApiUrl}, ctx.ControllerConfig.Id.CA(), nil)
	client.Credentials = edge_apis.NewUpdbCredentials(ctx.AdminAuthenticator.Username, ctx.AdminAuthenticator.Password)
	client.SetUseOidc(true)

	apiSession, err := client.Authenticate(client.Credentials, nil)
	ctx.Req.NoError(err)
	oidcApiSession, ok := apiSession.(*edge_apis.ApiSessionOidc)
	ctx.Req.True(ok, "expected an OIDC api session")

	tokens := oidcApiSession.OidcTokens
	return tokens.AccessToken, tokens.RefreshToken, tokens.IDToken, tokens.IDTokenClaims.ClientID
}

// tokenExchangeError is the error body the token endpoint returns.
type tokenExchangeError struct {
	Error            string `json:"error"`
	ErrorDescription string `json:"error_description"`
}

// Test_OIDC_TokenExchange_SubjectChecks verifies what the token-exchange grant accepts as a subject and
// which scopes it uses. An id token is never an exchange subject, even labeled as an access token.
// Refusals answer 400. An exchange that names no scopes keeps the subject token's, so an exchanged id
// token still names its subject and exchanged tokens keep their scopes.
func Test_OIDC_TokenExchange_SubjectChecks(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Teardown()
	ctx.StartServer()

	tokenUrl := "https://" + ctx.ApiHost + "/oidc/oauth/token"

	accessToken, refreshToken, idToken, clientID := oidcAdminTokens(ctx)
	accessClaims := &common.AccessClaims{}
	_, _, err := jwt.NewParser().ParseUnverified(accessToken, accessClaims)
	ctx.Req.NoError(err)
	ctx.Req.NotEmpty(accessClaims.CustomClaims.Scopes)

	t.Run("an id token labeled as an access token is refused", func(t *testing.T) {
		ctx.NextTest(t)

		resp, err := ctx.newAnonymousClientApiRequest().
			SetHeader("content-type", oidc_auth.FormContentType).
			SetMultiValueFormData(map[string][]string{
				"grant_type":           {string(oidc.GrantTypeTokenExchange)},
				"subject_token":        {idToken},
				"subject_token_type":   {string(oidc.AccessTokenType)},
				"requested_token_type": {string(oidc.AccessTokenType)},
				"client_id":            {clientID},
			}).
			Post(tokenUrl)
		ctx.Req.NoError(err)

		ctx.Req.Equal(http.StatusBadRequest, resp.StatusCode(), resp.String())
		errResp := &tokenExchangeError{}
		ctx.Req.NoError(json.Unmarshal(resp.Body(), errResp))
		ctx.Req.Equal(string(oidc.InvalidRequest), errResp.Error)
		ctx.Req.Equal("subject_token is not an access token", errResp.ErrorDescription,
			"the id token should be refused for its type, not because it failed verification")
	})

	t.Run("an id token subject answers 400", func(t *testing.T) {
		ctx.NextTest(t)

		resp, err := ctx.newAnonymousClientApiRequest().
			SetHeader("content-type", oidc_auth.FormContentType).
			SetMultiValueFormData(map[string][]string{
				"grant_type":           {string(oidc.GrantTypeTokenExchange)},
				"subject_token":        {idToken},
				"subject_token_type":   {string(oidc.IDTokenType)},
				"requested_token_type": {string(oidc.AccessTokenType)},
				"client_id":            {clientID},
			}).
			Post(tokenUrl)
		ctx.Req.NoError(err)

		ctx.Req.Equal(http.StatusBadRequest, resp.StatusCode(), resp.String())
		errResp := &tokenExchangeError{}
		ctx.Req.NoError(json.Unmarshal(resp.Body(), errResp))
		ctx.Req.Equal(string(oidc.InvalidRequest), errResp.Error)
	})

	t.Run("an unknown scope answers 400", func(t *testing.T) {
		ctx.NextTest(t)

		resp, err := ctx.newAnonymousClientApiRequest().
			SetHeader("content-type", oidc_auth.FormContentType).
			SetMultiValueFormData(map[string][]string{
				"grant_type":           {string(oidc.GrantTypeTokenExchange)},
				"subject_token":        {accessToken},
				"subject_token_type":   {string(oidc.AccessTokenType)},
				"requested_token_type": {string(oidc.AccessTokenType)},
				"scope":                {"openid openziti"},
				"client_id":            {clientID},
			}).
			Post(tokenUrl)
		ctx.Req.NoError(err)

		ctx.Req.Equal(http.StatusBadRequest, resp.StatusCode(), resp.String())
		errResp := &tokenExchangeError{}
		ctx.Req.NoError(json.Unmarshal(resp.Body(), errResp))
		ctx.Req.Equal(string(oidc.InvalidScope), errResp.Error)
	})

	t.Run("an id token exchanged from an access token without scopes names its subject", func(t *testing.T) {
		ctx.NextTest(t)

		result := &oidc.TokenExchangeResponse{}
		resp, err := ctx.newAnonymousClientApiRequest().
			SetHeader("content-type", oidc_auth.FormContentType).
			SetMultiValueFormData(map[string][]string{
				"grant_type":           {string(oidc.GrantTypeTokenExchange)},
				"subject_token":        {accessToken},
				"subject_token_type":   {string(oidc.AccessTokenType)},
				"requested_token_type": {string(oidc.IDTokenType)},
				"client_id":            {clientID},
			}).
			SetResult(result).
			Post(tokenUrl)
		ctx.Req.NoError(err)
		ctx.Req.Equal(http.StatusOK, resp.StatusCode(), resp.String())

		exchangedIdClaims := jwt.MapClaims{}
		_, _, err = jwt.NewParser().ParseUnverified(result.AccessToken, exchangedIdClaims)
		ctx.Req.NoError(err)
		subject, err := exchangedIdClaims.GetSubject()
		ctx.Req.NoError(err)
		ctx.Req.Equal(accessClaims.Subject, subject)
	})

	t.Run("an id token exchanged from a refresh token with an empty scope names its subject", func(t *testing.T) {
		ctx.NextTest(t)

		result := &oidc.TokenExchangeResponse{}
		resp, err := ctx.newAnonymousClientApiRequest().
			SetHeader("content-type", oidc_auth.FormContentType).
			SetMultiValueFormData(map[string][]string{
				"grant_type":           {string(oidc.GrantTypeTokenExchange)},
				"subject_token":        {refreshToken},
				"subject_token_type":   {string(oidc.RefreshTokenType)},
				"requested_token_type": {string(oidc.IDTokenType)},
				"scope":                {""}, // the Go SDK sends an empty scope, which the server reads as [""]
				"client_id":            {clientID},
			}).
			SetResult(result).
			Post(tokenUrl)
		ctx.Req.NoError(err)
		ctx.Req.Equal(http.StatusOK, resp.StatusCode(), resp.String())

		exchangedIdClaims := jwt.MapClaims{}
		_, _, err = jwt.NewParser().ParseUnverified(result.AccessToken, exchangedIdClaims)
		ctx.Req.NoError(err)
		subject, err := exchangedIdClaims.GetSubject()
		ctx.Req.NoError(err)
		ctx.Req.Equal(accessClaims.Subject, subject)
	})

	t.Run("an access token exchanged without scopes keeps the subject token's scopes", func(t *testing.T) {
		ctx.NextTest(t)

		result := &oidc.TokenExchangeResponse{}
		resp, err := ctx.newAnonymousClientApiRequest().
			SetHeader("content-type", oidc_auth.FormContentType).
			SetMultiValueFormData(map[string][]string{
				"grant_type":           {string(oidc.GrantTypeTokenExchange)},
				"subject_token":        {accessToken},
				"subject_token_type":   {string(oidc.AccessTokenType)},
				"requested_token_type": {string(oidc.AccessTokenType)},
				"client_id":            {clientID},
			}).
			SetResult(result).
			Post(tokenUrl)
		ctx.Req.NoError(err)
		ctx.Req.Equal(http.StatusOK, resp.StatusCode(), resp.String())

		exchangedClaims := &common.AccessClaims{}
		_, _, err = jwt.NewParser().ParseUnverified(result.AccessToken, exchangedClaims)
		ctx.Req.NoError(err)
		ctx.Req.Equal(accessClaims.CustomClaims.Scopes, exchangedClaims.CustomClaims.Scopes)
	})
}
