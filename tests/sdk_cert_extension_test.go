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
	"fmt"
	"strings"
	"testing"
	"time"

	idlib "github.com/openziti/identity"
	edge_apis "github.com/openziti/sdk-golang/v2/edge-apis"
	"github.com/openziti/sdk-golang/v2/ziti"
)

// Test_Sdk_CertExtension covers the Go SDK extending its identity's client certificate. The SDK extends when
// the controller requests it, uses the new certificate in memory, and emits EventAuthenticatorCertExtended
// with the new certificate and the CA bundle as PEM values. The SDK itself does not persist them. The
// controller stops accepting the previous certificate once the new one is confirmed.
func Test_Sdk_CertExtension(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Teardown()
	ctx.StartServer()

	managementHelper := ctx.NewEdgeManagementApi(nil)
	adminCreds := edge_apis.NewUpdbCredentials(ctx.AdminAuthenticator.Username, ctx.AdminAuthenticator.Password)
	_, err := managementHelper.Authenticate(adminCreds, nil)
	ctx.Req.NoError(err)

	ztApi := "https://" + ctx.ApiHost + EdgeClientApiPath
	caAddr := ctx.ControllerConfig.Id.GetConfig().CA

	t.Run("extends when the controller requests an extension", func(t *testing.T) {
		ctx.NextTest(t)

		identityDetail, certCreds, err := managementHelper.CreateAndEnrollOttIdentity(false)
		ctx.Req.NoError(err)
		authenticators, err := managementHelper.GetIdentityAuthenticators(*identityDetail.ID)
		ctx.Req.NoError(err)
		ctx.Req.Len(authenticators, 1, "an ott enrolled identity must have exactly its cert authenticator")
		ctx.Req.NoError(managementHelper.RequestExtendAuthenticator(*authenticators[0].ID, false))
		idConfig, err := newPemIdentityConfig(certCreds, caAddr)
		ctx.Req.NoError(err)
		sdkContext, err := ziti.NewContext(&ziti.Config{ZtAPI: ztApi, ID: idConfig})
		ctx.Req.NoError(err)
		defer sdkContext.Close()
		certExtensions := make(chan ziti.AuthenticatorCertExtendedEvent, 1)
		sdkContext.Events().AddAuthenticatorCertExtendedListener(func(_ ziti.Context, event ziti.AuthenticatorCertExtendedEvent) {
			certExtensions <- event
		})

		err = sdkContext.Authenticate()

		ctx.Req.NoError(err)
		var extended ziti.AuthenticatorCertExtendedEvent
		select {
		case extended = <-certExtensions:
		case <-time.After(10 * time.Second):
			ctx.Req.Fail("timed out waiting for the cert extended event")
		}
		ctx.Req.True(strings.HasPrefix(extended.ClientCertPem, "-----BEGIN CERTIFICATE-----"), "the event must have the new cert as PEM without a storage prefix")
		ctx.Req.NotEqual(strings.TrimPrefix(idConfig.Cert, "pem:"), extended.ClientCertPem, "the event must have a new cert")
		ctx.Req.False(strings.HasPrefix(extended.CaPem, "pem:"), "the event must have the returned ca bundle without a storage prefix")
		ctx.Req.Contains(extended.CaPem, "-----BEGIN CERTIFICATE-----", "the event must have the returned ca bundle as PEM")

		t.Run("the new cert authenticates with the current key", func(t *testing.T) {
			ctx.NextTest(t)
			clientHelper := ctx.NewEdgeClientApi(nil)
			savedConfig := idlib.Config{
				Key:  idConfig.Key,
				Cert: "pem:" + extended.ClientCertPem,
				CA:   "pem:" + extended.CaPem,
			}

			apiSession, err := clientHelper.Authenticate(edge_apis.NewIdentityCredentialsFromConfig(savedConfig), nil)

			ctx.Req.NoError(err, "the current key with the cert and ca bundle from the event must authenticate")
			ctx.Req.NotNil(apiSession)
		})

		t.Run("the previous cert no longer authenticates", func(t *testing.T) {
			ctx.NextTest(t)
			clientHelper := ctx.NewEdgeClientApi(nil)

			_, err := clientHelper.Authenticate(certCreds, nil)

			ctx.Req.Error(err, "the controller must reject the cert the extension replaced")
		})

		t.Run("the controller no longer requests an extension", func(t *testing.T) {
			ctx.NextTest(t)

			updatedAuthenticators, err := managementHelper.GetIdentityAuthenticators(*identityDetail.ID)

			ctx.Req.NoError(err)
			ctx.Req.Len(updatedAuthenticators, 1)
			ctx.Req.False(updatedAuthenticators[0].IsExtendRequested, "a completed extension must clear the extend request")
		})
	})

	t.Run("extends with the current key when the controller requests a key roll", func(t *testing.T) {
		ctx.NextTest(t)

		identityDetail, certCreds, err := managementHelper.CreateAndEnrollOttIdentity(false)
		ctx.Req.NoError(err)
		authenticators, err := managementHelper.GetIdentityAuthenticators(*identityDetail.ID)
		ctx.Req.NoError(err)
		ctx.Req.Len(authenticators, 1, "an ott enrolled identity must have exactly its cert authenticator")
		ctx.Req.NoError(managementHelper.RequestExtendAuthenticator(*authenticators[0].ID, true))
		idConfig, err := newPemIdentityConfig(certCreds, caAddr)
		ctx.Req.NoError(err)
		sdkContext, err := ziti.NewContext(&ziti.Config{ZtAPI: ztApi, ID: idConfig})
		ctx.Req.NoError(err)
		defer sdkContext.Close()
		certExtensions := make(chan ziti.AuthenticatorCertExtendedEvent, 1)
		sdkContext.Events().AddAuthenticatorCertExtendedListener(func(_ ziti.Context, event ziti.AuthenticatorCertExtendedEvent) {
			certExtensions <- event
		})

		err = sdkContext.Authenticate()

		ctx.Req.NoError(err)
		var extended ziti.AuthenticatorCertExtendedEvent
		select {
		case extended = <-certExtensions:
		case <-time.After(10 * time.Second):
			ctx.Req.Fail("timed out waiting for the cert extended event")
		}
		ctx.Req.NotEqual(strings.TrimPrefix(idConfig.Cert, "pem:"), extended.ClientCertPem, "a key roll request must still extend the cert")
		_, err = idlib.LoadIdentity(idlib.Config{Key: idConfig.Key, Cert: "pem:" + extended.ClientCertPem})
		ctx.Req.NoError(err, "key roll is not supported, the new cert must match the current key")
	})
}

// newPemIdentityConfig returns an identity configuration with the certificates and private key of the given
// credentials as `pem` values and the given CA bundle location.
func newPemIdentityConfig(creds *edge_apis.CertCredentials, caAddr string) (idlib.Config, error) {
	keyDer, err := x509.MarshalPKCS8PrivateKey(creds.Key)
	if err != nil {
		return idlib.Config{}, fmt.Errorf("failed to marshal the private key: %w", err)
	}

	certPem := ""
	for _, cert := range creds.Certs {
		certPem += string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw}))
	}

	return idlib.Config{
		Key:  "pem:" + string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDer})),
		Cert: "pem:" + certPem,
		CA:   caAddr,
	}, nil
}
