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
	"time"

	"github.com/go-openapi/runtime"
	"github.com/openziti/channel/v5"
	"github.com/openziti/channel/v5/protobufs"
	clientCurrentApiSession "github.com/openziti/edge-api/rest_client_api_client/current_api_session"
	clientService "github.com/openziti/edge-api/rest_client_api_client/service"
	clientSession "github.com/openziti/edge-api/rest_client_api_client/session"
	restservice "github.com/openziti/edge-api/rest_management_api_client/service"
	managementTerminator "github.com/openziti/edge-api/rest_management_api_client/terminator"
	"github.com/openziti/edge-api/rest_model"
	"github.com/openziti/foundation/v2/util"
	"github.com/openziti/sdk-golang/v2/ziti/edge"
	"github.com/openziti/ziti/v2/common"
	"github.com/openziti/ziti/v2/common/ctrl_msg"
	"github.com/openziti/ziti/v2/common/eid"
	"github.com/openziti/ziti/v2/common/pb/edge_ctrl_pb"
	fabricService "github.com/openziti/ziti/v2/controller/rest_client/service"
	fabricRestModel "github.com/openziti/ziti/v2/controller/rest_model"
	"github.com/stretchr/testify/assert"
	"google.golang.org/protobuf/proto"
)

// Test_ServiceDisabledManagement checks how the management APIs set and report a service's disabled
// flag.
func Test_ServiceDisabledManagement(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Teardown()
	ctx.StartServer()
	ctx.RequireAdminManagementApiLogin()

	edgeApi := ctx.RestClients.Edge
	fabricApi := ctx.RestClients.Fabric

	t.Run("a service created disabled reports disabled", func(t *testing.T) {
		ctx.NextTest(t)

		createResp, err := edgeApi.Service.CreateService(&restservice.CreateServiceParams{
			Service: &rest_model.ServiceCreate{
				Name:               util.Ptr(eid.New()),
				EncryptionRequired: util.Ptr(true),
				Disabled:           util.Ptr(true),
			},
		}, nil)
		ctx.Req.NoError(err)

		detailResp, err := edgeApi.Service.DetailService(&restservice.DetailServiceParams{ID: createResp.Payload.Data.ID}, nil)
		ctx.Req.NoError(err)
		ctx.Req.True(detailResp.Payload.Data.Disabled)
	})

	t.Run("a service created without disabled reports enabled", func(t *testing.T) {
		ctx.NextTest(t)

		createResp, err := edgeApi.Service.CreateService(&restservice.CreateServiceParams{
			Service: &rest_model.ServiceCreate{
				Name:               util.Ptr(eid.New()),
				EncryptionRequired: util.Ptr(true),
			},
		}, nil)
		ctx.Req.NoError(err)

		detailResp, err := edgeApi.Service.DetailService(&restservice.DetailServiceParams{ID: createResp.Payload.Data.ID}, nil)
		ctx.Req.NoError(err)
		ctx.Req.False(detailResp.Payload.Data.Disabled)
	})

	t.Run("PATCH disables and re-enables a service", func(t *testing.T) {
		ctx.NextTest(t)

		createResp, err := edgeApi.Service.CreateService(&restservice.CreateServiceParams{
			Service: &rest_model.ServiceCreate{
				Name:               util.Ptr(eid.New()),
				EncryptionRequired: util.Ptr(true),
			},
		}, nil)
		ctx.Req.NoError(err)
		serviceId := createResp.Payload.Data.ID

		_, err = edgeApi.Service.PatchService(&restservice.PatchServiceParams{
			ID:      serviceId,
			Service: &rest_model.ServicePatch{Disabled: util.Ptr(true)},
		}, nil)
		ctx.Req.NoError(err)

		detailResp, err := edgeApi.Service.DetailService(&restservice.DetailServiceParams{ID: serviceId}, nil)
		ctx.Req.NoError(err)
		ctx.Req.True(detailResp.Payload.Data.Disabled, "PATCH with disabled=true should disable the service")

		_, err = edgeApi.Service.PatchService(&restservice.PatchServiceParams{
			ID:      serviceId,
			Service: &rest_model.ServicePatch{Disabled: util.Ptr(false)},
		}, nil)
		ctx.Req.NoError(err)

		detailResp, err = edgeApi.Service.DetailService(&restservice.DetailServiceParams{ID: serviceId}, nil)
		ctx.Req.NoError(err)
		ctx.Req.False(detailResp.Payload.Data.Disabled, "PATCH with disabled=false should re-enable the service")
	})

	t.Run("PATCH without disabled leaves the service disabled", func(t *testing.T) {
		ctx.NextTest(t)

		createResp, err := edgeApi.Service.CreateService(&restservice.CreateServiceParams{
			Service: &rest_model.ServiceCreate{
				Name:               util.Ptr(eid.New()),
				EncryptionRequired: util.Ptr(true),
				Disabled:           util.Ptr(true),
			},
		}, nil)
		ctx.Req.NoError(err)
		serviceId := createResp.Payload.Data.ID

		newName := eid.New()
		_, err = edgeApi.Service.PatchService(&restservice.PatchServiceParams{
			ID:      serviceId,
			Service: &rest_model.ServicePatch{Name: newName},
		}, nil)
		ctx.Req.NoError(err)

		detailResp, err := edgeApi.Service.DetailService(&restservice.DetailServiceParams{ID: serviceId}, nil)
		ctx.Req.NoError(err)
		ctx.Req.Equal(newName, *detailResp.Payload.Data.Name, "the PATCH should have renamed the service")
		ctx.Req.True(detailResp.Payload.Data.Disabled, "a PATCH that doesn't send disabled should leave it as it was")
	})

	t.Run("PUT without disabled re-enables the service", func(t *testing.T) {
		ctx.NextTest(t)

		createResp, err := edgeApi.Service.CreateService(&restservice.CreateServiceParams{
			Service: &rest_model.ServiceCreate{
				Name:               util.Ptr(eid.New()),
				EncryptionRequired: util.Ptr(true),
				Disabled:           util.Ptr(true),
			},
		}, nil)
		ctx.Req.NoError(err)
		serviceId := createResp.Payload.Data.ID

		_, err = edgeApi.Service.UpdateService(&restservice.UpdateServiceParams{
			ID: serviceId,
			Service: &rest_model.ServiceUpdate{
				Name:               util.Ptr(eid.New()),
				EncryptionRequired: true,
			},
		}, nil)
		ctx.Req.NoError(err)

		// A PUT replaces every field its body can carry, and disabled is one of them, so omitting it
		// means false. This is deliberate: services don't get an exception to PUT semantics.
		detailResp, err := edgeApi.Service.DetailService(&restservice.DetailServiceParams{ID: serviceId}, nil)
		ctx.Req.NoError(err)
		ctx.Req.False(detailResp.Payload.Data.Disabled, "a PUT that omits disabled should reset it to false")
	})

	t.Run("PUT with disabled disables the service", func(t *testing.T) {
		ctx.NextTest(t)

		createResp, err := edgeApi.Service.CreateService(&restservice.CreateServiceParams{
			Service: &rest_model.ServiceCreate{
				Name:               util.Ptr(eid.New()),
				EncryptionRequired: util.Ptr(true),
			},
		}, nil)
		ctx.Req.NoError(err)
		serviceId := createResp.Payload.Data.ID

		_, err = edgeApi.Service.UpdateService(&restservice.UpdateServiceParams{
			ID: serviceId,
			Service: &rest_model.ServiceUpdate{
				Name:               util.Ptr(eid.New()),
				EncryptionRequired: true,
				Disabled:           util.Ptr(true),
			},
		}, nil)
		ctx.Req.NoError(err)

		detailResp, err := edgeApi.Service.DetailService(&restservice.DetailServiceParams{ID: serviceId}, nil)
		ctx.Req.NoError(err)
		ctx.Req.True(detailResp.Payload.Data.Disabled)
	})

	t.Run("the disabled filter selects services by their flag", func(t *testing.T) {
		ctx.NextTest(t)

		prefix := "svc-disabled-" + eid.New() + "-"
		disabledResp, err := edgeApi.Service.CreateService(&restservice.CreateServiceParams{
			Service: &rest_model.ServiceCreate{
				Name:               util.Ptr(prefix + "disabled"),
				EncryptionRequired: util.Ptr(true),
				Disabled:           util.Ptr(true),
			},
		}, nil)
		ctx.Req.NoError(err)

		enabledResp, err := edgeApi.Service.CreateService(&restservice.CreateServiceParams{
			Service: &rest_model.ServiceCreate{
				Name:               util.Ptr(prefix + "enabled"),
				EncryptionRequired: util.Ptr(true),
			},
		}, nil)
		ctx.Req.NoError(err)

		listResp, err := edgeApi.Service.ListServices(&restservice.ListServicesParams{
			Filter: util.Ptr(fmt.Sprintf(`name contains "%s" and disabled = true`, prefix)),
		}, nil)
		ctx.Req.NoError(err)
		ctx.Req.Len(listResp.Payload.Data, 1)
		ctx.Req.Equal(disabledResp.Payload.Data.ID, *listResp.Payload.Data[0].ID)

		listResp, err = edgeApi.Service.ListServices(&restservice.ListServicesParams{
			Filter: util.Ptr(fmt.Sprintf(`name contains "%s" and disabled = false`, prefix)),
		}, nil)
		ctx.Req.NoError(err)
		ctx.Req.Len(listResp.Payload.Data, 1)
		ctx.Req.Equal(enabledResp.Payload.Data.ID, *listResp.Payload.Data[0].ID)
	})

	t.Run("fabric PUT and PATCH leave the service disabled", func(t *testing.T) {
		ctx.NextTest(t)

		createResp, err := edgeApi.Service.CreateService(&restservice.CreateServiceParams{
			Service: &rest_model.ServiceCreate{
				Name:               util.Ptr(eid.New()),
				EncryptionRequired: util.Ptr(true),
				Disabled:           util.Ptr(true),
			},
		}, nil)
		ctx.Req.NoError(err)
		serviceId := createResp.Payload.Data.ID

		_, err = fabricApi.Service.UpdateService(&fabricService.UpdateServiceParams{
			ID:      serviceId,
			Service: &fabricRestModel.ServiceUpdate{Name: util.Ptr(eid.New())},
		}, nil)
		ctx.Req.NoError(err)

		detailResp, err := edgeApi.Service.DetailService(&restservice.DetailServiceParams{ID: serviceId}, nil)
		ctx.Req.NoError(err)
		ctx.Req.True(detailResp.Payload.Data.Disabled, "the fabric API can't carry disabled, so its PUT should leave it as it was")

		_, err = fabricApi.Service.PatchService(&fabricService.PatchServiceParams{
			ID:      serviceId,
			Service: &fabricRestModel.ServicePatch{Name: eid.New()},
		}, nil)
		ctx.Req.NoError(err)

		detailResp, err = edgeApi.Service.DetailService(&restservice.DetailServiceParams{ID: serviceId}, nil)
		ctx.Req.NoError(err)
		ctx.Req.True(detailResp.Payload.Data.Disabled, "the fabric API can't carry disabled, so its PATCH should leave it as it was")
	})
}

