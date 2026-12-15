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

	"github.com/openziti/edge-api/rest_management_api_client/auth_policy"
	"github.com/openziti/edge-api/rest_model"
	"github.com/openziti/foundation/v2/errorz"
	"github.com/openziti/ziti/v2/common/eid"
	"github.com/openziti/ziti/v2/controller/db"
)

// Test_AuthPolicy_Admin_Only locks in that only an admin can create, change or delete an auth
// policy. An auth policy decides how the identities under it may authenticate: the methods and
// signers accepted, the password and lockout rules, and whether a second factor is required. The
// default policy covers every identity not given another, admins included, so a non-admin able to
// change it can weaken or block how admins sign in.
//
// Two kinds of non-admin are covered: one holding auth-policy.read, the only auth policy
// permission that can be granted, and one whose stored permissions still hold the retired auth
// policy permissions, as a datastore written by an earlier version can.
func Test_AuthPolicy_Admin_Only(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Teardown()
	ctx.StartServer()

	adminHelper := ctx.NewEdgeManagementApi(nil)
	_, err := adminHelper.Authenticate(ctx.NewAdminCredentials(), nil)
	ctx.Req.NoError(err)

	defaultPolicy, err := adminHelper.GetAuthPolicy(db.DefaultAuthPolicyId)
	ctx.Req.NoError(err)

	policy, err := adminHelper.CreateAuthPolicy(&rest_model.AuthPolicyCreate{
		Name: ToPtr(eid.New()),
		Primary: &rest_model.AuthPolicyPrimary{
			Cert:   &rest_model.AuthPolicyPrimaryCert{Allowed: ToPtr(true), AllowExpiredCerts: ToPtr(false)},
			ExtJWT: &rest_model.AuthPolicyPrimaryExtJWT{Allowed: ToPtr(false), AllowedSigners: []string{}},
			Updb: &rest_model.AuthPolicyPrimaryUpdb{
				Allowed:                ToPtr(true),
				LockoutDurationMinutes: ToPtr(int64(30)),
				MaxAttempts:            ToPtr(int64(5)),
				MinPasswordLength:      ToPtr(int64(12)),
				RequireMixedCase:       ToPtr(true),
				RequireNumberChar:      ToPtr(true),
				RequireSpecialChar:     ToPtr(true),
			},
		},
		Secondary: &rest_model.AuthPolicySecondary{RequireTotp: ToPtr(false)},
	})
	ctx.Req.NoError(err)

	// what a refused create or update asks for. it differs from the default policy in its lockout
	// settings, so an update that got through shows
	refusedPolicy := rest_model.AuthPolicyCreate{
		Name: ToPtr(eid.New()),
		Primary: &rest_model.AuthPolicyPrimary{
			Cert:   &rest_model.AuthPolicyPrimaryCert{Allowed: ToPtr(true), AllowExpiredCerts: ToPtr(true)},
			ExtJWT: &rest_model.AuthPolicyPrimaryExtJWT{Allowed: ToPtr(true), AllowedSigners: []string{}},
			Updb: &rest_model.AuthPolicyPrimaryUpdb{
				Allowed:                ToPtr(true),
				LockoutDurationMinutes: ToPtr(int64(7)),
				MaxAttempts:            ToPtr(int64(9)),
				MinPasswordLength:      ToPtr(int64(5)),
				RequireMixedCase:       ToPtr(false),
				RequireNumberChar:      ToPtr(false),
				RequireSpecialChar:     ToPtr(false),
			},
		},
		Secondary: &rest_model.AuthPolicySecondary{RequireTotp: ToPtr(false)},
	}

	_, readCreds, err := adminHelper.CreateAndEnrollOttIdentityWithPermissions(false, []string{"auth-policy.read"})
	ctx.Req.NoError(err)
	readCreds.CaPool = ctx.ControllerCaPool()

	readHelper := ctx.NewEdgeManagementApi(nil)
	_, err = readHelper.Authenticate(readCreds, nil)
	ctx.Req.NoError(err)

	retiredIdentity, retiredCreds, err := adminHelper.CreateAndEnrollOttIdentityWithPermissions(false, nil)
	ctx.Req.NoError(err)
	retiredCreds.CaPool = ctx.ControllerCaPool()

	err = ctx.StoreIdentityPermissions(*retiredIdentity.ID, []string{
		"auth-policy", "auth-policy.create", "auth-policy.update", "auth-policy.delete",
	})
	ctx.Req.NoError(err)

	retiredHelper := ctx.NewEdgeManagementApi(nil)
	_, err = retiredHelper.Authenticate(retiredCreds, nil)
	ctx.Req.NoError(err)

	for _, caller := range []struct {
		name   string
		helper *ManagementHelperClient
	}{
		{"a caller holding auth-policy.read", readHelper},
		{"a caller whose stored permissions hold the retired auth policy permissions", retiredHelper},
	} {
		t.Run(caller.name+" can read an auth policy", func(t *testing.T) {
			ctx.testContextChanged(t)

			detail, err := caller.helper.GetAuthPolicy(*policy.ID)

			ctx.Req.NoError(err)
			ctx.Req.Equal(*policy.Name, *detail.Name)
		})

		t.Run(caller.name+" is refused creating an auth policy", func(t *testing.T) {
			ctx.testContextChanged(t)

			_, err := caller.helper.CreateAuthPolicy(&refusedPolicy)

			ctx.Req.ApiErrorWithCode(err, errorz.UnauthorizedCode)
		})

		t.Run(caller.name+" is refused updating the default auth policy", func(t *testing.T) {
			ctx.testContextChanged(t)

			_, err := caller.helper.API.AuthPolicy.UpdateAuthPolicy(&auth_policy.UpdateAuthPolicyParams{
				ID:         db.DefaultAuthPolicyId,
				AuthPolicy: &rest_model.AuthPolicyUpdate{AuthPolicyCreate: refusedPolicy},
			}, nil)

			ctx.Req.ApiErrorWithCode(err, errorz.UnauthorizedCode)
		})

		t.Run(caller.name+" is refused patching the default auth policy", func(t *testing.T) {
			ctx.testContextChanged(t)

			_, err := caller.helper.API.AuthPolicy.PatchAuthPolicy(&auth_policy.PatchAuthPolicyParams{
				ID: db.DefaultAuthPolicyId,
				AuthPolicy: &rest_model.AuthPolicyPatch{
					Primary: &rest_model.AuthPolicyPrimaryPatch{
						Updb: &rest_model.AuthPolicyPrimaryUpdbPatch{MaxAttempts: ToPtr(int64(9))},
					},
				},
			}, nil)

			ctx.Req.ApiErrorWithCode(err, errorz.UnauthorizedCode)
		})

		t.Run(caller.name+" is refused deleting an auth policy", func(t *testing.T) {
			ctx.testContextChanged(t)

			_, err := caller.helper.API.AuthPolicy.DeleteAuthPolicy(&auth_policy.DeleteAuthPolicyParams{
				ID: *policy.ID,
			}, nil)

			ctx.Req.ApiErrorWithCode(err, errorz.UnauthorizedCode)
		})
	}

	t.Run("the default auth policy is unchanged after the refused requests", func(t *testing.T) {
		ctx.testContextChanged(t)

		detail, err := adminHelper.GetAuthPolicy(db.DefaultAuthPolicyId)

		ctx.Req.NoError(err)
		ctx.Req.Equal(defaultPolicy.Primary, detail.Primary)
		ctx.Req.Equal(defaultPolicy.Secondary, detail.Secondary)
	})

	for _, permission := range []string{"auth-policy", "auth-policy.create", "auth-policy.update", "auth-policy.delete"} {
		t.Run(fmt.Sprintf("the %s permission can't be granted", permission), func(t *testing.T) {
			ctx.testContextChanged(t)

			_, err := adminHelper.CreateIdentityWithPermissions(eid.New(), false, []string{permission})

			ctx.Req.ApiErrorWithCode(err, errorz.CouldNotValidateCode)
		})
	}
}
