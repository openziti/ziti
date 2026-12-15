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
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	managementChangeSet "github.com/openziti/edge-api/rest_management_api_client/change_set"
	managementInformational "github.com/openziti/edge-api/rest_management_api_client/informational"
	managementService "github.com/openziti/edge-api/rest_management_api_client/service"
	managementServiceEdgeRouterPolicy "github.com/openziti/edge-api/rest_management_api_client/service_edge_router_policy"
	managementServicePolicy "github.com/openziti/edge-api/rest_management_api_client/service_policy"
	"github.com/openziti/edge-api/rest_model"
	"github.com/openziti/foundation/v2/errorz"
	"github.com/openziti/ziti/v2/common"
	"github.com/openziti/ziti/v2/common/eid"
	"github.com/openziti/ziti/v2/controller/api"
)

func Test_ChangeSetApi(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Teardown()
	ctx.StartServer()
	ctx.RequireAdminManagementApiLogin()

	admin := ctx.NewEdgeManagementApi(nil)
	_, err := admin.Authenticate(ctx.NewAdminCredentials(), nil)
	ctx.Req.NoError(err)

	configType, err := admin.CreateConfigType(nil)
	ctx.Req.NoError(err)

	t.Run("the version endpoint advertises the capability", func(t *testing.T) {
		ctx.testContextChanged(t)

		version, err := admin.GetVersion()
		ctx.Req.NoError(err)
		ctx.Req.Contains(version.Capabilities, string(rest_model.CapabilitiesCHANGESETS),
			"clients choose change sets over the sequential path by this flag")

		enumerated, err := admin.API.Informational.ListEnumeratedCapabilities(managementInformational.NewListEnumeratedCapabilitiesParams())
		ctx.Req.NoError(err)
		ctx.Req.Contains(enumerated.Payload.Data, rest_model.CapabilitiesCHANGESETS)
	})

	t.Run("the zrok share applies with its references resolved", func(t *testing.T) {
		ctx.testContextChanged(t)
		name := "cs-" + eid.New()
		configCreate := &rest_model.ChangeSetChange{
			EntityType:  ToPtr(rest_model.ChangeSetEntityTypeConfig),
			Action:      ToPtr(rest_model.ChangeSetActionCreate),
			ReferenceID: "cfg",
			Body: &rest_model.ConfigCreate{
				Name:         &name,
				ConfigTypeID: &configType.ID,
				Data:         map[string]any{"auth_scheme": "none"},
			},
		}
		serpCreate := &rest_model.ChangeSetChange{
			EntityType:  ToPtr(rest_model.ChangeSetEntityTypeServiceDashEdgeDashRouterDashPolicy),
			Action:      ToPtr(rest_model.ChangeSetActionCreate),
			ReferenceID: "serp",
			Body: &rest_model.ServiceEdgeRouterPolicyCreate{
				Name:            ToPtr(name + "-serp"),
				Semantic:        ToPtr(rest_model.SemanticAllOf),
				ServiceRoles:    rest_model.Roles{"@${svc}"},
				EdgeRouterRoles: rest_model.Roles{"#all"},
			},
		}

		results, err := admin.CreateChangeSet(
			configCreate,
			serviceCreateChange("svc", name, "${cfg}"),
			servicePolicyCreateChange("bind", name+"-bind", rest_model.DialBindBind, "hosts", "@${svc}"),
			servicePolicyCreateChange("dial", name+"-dial", rest_model.DialBindDial, "clients", "@${svc}"),
			serpCreate,
		)
		ctx.Req.NoError(err)

		ctx.Req.Len(results, 5, "one result per change")
		for idx, label := range []string{"cfg", "svc", "bind", "dial", "serp"} {
			ctx.Req.Equal(label, results[idx].ReferenceID, "results are in change order and carry the change's label")
			ctx.Req.NotEmpty(*results[idx].ID)
		}
		cfgId, svcId := *results[0].ID, *results[1].ID
		ctx.Req.Equal("./configs/"+cfgId, results[0].Links["self"].Href.String())
		ctx.Req.Equal("./services/"+svcId, results[1].Links["self"].Href.String())
		ctx.Req.Equal("./service-policies/"+*results[2].ID, results[2].Links["self"].Href.String())
		ctx.Req.Equal("./service-edge-router-policies/"+*results[4].ID, results[4].Links["self"].Href.String())

		service, err := admin.API.Service.DetailService(&managementService.DetailServiceParams{ID: svcId}, nil)
		ctx.Req.NoError(err)
		ctx.Req.Equal([]string{cfgId}, service.Payload.Data.Configs, "the config token resolved to the config created first")

		for _, idx := range []int{2, 3} {
			policy, err := admin.API.ServicePolicy.DetailServicePolicy(&managementServicePolicy.DetailServicePolicyParams{ID: *results[idx].ID}, nil)
			ctx.Req.NoError(err)
			ctx.Req.Equal(rest_model.Roles{"@" + svcId}, policy.Payload.Data.ServiceRoles, "the service token resolved inside the role")
		}
		serp, err := admin.API.ServiceEdgeRouterPolicy.DetailServiceEdgeRouterPolicy(&managementServiceEdgeRouterPolicy.DetailServiceEdgeRouterPolicyParams{ID: *results[4].ID}, nil)
		ctx.Req.NoError(err)
		ctx.Req.Equal(rest_model.Roles{"@" + svcId}, serp.Payload.Data.ServiceRoles)
	})

	t.Run("a number in a config's data is stored as the config endpoint stores it", func(t *testing.T) {
		ctx.testContextChanged(t)
		data := map[string]any{"port": int64(9007199254740993)}

		direct, err := admin.CreateConfig(configType.ID, data)
		ctx.Req.NoError(err)

		name := "cs-" + eid.New()
		results, err := admin.CreateChangeSet(&rest_model.ChangeSetChange{
			EntityType: ToPtr(rest_model.ChangeSetEntityTypeConfig),
			Action:     ToPtr(rest_model.ChangeSetActionCreate),
			Body: &rest_model.ConfigCreate{
				Name:         &name,
				ConfigTypeID: &configType.ID,
				Data:         data,
			},
		})
		ctx.Req.NoError(err)

		viaEndpoint, err := ctx.EdgeController.AppEnv.Managers.Config.Read(direct.ID)
		ctx.Req.NoError(err)
		viaChangeSet, err := ctx.EdgeController.AppEnv.Managers.Config.Read(*results[0].ID)
		ctx.Req.NoError(err)
		ctx.Req.Equal(int64(9007199254740993), viaEndpoint.Data["port"],
			"the config endpoint keeps an integer above float64 precision exact, which anchors the comparison")
		ctx.Req.Equal(viaEndpoint.Data["port"], viaChangeSet.Data["port"],
			"the change set stores the value and type the config endpoint stores")
	})

	t.Run("a delete result carries the id and no links", func(t *testing.T) {
		ctx.testContextChanged(t)
		name := "cs-" + eid.New()

		results, err := admin.CreateChangeSet(
			serviceCreateChange("svc", name),
			serviceDeleteChange("${svc}"),
		)
		ctx.Req.NoError(err)

		ctx.Req.Len(results, 2)
		ctx.Req.Equal(*results[0].ID, *results[1].ID, "the delete targeted the service the create made")
		ctx.Req.Empty(results[1].ReferenceID)
		ctx.Req.NotNil(results[1].Links, "the links field is present and empty rather than null")
		ctx.Req.Empty(results[1].Links)
	})

	t.Run("a change failing before dispatch is reported by index and label", func(t *testing.T) {
		ctx.testContextChanged(t)
		name := "cs-" + eid.New()

		_, err := admin.CreateChangeSet(
			serviceCreateChange("svc", name),
			servicePolicyCreateChange("pol", name, rest_model.DialBindDial, "clients", "@${svc}", "@${nope}"),
		)

		var badRequest *managementChangeSet.CreateChangeSetBadRequest
		ctx.Req.True(errors.As(err, &badRequest), "got %T: %v", err, err)
		apiErr := badRequest.Payload.Error
		ctx.Req.True(strings.HasPrefix(apiErr.Message, "change 1 (pol): "), "the message names the change and its label: %s", apiErr.Message)
		ctx.Req.NotNil(apiErr.Cause)
		ctx.Req.Equal("serviceRoles", apiErr.Cause.Field)
		ctx.Req.Contains(apiErr.Cause.Reason, `"nope"`)

		services, err := admin.ListServicesByFilter(fmt.Sprintf(`name="%s"`, name))
		ctx.Req.NoError(err)
		ctx.Req.Empty(services, "the service created by the earlier change must not exist")
	})

	t.Run("a change failing inside apply is reported the same way with ids as tokens", func(t *testing.T) {
		ctx.testContextChanged(t)
		name := "cs-" + eid.New()

		_, err := admin.CreateChangeSet(
			serviceCreateChange("svc", name),
			serviceDeleteChange("${svc}"),
			serviceDeleteChange("${svc}"),
		)

		var notFound *managementChangeSet.CreateChangeSetNotFound
		ctx.Req.True(errors.As(err, &notFound), "got %T: %v", err, err)
		apiErr := notFound.Payload.Error
		ctx.Req.Equal("change 2: "+errorz.NotFoundMessage, apiErr.Message)
		ctx.Req.NotNil(apiErr.Cause)
		ctx.Req.Contains(apiErr.Cause.Message, "${svc}", "the id the change set assigned is reported as its token")

		services, err := admin.ListServicesByFilter(fmt.Sprintf(`name="%s"`, name))
		ctx.Req.NoError(err)
		ctx.Req.Empty(services, "the whole change set rolled back")
	})

	t.Run("a null change is reported as that change", func(t *testing.T) {
		ctx.testContextChanged(t)

		_, err := admin.CreateChangeSet(serviceCreateChange("svc", "cs-"+eid.New()), nil)

		var badRequest *managementChangeSet.CreateChangeSetBadRequest
		ctx.Req.True(errors.As(err, &badRequest), "got %T: %v", err, err)
		ctx.Req.True(strings.HasPrefix(badRequest.Payload.Error.Message, "change 1: "), badRequest.Payload.Error.Message)
		ctx.Req.Equal("changes", badRequest.Payload.Error.Cause.Field)
	})

	t.Run("a change the envelope validation rejects is reported by its field path", func(t *testing.T) {
		ctx.testContextChanged(t)
		name := "cs-" + eid.New()
		noAction := &rest_model.ChangeSetChange{
			EntityType: ToPtr(rest_model.ChangeSetEntityTypeService),
			Body:       &rest_model.ServiceCreate{Name: ToPtr(name + "-2"), EncryptionRequired: ToPtr(true)},
		}

		_, err := admin.CreateChangeSet(serviceCreateChange("svc", name), noAction)

		var badRequest *managementChangeSet.CreateChangeSetBadRequest
		ctx.Req.True(errors.As(err, &badRequest), "got %T: %v", err, err)
		apiErr := badRequest.Payload.Error
		ctx.Req.Equal(errorz.CouldNotValidateCode, apiErr.Code)
		ctx.Req.False(strings.HasPrefix(apiErr.Message, "change "),
			"the generated validation ran before the handler, so there is no change prefix: %s", apiErr.Message)
		ctx.Req.NotNil(apiErr.Cause)
		ctx.Req.Equal("changes.1.action", apiErr.Cause.Field, "the cause names the change by index")
		ctx.Req.Contains(apiErr.Cause.Reason, "required")

		services, err := admin.ListServicesByFilter(fmt.Sprintf(`name="%s"`, name))
		ctx.Req.NoError(err)
		ctx.Req.Empty(services, "the valid change before it is not applied")
	})

	t.Run("a change set over maxChanges is rejected before any change is examined", func(t *testing.T) {
		ctx.testContextChanged(t)
		cfg := ctx.EdgeController.AppEnv.GetConfig()
		cfg.ChangeSets.MaxChanges = 1
		defer func() { cfg.ChangeSets.MaxChanges = 0 }()
		name := "cs-" + eid.New()
		// a service create without a name, which only the builder would reject
		invalid := &rest_model.ChangeSetChange{
			EntityType: ToPtr(rest_model.ChangeSetEntityTypeService),
			Action:     ToPtr(rest_model.ChangeSetActionCreate),
			Body:       map[string]any{},
		}

		_, err := admin.CreateChangeSet(serviceCreateChange("svc", name), invalid)

		var badRequest *managementChangeSet.CreateChangeSetBadRequest
		ctx.Req.True(errors.As(err, &badRequest), "got %T: %v", err, err)
		apiErr := badRequest.Payload.Error
		ctx.Req.NotNil(apiErr.Cause)
		ctx.Req.Equal("changes", apiErr.Cause.Field, "the limit is reported, not the invalid change after it: %s", apiErr.Cause.Reason)
		ctx.Req.Contains(apiErr.Cause.Reason, "maximum is 1")

		services, err := admin.ListServicesByFilter(fmt.Sprintf(`name="%s"`, name))
		ctx.Req.NoError(err)
		ctx.Req.Empty(services)
	})

	t.Run("a change set over maxChanges is rejected before a null change is reported", func(t *testing.T) {
		ctx.testContextChanged(t)
		cfg := ctx.EdgeController.AppEnv.GetConfig()
		cfg.ChangeSets.MaxChanges = 1
		defer func() { cfg.ChangeSets.MaxChanges = 0 }()

		_, err := admin.CreateChangeSet(nil, nil)

		var badRequest *managementChangeSet.CreateChangeSetBadRequest
		ctx.Req.True(errors.As(err, &badRequest), "got %T: %v", err, err)
		apiErr := badRequest.Payload.Error
		ctx.Req.False(strings.HasPrefix(apiErr.Message, "change "), "the limit is reported, not a change: %s", apiErr.Message)
		ctx.Req.NotNil(apiErr.Cause)
		ctx.Req.Equal("changes", apiErr.Cause.Field)
		ctx.Req.Contains(apiErr.Cause.Reason, "maximum is 1")
	})

	t.Run("a change set over maxBodySize is rejected before it is parsed", func(t *testing.T) {
		ctx.testContextChanged(t)
		cfg := ctx.EdgeController.AppEnv.GetConfig()
		cfg.ChangeSets.MaxBodySize = 256
		defer func() { cfg.ChangeSets.MaxBodySize = api.MaxRequestBodySize }()
		// not JSON at all, so anything but a 413 means the body was read and parsed
		oversize := bytes.Repeat([]byte("x"), 300)

		resp, err := ctx.AdminManagementSession.newAuthenticatedRequest().SetBody(oversize).Post("/change-sets")
		ctx.Req.NoError(err)
		ctx.Req.Equal(http.StatusRequestEntityTooLarge, resp.StatusCode(), "the declared length is over the change set limit: %s", resp.Body())

		resp, err = ctx.AdminManagementSession.newAuthenticatedRequest().SetBody(oversize).Post("/services")
		ctx.Req.NoError(err)
		ctx.Req.NotEqual(http.StatusRequestEntityTooLarge, resp.StatusCode(), "the limit is the change set route's, not the global cap")

		// a chunked body declares no length, so only the cap on the reader can stop it
		req, err := http.NewRequest(http.MethodPost, ctx.ManagementApiUrl().String()+"/change-sets", io.NopCloser(bytes.NewReader(oversize)))
		ctx.Req.NoError(err)
		req.Header.Set(common.ZtSessionHeader, *ctx.AdminManagementSession.AuthResponse.Token)
		req.Header.Set("content-type", "application/json")
		ctx.Req.Equal(int64(0), req.ContentLength, "the request must not declare its length for this check to mean anything")
		chunked, err := ctx.NewHttpClient(ctx.NewTransport()).Do(req)
		ctx.Req.NoError(err)
		defer func() { _ = chunked.Body.Close() }()
		ctx.Req.Equal(http.StatusRequestEntityTooLarge, chunked.StatusCode)
	})

	t.Run("each change needs its own permission and the endpoint needs nothing more", func(t *testing.T) {
		ctx.testContextChanged(t)
		_, creds, err := admin.CreateAndEnrollOttIdentityWithPermissions(false, []string{"service.create"})
		ctx.Req.NoError(err)
		creds.CaPool = ctx.ControllerCaPool()
		limited := ctx.NewEdgeManagementApi(nil)
		_, err = limited.Authenticate(creds, nil)
		ctx.Req.NoError(err)

		results, err := limited.CreateChangeSet(serviceCreateChange("svc", "cs-"+eid.New()))
		ctx.Req.NoError(err, "a service create is within the grant")
		ctx.Req.Len(results, 1)

		name := "cs-" + eid.New()
		_, err = limited.CreateChangeSet(
			serviceCreateChange("svc", name),
			servicePolicyCreateChange("pol", name, rest_model.DialBindDial, "clients", "@${svc}"),
		)

		var unauthorized *managementChangeSet.CreateChangeSetUnauthorized
		ctx.Req.True(errors.As(err, &unauthorized), "a policy create is outside the grant: got %T: %v", err, err)
		ctx.Req.True(strings.HasPrefix(unauthorized.Payload.Error.Message, "change 1 (pol): "), unauthorized.Payload.Error.Message)

		services, err := admin.ListServicesByFilter(fmt.Sprintf(`name="%s"`, name))
		ctx.Req.NoError(err)
		ctx.Req.Empty(services, "the service create beside the refused change is not applied")
	})

	t.Run("a caller with no permissions is refused at its first change, not at the endpoint", func(t *testing.T) {
		ctx.testContextChanged(t)
		_, creds, err := admin.CreateAndEnrollOttIdentityWithPermissions(false, nil)
		ctx.Req.NoError(err)
		creds.CaPool = ctx.ControllerCaPool()
		limited := ctx.NewEdgeManagementApi(nil)
		_, err = limited.Authenticate(creds, nil)
		ctx.Req.NoError(err)
		name := "cs-" + eid.New()

		_, err = limited.CreateChangeSet(serviceCreateChange("svc", name))

		var unauthorized *managementChangeSet.CreateChangeSetUnauthorized
		ctx.Req.True(errors.As(err, &unauthorized), "got %T: %v", err, err)
		ctx.Req.True(strings.HasPrefix(unauthorized.Payload.Error.Message, "change 0 (svc): "),
			"the change was refused, not the endpoint: %s", unauthorized.Payload.Error.Message)
		services, err := admin.ListServicesByFilter(fmt.Sprintf(`name="%s"`, name))
		ctx.Req.NoError(err)
		ctx.Req.Empty(services)
	})
}

