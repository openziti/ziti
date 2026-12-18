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
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/openziti/channel/v5/protobufs"
	"github.com/openziti/edge-api/rest_management_api_client/edge_router"
	"github.com/openziti/edge-api/rest_management_api_client/posture_checks"
	"github.com/openziti/edge-api/rest_management_api_client/posture_provider"
	"github.com/openziti/edge-api/rest_management_api_client/service_policy"
	"github.com/openziti/edge-api/rest_model"
	"github.com/openziti/ziti/v2/common/capabilities"
	"github.com/openziti/ziti/v2/common/eid"
	"github.com/openziti/ziti/v2/common/pb/edge_ctrl_pb"
	"github.com/openziti/ziti/v2/controller/event"
	"google.golang.org/protobuf/proto"
)

func Test_ExternalPostureChecks(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Teardown()
	ctx.StartServer()
	ctx.RequireAdminManagementApiLogin()

	mgmtClient := ctx.NewEdgeManagementApi(nil)
	_, err := mgmtClient.Authenticate(ctx.NewAdminCredentials(), nil)
	ctx.Req.NoError(err)
	checks := mgmtClient.API.PostureChecks

	t.Run("an external check can be created, read, updated, patched and deleted", func(t *testing.T) {
		ctx.testContextChanged(t)
		providerId, err := mgmtClient.CreatePostureProviderForTest(300)
		ctx.Req.NoError(err)

		created, err := mgmtClient.CreateExternalPostureCheck(providerId, 3600)
		ctx.Req.NoError(err)
		checkId := created.Data.ID

		detail, err := checks.DetailPostureCheck(&posture_checks.DetailPostureCheckParams{ID: checkId}, nil)
		ctx.Req.NoError(err)
		external, ok := detail.Payload.Data().(*rest_model.PostureCheckExternalDetail)
		ctx.Req.True(ok, "the detail is the EXTERNAL subtype, got %T", detail.Payload.Data())
		ctx.Req.Equal(providerId, *external.ProviderID)
		ctx.Req.Equal(int64(3600), *external.MaxAgeSeconds)
		ctx.Req.Equal(rest_model.PostureCheckExternalOutcomeFail, *external.OnStale)
		ctx.Req.Equal(map[string]interface{}{"path": "/compliant", "op": "eq", "value": true}, external.Rule)

		pass := rest_model.PostureCheckExternalOutcomePass
		update := &rest_model.PostureCheckExternalUpdate{PostureCheckExternalProperties: rest_model.PostureCheckExternalProperties{
			ProviderID:     &providerId,
			Rule:           map[string]interface{}{"not": map[string]interface{}{"path": "/jailBroken", "op": "eq", "value": "True"}},
			MaxAgeSeconds:  ToPtr(int64(7200)),
			OnUnmapped:     &pass,
			OnNoRecord:     &pass,
			OnStale:        &pass,
			OnNoValue:      &pass,
			OnTypeMismatch: &pass,
		}}
		update.SetName(ToPtr(eid.New()))
		_, err = checks.UpdatePostureCheck(&posture_checks.UpdatePostureCheckParams{ID: checkId, PostureCheck: update}, nil)
		ctx.Req.NoError(err)

		detail, err = checks.DetailPostureCheck(&posture_checks.DetailPostureCheckParams{ID: checkId}, nil)
		ctx.Req.NoError(err)
		external = detail.Payload.Data().(*rest_model.PostureCheckExternalDetail)
		ctx.Req.Equal(int64(7200), *external.MaxAgeSeconds)
		ctx.Req.Equal(rest_model.PostureCheckExternalOutcomePass, *external.OnTypeMismatch)
		ctx.Req.Equal(map[string]interface{}{"not": map[string]interface{}{"path": "/jailBroken", "op": "eq", "value": "True"}}, external.Rule)

		_, err = checks.PatchPostureCheck(&posture_checks.PatchPostureCheckParams{ID: checkId,
			PostureCheck: &rest_model.PostureCheckExternalPatch{PostureCheckExternalPropertiesPatch: rest_model.PostureCheckExternalPropertiesPatch{
				OnStale: rest_model.PostureCheckExternalOutcomeFail,
			}}}, nil)
		ctx.Req.NoError(err)

		detail, err = checks.DetailPostureCheck(&posture_checks.DetailPostureCheckParams{ID: checkId}, nil)
		ctx.Req.NoError(err)
		external = detail.Payload.Data().(*rest_model.PostureCheckExternalDetail)
		ctx.Req.Equal(rest_model.PostureCheckExternalOutcomeFail, *external.OnStale)
		ctx.Req.Equal(rest_model.PostureCheckExternalOutcomePass, *external.OnNoValue, "a patch leaves the fields it doesn't carry alone")

		_, err = checks.DeletePostureCheck(&posture_checks.DeletePostureCheckParams{ID: checkId}, nil)
		ctx.Req.NoError(err)
		_, err = checks.DetailPostureCheck(&posture_checks.DetailPostureCheckParams{ID: checkId}, nil)
		var notFound *posture_checks.DetailPostureCheckNotFound
		ctx.Req.ErrorAs(err, &notFound)
	})

	t.Run("every field is required on create", func(t *testing.T) {
		ctx.testContextChanged(t)
		providerId, err := mgmtClient.CreatePostureProviderForTest(300)
		ctx.Req.NoError(err)

		for _, field := range []string{"providerId", "rule", "maxAgeSeconds", "onUnmapped", "onNoRecord", "onStale", "onNoValue", "onTypeMismatch"} {
			fail := rest_model.PostureCheckExternalOutcomeFail
			props := rest_model.PostureCheckExternalProperties{
				ProviderID:     &providerId,
				Rule:           map[string]interface{}{"path": "/compliant", "op": "exists"},
				MaxAgeSeconds:  ToPtr(int64(3600)),
				OnUnmapped:     &fail,
				OnNoRecord:     &fail,
				OnStale:        &fail,
				OnNoValue:      &fail,
				OnTypeMismatch: &fail,
			}
			switch field {
			case "providerId":
				props.ProviderID = nil
			case "rule":
				props.Rule = nil
			case "maxAgeSeconds":
				props.MaxAgeSeconds = nil
			case "onUnmapped":
				props.OnUnmapped = nil
			case "onNoRecord":
				props.OnNoRecord = nil
			case "onStale":
				props.OnStale = nil
			case "onNoValue":
				props.OnNoValue = nil
			case "onTypeMismatch":
				props.OnTypeMismatch = nil
			}
			check := &rest_model.PostureCheckExternalCreate{PostureCheckExternalProperties: props}
			check.SetName(ToPtr(eid.New()))

			_, err := checks.CreatePostureCheck(&posture_checks.CreatePostureCheckParams{PostureCheck: check}, nil)

			ctx.Req.Error(err, "a create without %s is refused", field)
		}
	})

	t.Run("maxAgeSeconds is from 1 to 86400", func(t *testing.T) {
		ctx.testContextChanged(t)
		providerId, err := mgmtClient.CreatePostureProviderForTest(60)
		ctx.Req.NoError(err)

		for maxAge, valid := range map[int64]bool{0: false, 1: true, 86400: true, 86401: false} {
			_, err := mgmtClient.CreateExternalPostureCheck(providerId, maxAge)
			if valid {
				ctx.Req.NoError(err, "maxAgeSeconds %d", maxAge)
			} else {
				ctx.Req.Error(err, "maxAgeSeconds %d", maxAge)
			}
		}
	})

	t.Run("patching one field leaves the others alone", func(t *testing.T) {
		ctx.testContextChanged(t)
		providerId, err := mgmtClient.CreatePostureProviderForTest(300)
		ctx.Req.NoError(err)
		otherProviderId, err := mgmtClient.CreatePostureProviderForTest(300)
		ctx.Req.NoError(err)

		for _, field := range []string{"providerId", "rule", "maxAgeSeconds", "onUnmapped", "onNoRecord", "onStale", "onNoValue", "onTypeMismatch"} {
			created, err := mgmtClient.CreateExternalPostureCheck(providerId, 3600)
			ctx.Req.NoError(err)
			patch := &rest_model.PostureCheckExternalPatch{}
			switch field {
			case "providerId":
				patch.ProviderID = &otherProviderId
			case "rule":
				patch.Rule = map[string]interface{}{"path": "/score", "op": "gte", "value": 60}
			case "maxAgeSeconds":
				patch.MaxAgeSeconds = ToPtr(int64(60))
			case "onUnmapped":
				patch.OnUnmapped = rest_model.PostureCheckExternalOutcomePass
			case "onNoRecord":
				patch.OnNoRecord = rest_model.PostureCheckExternalOutcomePass
			case "onStale":
				patch.OnStale = rest_model.PostureCheckExternalOutcomePass
			case "onNoValue":
				patch.OnNoValue = rest_model.PostureCheckExternalOutcomePass
			case "onTypeMismatch":
				patch.OnTypeMismatch = rest_model.PostureCheckExternalOutcomePass
			}

			_, err = checks.PatchPostureCheck(&posture_checks.PatchPostureCheckParams{ID: created.Data.ID, PostureCheck: patch}, nil)
			ctx.Req.NoError(err, field)

			detail, err := checks.DetailPostureCheck(&posture_checks.DetailPostureCheckParams{ID: created.Data.ID}, nil)
			ctx.Req.NoError(err)
			external := detail.Payload.Data().(*rest_model.PostureCheckExternalDetail)
			got := map[string]interface{}{
				"providerId":     *external.ProviderID,
				"rule":           external.Rule,
				"maxAgeSeconds":  *external.MaxAgeSeconds,
				"onUnmapped":     *external.OnUnmapped,
				"onNoRecord":     *external.OnNoRecord,
				"onStale":        *external.OnStale,
				"onNoValue":      *external.OnNoValue,
				"onTypeMismatch": *external.OnTypeMismatch,
			}
			want := map[string]interface{}{
				"providerId":     providerId,
				"rule":           map[string]interface{}{"path": "/compliant", "op": "eq", "value": true},
				"maxAgeSeconds":  int64(3600),
				"onUnmapped":     rest_model.PostureCheckExternalOutcomeFail,
				"onNoRecord":     rest_model.PostureCheckExternalOutcomeFail,
				"onStale":        rest_model.PostureCheckExternalOutcomeFail,
				"onNoValue":      rest_model.PostureCheckExternalOutcomeFail,
				"onTypeMismatch": rest_model.PostureCheckExternalOutcomeFail,
			}
			switch field {
			case "providerId":
				want[field] = otherProviderId
			case "rule":
				want[field] = map[string]interface{}{"path": "/score", "op": "gte", "value": json.Number("60")}
			case "maxAgeSeconds":
				want[field] = int64(60)
			default:
				want[field] = rest_model.PostureCheckExternalOutcomePass
			}
			ctx.Req.Equal(want, got, "patching %s changes it alone", field)
		}
	})

	t.Run("a check names an existing provider, which can't be deleted while a check references it", func(t *testing.T) {
		ctx.testContextChanged(t)
		providerId, err := mgmtClient.CreatePostureProviderForTest(300)
		ctx.Req.NoError(err)

		_, err = mgmtClient.CreateExternalPostureCheck(eid.New(), 3600)
		var badRequest *posture_checks.CreatePostureCheckBadRequest
		ctx.Req.ErrorAs(err, &badRequest, "a provider id that names no provider is a field error")
		ctx.Req.Equal("providerId", badRequest.Payload.Error.Cause.APIFieldError.Field)

		created, err := mgmtClient.CreateExternalPostureCheck(providerId, 3600)
		ctx.Req.NoError(err)
		_, err = mgmtClient.API.PostureProvider.DeletePostureProvider(&posture_provider.DeletePostureProviderParams{ID: providerId}, nil)
		ctx.Req.Error(err, "a provider a check references can't be deleted")

		_, err = checks.DeletePostureCheck(&posture_checks.DeletePostureCheckParams{ID: created.Data.ID}, nil)
		ctx.Req.NoError(err)
		_, err = mgmtClient.API.PostureProvider.DeletePostureProvider(&posture_provider.DeletePostureProviderParams{ID: providerId}, nil)
		ctx.Req.NoError(err, "once the check is gone the provider can be deleted")
	})

	t.Run("the rule is read strictly and keeps its numbers exact", func(t *testing.T) {
		ctx.testContextChanged(t)
		providerId, err := mgmtClient.CreatePostureProviderForTest(300)
		ctx.Req.NoError(err)
		fail := rest_model.PostureCheckExternalOutcomeFail
		check := &rest_model.PostureCheckExternalCreate{PostureCheckExternalProperties: rest_model.PostureCheckExternalProperties{
			ProviderID:     &providerId,
			Rule:           map[string]interface{}{"allOf": []interface{}{map[string]interface{}{"Path": "/a", "op": "exists"}}},
			MaxAgeSeconds:  ToPtr(int64(3600)),
			OnUnmapped:     &fail,
			OnNoRecord:     &fail,
			OnStale:        &fail,
			OnNoValue:      &fail,
			OnTypeMismatch: &fail,
		}}
		check.SetName(ToPtr(eid.New()))

		_, err = checks.CreatePostureCheck(&posture_checks.CreatePostureCheckParams{PostureCheck: check}, nil)

		var badRequest *posture_checks.CreatePostureCheckBadRequest
		ctx.Req.ErrorAs(err, &badRequest)
		ctx.Req.Equal("rule/allOf/0", badRequest.Payload.Error.Cause.APIFieldError.Field)
		ctx.Req.Contains(badRequest.Payload.Error.Cause.APIFieldError.Reason, `unknown key "Path"`)

		t.Run("an integer a float64 can't hold reads back exactly", func(t *testing.T) {
			ctx.testContextChanged(t)
			check.Rule = map[string]interface{}{"path": "/id", "op": "in", "value": []interface{}{json.Number("9007199254740993"), json.Number("1.0")}}
			check.SetName(ToPtr(eid.New()))

			created, err := checks.CreatePostureCheck(&posture_checks.CreatePostureCheckParams{PostureCheck: check}, nil)
			ctx.Req.NoError(err)

			detail, err := checks.DetailPostureCheck(&posture_checks.DetailPostureCheckParams{ID: created.Payload.Data.ID}, nil)
			ctx.Req.NoError(err)
			external := detail.Payload.Data().(*rest_model.PostureCheckExternalDetail)
			ctx.Req.Equal([]interface{}{json.Number("9007199254740993"), json.Number("1.0")}, external.Rule.(map[string]interface{})["value"])
		})
	})

	t.Run("writes that leave an external check where routers can't use it warn", func(t *testing.T) {
		ctx.testContextChanged(t)
		routerName := "ext-warn-" + eid.New()
		_, err := mgmtClient.API.EdgeRouter.CreateEdgeRouter(&edge_router.CreateEdgeRouterParams{
			EdgeRouter: &rest_model.EdgeRouterCreate{Name: &routerName},
		}, nil)
		ctx.Req.NoError(err)
		alerts := newRecordingAlertHandler(16)
		dispatcher := ctx.fabricController.GetNetwork().GetEventDispatcher()
		dispatcher.AddAlertEventHandler(alerts)
		defer dispatcher.RemoveAlertEventHandler(alerts)
		providerId, err := mgmtClient.CreatePostureProviderForTest(600)
		ctx.Req.NoError(err)
		checkRole := "ext-warn-" + eid.New()

		created, err := mgmtClient.CreateExternalPostureCheck(providerId, 600, checkRole)

		ctx.Req.NoError(err)
		ctx.Req.Len(created.Meta.Warnings, 1, "no policy references the check yet, so only its short max age warns")
		ctx.Req.Contains(created.Meta.Warnings[0], "under twice its provider's poll interval")
		alerts.waitFor(t, 5*time.Second, func(e *event.AlertEvent) bool {
			return e.AlertSourceType == event.AlertSourceTypeController && e.Severity == event.AlertSeverityWarning &&
				e.RelatedEntities["postureCheck"] == created.Data.ID
		})

		t.Run("a policy that attaches it names the routers that won't grant through it", func(t *testing.T) {
			ctx.testContextChanged(t)

			policy, err := mgmtClient.API.ServicePolicy.CreateServicePolicy(&service_policy.CreateServicePolicyParams{
				Policy: &rest_model.ServicePolicyCreate{
					Name:              ToPtr(eid.New()),
					Type:              ToPtr(rest_model.DialBindDial),
					Semantic:          ToPtr(rest_model.SemanticAllOf),
					PostureCheckRoles: rest_model.Roles{"#" + checkRole},
				},
			}, nil)

			ctx.Req.NoError(err)
			ctx.Req.Len(policy.Payload.Meta.Warnings, 1)
			ctx.Req.Contains(policy.Payload.Meta.Warnings[0], "uses the EXTERNAL posture check")
			ctx.Req.Contains(policy.Payload.Meta.Warnings[0], routerName)
			alert := alerts.waitFor(t, 5*time.Second, func(e *event.AlertEvent) bool {
				return e.RelatedEntities["servicePolicy"] == policy.Payload.Data.ID
			})
			ctx.Req.Contains(alert.Details, routerName)

			t.Run("so does a later write to the check", func(t *testing.T) {
				ctx.testContextChanged(t)

				patched, err := checks.PatchPostureCheck(&posture_checks.PatchPostureCheckParams{ID: created.Data.ID,
					PostureCheck: &rest_model.PostureCheckExternalPatch{PostureCheckExternalPropertiesPatch: rest_model.PostureCheckExternalPropertiesPatch{
						MaxAgeSeconds: ToPtr(int64(7200)),
					}}}, nil)

				ctx.Req.NoError(err)
				ctx.Req.Len(patched.Payload.Meta.Warnings, 1, "a long max age no longer warns, but the attachment still does")
				ctx.Req.Contains(patched.Payload.Meta.Warnings[0], "the service policy that uses it")
				ctx.Req.Contains(patched.Payload.Meta.Warnings[0], routerName)
			})
		})
	})

	t.Run("a check that warns nothing returns no warnings", func(t *testing.T) {
		ctx.testContextChanged(t)
		providerId, err := mgmtClient.CreatePostureProviderForTest(60)
		ctx.Req.NoError(err)

		created, err := mgmtClient.CreateExternalPostureCheck(providerId, 3600)

		ctx.Req.NoError(err)
		ctx.Req.Empty(created.Meta.Warnings)
	})

	t.Run("services hide external checks from posture queries and refuse legacy sessions through them", func(t *testing.T) {
		ctx.testContextChanged(t)
		prefix := "ext-svc-" + eid.New() + "-"
		providerId, err := mgmtClient.CreatePostureProviderForTest(300)
		ctx.Req.NoError(err)
		_, err = mgmtClient.CreateExternalPostureCheck(providerId, 3600, prefix+"check")
		ctx.Req.NoError(err)
		service := ctx.AdminManagementSession.requireNewService(s(prefix+"service"), nil)
		ctx.AdminManagementSession.requireNewServicePolicyWithSemantic("Dial", "AllOf", s("#"+prefix+"service"), s("#"+prefix+"identity"), s("#"+prefix+"check"))
		ctx.AdminManagementSession.requireNewEdgeRouterPolicy(s("#all"), s("#"+prefix+"identity"))
		ctx.AdminManagementSession.requireNewServiceEdgeRouterPolicy(s("#all"), s("#"+prefix+"service"))
		identitySession := ctx.AdminManagementSession.createUserAndLoginClientApi(false, s(prefix+"identity"), nil)

		code, body := identitySession.query("/services/" + service.Id)

		ctx.Req.Equal(http.StatusOK, code)
		serviceEnvelope := &rest_model.DetailServiceEnvelope{}
		ctx.Req.NoError(serviceEnvelope.UnmarshalBinary(body))
		querySets := serviceEnvelope.Data.PostureQueries
		ctx.Req.Len(querySets, 1)
		ctx.Req.Empty(querySets[0].PostureQueries, "the EXTERNAL check is left out of the policy's posture queries")
		ctx.Req.True(*querySets[0].IsPassing, "a policy whose only check is EXTERNAL reads as passing to the client API")

		t.Run("a legacy session through the policy is refused", func(t *testing.T) {
			ctx.testContextChanged(t)

			resp, err := identitySession.createNewSession(service.Id)

			ctx.Req.NoError(err)
			ctx.Req.NotEqual(http.StatusCreated, resp.StatusCode())
			ctx.Req.True(strings.Contains(string(resp.Body()), "INVALID_POSTURE"), "the controller fails the EXTERNAL check closed: %s", resp.Body())
		})
	})

	t.Run("a router without the capability is sent neither the check nor the policy", func(t *testing.T) {
		ctx.testContextChanged(t)
		prefix := "ext-rdm-" + eid.New() + "-"
		providerId, err := mgmtClient.CreatePostureProviderForTest(300)
		ctx.Req.NoError(err)
		created, err := mgmtClient.CreateExternalPostureCheck(providerId, 3600, prefix+"check")
		ctx.Req.NoError(err)
		gated := ctx.AdminManagementSession.requireNewServicePolicyWithSemantic("Dial", "AllOf", s("#all"), s("#"+prefix+"identity"), s("#"+prefix+"check"))
		plain := ctx.AdminManagementSession.requireNewServicePolicyWithSemantic("Dial", "AllOf", s("#all"), s("#"+prefix+"identity"), nil)

		router := ctx.CreateEnrollAndStartEdgeRouter()

		ctx.Req.Eventually(func() bool {
			_, found := router.GetRouterDataModel().ServicePolicies.Get(plain.id)
			return found
		}, 5*time.Second, 50*time.Millisecond, "the router syncs the plain policy")
		_, found := router.GetRouterDataModel().ServicePolicies.Get(gated.id)
		ctx.Req.False(found, "the policy that references an EXTERNAL check is withheld")
		_, found = router.GetRouterDataModel().PostureChecks.Get(created.Data.ID)
		ctx.Req.False(found, "the EXTERNAL check is withheld")

		// The same comparison `ziti fabric validate router-data-model` asks the router for.
		routerId := router.GetRouterId().Token
		connected := ctx.fabricController.GetNetwork().GetConnectedRouter(routerId)
		ctx.Req.NotNil(connected)
		ctx.Req.False(connected.HasCapability(capabilities.RouterExternalPostureChecks))
		request := &edge_ctrl_pb.RouterDataModelValidateRequest{
			State: ctx.EdgeController.AppEnv.Broker.GetRouterDataModel().GetDataStateForRouter(routerId, false),
		}
		response := &edge_ctrl_pb.RouterDataModelValidateResponse{}
		reply, err := protobufs.MarshalTyped(request).WithTimeout(5 * time.Second).SendForReply(connected.Control.GetLowPrioritySender())
		ctx.Req.NoError(protobufs.TypedResponse(response).Unmarshall(reply, err))
		ctx.Req.Empty(response.Diffs, "the router's model matches the withheld state it should have been sent")
	})

	t.Run("the controller's model validation compares every external field", func(t *testing.T) {
		ctx.testContextChanged(t)
		providerId, err := mgmtClient.CreatePostureProviderForTest(300)
		ctx.Req.NoError(err)
		created, err := mgmtClient.CreateExternalPostureCheck(providerId, 3600)
		ctx.Req.NoError(err)
		checkId := created.Data.ID

		rdm := ctx.EdgeController.AppEnv.Broker.GetRouterDataModel()
		var original *edge_ctrl_pb.DataState_PostureCheck
		ctx.Req.Eventually(func() bool {
			original, _ = rdm.PostureChecks.Get(checkId)
			return original != nil
		}, 5*time.Second, 50*time.Millisecond, "the controller's model holds the new check")
		ctx.Req.Empty(ctx.EdgeController.AppEnv.Broker.GetRouterSyncStrategy().Validate(), "the model starts out matching the database")

		stale := proto.Clone(original).(*edge_ctrl_pb.DataState_PostureCheck)
		stale.GetExternal().MaxAgeSeconds++
		stale.GetExternal().OnStale = edge_ctrl_pb.DataState_PostureCheck_External_Pass
		rdm.PostureChecks.Set(checkId, stale)
		t.Cleanup(func() { rdm.PostureChecks.Set(checkId, original) })

		var reported []string
		for _, validateErr := range ctx.EdgeController.AppEnv.Broker.GetRouterSyncStrategy().Validate() {
			reported = append(reported, validateErr.Error())
		}
		ctx.Req.Len(reported, 2, "a stale max age and a stale outcome are each reported: %v", reported)
		ctx.Req.Contains(strings.Join(reported, "\n"), "external max age seconds")
		ctx.Req.Contains(strings.Join(reported, "\n"), "external on stale")
	})
}
