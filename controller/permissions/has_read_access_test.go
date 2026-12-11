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
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
)

// permissionSet is a Context holding a fixed set of permissions, for a request whose context names
// identity reads.
type permissionSet []string

func (self permissionSet) GetApi() Api { return Management }

func (self permissionSet) HasPermission(permission string) bool {
	return slices.Contains(self, permission)
}

func (self permissionSet) GetEntityType() string { return "identity" }

func (self permissionSet) GetEntityAction() string { return "identity.read" }

func (self permissionSet) GetAction() Action { return Read }

// updateRequest is a permissionSet for a request whose context names an identity update.
type updateRequest struct {
	permissionSet
}

func (self updateRequest) GetEntityAction() string { return "identity.update" }

func (self updateRequest) GetAction() Action { return Update }

// TestHasReadAccess verifies that read access to a type comes from the admin roles or from that
// type's own permissions, never from the type the request's context names, and doesn't depend on
// the request's action.
func TestHasReadAccess(t *testing.T) {
	tests := []struct {
		name       string
		entityType string
		request    Context
		allowed    bool
	}{
		{"admin", "service-policy", permissionSet{AdminPermission}, true},
		{"read-only admin", "service-policy", permissionSet{AdminReadOnlyPermission}, true},
		{"read-only admin, on a request for another action", "service-policy", updateRequest{permissionSet{AdminReadOnlyPermission}}, true},
		{"the type's permission", "service-policy", permissionSet{"service-policy"}, true},
		{"the type's read permission", "service-policy", permissionSet{"service-policy.read"}, true},
		{"the type's read permission, on a request for another action", "service-policy", updateRequest{permissionSet{"service-policy.read"}}, true},
		{"the context's type alone", "service-policy", permissionSet{"identity", "identity.read"}, false},
		{"another action on the type", "service-policy", permissionSet{"service-policy.update"}, false},
		{"no permissions", "service-policy", permissionSet{}, false},
		{"an empty type, for an admin", "", permissionSet{AdminPermission}, true},
		{"an empty type, for a read-only admin", "", permissionSet{AdminReadOnlyPermission}, true},
		{"an empty type, for anyone else", "", permissionSet{"", ".read", "identity"}, false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			allowed := HasReadAccess(tc.entityType).IsAllowed(tc.request)

			require.Equal(t, tc.allowed, allowed)
		})
	}
}