// Test_ServiceDisabledClientApi checks that the client API hides a disabled service from identities
// whose policies grant it.
func Test_ServiceDisabledClientApi(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Teardown()
	ctx.StartServer()

	managementHelper := ctx.NewEdgeManagementApi(nil)
	_, err := managementHelper.Authenticate(ctx.NewAdminCredentials(), nil)
	ctx.Req.NoError(err)

	prefix := "svc-disabled-client-" + eid.New() + "-"
	serviceRole := prefix + "service"
	dialerRole := prefix + "dialer"
	hostRole := prefix + "host"

	_, err = managementHelper.CreateServicePolicy(rest_model.DialBindDial, s("#"+serviceRole), s("#"+dialerRole), nil)
	ctx.Req.NoError(err)
	_, err = managementHelper.CreateServicePolicy(rest_model.DialBindBind, s("#"+serviceRole), s("#"+hostRole), nil)
	ctx.Req.NoError(err)

	// The disabled service has an enabled twin under the same policies, so an identity that sees the
	// twin but not the disabled service is being filtered on the flag and not on policy.
	disabledResp, err := managementHelper.API.Service.CreateService(&restservice.CreateServiceParams{
		Service: &rest_model.ServiceCreate{
			Name:               util.Ptr(prefix + "disabled"),
			EncryptionRequired: util.Ptr(true),
			RoleAttributes:     s(serviceRole),
			Disabled:           util.Ptr(true),
		},
	}, nil)
	ctx.Req.NoError(err)
	disabledId := disabledResp.Payload.Data.ID

	enabledResp, err := managementHelper.API.Service.CreateService(&restservice.CreateServiceParams{
		Service: &rest_model.ServiceCreate{
			Name:               util.Ptr(prefix + "enabled"),
			EncryptionRequired: util.Ptr(true),
			RoleAttributes:     s(serviceRole),
		},
	}, nil)
	ctx.Req.NoError(err)
	enabledId := enabledResp.Payload.Data.ID

	_, dialAndBindClient, err := managementHelper.CreateAndAuthenticateClient(dialerRole, hostRole)
	ctx.Req.NoError(err)

	identityCases := []struct {
		name  string
		roles []string
	}{
		{name: "dial-only", roles: s(dialerRole)},
		{name: "bind-only", roles: s(hostRole)},
		{name: "dial and bind", roles: s(dialerRole, hostRole)},
	}

	for _, identityCase := range identityCases {
		t.Run("the service list of a "+identityCase.name+" identity omits the disabled service", func(t *testing.T) {
			ctx.NextTest(t)

			_, client, err := managementHelper.CreateAndAuthenticateClient(identityCase.roles...)
			ctx.Req.NoError(err)

			listResp, err := client.API.Service.ListServices(&clientService.ListServicesParams{
				Filter: util.Ptr(fmt.Sprintf(`name contains "%s"`, prefix)),
			}, nil)

			ctx.Req.NoError(err)
			ctx.Req.Len(listResp.Payload.Data, 1, "only the enabled service should be listed")
			ctx.Req.Equal(enabledId, *listResp.Payload.Data[0].ID)
			ctx.Req.Equal(int64(1), *listResp.Payload.Meta.Pagination.TotalCount, "the count should leave out the disabled service too")
		})
	}

	t.Run("the disabled service's detail is not found", func(t *testing.T) {
		ctx.NextTest(t)

		_, err := dialAndBindClient.API.Service.DetailService(&clientService.DetailServiceParams{ID: enabledId}, nil)
		ctx.Req.NoError(err, "the identity's policies should grant the enabled twin")

		_, err = dialAndBindClient.API.Service.DetailService(&clientService.DetailServiceParams{ID: disabledId}, nil)

		var notFound *clientService.DetailServiceNotFound
		ctx.Req.ErrorAs(err, &notFound)
	})

	t.Run("the disabled service's terminators are not found", func(t *testing.T) {
		ctx.NextTest(t)

		_, err := dialAndBindClient.API.Service.ListServiceTerminators(&clientService.ListServiceTerminatorsParams{ID: enabledId}, nil)
		ctx.Req.NoError(err, "the identity's policies should grant the enabled twin")

		_, err = dialAndBindClient.API.Service.ListServiceTerminators(&clientService.ListServiceTerminatorsParams{ID: disabledId}, nil)

		// The client spec declares no 404 for this operation, so it arrives as a generic APIError.
		var apiErr *runtime.APIError
		ctx.Req.ErrorAs(err, &apiErr)
		ctx.Req.Equal(http.StatusNotFound, apiErr.Code)
	})

	t.Run("the disabled service's edge routers are not found", func(t *testing.T) {
		ctx.NextTest(t)

		_, err := dialAndBindClient.API.Service.ListServiceEdgeRouters(&clientService.ListServiceEdgeRoutersParams{ID: enabledId}, nil)
		ctx.Req.NoError(err, "the identity's policies should grant the enabled twin")

		_, err = dialAndBindClient.API.Service.ListServiceEdgeRouters(&clientService.ListServiceEdgeRoutersParams{ID: disabledId}, nil)

		var notFound *clientService.ListServiceEdgeRoutersNotFound
		ctx.Req.ErrorAs(err, &notFound)
	})

	t.Run("re-enabling a service returns it to the service list", func(t *testing.T) {
		ctx.NextTest(t)

		name := "svc-reenabled-" + eid.New()
		createResp, err := managementHelper.API.Service.CreateService(&restservice.CreateServiceParams{
			Service: &rest_model.ServiceCreate{
				Name:               util.Ptr(name),
				EncryptionRequired: util.Ptr(true),
				RoleAttributes:     s(serviceRole),
				Disabled:           util.Ptr(true),
			},
		}, nil)
		ctx.Req.NoError(err)

		listResp, err := dialAndBindClient.API.Service.ListServices(&clientService.ListServicesParams{
			Filter: util.Ptr(fmt.Sprintf(`name = "%s"`, name)),
		}, nil)
		ctx.Req.NoError(err)
		ctx.Req.Empty(listResp.Payload.Data, "the service should be hidden while disabled")

		_, err = managementHelper.API.Service.PatchService(&restservice.PatchServiceParams{
			ID:      createResp.Payload.Data.ID,
			Service: &rest_model.ServicePatch{Disabled: util.Ptr(false)},
		}, nil)
		ctx.Req.NoError(err)

		listResp, err = dialAndBindClient.API.Service.ListServices(&clientService.ListServicesParams{
			Filter: util.Ptr(fmt.Sprintf(`name = "%s"`, name)),
		}, nil)
		ctx.Req.NoError(err)
		ctx.Req.Len(listResp.Payload.Data, 1, "the service should be listed once re-enabled")
	})

	t.Run("toggling disabled advances the service list change time", func(t *testing.T) {
		ctx.NextTest(t)

		// Service events reach the refresh map asynchronously, after their transaction commits. The
		// client gets access through a policy created last, so that policy's event is the only one
		// aimed at it, and waiting for it leaves nothing pending to move the change time later.
		togglePrefix := "svc-toggled-" + eid.New() + "-"
		toggleServiceRole := togglePrefix + "service"
		toggleDialerRole := togglePrefix + "dialer"

		_, client, err := managementHelper.CreateAndAuthenticateClient(toggleDialerRole)
		ctx.Req.NoError(err)

		updatesResp, err := client.API.CurrentAPISession.ListServiceUpdates(&clientCurrentApiSession.ListServiceUpdatesParams{}, nil)
		ctx.Req.NoError(err)
		beforeAccess := time.Time(*updatesResp.Payload.Data.LastChangeAt)

		createResp, err := managementHelper.API.Service.CreateService(&restservice.CreateServiceParams{
			Service: &rest_model.ServiceCreate{
				Name:               util.Ptr("svc-toggled-" + eid.New()),
				EncryptionRequired: util.Ptr(true),
				RoleAttributes:     s(toggleServiceRole),
			},
		}, nil)
		ctx.Req.NoError(err)
		serviceId := createResp.Payload.Data.ID

		_, err = managementHelper.CreateServicePolicy(rest_model.DialBindDial, s("#"+toggleServiceRole), s("#"+toggleDialerRole), nil)
		ctx.Req.NoError(err)

		ctx.Req.Eventually(func() bool {
			resp, err := client.API.CurrentAPISession.ListServiceUpdates(&clientCurrentApiSession.ListServiceUpdatesParams{}, nil)
			return err == nil && time.Time(*resp.Payload.Data.LastChangeAt).After(beforeAccess)
		}, 5*time.Second, 10*time.Millisecond, "gaining dial access should tell the client to refresh its service list")

		updatesResp, err = client.API.CurrentAPISession.ListServiceUpdates(&clientCurrentApiSession.ListServiceUpdatesParams{}, nil)
		ctx.Req.NoError(err)
		beforeDisable := time.Time(*updatesResp.Payload.Data.LastChangeAt)

		_, err = managementHelper.API.Service.PatchService(&restservice.PatchServiceParams{
			ID:      serviceId,
			Service: &rest_model.ServicePatch{Disabled: util.Ptr(true)},
		}, nil)
		ctx.Req.NoError(err)

		ctx.Req.Eventually(func() bool {
			resp, err := client.API.CurrentAPISession.ListServiceUpdates(&clientCurrentApiSession.ListServiceUpdatesParams{}, nil)
			return err == nil && time.Time(*resp.Payload.Data.LastChangeAt).After(beforeDisable)
		}, 5*time.Second, 10*time.Millisecond, "disabling the service should tell its dialers to refresh their service list")

		updatesResp, err = client.API.CurrentAPISession.ListServiceUpdates(&clientCurrentApiSession.ListServiceUpdatesParams{}, nil)
		ctx.Req.NoError(err)
		beforeEnable := time.Time(*updatesResp.Payload.Data.LastChangeAt)

		_, err = managementHelper.API.Service.PatchService(&restservice.PatchServiceParams{
			ID:      serviceId,
			Service: &rest_model.ServicePatch{Disabled: util.Ptr(false)},
		}, nil)
		ctx.Req.NoError(err)

		ctx.Req.Eventually(func() bool {
			resp, err := client.API.CurrentAPISession.ListServiceUpdates(&clientCurrentApiSession.ListServiceUpdatesParams{}, nil)
			return err == nil && time.Time(*resp.Payload.Data.LastChangeAt).After(beforeEnable)
		}, 5*time.Second, 10*time.Millisecond, "re-enabling the service should tell its dialers to refresh their service list")
	})
}

