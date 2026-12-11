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

// RequireReadAccess allows callers that can read one entity type, whatever entity type the request's
// context names.
type RequireReadAccess struct {
	entityType string
}

// HasReadAccess returns a Resolver that allows admins, read-only admins, and callers holding the
// entityType permission or its read permission. A route that returns more than one entity type adds
// one for each type it returns. An empty entityType allows only admins and read-only admins.
func HasReadAccess(entityType string) *RequireReadAccess {
	return &RequireReadAccess{entityType: entityType}
}

func (self *RequireReadAccess) IsAllowed(ctx Context) bool {
	if ctx.HasPermission(AdminPermission) || ctx.HasPermission(AdminReadOnlyPermission) {
		return true
	}
	if self.entityType == "" {
		return false
	}
	return ctx.HasPermission(self.entityType) || ctx.HasPermission(self.entityType+"."+string(Read))
}
