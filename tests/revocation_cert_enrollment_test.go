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

	"github.com/google/uuid"
	"github.com/openziti/ziti/v2/controller/apierror"
)

// Test_Revocation_Cert_Enrollment tests that a certificate from a third-party CA with a CERTFP
// revocation cannot enroll, authenticate, or be extended.
func Test_Revocation_Cert_Enrollment(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Teardown()
	ctx.StartServer()

	adminClient := ctx.NewEdgeManagementApi(nil)
	_, err := adminClient.Authenticate(ctx.NewAdminCredentials(), nil)
	ctx.Req.NoError(err)

	caCert, caKey, err := newCaKeyPair()
	ctx.Req.NoError(err)
	caDetail, err := adminClient.CreateVerifiedCa(caCert, caKey)
	ctx.Req.NoError(err)

	t.Run("OTTCA enrollment fails with a revoked certificate", func(t *testing.T) {
		ctx.testContextChanged(t)

		identityLoc, err := adminClient.CreateIdentity(uuid.NewString(), false)
		ctx.Req.NoError(err)
		expiresAt := time.Now().Add(10 * time.Minute).UTC()
		enrollmentLoc, err := adminClient.CreateEnrollmentOttCa(&identityLoc.ID, caDetail.ID, &expiresAt)
		ctx.Req.NoError(err)
		enrollment, err := adminClient.GetEnrollment(enrollmentLoc.ID)
		ctx.Req.NoError(err)
		clientCert, clientKey, err := generateCaSignedClientCert(caCert, caKey, uuid.NewString())
		ctx.Req.NoError(err)
		clientCertPem := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: clientCert.Raw}))
		_, err = adminClient.CreateRevocationWithCertPem(clientCertPem)
		ctx.Req.NoError(err)

		_, err = ctx.NewEdgeClientApi(nil).CompleteOttCaEnrollment(*enrollment.Token, []*x509.Certificate{clientCert}, clientKey)

		ctx.Req.ErrorContains(err, apierror.CertRevokedCode)

		t.Run("the same enrollment succeeds with a certificate that is not revoked", func(t *testing.T) {
			ctx.testContextChanged(t)

			otherCert, otherKey, err := generateCaSignedClientCert(caCert, caKey, uuid.NewString())
			ctx.Req.NoError(err)

			_, err = ctx.NewEdgeClientApi(nil).CompleteOttCaEnrollment(*enrollment.Token, []*x509.Certificate{otherCert}, otherKey)

			ctx.Req.NoError(err)
		})
	})

	t.Run("auto CA enrollment fails with a revoked certificate", func(t *testing.T) {
		ctx.testContextChanged(t)

		clientCert, clientKey, err := generateCaSignedClientCert(caCert, caKey, uuid.NewString())
		ctx.Req.NoError(err)
		clientCertPem := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: clientCert.Raw}))
		_, err = adminClient.CreateRevocationWithCertPem(clientCertPem)
		ctx.Req.NoError(err)

		_, err = ctx.NewEdgeClientApi(nil).CompleteCaGenericEnrollment([]*x509.Certificate{clientCert}, clientKey)

		ctx.Req.ErrorContains(err, apierror.CertRevokedCode)

		t.Run("auto CA enrollment succeeds with a certificate that is not revoked", func(t *testing.T) {
			ctx.testContextChanged(t)

			otherCert, otherKey, err := generateCaSignedClientCert(caCert, caKey, uuid.NewString())
			ctx.Req.NoError(err)

			_, err = ctx.NewEdgeClientApi(nil).CompleteCaGenericEnrollment([]*x509.Certificate{otherCert}, otherKey)

			ctx.Req.NoError(err)
		})
	})

	t.Run("authentication with a third-party CA certificate fails after it is revoked", func(t *testing.T) {
		ctx.testContextChanged(t)

		clientCert, clientKey, err := generateCaSignedClientCert(caCert, caKey, uuid.NewString())
		ctx.Req.NoError(err)
		creds, err := ctx.NewEdgeClientApi(nil).CompleteCaGenericEnrollment([]*x509.Certificate{clientCert}, clientKey)
		ctx.Req.NoError(err)
		creds.CaPool = ctx.ControllerCaPool()
		beforeClient := ctx.NewEdgeClientApi(nil)
		_, err = beforeClient.Authenticate(creds, nil)
		ctx.Req.NoError(err, "authentication must succeed before the revocation")
		_, err = adminClient.CreateRevocationWithCredentials(creds)
		ctx.Req.NoError(err)

		_, err = ctx.NewEdgeClientApi(nil).Authenticate(creds, nil)

		ctx.Req.Error(err, "authentication must fail after the third-party CA certificate is revoked")
	})

	t.Run("authenticator certificate extension fails after the certificate is revoked", func(t *testing.T) {
		ctx.testContextChanged(t)

		identity, creds, err := adminClient.CreateAndEnrollOttIdentity(false)
		ctx.Req.NoError(err)
		creds.CaPool = ctx.ControllerCaPool()
		authenticators, err := adminClient.GetIdentityAuthenticators(*identity.ID)
		ctx.Req.NoError(err)
		ctx.Req.Len(authenticators, 1)
		client := ctx.NewEdgeClientApi(nil)
		_, err = client.Authenticate(creds, nil)
		ctx.Req.NoError(err)
		_, err = adminClient.CreateRevocationWithCredentials(creds)
		ctx.Req.NoError(err)

		_, err = client.ExtendCertsWithAuthenticatorId(*authenticators[0].ID)

		ctx.Req.Error(err, "a revoked certificate must not be extended")
	})
}
