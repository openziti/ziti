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
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/openziti/edge-api/rest_management_api_client/posture_provider"
	"github.com/openziti/edge-api/rest_model"
	"github.com/openziti/ziti/v2/common"
	"github.com/openziti/ziti/v2/common/eid"
	"github.com/openziti/ziti/v2/common/pb/edge_ctrl_pb"
)

func newPostureProviderCreate() *rest_model.PostureProviderCreate {
	enforcement := rest_model.PostureProviderEnforcementObserve
	return &rest_model.PostureProviderCreate{
		Name:                ToPtr(eid.New()),
		Type:                ToPtr(rest_model.PostureProviderTypeCrowdstrike),
		Enabled:             ToPtr(true),
		Enforcement:         &enforcement,
		Endpoint:            ToPtr("https://api.crowdstrike.com"),
		CredentialRef:       ToPtr("crowdstrike-prod"),
		PollIntervalSeconds: ToPtr(int64(300)),
		PollMode:            ToPtr(rest_model.PostureProviderPollModePerIdentity),
		Source:              ToPtr(rest_model.PostureProviderSourceManualDashMapping),
		KeepPaths:           []string{"/device/platform"},
		Config:              map[string]interface{}{"filter": "platform_name:'Windows'", "pageSize": 100},
	}
}

func mapping(identityId, externalId string) *rest_model.PostureProviderIdentityMapping {
	return &rest_model.PostureProviderIdentityMapping{IdentityID: ToPtr(identityId), ExternalID: ToPtr(externalId)}
}

