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

package permissions

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func Test_ReplaceRetired(t *testing.T) {
	t.Run("a list with no retired names is returned as it is", func(t *testing.T) {
		perms := []string{"service", "identity.read", "not-a-permission"}

		result, changed := ReplaceRetired(perms)

		require.False(t, changed)
		require.Equal(t, perms, result)
	})

	t.Run("an empty list is unchanged", func(t *testing.T) {
		result, changed := ReplaceRetired(nil)

		require.False(t, changed)
		require.Empty(t, result)
	})

	t.Run("a retired entity permission becomes its read permission", func(t *testing.T) {
		result, changed := ReplaceRetired([]string{"service", "external-jwt-signer", "identity.read"})

		require.True(t, changed)
		require.Equal(t, []string{"service", "external-jwt-signer.read", "identity.read"}, result)
	})

	t.Run("retired write permissions are dropped", func(t *testing.T) {
		result, changed := ReplaceRetired([]string{
			"external-jwt-signer.create", "service", "external-jwt-signer.update", "external-jwt-signer.delete",
		})

		require.True(t, changed)
		require.Equal(t, []string{"service"}, result)
	})

	t.Run("a replacement already held is not added twice", func(t *testing.T) {
		result, changed := ReplaceRetired([]string{"external-jwt-signer.read", "external-jwt-signer"})

		require.True(t, changed)
		require.Equal(t, []string{"external-jwt-signer.read"}, result)
	})

	t.Run("a list of only dropped names becomes empty", func(t *testing.T) {
		result, changed := ReplaceRetired([]string{"external-jwt-signer.delete"})

		require.True(t, changed)
		require.Empty(t, result)
	})
}

// Test_RetiredPermissions checks the retired names against the valid ones: a retired name can't be
// granted, and what replaces it can.
func Test_RetiredPermissions(t *testing.T) {
	require.NotEmpty(t, retiredPermissions)

	for retired, replacement := range retiredPermissions {
		require.NotContains(t, AllPermissions, retired, "retired permission %q is still valid", retired)
		if replacement != "" {
			require.Contains(t, AllPermissions, replacement, "replacement %q for %q is not valid", replacement, retired)
		}
	}
}
