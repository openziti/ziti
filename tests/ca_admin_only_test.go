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
	"fmt"
	"testing"

	"github.com/openziti/edge-api/rest_management_api_client/certificate_authority"
	"github.com/openziti/edge-api/rest_model"
	"github.com/openziti/foundation/v2/errorz"
	nfpem "github.com/openziti/foundation/v2/pem"
	"github.com/openziti/ziti/v2/common/eid"
)

// Test_Ca_Admin_Only locks in that only an admin can create, change, verify or delete a CA. A CA
// with auth enabled decides which identity its certificates authenticate as, admins included, and
// its roles are given to the identities it enrolls, so a non-admin able to add or change one can
// sign in as anyone.
//
// Two kinds of non-admin are covered: one holding ca.read, the only CA permission that can be
// granted, and one whose stored permissions still hold the retired CA permissions, as a datastore
// written by an earlier version can.
func Test_Ca_Admin_Only(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Teardown()
	ctx.StartServer()

	adminHelper := ctx.NewEdgeManagementApi(nil)
	_, err := adminHelper.Authenticate(ctx.NewAdminCredentials(), nil)
	ctx.Req.NoError(err)

	caLoc, err := adminHelper.CreateOttCaEnabledCa(eid.New())
	ctx.Req.NoError(err)

	ca, err := adminHelper.GetCa(caLoc.ID)
	ctx.Req.NoError(err)

	// any certificate will do: a verification request is expected to be refused before it's read
	verifyCert, _ := newSelfSignedCert("admin-only-test-verify")
	verifyCertPem := nfpem.EncodeToString(verifyCert)

	_, readCreds, err := adminHelper.CreateAndEnrollOttIdentityWithPermissions(false, []string{"ca.read"})
	ctx.Req.NoError(err)
	readCreds.CaPool = ctx.ControllerCaPool()

	readHelper := ctx.NewEdgeManagementApi(nil)
	_, err = readHelper.Authenticate(readCreds, nil)
	ctx.Req.NoError(err)

	retiredIdentity, retiredCreds, err := adminHelper.CreateAndEnrollOttIdentityWithPermissions(false, nil)
	ctx.Req.NoError(err)
	retiredCreds.CaPool = ctx.ControllerCaPool()

	err = ctx.StoreIdentityPermissions(*retiredIdentity.ID, []string{"ca", "ca.create", "ca.update", "ca.delete"})
	ctx.Req.NoError(err)

	retiredHelper := ctx.NewEdgeManagementApi(nil)
	_, err = retiredHelper.Authenticate(retiredCreds, nil)
	ctx.Req.NoError(err)

	for _, caller := range []struct {
		name   string
		helper *ManagementHelperClient
	}{
		{"a caller holding ca.read", readHelper},
		{"a caller whose stored permissions hold the retired ca permissions", retiredHelper},
	} {
		t.Run(caller.name+" can read a ca", func(t *testing.T) {
			ctx.testContextChanged(t)

			detail, err := caller.helper.GetCa(caLoc.ID)

			ctx.Req.NoError(err)
			ctx.Req.Equal(*ca.Name, *detail.Name)
		})

		t.Run(caller.name+" is refused creating a ca", func(t *testing.T) {
			ctx.testContextChanged(t)

			_, err := caller.helper.CreateOttCaEnabledCa(eid.New())

			ctx.Req.ApiErrorWithCode(err, errorz.UnauthorizedCode)
		})

		t.Run(caller.name+" is refused updating a ca", func(t *testing.T) {
			ctx.testContextChanged(t)

			_, err := caller.helper.API.CertificateAuthority.UpdateCa(&certificate_authority.UpdateCaParams{
				ID: caLoc.ID,
				Ca: &rest_model.CaUpdate{
					Name:                      ca.Name,
					IdentityNameFormat:        ToPtr("[caName]-[commonName]"),
					IdentityRoles:             rest_model.Roles{"refused-update"},
					IsAuthEnabled:             ToPtr(true),
					IsAutoCaEnrollmentEnabled: ToPtr(true),
					IsOttCaEnrollmentEnabled:  ToPtr(true),
				},
			}, nil)

			ctx.Req.ApiErrorWithCode(err, errorz.UnauthorizedCode)
		})

		t.Run(caller.name+" is refused patching a ca", func(t *testing.T) {
			ctx.testContextChanged(t)

			_, err := caller.helper.API.CertificateAuthority.PatchCa(&certificate_authority.PatchCaParams{
				ID: caLoc.ID,
				Ca: &rest_model.CaPatch{IdentityRoles: rest_model.Roles{"refused-patch"}},
			}, nil)

			ctx.Req.ApiErrorWithCode(err, errorz.UnauthorizedCode)
		})

		t.Run(caller.name+" is refused verifying a ca", func(t *testing.T) {
			ctx.testContextChanged(t)

			_, err := caller.helper.API.CertificateAuthority.VerifyCa(&certificate_authority.VerifyCaParams{
				ID:          caLoc.ID,
				Certificate: verifyCertPem,
			}, nil)

			ctx.Req.ApiErrorWithCode(err, errorz.UnauthorizedCode)
		})

		t.Run(caller.name+" is refused deleting a ca", func(t *testing.T) {
			ctx.testContextChanged(t)

			_, err := caller.helper.API.CertificateAuthority.DeleteCa(&certificate_authority.DeleteCaParams{
				ID: caLoc.ID,
			}, nil)

			ctx.Req.ApiErrorWithCode(err, errorz.UnauthorizedCode)
		})
	}

	t.Run("the ca is unchanged after the refused requests", func(t *testing.T) {
		ctx.testContextChanged(t)

		detail, err := adminHelper.GetCa(caLoc.ID)

		ctx.Req.NoError(err)
		ctx.Req.Equal(ca.IdentityRoles, detail.IdentityRoles)
		ctx.Req.False(*detail.IsVerified)
	})

	for _, permission := range []string{"ca", "ca.create", "ca.update", "ca.delete"} {
		t.Run(fmt.Sprintf("the %s permission can't be granted", permission), func(t *testing.T) {
			ctx.testContextChanged(t)

			_, err := adminHelper.CreateIdentityWithPermissions(eid.New(), false, []string{permission})

			ctx.Req.ApiErrorWithCode(err, errorz.CouldNotValidateCode)
		})
	}
}
