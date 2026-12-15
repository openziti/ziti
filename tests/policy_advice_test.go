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
	"net/http"
	"testing"

	"github.com/openziti/ziti/v2/controller/permissions"
)

func Test_PolicyAdvicePermissions(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Teardown()
	ctx.StartServer()
	ctx.RequireAdminManagementApiLogin()

	// Policy advice reports on the service, the identity, the policies joining the two and the edge
	// routers they share, so it requires read access to all of those types. Raw HTTP is deliberate:
	// status codes are the point.
	testHelper := permissionTestHelper{}
	readOnlyAdmin := testHelper.newIdentityWithPermissions(ctx, []string{permissions.AdminReadOnlyPermission})
	identity := ctx.AdminManagementSession.requireNewIdentity(false)
	service := ctx.AdminManagementSession.requireNewService(nil, nil)
	path := fmt.Sprintf("/identities/%s/policy-advice/%s", identity.Id, service.Id)
	types := []string{"service", "identity", "service-policy", "edge-router-policy", "service-edge-router-policy", "router"}
	var reads []string
	for _, entityType := range types {
		reads = append(reads, entityType+".read")
	}

	t.Run("is allowed with read access to every type it reports", func(t *testing.T) {
		ctx.testContextChanged(t)
		caller := testHelper.newIdentityWithPermissions(ctx, reads)

		resp, err := caller.newAuthenticatedRequest().Get(path)

		ctx.Req.NoError(err)
		ctx.Req.Equal(http.StatusOK, resp.StatusCode(), "%s with %v: %s", path, reads, resp.Body())
	})

	t.Run("is allowed for a read-only admin", func(t *testing.T) {
		ctx.testContextChanged(t)

		resp, err := readOnlyAdmin.newAuthenticatedRequest().Get(path)

		ctx.Req.NoError(err)
		ctx.Req.Equal(http.StatusOK, resp.StatusCode(), "%s as a read-only admin: %s", path, resp.Body())
	})

	for i, missing := range types {
		t.Run("is refused without "+missing+" read", func(t *testing.T) {
			ctx.testContextChanged(t)
			others := append(append([]string{}, reads[:i]...), reads[i+1:]...)
			caller := testHelper.newIdentityWithPermissions(ctx, others)

			resp, err := caller.newAuthenticatedRequest().Get(path)

			ctx.Req.NoError(err)
			ctx.Req.Equal(http.StatusUnauthorized, resp.StatusCode(), "%s with only %v should be refused", path, others)
		})
	}
}
