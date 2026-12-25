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

package edge

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/openziti/edge-api/rest_model"
	"github.com/stretchr/testify/require"
)

func Test_newCertRevocationCreate(t *testing.T) {
	const fingerprint = "0123456789abcdef0123456789abcdef01234567"
	const certPem = "-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----\n"

	t.Run("a pem file becomes the certPem of a CERTFP revocation", func(t *testing.T) {
		pemFile := filepath.Join(t.TempDir(), "cert.pem")
		require.NoError(t, os.WriteFile(pemFile, []byte(certPem), 0600))

		create, err := newCertRevocationCreate(pemFile, "", "")

		require.NoError(t, err)
		require.Equal(t, rest_model.RevocationTypeEnumCERTFP, *create.Type)
		require.Equal(t, certPem, create.CertPem)
		require.Nil(t, create.ID)
		require.True(t, time.Time(create.ExpiresAt).IsZero())
	})

	t.Run("a fingerprint and an expiresAt time become the id and expiresAt of a CERTFP revocation", func(t *testing.T) {
		expiresAt := time.Now().Add(time.Hour).UTC().Truncate(time.Second)

		create, err := newCertRevocationCreate("", fingerprint, expiresAt.Format(time.RFC3339))

		require.NoError(t, err)
		require.Equal(t, rest_model.RevocationTypeEnumCERTFP, *create.Type)
		require.Equal(t, fingerprint, *create.ID)
		require.True(t, expiresAt.Equal(time.Time(create.ExpiresAt)))
		require.Empty(t, create.CertPem)
	})

	t.Run("a pem value that is not a readable file is rejected", func(t *testing.T) {
		_, err := newCertRevocationCreate(certPem, "", "")

		require.ErrorContains(t, err, "--pem")
	})

	t.Run("a directory as the pem value is rejected", func(t *testing.T) {
		_, err := newCertRevocationCreate(t.TempDir(), "", "")

		require.ErrorContains(t, err, "--pem")
	})

	t.Run("neither a pem file nor a fingerprint is rejected", func(t *testing.T) {
		_, err := newCertRevocationCreate("", "", "")

		require.Error(t, err)
	})

	t.Run("both a pem file and a fingerprint are rejected", func(t *testing.T) {
		pemFile := filepath.Join(t.TempDir(), "cert.pem")
		require.NoError(t, os.WriteFile(pemFile, []byte(certPem), 0600))

		_, err := newCertRevocationCreate(pemFile, fingerprint, time.Now().Add(time.Hour).Format(time.RFC3339))

		require.Error(t, err)
	})

	t.Run("a pem file with an expiresAt time becomes the certPem and expiresAt of a CERTFP revocation", func(t *testing.T) {
		pemFile := filepath.Join(t.TempDir(), "cert.pem")
		require.NoError(t, os.WriteFile(pemFile, []byte(certPem), 0600))
		expiresAt := time.Now().Add(time.Hour).UTC().Truncate(time.Second)

		create, err := newCertRevocationCreate(pemFile, "", expiresAt.Format(time.RFC3339))

		require.NoError(t, err)
		require.Equal(t, certPem, create.CertPem)
		require.Nil(t, create.ID)
		require.True(t, expiresAt.Equal(time.Time(create.ExpiresAt)))
	})

	t.Run("a pem file with an expiresAt time that is not RFC 3339 is rejected", func(t *testing.T) {
		pemFile := filepath.Join(t.TempDir(), "cert.pem")
		require.NoError(t, os.WriteFile(pemFile, []byte(certPem), 0600))

		_, err := newCertRevocationCreate(pemFile, "", "tomorrow")

		require.ErrorContains(t, err, "--expires-at")
	})

	t.Run("a fingerprint without an expiresAt time is rejected", func(t *testing.T) {
		_, err := newCertRevocationCreate("", fingerprint, "")

		require.ErrorContains(t, err, "--expires-at")
	})

	t.Run("an expiresAt time that is not RFC 3339 is rejected", func(t *testing.T) {
		_, err := newCertRevocationCreate("", fingerprint, "tomorrow")

		require.ErrorContains(t, err, "--expires-at")
	})
}
