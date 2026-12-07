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

	"github.com/openziti/edge-api/rest_management_api_client/external_jwt_signer"
	"github.com/openziti/edge-api/rest_model"
	"github.com/openziti/foundation/v2/errorz"
	nfpem "github.com/openziti/foundation/v2/pem"
	"github.com/openziti/ziti/v2/common/eid"
)

// Test_ExternalJwtSigner_Admin_Only locks in that only an admin can create, change or delete an
// external JWT signer. A signer decides which identity its tokens authenticate as, admins included,
// so a non-admin able to add or change one can sign in as anyone.
//
// Two kinds of non-admin are covered: one holding external-jwt-signer.read, and one holding every
// external-jwt-signer permission, which no longer allows any change.
func Test_ExternalJwtSigner_Admin_Only(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Teardown()
	ctx.StartServer()

	adminHelper := ctx.NewEdgeManagementApi(nil)
	_, err := adminHelper.Authenticate(ctx.NewAdminCredentials(), nil)
	ctx.Req.NoError(err)

	signerCert, _ := newSelfSignedCert("admin-only-test-signer")
	signerCertPem := nfpem.EncodeToString(signerCert)

	signer, err := adminHelper.CreateExtJwtSigner(&rest_model.ExternalJWTSignerCreate{
		Name:        ToPtr(eid.New()),
		CertPem:     &signerCertPem,
		Enabled:     ToPtr(true),
		Kid:         ToPtr(eid.New()),
		Issuer:      ToPtr(eid.New()),
		Audience:    ToPtr(eid.New()),
		TargetToken: ToPtr(rest_model.TargetTokenID),
	})
	ctx.Req.NoError(err)

	// never created: every attempt to create it is expected to be refused
	refusedSigner := &rest_model.ExternalJWTSignerCreate{
		Name:        ToPtr(eid.New()),
		CertPem:     &signerCertPem,
		Enabled:     ToPtr(true),
		Kid:         ToPtr(eid.New()),
		Issuer:      ToPtr(eid.New()),
		Audience:    ToPtr(eid.New()),
		TargetToken: ToPtr(rest_model.TargetTokenID),
	}

	_, readCreds, err := adminHelper.CreateAndEnrollOttIdentityWithPermissions(false, []string{"external-jwt-signer.read"})
	ctx.Req.NoError(err)
	readCreds.CaPool = ctx.ControllerCaPool()

	readHelper := ctx.NewEdgeManagementApi(nil)
	_, err = readHelper.Authenticate(readCreds, nil)
	ctx.Req.NoError(err)

	_, fullCreds, err := adminHelper.CreateAndEnrollOttIdentityWithPermissions(false, []string{
		"external-jwt-signer", "external-jwt-signer.create", "external-jwt-signer.update", "external-jwt-signer.delete",
	})
	ctx.Req.NoError(err)
	fullCreds.CaPool = ctx.ControllerCaPool()

	fullHelper := ctx.NewEdgeManagementApi(nil)
	_, err = fullHelper.Authenticate(fullCreds, nil)
	ctx.Req.NoError(err)

	for _, caller := range []struct {
		name   string
		helper *ManagementHelperClient
	}{
		{"a caller holding external-jwt-signer.read", readHelper},
		{"a caller holding every external-jwt-signer permission", fullHelper},
	} {
		t.Run(caller.name+" can read a signer", func(t *testing.T) {
			ctx.testContextChanged(t)

			detail, err := caller.helper.GetExtJwtSigner(*signer.ID)

			ctx.Req.NoError(err)
			ctx.Req.Equal(*signer.Name, *detail.Name)
		})

		t.Run(caller.name+" is refused creating a signer", func(t *testing.T) {
			ctx.testContextChanged(t)

			_, err := caller.helper.CreateExtJwtSigner(refusedSigner)

			ctx.Req.ApiErrorWithCode(err, errorz.UnauthorizedCode)
		})

		t.Run(caller.name+" is refused updating a signer", func(t *testing.T) {
			ctx.testContextChanged(t)

			_, err := caller.helper.API.ExternalJWTSigner.UpdateExternalJWTSigner(&external_jwt_signer.UpdateExternalJWTSignerParams{
				ID: *signer.ID,
				ExternalJWTSigner: &rest_model.ExternalJWTSignerUpdate{
					Name:     signer.Name,
					CertPem:  &signerCertPem,
					Enabled:  ToPtr(true),
					Issuer:   ToPtr(eid.New()),
					Audience: ToPtr(eid.New()),
				},
			}, nil)

			ctx.Req.ApiErrorWithCode(err, errorz.UnauthorizedCode)
		})

		t.Run(caller.name+" is refused patching a signer", func(t *testing.T) {
			ctx.testContextChanged(t)

			_, err := caller.helper.API.ExternalJWTSigner.PatchExternalJWTSigner(&external_jwt_signer.PatchExternalJWTSignerParams{
				ID:                *signer.ID,
				ExternalJWTSigner: &rest_model.ExternalJWTSignerPatch{Issuer: ToPtr(eid.New())},
			}, nil)

			ctx.Req.ApiErrorWithCode(err, errorz.UnauthorizedCode)
		})

		t.Run(caller.name+" is refused deleting a signer", func(t *testing.T) {
			ctx.testContextChanged(t)

			_, err := caller.helper.API.ExternalJWTSigner.DeleteExternalJWTSigner(&external_jwt_signer.DeleteExternalJWTSignerParams{
				ID: *signer.ID,
			}, nil)

			ctx.Req.ApiErrorWithCode(err, errorz.UnauthorizedCode)
		})
	}

	t.Run("the signer is unchanged after the refused requests", func(t *testing.T) {
		ctx.testContextChanged(t)

		detail, err := adminHelper.GetExtJwtSigner(*signer.ID)

		ctx.Req.NoError(err)
		ctx.Req.Equal(*signer.Issuer, *detail.Issuer)
	})
}