func Test_PostureProviders(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Teardown()
	ctx.StartServer()
	ctx.RequireAdminManagementApiLogin()

	router := ctx.CreateEnrollAndStartHAEdgeRouter()
	api := ctx.RestClients.Edge.PostureProvider

	t.Run("create, read and system fields", func(t *testing.T) {
		ctx.testContextChanged(t)

		createParams := posture_provider.NewCreatePostureProviderParams()
		createParams.PostureProvider = newPostureProviderCreate()
		created, err := api.CreatePostureProvider(createParams, nil)
		ctx.Req.NoError(err)
		id := created.Payload.Data.ID

		detailParams := posture_provider.NewDetailPostureProviderParams()
		detailParams.ID = id
		detail, err := api.DetailPostureProvider(detailParams, nil)
		ctx.Req.NoError(err)
		data := detail.Payload.Data
		ctx.Req.Equal(*createParams.PostureProvider.Name, *data.Name)
		ctx.Req.Equal(rest_model.PostureProviderEnforcementObserve, *data.Enforcement)
		ctx.Req.Equal("100", fmt.Sprint(data.Config.(map[string]interface{})["pageSize"]))
		ctx.Req.Equal(int64(0), *data.Generation)
		ctx.Req.Equal("", *data.Assignee)
		ctx.Req.Empty(data.GenerationEnds)

		mapped, ok := router.WaitForPostureProviderIdentities(id, 5*time.Second)
		ctx.Req.True(ok, "the router should hold the new provider with no identities mapped, maps %v", mapped)

		rdmProvider, _ := router.GetRouterDataModel().GetPostureProvider(id)
		ctx.Req.Equal(edge_ctrl_pb.PostureProviderEnforcement_Observe, rdmProvider.Enforcement)

		patchParams := posture_provider.NewPatchPostureProviderParams()
		patchParams.ID = id
		patchParams.PostureProvider = &rest_model.PostureProviderPatch{Enabled: ToPtr(false)}
		_, err = api.PatchPostureProvider(patchParams, nil)
		ctx.Req.NoError(err)

		detail, err = api.DetailPostureProvider(detailParams, nil)
		ctx.Req.NoError(err)
		ctx.Req.Equal(int64(1), *detail.Payload.Data.Generation)
		ctx.Req.Equal(int64(1), *detail.Payload.Data.GenerationFloor)
		ctx.Req.Len(detail.Payload.Data.GenerationEnds, 1)

		ctx.Req.Eventually(func() bool {
			p, found := router.GetRouterDataModel().GetPostureProvider(id)
			return found && !p.Enabled && p.GenerationFloor == 1
		}, 5*time.Second, 50*time.Millisecond)

		ctx.Req.Empty(ctx.EdgeController.AppEnv.Broker.GetRouterSyncStrategy().Validate(), "the router's data model should match the controller's")
	})

	t.Run("invalid providers are refused", func(t *testing.T) {
		ctx.testContextChanged(t)

		for name, modify := range map[string]func(p *rest_model.PostureProviderCreate){
			"http endpoint":  func(p *rest_model.PostureProviderCreate) { p.Endpoint = ToPtr("http://api.crowdstrike.com") },
			"unknown type":   func(p *rest_model.PostureProviderCreate) { p.Type = ToPtr(rest_model.PostureProviderType("intune")) },
			"short interval": func(p *rest_model.PostureProviderCreate) { p.PollIntervalSeconds = ToPtr(int64(10)) },
			"long interval":  func(p *rest_model.PostureProviderCreate) { p.PollIntervalSeconds = ToPtr(int64(86401)) },
			"too many keep paths": func(p *rest_model.PostureProviderCreate) {
				for i := 0; i <= 32; i++ {
					p.KeepPaths = append(p.KeepPaths, fmt.Sprintf("/field%d", i))
				}
			},
			"enumerate mode": func(p *rest_model.PostureProviderCreate) {
				p.PollMode = ToPtr(rest_model.PostureProviderPollMode("enumerate"))
			},
			"tag source": func(p *rest_model.PostureProviderCreate) {
				p.Source = ToPtr(rest_model.PostureProviderSource("identity.tags.dept"))
			},
			"bad keep path":     func(p *rest_model.PostureProviderCreate) { p.KeepPaths = []string{"device"} },
			"root keep path":    func(p *rest_model.PostureProviderCreate) { p.KeepPaths = []string{""} },
			"slash keep path":   func(p *rest_model.PostureProviderCreate) { p.KeepPaths = []string{"/"} },
			"non-object config": func(p *rest_model.PostureProviderCreate) { p.Config = "filter" },
		} {
			params := posture_provider.NewCreatePostureProviderParams()
			params.PostureProvider = newPostureProviderCreate()
			modify(params.PostureProvider)
			_, err := api.CreatePostureProvider(params, nil)
			ctx.Req.Errorf(err, name)
		}
	})

	t.Run("a refused keep path's error gives the limit or the fix", func(t *testing.T) {
		ctx.testContextChanged(t)

		for path, reason := range map[string]string{
			"device/platform":              "did you mean",
			"/" + strings.Repeat("a", 256): "is 257 bytes; at most 256 are allowed",
		} {
			params := posture_provider.NewCreatePostureProviderParams()
			params.PostureProvider = newPostureProviderCreate()
			params.PostureProvider.KeepPaths = []string{path}
			_, err := api.CreatePostureProvider(params, nil)
			var badRequest *posture_provider.CreatePostureProviderBadRequest
			ctx.Req.ErrorAs(err, &badRequest, path)
			body, err := json.Marshal(badRequest.Payload)
			ctx.Req.NoError(err)
			ctx.Req.Contains(string(body), reason, path)
		}
	})

	t.Run("numbers outside float64 are refused", func(t *testing.T) {
		ctx.testContextChanged(t)

		for _, number := range []json.Number{"1e400", "-1e400"} {
			params := posture_provider.NewCreatePostureProviderParams()
			params.PostureProvider = newPostureProviderCreate()
			params.PostureProvider.Config = map[string]interface{}{"nested": map[string]interface{}{"value": number}}
			_, err := api.CreatePostureProvider(params, nil)
			var badRequest *posture_provider.CreatePostureProviderBadRequest
			ctx.Req.ErrorAs(err, &badRequest, string(number))
			apiErr := badRequest.Payload.Error
			ctx.Req.Equal("INVALID_FIELD", apiErr.Code)
			ctx.Req.NotNil(apiErr.Cause)
			// a field error names its field in the cause's field or, wrapped as a bad request, its message
			ctx.Req.Contains(apiErr.Cause.APIFieldError.Field+" "+apiErr.Cause.APIError.Message, "config.nested.value")
		}
	})

	t.Run("numbers read back can be written back unchanged", func(t *testing.T) {
		ctx.testContextChanged(t)

		// 1e20 is a float, which a response renders as 100000000000000000000; 9007199254740993 is an
		// integer a float64 can't hold
		createParams := posture_provider.NewCreatePostureProviderParams()
		createParams.PostureProvider = newPostureProviderCreate()
		createParams.PostureProvider.Config = map[string]interface{}{
			"big": json.Number("1e20"),
			"id":  json.Number("9007199254740993"),
		}
		created, err := api.CreatePostureProvider(createParams, nil)
		ctx.Req.NoError(err)

		detailParams := posture_provider.NewDetailPostureProviderParams()
		detailParams.ID = created.Payload.Data.ID
		detail, err := api.DetailPostureProvider(detailParams, nil)
		ctx.Req.NoError(err)
		config := detail.Payload.Data.Config.(map[string]interface{})
		ctx.Req.Equal(json.Number("100000000000000000000"), config["big"])
		ctx.Req.Equal(json.Number("9007199254740993"), config["id"])

		patchParams := posture_provider.NewPatchPostureProviderParams()
		patchParams.ID = created.Payload.Data.ID
		patchParams.PostureProvider = &rest_model.PostureProviderPatch{Config: detail.Payload.Data.Config}
		_, err = api.PatchPostureProvider(patchParams, nil)
		ctx.Req.NoError(err)

		detail, err = api.DetailPostureProvider(detailParams, nil)
		ctx.Req.NoError(err)
		config = detail.Payload.Data.Config.(map[string]interface{})
		ctx.Req.Equal(json.Number("100000000000000000000"), config["big"], "a read-back value written back unchanged stays exact")
		ctx.Req.Equal(json.Number("9007199254740993"), config["id"], "a read-back value written back unchanged stays exact")
	})

	t.Run("a patch of a map holding only nulls replaces it", func(t *testing.T) {
		ctx.testContextChanged(t)

		createParams := posture_provider.NewCreatePostureProviderParams()
		createParams.PostureProvider = newPostureProviderCreate()
		createParams.PostureProvider.Tags = &rest_model.Tags{SubTags: rest_model.SubTags{"team": "edge"}}
		created, err := api.CreatePostureProvider(createParams, nil)
		ctx.Req.NoError(err)
		id := created.Payload.Data.ID

		patchParams := posture_provider.NewPatchPostureProviderParams()
		patchParams.ID = id
		patchParams.PostureProvider = &rest_model.PostureProviderPatch{
			Config: map[string]interface{}{"proxy": nil},
			Tags:   &rest_model.Tags{SubTags: rest_model.SubTags{"owner": nil}},
		}
		_, err = api.PatchPostureProvider(patchParams, nil)
		ctx.Req.NoError(err)

		detailParams := posture_provider.NewDetailPostureProviderParams()
		detailParams.ID = id
		detail, err := api.DetailPostureProvider(detailParams, nil)
		ctx.Req.NoError(err)
		ctx.Req.Equal(map[string]interface{}{"proxy": nil}, detail.Payload.Data.Config)
		ctx.Req.Equal(rest_model.SubTags{"owner": nil}, detail.Payload.Data.Tags.SubTags)
	})

	t.Run("mappings reach routers", func(t *testing.T) {
		ctx.testContextChanged(t)

		createParams := posture_provider.NewCreatePostureProviderParams()
		createParams.PostureProvider = newPostureProviderCreate()
		created, err := api.CreatePostureProvider(createParams, nil)
		ctx.Req.NoError(err)
		providerId := created.Payload.Data.ID

		identity1 := ctx.AdminManagementSession.requireNewIdentity(false)
		identity2 := ctx.AdminManagementSession.requireNewIdentity(false)
		identity3 := ctx.AdminManagementSession.requireNewIdentity(false)

		setParams := posture_provider.NewSetPostureProviderIdentityMappingsParams()
		setParams.ID = providerId
		setParams.IdentityMappings = rest_model.PostureProviderIdentityMappingList{
			mapping(identity1.Id, "agent-1"),
			mapping(identity2.Id, "agent-2"),
		}
		_, err = api.SetPostureProviderIdentityMappings(setParams, nil)
		ctx.Req.NoError(err)
		mapped, ok := router.WaitForPostureProviderIdentities(providerId, 5*time.Second, identity1.Id, identity2.Id)
		ctx.Req.True(ok, "the router should map identities 1 and 2 after the set, maps %v", mapped)

		addParams := posture_provider.NewAddPostureProviderIdentityMappingsParams()
		addParams.ID = providerId
		addParams.IdentityMappings = rest_model.PostureProviderIdentityMappingList{mapping(identity3.Id, "agent-3")}
		_, err = api.AddPostureProviderIdentityMappings(addParams, nil)
		ctx.Req.NoError(err)
		mapped, ok = router.WaitForPostureProviderIdentities(providerId, 5*time.Second, identity1.Id, identity2.Id, identity3.Id)
		ctx.Req.True(ok, "the router should map identities 1, 2 and 3 after the add, maps %v", mapped)

		// an external id already in use by another identity is refused
		addParams.IdentityMappings = rest_model.PostureProviderIdentityMappingList{mapping(identity3.Id, "agent-1")}
		_, err = api.AddPostureProviderIdentityMappings(addParams, nil)
		ctx.Req.Error(err)

		// a null entry is refused rather than dropped, so it can't turn a set into a clear
		setParams.IdentityMappings = rest_model.PostureProviderIdentityMappingList{nil}
		_, err = api.SetPostureProviderIdentityMappings(setParams, nil)
		var setBadRequest *posture_provider.SetPostureProviderIdentityMappingsBadRequest
		ctx.Req.ErrorAs(err, &setBadRequest)

		addParams.IdentityMappings = rest_model.PostureProviderIdentityMappingList{mapping(identity3.Id, "agent-3"), nil}
		_, err = api.AddPostureProviderIdentityMappings(addParams, nil)
		var addBadRequest *posture_provider.AddPostureProviderIdentityMappingsBadRequest
		ctx.Req.ErrorAs(err, &addBadRequest)

		// a body of null decodes to a nil list, which must not be taken as an empty set. Raw HTTP,
		// since the typed client omits a nil body rather than sending null.
		resp, err := ctx.newAnonymousManagementApiRequest().
			SetHeader(common.ZtSessionHeader, *ctx.AdminManagementSession.AuthResponse.Token).
			SetBody("null").
			Put("posture-providers/" + providerId + "/identity-mappings")
		ctx.Req.NoError(err)
		ctx.Req.Equal(http.StatusBadRequest, resp.StatusCode(), string(resp.Body()))

		mapped, ok = router.WaitForPostureProviderIdentities(providerId, 5*time.Second, identity1.Id, identity2.Id, identity3.Id)
		ctx.Req.True(ok, "refused requests should leave the router's mappings unchanged, maps %v", mapped)

		listParams := posture_provider.NewListPostureProviderIdentityMappingsParams()
		listParams.ID = providerId
		listParams.ExternalID = ToPtr("agent-2")
		list, err := api.ListPostureProviderIdentityMappings(listParams, nil)
		ctx.Req.NoError(err)
		ctx.Req.Len(list.Payload.Data, 1)
		ctx.Req.Equal(identity2.Id, *list.Payload.Data[0].IdentityID)
		ctx.Req.Equal(int64(1), *list.Payload.Meta.Pagination.TotalCount)

		listParams = posture_provider.NewListPostureProviderIdentityMappingsParams()
		listParams.ID = providerId
		list, err = api.ListPostureProviderIdentityMappings(listParams, nil)
		ctx.Req.NoError(err)
		ctx.Req.Len(list.Payload.Data, 3)

		removeParams := posture_provider.NewRemovePostureProviderIdentityMappingsParams()
		removeParams.ID = providerId
		removeParams.IdentityMappings = &rest_model.PostureProviderIdentityMappingRemove{IdentityIds: []string{identity1.Id}}
		_, err = api.RemovePostureProviderIdentityMappings(removeParams, nil)
		ctx.Req.NoError(err)
		mapped, ok = router.WaitForPostureProviderIdentities(providerId, 5*time.Second, identity2.Id, identity3.Id)
		ctx.Req.True(ok, "the router should drop identity 1 after the remove, maps %v", mapped)

		ctx.AdminManagementSession.requireDeleteEntity(identity2)
		mapped, ok = router.WaitForPostureProviderIdentities(providerId, 5*time.Second, identity3.Id)
		ctx.Req.True(ok, "deleting identity 2 should drop its mapping on the router, maps %v", mapped)

		ctx.Req.Empty(ctx.EdgeController.AppEnv.Broker.GetRouterSyncStrategy().Validate(), "the router's data model should match the controller's")

		deleteParams := posture_provider.NewDeletePostureProviderParams()
		deleteParams.ID = providerId
		_, err = api.DeletePostureProvider(deleteParams, nil)
		ctx.Req.NoError(err)
		ctx.Req.Eventually(func() bool {
			_, found := router.GetRouterDataModel().GetPostureProvider(providerId)
			return !found
		}, 5*time.Second, 50*time.Millisecond)

		ctx.Req.Empty(ctx.EdgeController.AppEnv.Broker.GetRouterSyncStrategy().Validate(), "the router's data model should match the controller's")
	})
}
