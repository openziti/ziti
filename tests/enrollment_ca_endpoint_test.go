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
)

// Test_Enrollment_Ca_Endpoint tests auto CA enrollment through POST /enroll/ca, which sends no
// request body.
func Test_Enrollment_Ca_Endpoint(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Teardown()
	ctx.StartServer()

	adminClient := ctx.NewEdgeManagementApi(nil)
	_, err := adminClient.Authenticate(ctx.NewAdminCredentials(), nil)
	ctx.Req.NoError(err)

	caCert, caKey, err := newCaKeyPair()
	ctx.Req.NoError(err)
	_, err = adminClient.CreateVerifiedCa(caCert, caKey)
	ctx.Req.NoError(err)

	t.Run("a certificate signed by a verified CA enrolls", func(t *testing.T) {
		ctx.testContextChanged(t)

		clientCert, clientKey, err := generateCaSignedClientCert(caCert, caKey, uuid.NewString())
		ctx.Req.NoError(err)

		creds, err := ctx.NewEdgeClientApi(nil).CompleteCaEnrollment([]*x509.Certificate{clientCert}, clientKey)

		ctx.Req.NoError(err, "POST /enroll/ca should enroll without a request body")

		t.Run("the enrolled certificate can authenticate", func(t *testing.T) {
			ctx.testContextChanged(t)

			creds.CaPool = ctx.ControllerCaPool()

			apiSession, err := ctx.NewEdgeClientApi(nil).Authenticate(creds, nil)

			ctx.Req.NoError(err)
			ctx.Req.NotNil(apiSession)
		})
	})
}
