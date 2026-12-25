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

package routes

import (
	"testing"

	"github.com/openziti/edge-api/rest_model"
	"github.com/stretchr/testify/require"
)

func TestMapPatchAuthPolicyToModel_UpdbFields(t *testing.T) {
	boolPtr := func(v bool) *bool { return &v }
	int64Ptr := func(v int64) *int64 { return &v }
	strPtr := func(v string) *string { return &v }

	t.Run("maps minPasswordLength and requireNumberChar independently from requireMixedCase", func(t *testing.T) {
		patch := &rest_model.AuthPolicyPatch{
			Name: strPtr("patched-policy"),
			Primary: &rest_model.AuthPolicyPrimaryPatch{
				Updb: &rest_model.AuthPolicyPrimaryUpdbPatch{
					Allowed:                boolPtr(true),
					MinPasswordLength:      int64Ptr(12),
					RequireMixedCase:       boolPtr(true),
					RequireNumberChar:      boolPtr(false),
					RequireSpecialChar:     boolPtr(true),
					MaxAttempts:            int64Ptr(7),
					LockoutDurationMinutes: int64Ptr(15),
				},
			},
		}

		got := MapPatchAuthPolicyToModel("policy-1", patch)
		require.Equal(t, "policy-1", got.Id)
		require.Equal(t, "patched-policy", got.Name)
		require.True(t, got.Primary.Updb.Allowed)
		require.Equal(t, int64(12), got.Primary.Updb.MinPasswordLength)
		require.True(t, got.Primary.Updb.RequireMixedCase)
		require.False(t, got.Primary.Updb.RequireNumberChar)
		require.True(t, got.Primary.Updb.RequireSpecialChar)
		require.Equal(t, int64(7), got.Primary.Updb.MaxAttempts)
		require.Equal(t, int64(15), got.Primary.Updb.LockoutDurationMinutes)
	})

	t.Run("maps requireNumberChar true when requireMixedCase is false", func(t *testing.T) {
		patch := &rest_model.AuthPolicyPatch{
			Primary: &rest_model.AuthPolicyPrimaryPatch{
				Updb: &rest_model.AuthPolicyPrimaryUpdbPatch{
					MinPasswordLength: int64Ptr(16),
					RequireMixedCase:  boolPtr(false),
					RequireNumberChar: boolPtr(true),
				},
			},
		}

		got := MapPatchAuthPolicyToModel("policy-2", patch)
		require.Equal(t, int64(16), got.Primary.Updb.MinPasswordLength)
		require.False(t, got.Primary.Updb.RequireMixedCase)
		require.True(t, got.Primary.Updb.RequireNumberChar)
	})

	t.Run("handles nil optional sub-structs and nil updb fields", func(t *testing.T) {
		patch := &rest_model.AuthPolicyPatch{
			Primary: &rest_model.AuthPolicyPrimaryPatch{
				Updb: &rest_model.AuthPolicyPrimaryUpdbPatch{},
			},
		}

		got := MapPatchAuthPolicyToModel("policy-3", patch)
		require.Equal(t, int64(0), got.Primary.Updb.MinPasswordLength)
		require.False(t, got.Primary.Updb.RequireNumberChar)
		require.False(t, got.Primary.Updb.RequireMixedCase)
	})
}
