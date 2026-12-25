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
	"testing"
)

// Test_Revocation_Cert_Authentication tests that a certificate with a CERTFP revocation
// cannot authenticate.
func Test_Revocation_Cert_Authentication(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Teardown()
	ctx.StartServer()

	adminClient := ctx.NewEdgeManagementApi(nil)
	_, err := adminClient.Authenticate(ctx.NewAdminCredentials(), nil)
	ctx.Req.NoError(err)

	t.Run("legacy cert authentication fails after the certificate is revoked", func(t *testing.T) {
		ctx.testContextChanged(t)

		_, creds, err := adminClient.CreateAndEnrollOttIdentity(false)
		ctx.Req.NoError(err)
		creds.CaPool = ctx.ControllerCaPool()

		beforeClient := ctx.NewEdgeClientApi(nil)
		beforeClient.SetUseOidc(false)
		_, err = beforeClient.Authenticate(creds, nil)
		ctx.Req.NoError(err, "authentication must succeed before the revocation")

		_, err = adminClient.CreateRevocationWithCredentials(creds)
		ctx.Req.NoError(err)

		afterClient := ctx.NewEdgeClientApi(nil)
		afterClient.SetUseOidc(false)
		_, err = afterClient.Authenticate(creds, nil)

		ctx.Req.Error(err, "authentication must fail after the certificate is revoked")
	})

	t.Run("OIDC cert authentication fails after the certificate is revoked", func(t *testing.T) {
		ctx.testContextChanged(t)

		_, creds, err := adminClient.CreateAndEnrollOttIdentity(false)
		ctx.Req.NoError(err)
		creds.CaPool = ctx.ControllerCaPool()

		beforeClient := ctx.NewEdgeClientApi(nil)
		beforeClient.SetUseOidc(true)
		_, err = beforeClient.Authenticate(creds, nil)
		ctx.Req.NoError(err, "authentication must succeed before the revocation")

		_, err = adminClient.CreateRevocationWithCredentials(creds)
		ctx.Req.NoError(err)

		afterClient := ctx.NewEdgeClientApi(nil)
		afterClient.SetUseOidc(true)
		_, err = afterClient.Authenticate(creds, nil)

		ctx.Req.Error(err, "authentication must fail after the certificate is revoked")
	})
}