// Test_ServiceDisabledCreateGuards checks that the controller refuses to create sessions, circuits
// and terminators for a disabled service. Circuit and terminator creates go straight to the
// controller over a router's control channel, as a router that doesn't know about the flag would
// send them, with one subtest for each service loader the create handlers use. The identities
// involved have policy for the service, so the refusal comes from the flag alone.
func Test_ServiceDisabledCreateGuards(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Teardown()
	ctx.StartServer()
	ctx.RequireAdminManagementApiLogin()

	managementHelper := ctx.NewEdgeManagementApi(nil)
	_, err := managementHelper.Authenticate(ctx.NewAdminCredentials(), nil)
	ctx.Req.NoError(err)

	edgeRouter := ctx.CreateEnrollAndStartTunnelerEdgeRouter()
	ctrlCh := edgeRouter.GetNetworkControllers().AnyCtrlChannel()
	ctx.Req.NotNil(ctrlCh)
	routerIdentityRole := "@" + edgeRouter.GetRouterId().Token

	prefix := "svc-disabled-guard-" + eid.New() + "-"
	serviceRole := prefix + "service"
	dialerRole := prefix + "dialer"
	hostRole := prefix + "host"

	_, err = managementHelper.CreateEdgeRouterPolicy(s("#all"), s("#all"))
	ctx.Req.NoError(err)
	_, err = managementHelper.CreateServiceEdgeRouterPolicy(s("#all"), s("#all"))
	ctx.Req.NoError(err)
	_, err = managementHelper.CreateServicePolicy(rest_model.DialBindDial, s("#"+serviceRole), s("#"+dialerRole), nil)
	ctx.Req.NoError(err)
	_, err = managementHelper.CreateServicePolicy(rest_model.DialBindBind, s("#"+serviceRole), s("#"+hostRole), nil)
	ctx.Req.NoError(err)
	_, err = managementHelper.CreateServicePolicy(rest_model.DialBindDial, s("#"+serviceRole), s(routerIdentityRole), nil)
	ctx.Req.NoError(err)
	_, err = managementHelper.CreateServicePolicy(rest_model.DialBindBind, s("#"+serviceRole), s(routerIdentityRole), nil)
	ctx.Req.NoError(err)

	dialerIdentity, dialerClient, err := managementHelper.CreateAndAuthenticateClient(dialerRole)
	ctx.Req.NoError(err)
	_, hostClient, err := managementHelper.CreateAndAuthenticateClient(hostRole)
	ctx.Req.NoError(err)

	// requireInvalidServiceReply checks that an error reply refuses with InvalidService and the
	// default retry hint.
	requireInvalidServiceReply := func(reply *channel.Message) {
		ctx.Req.Equal(int32(edge_ctrl_pb.ContentType_ErrorType), reply.ContentType, "expected an error reply")
		code, _ := reply.GetUint32Header(edge.ErrorCodeHeader)
		ctx.Req.Equal(uint32(edge.ErrorCodeInvalidService), code, "unexpected error code, message was: %s", string(reply.Body))
		hint, found := reply.GetUint32Header(ctrl_msg.ErrorRetryHintHeader)
		ctx.Req.True(found, "the error reply should carry a retry hint")
		ctx.Req.Equal(uint32(edge.RetryDefault), hint, "the refusal must not be marked final")
	}

	t.Run("session create refuses a disabled service", func(t *testing.T) {
		ctx.NextTest(t)

		createResp, err := managementHelper.API.Service.CreateService(&restservice.CreateServiceParams{
			Service: &rest_model.ServiceCreate{
				Name:               util.Ptr(prefix + eid.New()),
				EncryptionRequired: util.Ptr(true),
				RoleAttributes:     s(serviceRole),
			},
		}, nil)
		ctx.Req.NoError(err)
		serviceId := createResp.Payload.Data.ID

		_, err = dialerClient.API.Session.CreateSession(&clientSession.CreateSessionParams{
			Session: &rest_model.SessionCreate{ServiceID: serviceId, Type: rest_model.DialBindDial},
		}, nil)
		ctx.Req.NoError(err, "a session should be granted while the service is enabled")

		_, err = managementHelper.API.Service.PatchService(&restservice.PatchServiceParams{
			ID:      serviceId,
			Service: &rest_model.ServicePatch{Disabled: util.Ptr(true)},
		}, nil)
		ctx.Req.NoError(err)

		_, err = dialerClient.API.Session.CreateSession(&clientSession.CreateSessionParams{
			Session: &rest_model.SessionCreate{ServiceID: serviceId, Type: rest_model.DialBindDial},
		}, nil)

		var notFound *clientSession.CreateSessionNotFound
		ctx.Req.ErrorAs(err, &notFound)
	})

	// The session-based handlers need a session, which can't be created for a disabled service, so
	// these subtests create it first and disable the service after, as happens to a client holding
	// a session when an administrator disables the service.
	t.Run("create circuit v2 with a session refuses a disabled service", func(t *testing.T) {
		ctx.NextTest(t)

		createResp, err := managementHelper.API.Service.CreateService(&restservice.CreateServiceParams{
			Service: &rest_model.ServiceCreate{
				Name:               util.Ptr(prefix + eid.New()),
				EncryptionRequired: util.Ptr(true),
				RoleAttributes:     s(serviceRole),
			},
		}, nil)
		ctx.Req.NoError(err)
		serviceId := createResp.Payload.Data.ID

		sessionResp, err := dialerClient.API.Session.CreateSession(&clientSession.CreateSessionParams{
			Session: &rest_model.SessionCreate{ServiceID: serviceId, Type: rest_model.DialBindDial},
		}, nil)
		ctx.Req.NoError(err)

		_, err = managementHelper.API.Service.PatchService(&restservice.PatchServiceParams{
			ID:      serviceId,
			Service: &rest_model.ServicePatch{Disabled: util.Ptr(true)},
		}, nil)
		ctx.Req.NoError(err)

		request := &ctrl_msg.CreateCircuitV2Request{
			ApiSessionToken: string(dialerClient.GetCurrentApiSession().GetToken()),
			SessionToken:    *sessionResp.Payload.Data.Token,
			PeerData:        map[uint32][]byte{},
		}
		reply, err := request.ToMessage().WithTimeout(5 * time.Second).SendForReply(ctrlCh.GetDefaultSender())

		ctx.Req.NoError(err)
		requireInvalidServiceReply(reply)
	})

	t.Run("create terminator v2 with a session refuses a disabled service", func(t *testing.T) {
		ctx.NextTest(t)

		createResp, err := managementHelper.API.Service.CreateService(&restservice.CreateServiceParams{
			Service: &rest_model.ServiceCreate{
				Name:               util.Ptr(prefix + eid.New()),
				EncryptionRequired: util.Ptr(true),
				RoleAttributes:     s(serviceRole),
			},
		}, nil)
		ctx.Req.NoError(err)
		serviceId := createResp.Payload.Data.ID

		sessionResp, err := hostClient.API.Session.CreateSession(&clientSession.CreateSessionParams{
			Session: &rest_model.SessionCreate{ServiceID: serviceId, Type: rest_model.DialBindBind},
		}, nil)
		ctx.Req.NoError(err)

		_, err = managementHelper.API.Service.PatchService(&restservice.PatchServiceParams{
			ID:      serviceId,
			Service: &rest_model.ServicePatch{Disabled: util.Ptr(true)},
		}, nil)
		ctx.Req.NoError(err)

		request := &edge_ctrl_pb.CreateTerminatorV2Request{
			Address:         eid.New(),
			ApiSessionToken: string(hostClient.GetCurrentApiSession().GetToken()),
			SessionToken:    *sessionResp.Payload.Data.Token,
			PeerData:        map[uint32][]byte{},
		}
		reply, err := protobufs.MarshalTyped(request).WithTimeout(5 * time.Second).SendForReply(ctrlCh.GetDefaultSender())

		ctx.Req.NoError(err)
		ctx.Req.Equal(int32(edge_ctrl_pb.ContentType_CreateTerminatorV2ResponseType), reply.ContentType)
		response := &edge_ctrl_pb.CreateTerminatorV2Response{}
		ctx.Req.NoError(proto.Unmarshal(reply.Body, response))
		ctx.Req.Equal(uint32(edge.ErrorCodeInvalidService), response.ErrorCode, "unexpected error code, message was: %s", response.Msg)
		ctx.Req.Equal(uint32(edge.RetryDefault), response.RetryHint, "the refusal must not be marked final")

		terminators, err := managementHelper.API.Terminator.ListTerminators(&managementTerminator.ListTerminatorsParams{
			Filter: util.Ptr(fmt.Sprintf(`service = "%s"`, serviceId)),
		}, nil)
		ctx.Req.NoError(err)
		ctx.Req.Empty(terminators.Payload.Data, "no terminator should have been created")
	})

	t.Run("create circuit v3 refuses a disabled service", func(t *testing.T) {
		ctx.NextTest(t)

		createResp, err := managementHelper.API.Service.CreateService(&restservice.CreateServiceParams{
			Service: &rest_model.ServiceCreate{
				Name:               util.Ptr(prefix + eid.New()),
				EncryptionRequired: util.Ptr(true),
				RoleAttributes:     s(serviceRole),
				Disabled:           util.Ptr(true),
			},
		}, nil)
		ctx.Req.NoError(err)

		request := &ctrl_msg.CreateCircuitV3Request{
			IdentityId:      *dialerIdentity.ID,
			ServiceId:       createResp.Payload.Data.ID,
			ApiSessionToken: string(dialerClient.GetCurrentApiSession().GetToken()),
			PeerData:        map[uint32][]byte{},
		}
		reply, err := request.ToMessage().WithTimeout(5 * time.Second).SendForReply(ctrlCh.GetDefaultSender())

		ctx.Req.NoError(err)
		requireInvalidServiceReply(reply)
	})

	t.Run("create tunnel circuit v2 refuses a disabled service", func(t *testing.T) {
		ctx.NextTest(t)

		name := prefix + eid.New()
		_, err := managementHelper.API.Service.CreateService(&restservice.CreateServiceParams{
			Service: &rest_model.ServiceCreate{
				Name:               util.Ptr(name),
				EncryptionRequired: util.Ptr(true),
				RoleAttributes:     s(serviceRole),
				Disabled:           util.Ptr(true),
			},
		}, nil)
		ctx.Req.NoError(err)

		request := &edge_ctrl_pb.CreateTunnelCircuitV2Request{ServiceName: name}
		reply, err := protobufs.MarshalTyped(request).WithTimeout(5 * time.Second).SendForReply(ctrlCh.GetDefaultSender())

		ctx.Req.NoError(err)
		requireInvalidServiceReply(reply)
	})

	t.Run("create tunnel terminator v2 refuses a disabled service", func(t *testing.T) {
		ctx.NextTest(t)

		createResp, err := managementHelper.API.Service.CreateService(&restservice.CreateServiceParams{
			Service: &rest_model.ServiceCreate{
				Name:               util.Ptr(prefix + eid.New()),
				EncryptionRequired: util.Ptr(true),
				RoleAttributes:     s(serviceRole),
				Disabled:           util.Ptr(true),
			},
		}, nil)
		ctx.Req.NoError(err)
		serviceId := createResp.Payload.Data.ID

		request := &edge_ctrl_pb.CreateTunnelTerminatorRequestV2{
			ServiceId: serviceId,
			Address:   eid.New(),
			PeerData:  map[uint32][]byte{},
		}
		reply, err := protobufs.MarshalTyped(request).WithTimeout(5 * time.Second).SendForReply(ctrlCh.GetDefaultSender())

		ctx.Req.NoError(err)
		ctx.Req.Equal(int32(edge_ctrl_pb.ContentType_CreateTunnelTerminatorResponseV2Type), reply.ContentType)
		response := &edge_ctrl_pb.CreateTunnelTerminatorResponseV2{}
		ctx.Req.NoError(proto.Unmarshal(reply.Body, response))
		ctx.Req.Equal(uint32(edge.ErrorCodeInvalidService), response.ErrorCode, "unexpected error code, message was: %s", response.Msg)
		ctx.Req.Equal(uint32(edge.RetryDefault), response.RetryHint, "the refusal must not be marked final")

		terminators, err := managementHelper.API.Terminator.ListTerminators(&managementTerminator.ListTerminatorsParams{
			Filter: util.Ptr(fmt.Sprintf(`service = "%s"`, serviceId)),
		}, nil)
		ctx.Req.NoError(err)
		ctx.Req.Empty(terminators.Payload.Data, "no terminator should have been created")
	})
}