// serviceCreateChange returns a change creating a service with the given name and configs.
func serviceCreateChange(referenceId, name string, configs ...string) *rest_model.ChangeSetChange {
	return &rest_model.ChangeSetChange{
		EntityType:  ToPtr(rest_model.ChangeSetEntityTypeService),
		Action:      ToPtr(rest_model.ChangeSetActionCreate),
		ReferenceID: referenceId,
		Body: &rest_model.ServiceCreate{
			Name:               &name,
			Configs:            configs,
			EncryptionRequired: ToPtr(true),
		},
	}
}

// serviceDeleteChange returns a change deleting the service with the given id, which may be a
// reference token.
func serviceDeleteChange(id string) *rest_model.ChangeSetChange {
	return &rest_model.ChangeSetChange{
		EntityType: ToPtr(rest_model.ChangeSetEntityTypeService),
		Action:     ToPtr(rest_model.ChangeSetActionDelete),
		ID:         id,
	}
}

// servicePolicyCreateChange returns a change creating a policy of the given type over the given
// service roles for every identity tagged with the given attribute.
func servicePolicyCreateChange(referenceId, name string, policyType rest_model.DialBind, identityAttr string, serviceRoles ...string) *rest_model.ChangeSetChange {
	return &rest_model.ChangeSetChange{
		EntityType:  ToPtr(rest_model.ChangeSetEntityTypeServiceDashPolicy),
		Action:      ToPtr(rest_model.ChangeSetActionCreate),
		ReferenceID: referenceId,
		Body: &rest_model.ServicePolicyCreate{
			Name:          &name,
			Type:          &policyType,
			Semantic:      ToPtr(rest_model.SemanticAllOf),
			IdentityRoles: rest_model.Roles{"#" + identityAttr},
			ServiceRoles:  serviceRoles,
		},
	}
}
