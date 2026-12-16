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
	"crypto/x509"
	"encoding/pem"
	"testing"
	"time"

	nfpem "github.com/openziti/foundation/v2/pem"
)

// Test_Revocation_Cert_Own tests that an administrator cannot create a CERTFP revocation for a
// certificate their own API session is using, and can create one for another administrator's certificate.
func Test_Revocation_Cert_Own(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Teardown()
	ctx.StartServer()

	adminClient := ctx.NewEdgeManagementApi(nil)
	_, err := adminClient.Authenticate(ctx.NewAdminCredentials(), nil)
	ctx.Req.NoError(err)

	t.Run("OIDC session", func(t *testing.T) {
		ctx.testContextChanged(t)

		t.Run("revoking the presented certificate by PEM is rejected", func(t *testing.T) {
			ctx.testContextChanged(t)

			_, creds, err := adminClient.CreateAndEnrollOttIdentity(true)
			ctx.Req.NoError(err)
			creds.CaPool = ctx.ControllerCaPool()
			certAdminClient := ctx.NewEdgeManagementApi(nil)
			certAdminClient.SetUseOidc(true)
			_, err = certAdminClient.Authenticate(creds, nil)
			ctx.Req.NoError(err)

			_, err = certAdminClient.CreateRevocationWithCredentials(creds)

			ctx.Req.Error(err, "an administrator must not revoke the certificate presented on the request")
			ctx.Req.ErrorContains(err, "certPem")

			t.Run("the certificate still authenticates", func(t *testing.T) {
				ctx.testContextChanged(t)

				newClient := ctx.NewEdgeManagementApi(nil)
				newClient.SetUseOidc(true)

				_, err := newClient.Authenticate(creds, nil)

				ctx.Req.NoError(err)
			})
		})

		t.Run("revoking the presented certificate by fingerprint is rejected", func(t *testing.T) {
			ctx.testContextChanged(t)

			_, creds, err := adminClient.CreateAndEnrollOttIdentity(true)
			ctx.Req.NoError(err)
			creds.CaPool = ctx.ControllerCaPool()
			cert, err := x509.ParseCertificate(creds.TlsCerts()[0].Certificate[0])
			ctx.Req.NoError(err)
			certAdminClient := ctx.NewEdgeManagementApi(nil)
			certAdminClient.SetUseOidc(true)
			_, err = certAdminClient.Authenticate(creds, nil)
			ctx.Req.NoError(err)

			_, err = certAdminClient.CreateRevocationWithFingerprint(nfpem.FingerprintFromCertificate(cert), time.Now().Add(time.Hour))

			ctx.Req.Error(err, "an administrator must not revoke the certificate presented on the request")
			ctx.Req.ErrorContains(err, "id")
		})

		t.Run("revoking the authenticating certificate while presenting an API session certificate is rejected", func(t *testing.T) {
			ctx.testContextChanged(t)

			_, creds, err := adminClient.CreateAndEnrollOttIdentity(true)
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
			certAdminClient := ctx.NewEdgeManagementApiWithToken(accessToken)
			tlsCfg = certAdminClient.Components.TlsAwareTransport.GetTlsClientConfig()
			tlsCfg.Certificates = apiSessionTlsCerts
			certAdminClient.Components.TlsAwareTransport.SetTlsClientConfig(tlsCfg)
			certAdminClient.Components.HttpClient.CloseIdleConnections()
			_, err = certAdminClient.ListRevocations()
			ctx.Req.NoError(err, "the request presenting the API session certificate must succeed before the revocation attempt")

			_, err = certAdminClient.CreateRevocationWithCredentials(creds)

			ctx.Req.Error(err, "an administrator must not revoke the certificate that authenticated their API session")
			ctx.Req.ErrorContains(err, "certPem")
		})

		t.Run("revoking another administrator's certificate succeeds", func(t *testing.T) {
			ctx.testContextChanged(t)

			_, creds, err := adminClient.CreateAndEnrollOttIdentity(true)
			ctx.Req.NoError(err)
			creds.CaPool = ctx.ControllerCaPool()
			_, otherCreds, err := adminClient.CreateAndEnrollOttIdentity(true)
			ctx.Req.NoError(err)
			certAdminClient := ctx.NewEdgeManagementApi(nil)
			certAdminClient.SetUseOidc(true)
			_, err = certAdminClient.Authenticate(creds, nil)
			ctx.Req.NoError(err)

			loc, err := certAdminClient.CreateRevocationWithCredentials(otherCreds)

			ctx.Req.NoError(err)
			ctx.Req.NotNil(loc)
		})
	})

	t.Run("legacy session", func(t *testing.T) {
		ctx.testContextChanged(t)

		t.Run("revoking the presented certificate by PEM is rejected", func(t *testing.T) {
			ctx.testContextChanged(t)

			_, creds, err := adminClient.CreateAndEnrollOttIdentity(true)
			ctx.Req.NoError(err)
			creds.CaPool = ctx.ControllerCaPool()
			certAdminClient := ctx.NewEdgeManagementApi(nil)
			certAdminClient.SetUseOidc(false)
			_, err = certAdminClient.Authenticate(creds, nil)
			ctx.Req.NoError(err)

			_, err = certAdminClient.CreateRevocationWithCredentials(creds)

			ctx.Req.Error(err, "an administrator must not revoke the certificate presented on the request")
			ctx.Req.ErrorContains(err, "certPem")
		})

		t.Run("revoking another administrator's certificate succeeds", func(t *testing.T) {
			ctx.testContextChanged(t)

			_, creds, err := adminClient.CreateAndEnrollOttIdentity(true)
			ctx.Req.NoError(err)
			creds.CaPool = ctx.ControllerCaPool()
			_, otherCreds, err := adminClient.CreateAndEnrollOttIdentity(true)
			ctx.Req.NoError(err)
			certPem := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: otherCreds.TlsCerts()[0].Certificate[0]}))
			certAdminClient := ctx.NewEdgeManagementApi(nil)
			certAdminClient.SetUseOidc(false)
			_, err = certAdminClient.Authenticate(creds, nil)
			ctx.Req.NoError(err)

			loc, err := certAdminClient.CreateRevocationWithCertPem(certPem)

			ctx.Req.NoError(err)
			ctx.Req.NotNil(loc)
		})
	})
}
