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
	"net/http"
	"testing"

	"github.com/openziti/edge-api/rest_model"
	"github.com/openziti/ziti/v2/common/eid"
	"github.com/openziti/ziti/v2/controller/permissions"
)

func Test_Permissions_PostureProvider(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Teardown()
	ctx.StartServer()
	ctx.RequireAdminManagementApiLogin()

	helper := permissionTestHelper{}
	identityId := ctx.AdminManagementSession.requireNewIdentity(false).Id

	type expectations struct {
		create, read, update, delete, listMappings, changeMappings int
	}

	check := func(t *testing.T, s *session, expect expectations) {
		ctx.testContextChanged(t)

		providerId := createPostureProvider(ctx, ctx.AdminManagementSession, http.StatusCreated)

		createPostureProvider(ctx, s, expect.create)
		requestStatus(ctx, s, http.MethodGet, "/posture-providers/"+providerId, nil, expect.read)
		requestStatus(ctx, s, http.MethodGet, "/posture-providers", nil, expect.read)
		requestStatus(ctx, s, http.MethodPatch, "/posture-providers/"+providerId,
			&rest_model.PostureProviderPatch{Tags: ToPtr(rest_model.Tags{SubTags: rest_model.SubTags{"updated": true}})}, expect.update)

		requestStatus(ctx, s, http.MethodGet, "/posture-providers/"+providerId+"/identity-mappings", nil, expect.listMappings)
		requestStatus(ctx, s, http.MethodPost, "/posture-providers/"+providerId+"/identity-mappings/add",
			rest_model.PostureProviderIdentityMappingList{mapping(identityId, eid.New())}, expect.changeMappings)
		requestStatus(ctx, s, http.MethodPut, "/posture-providers/"+providerId+"/identity-mappings",
			rest_model.PostureProviderIdentityMappingList{}, expect.changeMappings)
		requestStatus(ctx, s, http.MethodPost, "/posture-providers/"+providerId+"/identity-mappings/remove",
			&rest_model.PostureProviderIdentityMappingRemove{IdentityIds: []string{identityId}}, expect.changeMappings)

		requestStatus(ctx, s, http.MethodDelete, "/posture-providers/"+providerId, nil, expect.delete)
		if expect.delete != http.StatusOK {
			requestStatus(ctx, ctx.AdminManagementSession, http.MethodDelete, "/posture-providers/"+providerId, nil, http.StatusOK)
		}
	}

	allowed := expectations{http.StatusCreated, http.StatusOK, http.StatusOK, http.StatusOK, http.StatusOK, http.StatusOK}
	denied := http.StatusUnauthorized

	t.Run("admin may do everything", func(t *testing.T) {
		check(t, ctx.AdminManagementSession, allowed)
	})

	t.Run("posture-provider entity permission may do everything", func(t *testing.T) {
		check(t, helper.newIdentityWithPermissions(ctx, []string{"posture-provider"}), allowed)
	})

	t.Run("admin_readonly may only read", func(t *testing.T) {
		check(t, helper.newIdentityWithPermissions(ctx, []string{permissions.AdminReadOnlyPermission}),
			expectations{denied, http.StatusOK, denied, denied, http.StatusOK, denied})
	})

	t.Run("read permission may read providers and mappings", func(t *testing.T) {
		check(t, helper.newIdentityWithPermissions(ctx, []string{"posture-provider.read"}),
			expectations{denied, http.StatusOK, denied, denied, http.StatusOK, denied})
	})

	t.Run("update permission may change mappings", func(t *testing.T) {
		check(t, helper.newIdentityWithPermissions(ctx, []string{"posture-provider.update"}),
			expectations{denied, denied, http.StatusOK, denied, denied, http.StatusOK})
	})

	t.Run("no permissions deny everything", func(t *testing.T) {
		check(t, helper.newIdentityWithPermissions(ctx, []string{}),
			expectations{denied, denied, denied, denied, denied, denied})
	})
}

func createPostureProvider(ctx *TestContext, s *session, expected int) string {
	result := &rest_model.CreateEnvelope{}
	resp, err := s.newAuthenticatedRequest().
		SetResult(result).
		SetBody(newPostureProviderCreate()).
		Post("/posture-providers")
	ctx.Req.NoError(err)
	ctx.Req.Equal(expected, resp.StatusCode(), string(resp.Body()))
	if result.Data != nil {
		return result.Data.ID
	}
	return ""
}

func requestStatus(ctx *TestContext, s *session, method, path string, body any, expected int) {
	req := s.newAuthenticatedRequest()
	if body != nil {
		req = req.SetBody(body)
	}
	resp, err := req.Execute(method, path)
	ctx.Req.NoError(err)
	ctx.Req.Equal(expected, resp.StatusCode(), "%s %s: %s", method, path, string(resp.Body()))
}