// Test_ServiceDisabledRouterDataModel checks that the disabled flag reaches a router's data model,
// where it drops the service from a subscribed identity's service list until it is re-enabled, and
// that the controller's and router's data models still validate while the service is disabled.
func Test_ServiceDisabledRouterDataModel(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Teardown()
	ctx.StartServer()
	ctx.RequireAdminManagementApiLogin()

	managementHelper := ctx.NewEdgeManagementApi(nil)
	_, err := managementHelper.Authenticate(ctx.NewAdminCredentials(), nil)
	ctx.Req.NoError(err)

	edgeRouter := ctx.CreateEnrollAndStartHAEdgeRouter()
	routerId := edgeRouter.GetRouterId().Token
	broker := ctx.EdgeController.AppEnv.Broker

	prefix := "svc-disabled-rdm-" + eid.New() + "-"
	serviceRole := prefix + "service"
	dialerRole := prefix + "dialer"

	_, err = managementHelper.CreateServicePolicy(rest_model.DialBindDial, s("#"+serviceRole), s("#"+dialerRole), nil)
	ctx.Req.NoError(err)

	dialerLoc, err := managementHelper.CreateIdentity(prefix+"dialer", false, dialerRole)
	ctx.Req.NoError(err)
	dialerId := dialerLoc.ID

	sub := newTestSubscriber(ctx)
	edgeRouter.GetRouterDataModel().SubscribeToIdentityChanges(dialerId, sub, false)
	sub.getNextIdentityEvent(common.IdentityFullState)

	createResp, err := managementHelper.API.Service.CreateService(&restservice.CreateServiceParams{
		Service: &rest_model.ServiceCreate{
			Name:               util.Ptr(prefix + eid.New()),
			EncryptionRequired: util.Ptr(true),
			RoleAttributes:     s(serviceRole),
		},
	}, nil)
	ctx.Req.NoError(err)
	serviceId := createResp.Payload.Data.ID

	svcEvent := sub.getNextServiceEvent(common.ServiceAccessGainedEvent)
	ctx.Req.Equal(serviceId, svcEvent.service.Service.Id)

	t.Run("disabling the service drops it from the identity's service list", func(t *testing.T) {
		ctx.NextTest(t)

		_, err := managementHelper.API.Service.PatchService(&restservice.PatchServiceParams{
			ID:      serviceId,
			Service: &rest_model.ServicePatch{Disabled: util.Ptr(true)},
		}, nil)
		ctx.Req.NoError(err)

		svcEvent := sub.getNextServiceEvent(common.ServiceAccessLostEvent)
		ctx.Req.Equal(serviceId, svcEvent.service.Service.Id)
		ctx.Req.NotContains(svcEvent.state.Services, serviceId)

		service, found := edgeRouter.GetRouterDataModel().Services.Get(serviceId)
		ctx.Req.True(found, "a disabled service should stay in the router's data model")
		ctx.Req.True(service.Disabled)

		t.Run("data models validate while the service is disabled", func(t *testing.T) {
			ctx.NextTest(t)

			ctx.Req.Empty(broker.ValidateRouterDataModel(), "the controller's data model should match its store")

			ctx.Req.EventuallyWithT(func(c *assert.CollectT) {
				diffs, err := edgeRouter.DataModelDiffs(broker.GetRouterDataModel().GetDataStateForRouter(routerId))
				assert.NoError(c, err)
				assert.Empty(c, diffs)
			}, 5*time.Second, 50*time.Millisecond, "the router's data model should match the controller's")
		})

		t.Run("controller validation reports a disabled flag that doesn't match the store", func(t *testing.T) {
			ctx.NextTest(t)

			sender := broker.GetRouterDataModel()
			stored, found := sender.Services.Get(serviceId)
			ctx.Req.True(found)

			drifted := proto.Clone(stored).(*edge_ctrl_pb.DataState_Service)
			drifted.Disabled = false
			sender.Services.Set(serviceId, drifted)
			errs := broker.ValidateRouterDataModel()
			sender.Services.Set(serviceId, stored)

			ctx.Req.Len(errs, 1)
			ctx.Req.ErrorContains(errs[0], "disabled")
		})

		t.Run("re-enabling the service restores it to the identity's service list", func(t *testing.T) {
			ctx.NextTest(t)

			_, err := managementHelper.API.Service.PatchService(&restservice.PatchServiceParams{
				ID:      serviceId,
				Service: &rest_model.ServicePatch{Disabled: util.Ptr(false)},
			}, nil)
			ctx.Req.NoError(err)

			svcEvent := sub.getNextServiceEvent(common.ServiceAccessGainedEvent)
			ctx.Req.Equal(serviceId, svcEvent.service.Service.Id)
			ctx.Req.Contains(svcEvent.state.Services, serviceId)

			service, found := edgeRouter.GetRouterDataModel().Services.Get(serviceId)
			ctx.Req.True(found)
			ctx.Req.False(service.Disabled)
		})
	})
}
