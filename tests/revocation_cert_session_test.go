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
	"encoding/pem"
	"net/http"
	"testing"

	"github.com/openziti/foundation/v2/errorz"
	"github.com/openziti/ziti/v2/controller/oidc_auth"
)

type oidcTokenError struct {
	Error            string `json:"error"`
	ErrorDescription string `json:"error_description"`
}

// Test_Revocation_Cert_Session tests that requests on an existing API session fail once the
// certificate that authenticated the session, or the certificate presented on the request, has a
// CERTFP revocation, and that the error does not give the reason.
func Test_Revocation_Cert_Session(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Teardown()
	ctx.StartServer()

	adminClient := ctx.NewEdgeManagementApi(nil)
	_, err := adminClient.Authenticate(ctx.NewAdminCredentials(), nil)
	ctx.Req.NoError(err)

	t.Run("OIDC session", func(t *testing.T) {
		ctx.testContextChanged(t)

		t.Run("a request presenting the authenticating certificate fails after it is revoked", func(t *testing.T) {
			ctx.testContextChanged(t)

			_, creds, err := adminClient.CreateAndEnrollOttIdentity(false)
			ctx.Req.NoError(err)
			creds.CaPool = ctx.ControllerCaPool()
			accessToken, _, err := ctx.NewEdgeClientApi(nil).OidcAccessToken(creds)
			ctx.Req.NoError(err)
			client := ctx.NewEdgeClientApiWithToken(accessToken)
			tlsCfg := client.Components.TlsAwareTransport.GetTlsClientConfig()
			tlsCfg.Certificates = creds.TlsCerts()
			client.Components.TlsAwareTransport.SetTlsClientConfig(tlsCfg)
			_, err = client.GetCurrentApiSessionDetail()
			ctx.Req.NoError(err, "the request must succeed before the revocation")
			_, err = adminClient.CreateRevocationWithCredentials(creds)
			ctx.Req.NoError(err)

			_, err = client.GetCurrentApiSessionDetail()

			ctx.Req.ErrorContains(err, errorz.UnauthorizedMessage)
			ctx.Req.NotContains(err.Error(), "revoked", "the error must not give the reason")
		})

		t.Run("a request presenting a valid API session certificate fails after the authenticating certificate is revoked", func(t *testing.T) {
			ctx.testContextChanged(t)

			_, creds, err := adminClient.CreateAndEnrollOttIdentity(false)
			ctx.Req.NoError(err)
			creds.CaPool = ctx.ControllerCaPool()
			accessToken, _, err := ctx.NewEdgeClientApi(nil).OidcAccessToken(creds)
			ctx.Req.NoError(err)
			client := ctx.NewEdgeClientApiWithToken(accessToken)
			tlsCfg := client.Components.TlsAwareTransport.GetTlsClientConfig()
			tlsCfg.Certificates = creds.TlsCerts()
			client.Components.TlsAwareTransport.SetTlsClientConfig(tlsCfg)
			_, apiSessionTlsCerts, err := client.CreateCurrentApiSessionCertificateWithKey()
			ctx.Req.NoError(err)
			tlsCfg = client.Components.TlsAwareTransport.GetTlsClientConfig()
			tlsCfg.Certificates = apiSessionTlsCerts
			client.Components.TlsAwareTransport.SetTlsClientConfig(tlsCfg)
			client.Components.HttpClient.CloseIdleConnections()
			_, err = client.GetCurrentApiSessionDetail()
			ctx.Req.NoError(err, "the request presenting the API session certificate must succeed before the revocation")
			_, err = adminClient.CreateRevocationWithCredentials(creds)
			ctx.Req.NoError(err)

			_, err = client.GetCurrentApiSessionDetail()

			ctx.Req.ErrorContains(err, errorz.UnauthorizedMessage)
			ctx.Req.NotContains(err.Error(), "revoked", "the error must not give the reason")
		})

		t.Run("revoking only the API session certificate", func(t *testing.T) {
			ctx.testContextChanged(t)

			_, creds, err := adminClient.CreateAndEnrollOttIdentity(false)
			ctx.Req.NoError(err)
			creds.CaPool = ctx.ControllerCaPool()
			accessToken, _, err := ctx.NewEdgeClientApi(nil).OidcAccessToken(creds)
			ctx.Req.NoError(err)
			client := ctx.NewEdgeClientApiWithToken(accessToken)
			tlsCfg := client.Components.TlsAwareTransport.GetTlsClientConfig()
			tlsCfg.Certificates = creds.TlsCerts()
			client.Components.TlsAwareTransport.SetTlsClientConfig(tlsCfg)
			_, apiSessionTlsCerts, err := client.CreateCurrentApiSessionCertificateWithKey()
			ctx.Req.NoError(err)
			tlsCfg = client.Components.TlsAwareTransport.GetTlsClientConfig()
			tlsCfg.Certificates = apiSessionTlsCerts
			client.Components.TlsAwareTransport.SetTlsClientConfig(tlsCfg)
			client.Components.HttpClient.CloseIdleConnections()
			_, err = client.GetCurrentApiSessionDetail()
			ctx.Req.NoError(err, "the request presenting the API session certificate must succeed before the revocation")
			apiSessionCertPem := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: apiSessionTlsCerts[0].Certificate[0]}))
			_, err = adminClient.CreateRevocationWithCertPem(apiSessionCertPem)
			ctx.Req.NoError(err)

			_, err = client.GetCurrentApiSessionDetail()

			ctx.Req.ErrorContains(err, errorz.UnauthorizedMessage)
			ctx.Req.NotContains(err.Error(), "revoked", "the error must not give the reason")

			t.Run("the authenticating certificate can still authenticate", func(t *testing.T) {
				ctx.testContextChanged(t)

				newClient := ctx.NewEdgeClientApi(nil)
				newClient.SetUseOidc(true)

				_, err := newClient.Authenticate(creds, nil)

				ctx.Req.NoError(err)
			})
		})
	})

	t.Run("OIDC token endpoint", func(t *testing.T) {
		ctx.testContextChanged(t)

		t.Run("a refresh fails after the authenticating certificate is revoked", func(t *testing.T) {
			ctx.testContextChanged(t)

			_, creds, err := adminClient.CreateAndEnrollOttIdentity(false)
			ctx.Req.NoError(err)
			creds.CaPool = ctx.ControllerCaPool()
			tokens, _, err := ctx.NewEdgeClientApi(nil).RawOidcAuthRequest(creds)
			ctx.Req.NoError(err)
			_, refreshToken, _, status := doRefreshRequest(ctx, tokens.RefreshToken, tokens.IDTokenClaims.ClientID, creds.TlsCerts(), "", false)
			ctx.Req.Equal(http.StatusOK, status, "the refresh must succeed before the revocation")
			_, err = adminClient.CreateRevocationWithCredentials(creds)
			ctx.Req.NoError(err)
			result := &oidcTokenError{}

			resp, err := ctx.newRequestWithTlsCerts(creds.TlsCerts()).
				SetHeader("content-type", oidc_auth.FormContentType).
				SetMultiValueFormData(map[string][]string{
					"grant_type":    {"refresh_token"},
					"refresh_token": {refreshToken},
					"client_id":     {tokens.IDTokenClaims.ClientID},
					"scope":         {"openid offline_access"},
				}).
				SetError(result).
				Post("https://" + ctx.ApiHost + "/oidc/oauth/token")

			ctx.Req.NoError(err)
			ctx.Req.NotEqual(http.StatusOK, resp.StatusCode(), "the refresh must fail after the authenticating certificate is revoked")
			ctx.Req.Equal("access_denied", result.Error)
			ctx.Req.NotContains(result.ErrorDescription, "revoked", "the error must not give the reason")
		})

		t.Run("a token exchange fails after the authenticating certificate is revoked", func(t *testing.T) {
			ctx.testContextChanged(t)

			_, creds, err := adminClient.CreateAndEnrollOttIdentity(false)
			ctx.Req.NoError(err)
			creds.CaPool = ctx.ControllerCaPool()
			tokens, _, err := ctx.NewEdgeClientApi(nil).RawOidcAuthRequest(creds)
			ctx.Req.NoError(err)
			_, _, _, status := doTokenExchangeRequestForClient(ctx, tokens.AccessToken, tokens.IDTokenClaims.ClientID, creds.TlsCerts(), "", false)
			ctx.Req.Equal(http.StatusOK, status, "the token exchange must succeed before the revocation")
			_, err = adminClient.CreateRevocationWithCredentials(creds)
			ctx.Req.NoError(err)
			result := &oidcTokenError{}

			resp, err := ctx.newRequestWithTlsCerts(creds.TlsCerts()).
				SetHeader("content-type", oidc_auth.FormContentType).
				SetMultiValueFormData(map[string][]string{
					"grant_type":         {"urn:ietf:params:oauth:grant-type:token-exchange"},
					"subject_token":      {tokens.AccessToken},
					"subject_token_type": {"urn:ietf:params:oauth:token-type:access_token"},
					"client_id":          {tokens.IDTokenClaims.ClientID},
					"scope":              {"openid offline_access"},
				}).
				SetError(result).
				Post("https://" + ctx.ApiHost + "/oidc/oauth/token")

			ctx.Req.NoError(err)
			ctx.Req.NotEqual(http.StatusOK, resp.StatusCode(), "the token exchange must fail after the authenticating certificate is revoked")
			ctx.Req.Equal("access_denied", result.Error)
			ctx.Req.NotContains(result.ErrorDescription, "revoked", "the error must not give the reason")
		})
	})

	t.Run("legacy session", func(t *testing.T) {
		ctx.testContextChanged(t)

		t.Run("a request presenting the authenticating certificate fails after it is revoked", func(t *testing.T) {
			ctx.testContextChanged(t)

			_, creds, err := adminClient.CreateAndEnrollOttIdentity(false)
			ctx.Req.NoError(err)
			creds.CaPool = ctx.ControllerCaPool()
			client := ctx.NewEdgeClientApi(nil)
			client.SetUseOidc(false)
			_, err = client.Authenticate(creds, nil)
			ctx.Req.NoError(err)
			_, err = client.GetCurrentApiSessionDetail()
			ctx.Req.NoError(err, "the request must succeed before the revocation")
			_, err = adminClient.CreateRevocationWithCredentials(creds)
			ctx.Req.NoError(err)

			_, err = client.GetCurrentApiSessionDetail()

			ctx.Req.ErrorContains(err, errorz.UnauthorizedMessage)
			ctx.Req.NotContains(err.Error(), "revoked", "the error must not give the reason")
		})

		t.Run("a request presenting a valid API session certificate fails after the authenticating certificate is revoked", func(t *testing.T) {
			ctx.testContextChanged(t)

			_, creds, err := adminClient.CreateAndEnrollOttIdentity(false)
			ctx.Req.NoError(err)
			creds.CaPool = ctx.ControllerCaPool()
			client := ctx.NewEdgeClientApi(nil)
			client.SetUseOidc(false)
			_, err = client.Authenticate(creds, nil)
			ctx.Req.NoError(err)
			_, apiSessionTlsCerts, err := client.CreateCurrentApiSessionCertificateWithKey()
			ctx.Req.NoError(err)
			tlsCfg := client.Components.TlsAwareTransport.GetTlsClientConfig()
			tlsCfg.Certificates = apiSessionTlsCerts
			client.Components.TlsAwareTransport.SetTlsClientConfig(tlsCfg)
			client.Components.HttpClient.CloseIdleConnections()
			_, err = client.GetCurrentApiSessionDetail()
			ctx.Req.NoError(err, "the request presenting the API session certificate must succeed before the revocation")
			_, err = adminClient.CreateRevocationWithCredentials(creds)
			ctx.Req.NoError(err)

			_, err = client.GetCurrentApiSessionDetail()

			ctx.Req.ErrorContains(err, errorz.UnauthorizedMessage)
			ctx.Req.NotContains(err.Error(), "revoked", "the error must not give the reason")
		})

		t.Run("revoking only the API session certificate", func(t *testing.T) {
			ctx.testContextChanged(t)

			_, creds, err := adminClient.CreateAndEnrollOttIdentity(false)
			ctx.Req.NoError(err)
			creds.CaPool = ctx.ControllerCaPool()
			client := ctx.NewEdgeClientApi(nil)
			client.SetUseOidc(false)
			_, err = client.Authenticate(creds, nil)
			ctx.Req.NoError(err)
			_, apiSessionTlsCerts, err := client.CreateCurrentApiSessionCertificateWithKey()
			ctx.Req.NoError(err)
			tlsCfg := client.Components.TlsAwareTransport.GetTlsClientConfig()
			tlsCfg.Certificates = apiSessionTlsCerts
			client.Components.TlsAwareTransport.SetTlsClientConfig(tlsCfg)
			client.Components.HttpClient.CloseIdleConnections()
			_, err = client.GetCurrentApiSessionDetail()
			ctx.Req.NoError(err, "the request presenting the API session certificate must succeed before the revocation")
			apiSessionCertPem := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: apiSessionTlsCerts[0].Certificate[0]}))
			_, err = adminClient.CreateRevocationWithCertPem(apiSessionCertPem)
			ctx.Req.NoError(err)

			_, err = client.GetCurrentApiSessionDetail()

			ctx.Req.ErrorContains(err, errorz.UnauthorizedMessage)
			ctx.Req.NotContains(err.Error(), "revoked", "the error must not give the reason")

			t.Run("a request presenting the authenticating certificate still succeeds", func(t *testing.T) {
				ctx.testContextChanged(t)

				tlsCfg := client.Components.TlsAwareTransport.GetTlsClientConfig()
				tlsCfg.Certificates = creds.TlsCerts()
				client.Components.TlsAwareTransport.SetTlsClientConfig(tlsCfg)
				client.Components.HttpClient.CloseIdleConnections()

				_, err := client.GetCurrentApiSessionDetail()

				ctx.Req.NoError(err)
			})
		})
	})
}
