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

	"github.com/openziti/edge-api/rest_management_api_client/auth_policy"
	"github.com/openziti/edge-api/rest_model"
	"github.com/openziti/ziti/v2/common/eid"
)

// Test_AuthPolicy_Patch_Updb checks that patching an auth policy's password rules sets each rule
// from its own field in the request, and leaves the rules the request doesn't name as they were.
func Test_AuthPolicy_Patch_Updb(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Teardown()
	ctx.StartServer()

	adminHelper := ctx.NewEdgeManagementApi(nil)
	_, err := adminHelper.Authenticate(ctx.NewAdminCredentials(), nil)
	ctx.Req.NoError(err)

	for _, test := range []struct {
		name               string
		patch              rest_model.AuthPolicyPrimaryUpdbPatch
		minPasswordLength  int64
		requireMixedCase   bool
		requireNumberChar  bool
		requireSpecialChar bool
	}{
		{
			name:              "the minimum password length alone",
			patch:             rest_model.AuthPolicyPrimaryUpdbPatch{MinPasswordLength: ToPtr(int64(12))},
			minPasswordLength: 12,
		},
		{
			name:              "requireNumberChar alone",
			patch:             rest_model.AuthPolicyPrimaryUpdbPatch{RequireNumberChar: ToPtr(true)},
			minPasswordLength: 8,
			requireNumberChar: true,
		},
		{
			// passes without the mapping fix too. it's here so each rule is covered
			name:              "requireMixedCase alone",
			patch:             rest_model.AuthPolicyPrimaryUpdbPatch{RequireMixedCase: ToPtr(true)},
			minPasswordLength: 8,
			requireMixedCase:  true,
		},
		{
			name: "the length and both character rules together",
			patch: rest_model.AuthPolicyPrimaryUpdbPatch{
				MinPasswordLength: ToPtr(int64(12)),
				RequireMixedCase:  ToPtr(true),
				RequireNumberChar: ToPtr(false),
			},
			minPasswordLength: 12,
			requireMixedCase:  true,
		},
	} {
		t.Run("a patch sets "+test.name, func(t *testing.T) {
			ctx.testContextChanged(t)

			policy, err := adminHelper.CreateAuthPolicy(&rest_model.AuthPolicyCreate{
				Name: ToPtr(eid.New()),
				Primary: &rest_model.AuthPolicyPrimary{
					Cert:   &rest_model.AuthPolicyPrimaryCert{Allowed: ToPtr(true), AllowExpiredCerts: ToPtr(false)},
					ExtJWT: &rest_model.AuthPolicyPrimaryExtJWT{Allowed: ToPtr(false), AllowedSigners: []string{}},
					Updb: &rest_model.AuthPolicyPrimaryUpdb{
						Allowed:                ToPtr(true),
						LockoutDurationMinutes: ToPtr(int64(0)),
						MaxAttempts:            ToPtr(int64(0)),
						MinPasswordLength:      ToPtr(int64(8)),
						RequireMixedCase:       ToPtr(false),
						RequireNumberChar:      ToPtr(false),
						RequireSpecialChar:     ToPtr(false),
					},
				},
				Secondary: &rest_model.AuthPolicySecondary{RequireTotp: ToPtr(false)},
			})
			ctx.Req.NoError(err)

			_, err = adminHelper.API.AuthPolicy.PatchAuthPolicy(&auth_policy.PatchAuthPolicyParams{
				ID: *policy.ID,
				AuthPolicy: &rest_model.AuthPolicyPatch{
					Primary: &rest_model.AuthPolicyPrimaryPatch{Updb: &test.patch},
				},
			}, nil)
			ctx.Req.NoError(err)

			detail, err := adminHelper.GetAuthPolicy(*policy.ID)
			ctx.Req.NoError(err)
			ctx.Req.Equal(test.minPasswordLength, *detail.Primary.Updb.MinPasswordLength, "minPasswordLength")
			ctx.Req.Equal(test.requireMixedCase, *detail.Primary.Updb.RequireMixedCase, "requireMixedCase")
			ctx.Req.Equal(test.requireNumberChar, *detail.Primary.Updb.RequireNumberChar, "requireNumberChar")
			ctx.Req.Equal(test.requireSpecialChar, *detail.Primary.Updb.RequireSpecialChar, "requireSpecialChar")
		})
	}
}
