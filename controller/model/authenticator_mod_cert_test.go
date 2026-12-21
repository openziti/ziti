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

package model

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// newTestIdentityCert returns a self-signed certificate with the given extended key usages and URI SANs.
func newTestIdentityCert(extKeyUsages []x509.ExtKeyUsage, uriSans ...string) (*x509.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}

	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "usable certificate test"},
		NotBefore:    time.Now().Add(-time.Minute),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  extKeyUsages,
	}

	for _, uriSan := range uriSans {
		uri, err := url.Parse(uriSan)
		if err != nil {
			return nil, err
		}
		template.URIs = append(template.URIs, uri)
	}

	der, err := x509.CreateCertificate(rand.Reader, template, template, key.Public(), key)
	if err != nil {
		return nil, err
	}

	return x509.ParseCertificate(der)
}

func Test_MissingUsableCertParts(t *testing.T) {
	const identityId = "identity1"

	bothUsages := []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth}
	clientAuthOnly := []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}

	t.Run("a certificate with both usages and the identity's SPIFFE ID lacks nothing", func(t *testing.T) {
		clientCert, err := newTestIdentityCert(bothUsages, "spiffe://trust-domain/identity/identity1")
		require.NoError(t, err)

		missing := missingUsableCertParts(clientCert, identityId)

		require.Empty(t, missing)
	})

	t.Run("a certificate without serverAuth lacks serverAuth", func(t *testing.T) {
		clientCert, err := newTestIdentityCert(clientAuthOnly, "spiffe://trust-domain/identity/identity1")
		require.NoError(t, err)

		missing := missingUsableCertParts(clientCert, identityId)

		require.Equal(t, []string{usableCertPartServerAuth}, missing)
	})

	t.Run("a certificate without a SPIFFE ID lacks the SPIFFE ID", func(t *testing.T) {
		clientCert, err := newTestIdentityCert(bothUsages)
		require.NoError(t, err)

		missing := missingUsableCertParts(clientCert, identityId)

		require.Equal(t, []string{usableCertPartSpiffeId}, missing)
	})

	t.Run("a certificate with neither lacks both", func(t *testing.T) {
		clientCert, err := newTestIdentityCert(clientAuthOnly)
		require.NoError(t, err)

		missing := missingUsableCertParts(clientCert, identityId)

		require.Equal(t, []string{usableCertPartServerAuth, usableCertPartSpiffeId}, missing)
	})

	t.Run("a SPIFFE ID for another identity counts as missing", func(t *testing.T) {
		clientCert, err := newTestIdentityCert(bothUsages, "spiffe://trust-domain/identity/identity2")
		require.NoError(t, err)

		missing := missingUsableCertParts(clientCert, identityId)

		require.Equal(t, []string{usableCertPartSpiffeId}, missing)
	})

	t.Run("an identity id that is only a prefix of the SPIFFE ID segment counts as missing", func(t *testing.T) {
		clientCert, err := newTestIdentityCert(bothUsages, "spiffe://trust-domain/identity/identity10")
		require.NoError(t, err)

		missing := missingUsableCertParts(clientCert, identityId)

		require.Equal(t, []string{usableCertPartSpiffeId}, missing)
	})

	t.Run("a Router SPIFFE ID counts as missing", func(t *testing.T) {
		clientCert, err := newTestIdentityCert(bothUsages, "spiffe://trust-domain/router/identity1")
		require.NoError(t, err)

		missing := missingUsableCertParts(clientCert, identityId)

		require.Equal(t, []string{usableCertPartSpiffeId}, missing)
	})

	t.Run("two SPIFFE IDs count as missing", func(t *testing.T) {
		clientCert, err := newTestIdentityCert(bothUsages, "spiffe://trust-domain/identity/identity1", "spiffe://trust-domain/identity/identity2")
		require.NoError(t, err)

		missing := missingUsableCertParts(clientCert, identityId)

		require.Equal(t, []string{usableCertPartSpiffeId}, missing)
	})

	t.Run("a non SPIFFE URI SAN does not count as a SPIFFE ID", func(t *testing.T) {
		clientCert, err := newTestIdentityCert(bothUsages, "https://trust-domain/identity/identity1")
		require.NoError(t, err)

		missing := missingUsableCertParts(clientCert, identityId)

		require.Equal(t, []string{usableCertPartSpiffeId}, missing)
	})
}
