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
	"testing"

	"github.com/google/uuid"
	edge_apis "github.com/openziti/sdk-golang/v2/edge-apis"
)

func Test_CertExtendRequested_UsableCertificate(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Teardown()
	ctx.StartServer()

	mgmtClient := ctx.NewEdgeManagementApi(nil)
	_, err := mgmtClient.Authenticate(ctx.NewAdminCredentials(), nil)
	ctx.Req.NoError(err)

	t.Run("a network issued certificate without serverAuth and a SPIFFE ID", func(t *testing.T) {
		ctx.NextTest(t)

		identityLoc, err := mgmtClient.CreateIdentity(uuid.NewString(), false)
		ctx.Req.NoError(err)

		signer := ctx.EdgeController.AppEnv.ApiClientCsrSigner
		clientCert, clientKey, err := generateCaSignedClientCert(signer.Cert(), signer.Signer(), uuid.NewString())
		ctx.Req.NoError(err)
		ctx.Req.NoError(ctx.Managers.CreateCertAuthenticator(identityLoc.ID, clientCert, true))

		certChain := append([]*x509.Certificate{clientCert}, ctx.EdgeController.AppEnv.GetConfig().Edge.Enrollment.SigningCert.GetX509ActiveClientCertChain()...)
		creds := edge_apis.NewCertCredentials(certChain, clientKey)

		t.Run("legacy authentication reports isCertExtendRequested", func(t *testing.T) {
			ctx.NextTest(t)

			clientClient := ctx.NewEdgeClientApi(nil)
			clientClient.SetUseOidc(false)
			_, err := clientClient.Authenticate(creds, nil)
			ctx.Req.NoError(err)

			currentSession, err := clientClient.GetCurrentApiSessionDetail()

			ctx.Req.NoError(err)
			ctx.Req.True(currentSession.IsCertExtendRequested, "a certificate that lacks serverAuth and a SPIFFE ID asks for an extend")
			ctx.Req.False(currentSession.IsCertKeyRollRequested, "an unusable certificate never asks for a key roll")
		})

		t.Run("OIDC authentication reports isCertExtendRequested", func(t *testing.T) {
			ctx.NextTest(t)

			clientClient := ctx.NewEdgeClientApi(nil)
			clientClient.SetUseOidc(true)
			_, err := clientClient.Authenticate(creds, nil)
			ctx.Req.NoError(err)

			currentSession, err := clientClient.GetCurrentApiSessionDetail()

			ctx.Req.NoError(err)
			ctx.Req.True(currentSession.IsCertExtendRequested, "a certificate that lacks serverAuth and a SPIFFE ID asks for an extend")
			ctx.Req.False(currentSession.IsCertKeyRollRequested, "an unusable certificate never asks for a key roll")
		})

		t.Run("authentication does not store isExtendRequested on the authenticator", func(t *testing.T) {
			ctx.NextTest(t)

			clientClient := ctx.NewEdgeClientApi(nil)
			_, err := clientClient.Authenticate(creds, nil)
			ctx.Req.NoError(err)

			authenticators, err := mgmtClient.GetIdentityAuthenticators(identityLoc.ID)

			ctx.Req.NoError(err)
			ctx.Req.Len(authenticators, 1)
			ctx.Req.False(authenticators[0].IsExtendRequested, "the extend request is computed for each authentication and never stored")
		})
	})

	t.Run("a third party certificate without serverAuth and a SPIFFE ID", func(t *testing.T) {
		ctx.NextTest(t)

		identityLoc, err := mgmtClient.CreateIdentity(uuid.NewString(), false)
		ctx.Req.NoError(err)

		signer := ctx.EdgeController.AppEnv.ApiClientCsrSigner
		clientCert, clientKey, err := generateCaSignedClientCert(signer.Cert(), signer.Signer(), uuid.NewString())
		ctx.Req.NoError(err)
		ctx.Req.NoError(ctx.Managers.CreateCertAuthenticator(identityLoc.ID, clientCert, false))

		certChain := append([]*x509.Certificate{clientCert}, ctx.EdgeController.AppEnv.GetConfig().Edge.Enrollment.SigningCert.GetX509ActiveClientCertChain()...)
		creds := edge_apis.NewCertCredentials(certChain, clientKey)

		t.Run("legacy authentication does not report isCertExtendRequested", func(t *testing.T) {
			ctx.NextTest(t)

			clientClient := ctx.NewEdgeClientApi(nil)
			clientClient.SetUseOidc(false)
			_, err := clientClient.Authenticate(creds, nil)
			ctx.Req.NoError(err)

			currentSession, err := clientClient.GetCurrentApiSessionDetail()

			ctx.Req.NoError(err)
			ctx.Req.False(currentSession.IsCertExtendRequested, "a certificate the network did not issue cannot be extended")
		})

		t.Run("OIDC authentication does not report isCertExtendRequested", func(t *testing.T) {
			ctx.NextTest(t)

			clientClient := ctx.NewEdgeClientApi(nil)
			clientClient.SetUseOidc(true)
			_, err := clientClient.Authenticate(creds, nil)
			ctx.Req.NoError(err)

			currentSession, err := clientClient.GetCurrentApiSessionDetail()

			ctx.Req.NoError(err)
			ctx.Req.False(currentSession.IsCertExtendRequested, "a certificate the network did not issue cannot be extended")
		})
	})

	t.Run("an enrolled identity certificate", func(t *testing.T) {
		ctx.NextTest(t)

		_, creds, err := mgmtClient.CreateAndEnrollOttIdentity(false)
		ctx.Req.NoError(err)

		t.Run("legacy authentication does not report isCertExtendRequested", func(t *testing.T) {
			ctx.NextTest(t)

			clientClient := ctx.NewEdgeClientApi(nil)
			clientClient.SetUseOidc(false)
			_, err := clientClient.Authenticate(creds, nil)
			ctx.Req.NoError(err)

			currentSession, err := clientClient.GetCurrentApiSessionDetail()

			ctx.Req.NoError(err)
			ctx.Req.False(currentSession.IsCertExtendRequested, "an enrolled certificate carries serverAuth and its SPIFFE ID")
		})

		t.Run("OIDC authentication does not report isCertExtendRequested", func(t *testing.T) {
			ctx.NextTest(t)

			clientClient := ctx.NewEdgeClientApi(nil)
			clientClient.SetUseOidc(true)
			_, err := clientClient.Authenticate(creds, nil)
			ctx.Req.NoError(err)

			currentSession, err := clientClient.GetCurrentApiSessionDetail()

			ctx.Req.NoError(err)
			ctx.Req.False(currentSession.IsCertExtendRequested, "an enrolled certificate carries serverAuth and its SPIFFE ID")
		})
	})
}
