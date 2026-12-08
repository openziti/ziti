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

package routes

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"strings"
	"testing"
	"time"

	"github.com/go-openapi/strfmt"
	"github.com/openziti/edge-api/rest_model"
	nfpem "github.com/openziti/foundation/v2/pem"
	"github.com/stretchr/testify/require"
)

// newSelfSignedTestCert returns a self-signed certificate and its PEM encoding.
func newSelfSignedTestCert(notAfter time.Time) (*x509.Certificate, string, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, "", err
	}

	template := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: "revocation test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     notAfter,
	}

	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return nil, "", err
	}

	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, "", err
	}

	return cert, string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})), nil
}

func Test_mapCreateCertRevocationToModel(t *testing.T) {
	const fingerprint = "0123456789abcdef0123456789abcdef01234567"
	certFpType := rest_model.RevocationTypeEnumCERTFP

	t.Run("a pem yields the certificate's fingerprint and NotAfter", func(t *testing.T) {
		cert, certPem, err := newSelfSignedTestCert(time.Now().Add(24 * time.Hour))
		require.NoError(t, err)

		entity, err := mapCreateCertRevocationToModel(&rest_model.RevocationCreate{Type: &certFpType, CertPem: certPem})

		require.NoError(t, err)
		require.Equal(t, nfpem.FingerprintFromCertificate(cert), entity.Id)
		require.True(t, cert.NotAfter.Equal(entity.ExpiresAt))
		require.Equal(t, string(rest_model.RevocationTypeEnumCERTFP), entity.Type)
	})

	t.Run("a fingerprint and expiresAt yield the fingerprint and expiresAt", func(t *testing.T) {
		expiresAt := time.Now().Add(time.Hour)
		id := fingerprint

		entity, err := mapCreateCertRevocationToModel(&rest_model.RevocationCreate{Type: &certFpType, ID: &id, ExpiresAt: strfmt.DateTime(expiresAt)})

		require.NoError(t, err)
		require.Equal(t, fingerprint, entity.Id)
		require.True(t, expiresAt.Equal(entity.ExpiresAt))
	})

	t.Run("an upper case fingerprint with colons is stored lower case without colons", func(t *testing.T) {
		id := "01:23:45:67:89:AB:CD:EF:01:23:45:67:89:AB:CD:EF:01:23:45:67"

		entity, err := mapCreateCertRevocationToModel(&rest_model.RevocationCreate{Type: &certFpType, ID: &id, ExpiresAt: strfmt.DateTime(time.Now().Add(time.Hour))})

		require.NoError(t, err)
		require.Equal(t, fingerprint, entity.Id)
	})

	t.Run("a pem with an id is rejected", func(t *testing.T) {
		_, certPem, err := newSelfSignedTestCert(time.Now().Add(24 * time.Hour))
		require.NoError(t, err)
		id := fingerprint

		_, err = mapCreateCertRevocationToModel(&rest_model.RevocationCreate{Type: &certFpType, CertPem: certPem, ID: &id})

		require.Error(t, err)
	})

	t.Run("a pem with expiresAt yields the certificate's fingerprint and expiresAt", func(t *testing.T) {
		cert, certPem, err := newSelfSignedTestCert(time.Now().Add(24 * time.Hour))
		require.NoError(t, err)
		expiresAt := time.Now().Add(48 * time.Hour)

		entity, err := mapCreateCertRevocationToModel(&rest_model.RevocationCreate{Type: &certFpType, CertPem: certPem, ExpiresAt: strfmt.DateTime(expiresAt)})

		require.NoError(t, err)
		require.Equal(t, nfpem.FingerprintFromCertificate(cert), entity.Id)
		require.True(t, expiresAt.Equal(entity.ExpiresAt), "expiresAt must replace the certificate's NotAfter")
	})

	t.Run("a pem with expiresAt in the past is rejected", func(t *testing.T) {
		_, certPem, err := newSelfSignedTestCert(time.Now().Add(24 * time.Hour))
		require.NoError(t, err)

		_, err = mapCreateCertRevocationToModel(&rest_model.RevocationCreate{Type: &certFpType, CertPem: certPem, ExpiresAt: strfmt.DateTime(time.Now().Add(-time.Hour))})

		require.Error(t, err)
	})

	t.Run("neither form is rejected", func(t *testing.T) {
		_, err := mapCreateCertRevocationToModel(&rest_model.RevocationCreate{Type: &certFpType})

		require.Error(t, err)
	})

	t.Run("a fingerprint without expiresAt is rejected", func(t *testing.T) {
		id := fingerprint

		_, err := mapCreateCertRevocationToModel(&rest_model.RevocationCreate{Type: &certFpType, ID: &id})

		require.Error(t, err)
	})

	t.Run("expiresAt without a fingerprint is rejected", func(t *testing.T) {
		_, err := mapCreateCertRevocationToModel(&rest_model.RevocationCreate{Type: &certFpType, ExpiresAt: strfmt.DateTime(time.Now().Add(time.Hour))})

		require.Error(t, err)
	})

	t.Run("expiresAt in the past is rejected", func(t *testing.T) {
		id := fingerprint

		_, err := mapCreateCertRevocationToModel(&rest_model.RevocationCreate{Type: &certFpType, ID: &id, ExpiresAt: strfmt.DateTime(time.Now().Add(-time.Hour))})

		require.Error(t, err)
	})

	t.Run("a fingerprint that is not 40 hex characters is rejected", func(t *testing.T) {
		id := "0123456789abcdef"

		_, err := mapCreateCertRevocationToModel(&rest_model.RevocationCreate{Type: &certFpType, ID: &id, ExpiresAt: strfmt.DateTime(time.Now().Add(time.Hour))})

		require.Error(t, err)
	})

	t.Run("a pem holding two certificates is rejected", func(t *testing.T) {
		_, firstPem, err := newSelfSignedTestCert(time.Now().Add(24 * time.Hour))
		require.NoError(t, err)
		_, secondPem, err := newSelfSignedTestCert(time.Now().Add(24 * time.Hour))
		require.NoError(t, err)

		_, err = mapCreateCertRevocationToModel(&rest_model.RevocationCreate{Type: &certFpType, CertPem: firstPem + secondPem})

		require.Error(t, err)
	})

	t.Run("a pem holding no certificate is rejected", func(t *testing.T) {
		_, err := mapCreateCertRevocationToModel(&rest_model.RevocationCreate{Type: &certFpType, CertPem: strings.Repeat("not a pem ", 3)})

		require.Error(t, err)
	})
}
