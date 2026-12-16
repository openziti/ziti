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
	"strings"
	"testing"
	"time"

	"github.com/go-openapi/strfmt"
	"github.com/openziti/edge-api/rest_model"
	nfpem "github.com/openziti/foundation/v2/pem"
)

// Test_Revocation_Cert_Create tests creating CERTFP revocations through the Management API
// from a PEM and from a fingerprint, and the input rules for both forms.
func Test_Revocation_Cert_Create(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Teardown()
	ctx.StartServer()

	adminClient := ctx.NewEdgeManagementApi(nil)
	_, err := adminClient.Authenticate(ctx.NewAdminCredentials(), nil)
	ctx.Req.NoError(err)

	t.Run("create from a PEM", func(t *testing.T) {
		ctx.testContextChanged(t)

		_, creds, err := adminClient.CreateAndEnrollOttIdentity(false)
		ctx.Req.NoError(err)
		cert, err := x509.ParseCertificate(creds.TlsCerts()[0].Certificate[0])
		ctx.Req.NoError(err)
		certPem := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw}))
		fingerprint := nfpem.FingerprintFromCertificate(cert)

		loc, err := adminClient.CreateRevocationWithCertPem(certPem)

		ctx.Req.NoError(err)
		ctx.Req.NotNil(loc)
		ctx.Req.Equal(fingerprint, loc.ID, "the revocation id must be the certificate's SHA-1 fingerprint")

		t.Run("detail has the CERTFP type and expires at NotAfter", func(t *testing.T) {
			ctx.testContextChanged(t)

			detail, err := adminClient.GetRevocation(fingerprint)

			ctx.Req.NoError(err)
			ctx.Req.NotNil(detail)
			ctx.Req.NotNil(detail.Type)
			ctx.Req.Equal(rest_model.RevocationTypeEnumCERTFP, *detail.Type)
			ctx.Req.NotNil(detail.ExpiresAt)
			ctx.Req.True(cert.NotAfter.Equal(time.Time(*detail.ExpiresAt)), "expiresAt %v must equal the certificate's NotAfter %v", time.Time(*detail.ExpiresAt), cert.NotAfter)
		})
	})

	t.Run("create from a PEM and expiresAt", func(t *testing.T) {
		ctx.testContextChanged(t)

		_, creds, err := adminClient.CreateAndEnrollOttIdentity(false)
		ctx.Req.NoError(err)
		cert, err := x509.ParseCertificate(creds.TlsCerts()[0].Certificate[0])
		ctx.Req.NoError(err)
		certPem := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw}))
		expiresAt := cert.NotAfter.Add(24 * time.Hour).UTC().Truncate(time.Second)
		loc, err := adminClient.CreateRevocationWithRequest(&rest_model.RevocationCreate{
			Type:      ToPtr(rest_model.RevocationTypeEnumCERTFP),
			CertPem:   certPem,
			ExpiresAt: strfmt.DateTime(expiresAt),
		})
		ctx.Req.NoError(err)

		detail, err := adminClient.GetRevocation(loc.ID)

		ctx.Req.NoError(err)
		ctx.Req.NotNil(detail.ExpiresAt)
		ctx.Req.True(expiresAt.Equal(time.Time(*detail.ExpiresAt)), "the detail expiresAt %v must equal the requested expiresAt %v, not the certificate's NotAfter", time.Time(*detail.ExpiresAt), expiresAt)
	})

	t.Run("create from a fingerprint and expiresAt", func(t *testing.T) {
		ctx.testContextChanged(t)

		fingerprint := "0123456789abcdef0123456789abcdef01234567"
		expiresAt := time.Now().Add(24 * time.Hour).UTC().Truncate(time.Second)

		loc, err := adminClient.CreateRevocationWithFingerprint(fingerprint, expiresAt)

		ctx.Req.NoError(err)
		ctx.Req.NotNil(loc)
		ctx.Req.Equal(fingerprint, loc.ID)

		t.Run("detail has the CERTFP type and expires at expiresAt", func(t *testing.T) {
			ctx.testContextChanged(t)

			detail, err := adminClient.GetRevocation(fingerprint)

			ctx.Req.NoError(err)
			ctx.Req.NotNil(detail)
			ctx.Req.NotNil(detail.Type)
			ctx.Req.Equal(rest_model.RevocationTypeEnumCERTFP, *detail.Type)
			ctx.Req.NotNil(detail.ExpiresAt)
			ctx.Req.True(expiresAt.Equal(time.Time(*detail.ExpiresAt)), "the detail expiresAt %v must equal the requested expiresAt %v", time.Time(*detail.ExpiresAt), expiresAt)
		})
	})

	t.Run("an uppercase fingerprint with colons is stored as lowercase hex", func(t *testing.T) {
		ctx.testContextChanged(t)

		normalized := "89abcdef0123456789abcdef0123456789abcdef"
		submitted := "89:AB:CD:EF:01:23:45:67:89:AB:CD:EF:01:23:45:67:89:AB:CD:EF"

		loc, err := adminClient.CreateRevocationWithFingerprint(submitted, time.Now().Add(time.Hour))

		ctx.Req.NoError(err)
		ctx.Req.NotNil(loc)
		ctx.Req.Equal(normalized, loc.ID)
	})

	t.Run("create validation", func(t *testing.T) {
		ctx.testContextChanged(t)

		_, creds, err := adminClient.CreateAndEnrollOttIdentity(false)
		ctx.Req.NoError(err)
		certPem := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: creds.TlsCerts()[0].Certificate[0]}))
		fingerprint := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		expiresAt := strfmt.DateTime(time.Now().Add(time.Hour))

		t.Run("rejects a PEM together with a fingerprint and expiresAt", func(t *testing.T) {
			ctx.testContextChanged(t)

			_, err := adminClient.CreateRevocationWithRequest(&rest_model.RevocationCreate{
				Type:      ToPtr(rest_model.RevocationTypeEnumCERTFP),
				CertPem:   certPem,
				ID:        &fingerprint,
				ExpiresAt: expiresAt,
			})

			ctx.Req.Error(err, "a request with both forms must be rejected")
		})

		t.Run("rejects a request with neither form", func(t *testing.T) {
			ctx.testContextChanged(t)

			_, err := adminClient.CreateRevocationWithRequest(&rest_model.RevocationCreate{
				Type: ToPtr(rest_model.RevocationTypeEnumCERTFP),
			})

			ctx.Req.Error(err, "a request with neither form must be rejected")
		})

		t.Run("rejects a fingerprint without expiresAt", func(t *testing.T) {
			ctx.testContextChanged(t)

			_, err := adminClient.CreateRevocationWithRequest(&rest_model.RevocationCreate{
				Type: ToPtr(rest_model.RevocationTypeEnumCERTFP),
				ID:   &fingerprint,
			})

			ctx.Req.Error(err, "a fingerprint without expiresAt must be rejected")
		})

		t.Run("rejects expiresAt without a fingerprint", func(t *testing.T) {
			ctx.testContextChanged(t)

			_, err := adminClient.CreateRevocationWithRequest(&rest_model.RevocationCreate{
				Type:      ToPtr(rest_model.RevocationTypeEnumCERTFP),
				ExpiresAt: expiresAt,
			})

			ctx.Req.Error(err, "expiresAt without a fingerprint must be rejected")
		})

		t.Run("rejects an expiresAt time in the past", func(t *testing.T) {
			ctx.testContextChanged(t)

			_, err := adminClient.CreateRevocationWithFingerprint(fingerprint, time.Now().Add(-time.Hour))

			ctx.Req.Error(err, "an expiresAt time in the past must be rejected")
		})

		t.Run("rejects a fingerprint that is not 40 hex characters", func(t *testing.T) {
			ctx.testContextChanged(t)

			_, err := adminClient.CreateRevocationWithFingerprint("not-a-fingerprint", time.Now().Add(time.Hour))

			ctx.Req.Error(err, "a malformed fingerprint must be rejected")
		})

		t.Run("rejects a PEM holding more than one certificate", func(t *testing.T) {
			ctx.testContextChanged(t)

			_, err := adminClient.CreateRevocationWithCertPem(certPem + certPem)

			ctx.Req.Error(err, "a PEM with two certificates must be rejected")
		})

		t.Run("rejects a PEM that holds no certificate", func(t *testing.T) {
			ctx.testContextChanged(t)

			_, err := adminClient.CreateRevocationWithCertPem("not a pem")

			ctx.Req.Error(err, "a PEM with no certificate must be rejected")
		})

		t.Run("rejects certPem on a JTI revocation", func(t *testing.T) {
			ctx.testContextChanged(t)

			_, err := adminClient.CreateRevocationWithRequest(&rest_model.RevocationCreate{
				Type:    ToPtr(rest_model.RevocationTypeEnumJTI),
				ID:      ToPtr("7f3c1d1e-2a4b-4c5d-8e6f-9a0b1c2d3e4f"),
				CertPem: certPem,
			})

			ctx.Req.Error(err, "certPem is only valid for the CERTFP type")
		})

		t.Run("rejects a JTI revocation without an id", func(t *testing.T) {
			ctx.testContextChanged(t)

			_, err := adminClient.CreateRevocationWithRequest(&rest_model.RevocationCreate{
				Type: ToPtr(rest_model.RevocationTypeEnumJTI),
			})

			ctx.Req.Error(err, "the JTI type requires an id")
		})
	})

	t.Run("list includes a CERTFP revocation", func(t *testing.T) {
		ctx.testContextChanged(t)

		fingerprint := strings.Repeat("b", 40)
		_, err := adminClient.CreateRevocationWithFingerprint(fingerprint, time.Now().Add(time.Hour))
		ctx.Req.NoError(err)

		revocations, err := adminClient.ListRevocations()

		ctx.Req.NoError(err)
		found := false
		for _, r := range revocations {
			if r.ID != nil && *r.ID == fingerprint {
				found = true
				break
			}
		}
		ctx.Req.True(found, "created CERTFP revocation not found in list response")
	})
}
