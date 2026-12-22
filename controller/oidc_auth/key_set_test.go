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
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha1"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"math/big"
	"testing"
	"time"

	nfPem "github.com/openziti/foundation/v2/pem"
	"github.com/openziti/ziti/v2/controller/model"
	"github.com/stretchr/testify/require"
)

// newSelfSignedCert returns a self-signed certificate named name for signer's public key.
func newSelfSignedCert(name string, public any, signer any) (*x509.Certificate, error) {
	template := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: name},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}

	der, err := x509.CreateCertificate(rand.Reader, template, template, public, signer)
	if err != nil {
		return nil, err
	}

	return x509.ParseCertificate(der)
}

// newEcdsaCert returns a self-signed certificate named name with a new P-256 key.
func newEcdsaCert(name string) (*x509.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}

	return newSelfSignedCert(name, &key.PublicKey, key)
}

func Test_controllerPubKeys(t *testing.T) {
	t.Run("returns one key per controller, with the SHA-1 of its first certificate as the key id", func(t *testing.T) {
		cert1, err := newEcdsaCert("ctrl1")
		require.NoError(t, err)
		cert2, err := newEcdsaCert("ctrl2")
		require.NoError(t, err)
		chainCert, err := newEcdsaCert("ctrl2 intermediate")
		require.NoError(t, err)
		controllers := []*model.Controller{
			{CertPem: nfPem.EncodeToString(cert1)},
			{CertPem: nfPem.EncodeToString(cert2) + nfPem.EncodeToString(chainCert)},
		}

		keys := controllerPubKeys(controllers, "")

		require.Len(t, keys, 2, "a certificate after the first in a chain is not a key")
		require.Equal(t, fmt.Sprintf("%x", sha1.Sum(cert1.Raw)), keys[0].ID())
		require.Equal(t, cert1.PublicKey, keys[0].Key())
		require.Equal(t, fmt.Sprintf("%x", sha1.Sum(cert2.Raw)), keys[1].ID())
		require.Equal(t, cert2.PublicKey, keys[1].Key())
	})

	t.Run("leaves out the controller with the skipped key id", func(t *testing.T) {
		own, err := newEcdsaCert("own")
		require.NoError(t, err)
		peer, err := newEcdsaCert("peer")
		require.NoError(t, err)
		controllers := []*model.Controller{
			{CertPem: nfPem.EncodeToString(own)},
			{CertPem: nfPem.EncodeToString(peer)},
		}

		keys := controllerPubKeys(controllers, fmt.Sprintf("%x", sha1.Sum(own.Raw)))

		require.Len(t, keys, 1)
		require.Equal(t, fmt.Sprintf("%x", sha1.Sum(peer.Raw)), keys[0].ID())
	})

	t.Run("returns a certificate two controllers share once", func(t *testing.T) {
		cert, err := newEcdsaCert("shared")
		require.NoError(t, err)
		controllers := []*model.Controller{
			{CertPem: nfPem.EncodeToString(cert)},
			{CertPem: nfPem.EncodeToString(cert)},
		}

		keys := controllerPubKeys(controllers, "")

		require.Len(t, keys, 1)
	})

	t.Run("leaves out a controller with no certificate", func(t *testing.T) {
		cert, err := newEcdsaCert("ctrl1")
		require.NoError(t, err)
		controllers := []*model.Controller{
			{CertPem: ""},
			{CertPem: "not a certificate"},
			{CertPem: nfPem.EncodeToString(cert)},
		}

		keys := controllerPubKeys(controllers, "")

		require.Len(t, keys, 1)
	})

	t.Run("leaves out a controller whose key type has no signing method", func(t *testing.T) {
		public, private, err := ed25519.GenerateKey(rand.Reader)
		require.NoError(t, err)
		cert, err := newSelfSignedCert("ed25519", public, private)
		require.NoError(t, err)
		controllers := []*model.Controller{{CertPem: nfPem.EncodeToString(cert)}}

		keys := controllerPubKeys(controllers, "")

		require.Empty(t, keys)
	})
}
