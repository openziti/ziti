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

package state

import "github.com/openziti/ziti/v2/common"

// ApiSessionDenial returns why the router data model refuses an api session, or "" if it doesn't:
// the api session is revoked, its identity is disabled, or, for a JWT session, an identity revocation
// covers the time it was issued. A nil model refuses nothing, and neither does a model that doesn't
// hold the identity, since a router may not have synced it yet. Token expiry is not checked.
func ApiSessionDenial(rdm *common.RouterDataModel, apiSession *ApiSessionToken) string {
	if rdm == nil || apiSession == nil {
		return ""
	}
	if rdm.IsApiSessionRevoked(apiSession.Id) {
		return "api session revoked"
	}
	if rdm.IsIdentityDisabled(apiSession.IdentityId) {
		return "identity disabled"
	}
	if apiSession.Type == ApiSessionTokenJwt && apiSession.Claims != nil &&
		rdm.IsIdentityRevoked(apiSession.IdentityId, apiSession.Claims.IssuedAt.AsTime()) {
		return "identity revoked"
	}
	return ""
}
