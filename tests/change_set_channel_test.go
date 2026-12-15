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
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/michaelquigley/pfxlog"
	"github.com/openziti/channel/v5"
	"github.com/openziti/channel/v5/protobufs"
	"github.com/openziti/edge-api/rest_model"
	"github.com/openziti/foundation/v2/errorz"
	"github.com/openziti/metrics"
	"github.com/openziti/ziti/v2/common/eid"
	"github.com/openziti/ziti/v2/common/pb/mgmt_pb"
	"github.com/openziti/ziti/v2/controller/api"
	"github.com/openziti/ziti/v2/controller/apierror"
	"github.com/openziti/ziti/v2/controller/config"
	"github.com/openziti/ziti/v2/controller/handler_mgmt"
	"github.com/openziti/ziti/v2/controller/permissions"
	"google.golang.org/protobuf/proto"
)

func Test_ChangeSetChannel(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Teardown()
	ctx.StartServer()
	ctx.RequireAdminManagementApiLogin()

	admin := ctx.NewEdgeManagementApi(nil)
	_, err := admin.Authenticate(ctx.NewAdminCredentials(), nil)
	ctx.Req.NoError(err)

	stream, err := newChangeSetStream(ctx)
	ctx.Req.NoError(err)
	defer func() { _ = stream.Close() }()

	t.Run("a streamed change set applies like the same changes over HTTP", func(t *testing.T) {
		ctx.testContextChanged(t)
		streamed, posted := "cs-"+eid.New(), "cs-"+eid.New()

		id, err := stream.Start("")
		ctx.Req.NoError(err)
		ctx.Req.NoError(stream.Change(id, serviceCreateChange("svc", streamed)))
		ctx.Req.NoError(stream.Change(id, servicePolicyCreateChange("pol", streamed, rest_model.DialBindDial, "clients", "@${svc}")))
		streamedResults, err := stream.Complete(id, 2)
		ctx.Req.NoError(err)

		postedResults, err := admin.CreateChangeSet(
			serviceCreateChange("svc", posted),
			servicePolicyCreateChange("pol", posted, rest_model.DialBindDial, "clients", "@${svc}"),
		)
		ctx.Req.NoError(err)

		ctx.Req.Len(streamedResults, len(postedResults))
		for i, result := range streamedResults {
			ctx.Req.Equal(postedResults[i].ReferenceID, result.ReferenceId, "results come back in change order with their labels")
			ctx.Req.NotEmpty(result.Id)
		}
		service, err := ctx.EdgeController.AppEnv.Managers.Service.Read(streamedResults[0].Id)
		ctx.Req.NoError(err)
		ctx.Req.Equal(streamed, service.Name)
		policy, err := ctx.EdgeController.AppEnv.Managers.ServicePolicy.Read(streamedResults[1].Id)
		ctx.Req.NoError(err)
		ctx.Req.Equal([]string{"@" + service.Id}, policy.ServiceRoles, "the reference resolved to the streamed service")
	})

	t.Run("a failing change aborts the change set and later changes are dropped", func(t *testing.T) {
		ctx.testContextChanged(t)
		name := "cs-" + eid.New()

		id, err := stream.Start("")
		ctx.Req.NoError(err)
		ctx.Req.NoError(stream.Change(id, serviceCreateChange("svc", name)))
		ctx.Req.NoError(stream.Change(id, servicePolicyCreateChange("pol", name, rest_model.DialBindDial, "clients", "@${svc}", "@${nope}")))

		aborted := stream.requireAborted(ctx, id)
		apiErr := decodeChannelApiError(aborted.Error)
		ctx.Req.True(strings.HasPrefix(apiErr.Message, "change 1 (pol): "), "the notification names the change and its label: %s", apiErr.Message)
		ctx.Req.NotNil(apiErr.Cause)
		ctx.Req.Equal("serviceRoles", apiErr.Cause.Field)
		ctx.Req.Contains(apiErr.Cause.Reason, `"nope"`)

		// the client has been told to stop; a straggler is dropped without a second notification
		ctx.Req.NoError(stream.Change(id, serviceCreateChange("late", name+"-late")))
		_, err = stream.Complete(id, 3)
		var completeErr *channelApiError
		ctx.Req.True(errors.As(err, &completeErr), "got %T: %v", err, err)
		ctx.Req.Equal(apiErr.Message, completeErr.Message, "Complete reports the error the notification carried")
		ctx.Req.Equal(apiErr.Cause.Field, completeErr.Cause.Field)
		select {
		case extra := <-stream.Aborted:
			ctx.Req.Fail("a dropped change must not produce a second notification", "got %s", extra.Error)
		case <-time.After(100 * time.Millisecond):
		}

		services, err := admin.ListServicesByFilter(fmt.Sprintf(`name contains "%s"`, name))
		ctx.Req.NoError(err)
		ctx.Req.Empty(services, "nothing from the aborted change set is written")
	})

	t.Run("a change with a stale id is dropped", func(t *testing.T) {
		ctx.testContextChanged(t)
		name, stale := "cs-"+eid.New(), "cs-"+eid.New()

		id, err := stream.Start("")
		ctx.Req.NoError(err)
		ctx.Req.NoError(stream.Change("not-"+id, serviceCreateChange("stale", stale)))
		ctx.Req.NoError(stream.Change(id, serviceCreateChange("svc", name)))
		results, err := stream.Complete(id, 1)

		ctx.Req.NoError(err, "the stale change does not count against the declared count")
		ctx.Req.Len(results, 1)
		ctx.Req.Equal("svc", results[0].ReferenceId)
		services, err := admin.ListServicesByFilter(fmt.Sprintf(`name="%s"`, stale))
		ctx.Req.NoError(err)
		ctx.Req.Empty(services, "the stale change was dropped, not applied")
	})

	t.Run("a declared count that disagrees with the changes received aborts", func(t *testing.T) {
		ctx.testContextChanged(t)
		name := "cs-" + eid.New()

		id, err := stream.Start("")
		ctx.Req.NoError(err)
		ctx.Req.NoError(stream.Change(id, serviceCreateChange("a", name+"-a")))
		ctx.Req.NoError(stream.Change(id, serviceCreateChange("b", name+"-b")))
		_, err = stream.Complete(id, 3)

		var apiErr *channelApiError
		ctx.Req.True(errors.As(err, &apiErr), "got %T: %v", err, err)
		ctx.Req.NotNil(apiErr.Cause)
		ctx.Req.Equal("changeCount", apiErr.Cause.Field)
		ctx.Req.Contains(apiErr.Cause.Reason, "2 changes were received, 3 were declared")
		services, err := admin.ListServicesByFilter(fmt.Sprintf(`name contains "%s"`, name))
		ctx.Req.NoError(err)
		ctx.Req.Empty(services, "a change set with a lost tail must not commit as a shorter one")

		t.Run("and the connection is free for the next change set", func(t *testing.T) {
			ctx.testContextChanged(t)

			next, err := stream.Start("")

			ctx.Req.NoError(err)
			ctx.Req.NoError(stream.Abort(next))
		})
	})

	t.Run("a second start while a change set is open is refused", func(t *testing.T) {
		ctx.testContextChanged(t)

		id, err := stream.Start("")
		ctx.Req.NoError(err)
		_, err = stream.Start("")

		var apiErr *channelApiError
		ctx.Req.True(errors.As(err, &apiErr), "got %T: %v", err, err)
		ctx.Req.NotNil(apiErr.Cause)
		ctx.Req.Equal("changeSetId", apiErr.Cause.Field)
		ctx.Req.Equal(id, apiErr.Cause.Value, "the open change set is named")

		t.Run("until it is aborted", func(t *testing.T) {
			ctx.testContextChanged(t)
			ctx.Req.NoError(stream.Abort(id))

			next, err := stream.Start("")

			ctx.Req.NoError(err)
			ctx.Req.NotEqual(id, next)
			ctx.Req.NoError(stream.Abort(next))
		})
	})

	t.Run("the idle timeout aborts with a notification and frees the connection", func(t *testing.T) {
		ctx.testContextChanged(t)
		cfg := ctx.EdgeController.AppEnv.GetConfig()
		cfg.ChangeSets.IdleTimeout = 200 * time.Millisecond
		defer func() { cfg.ChangeSets.IdleTimeout = config.DefaultChangeSetIdleTimeout }()

		id, err := stream.Start("")
		ctx.Req.NoError(err)

		aborted := stream.requireAborted(ctx, id)
		apiErr := decodeChannelApiError(aborted.Error)
		ctx.Req.NotNil(apiErr.Cause)
		ctx.Req.Equal("changeSetId", apiErr.Cause.Field)
		ctx.Req.Contains(apiErr.Cause.Reason, "no message received for 200ms")
		_, err = stream.Complete(id, 0)
		var completeErr *channelApiError
		ctx.Req.True(errors.As(err, &completeErr), "got %T: %v", err, err)
		ctx.Req.Equal(apiErr.Cause.Reason, completeErr.Cause.Reason, "Complete reports the timeout the notification carried")

		t.Run("and a new change set can start", func(t *testing.T) {
			ctx.testContextChanged(t)
			cfg.ChangeSets.IdleTimeout = config.DefaultChangeSetIdleTimeout

			next, err := stream.Start("")

			ctx.Req.NoError(err)
			ctx.Req.NoError(stream.Abort(next))
		})
	})

	t.Run("closing the channel frees the open change set", func(t *testing.T) {
		ctx.testContextChanged(t)
		// an abort is fire and forget, so a reply-bearing request first: everything sent earlier on
		// the connection has been handled once it returns, and the gauge baseline is settled
		_, err := stream.Complete("", 0)
		ctx.Req.Error(err)
		gauge := ctx.EdgeController.AppEnv.GetMetricsRegistry().Gauge(handler_mgmt.OpenChangeSetsGauge)
		before := gauge.Value()
		other, err := newChangeSetStream(ctx)
		ctx.Req.NoError(err)
		_, err = other.Start("")
		ctx.Req.NoError(err)
		ctx.Req.Equal(before+1, gauge.Value(), "a started change set is counted open")

		ctx.Req.NoError(other.Close())

		ctx.Req.Equal(before, awaitGaugeValue(gauge, before), "the change set open on the closed connection is discarded")
	})

	t.Run("changes sent back to back are collected in wire order", func(t *testing.T) {
		ctx.testContextChanged(t)
		prefix := "cs-" + eid.New() + "-"
		const pairs = 100

		id, err := stream.Start("")
		ctx.Req.NoError(err)
		// each patch depends on the create just before it, so a handler that runs messages
		// concurrently fails on an undeclared label somewhere in the burst
		for i := 0; i < pairs; i++ {
			label := fmt.Sprintf("svc%d", i)
			ctx.Req.NoError(stream.Change(id, serviceCreateChange(label, fmt.Sprintf("%s%d", prefix, i))))
			ctx.Req.NoError(stream.Change(id, &rest_model.ChangeSetChange{
				EntityType: ToPtr(rest_model.ChangeSetEntityTypeService),
				Action:     ToPtr(rest_model.ChangeSetActionPatch),
				ID:         "${" + label + "}",
				Body:       &rest_model.ServicePatch{Name: fmt.Sprintf("%s%d-patched", prefix, i)},
			}))
		}
		results, err := stream.Complete(id, 2*pairs)

		ctx.Req.NoError(err)
		ctx.Req.Len(results, 2*pairs)
		last, err := ctx.EdgeController.AppEnv.Managers.Service.Read(results[2*pairs-1].Id)
		ctx.Req.NoError(err)
		ctx.Req.Equal(fmt.Sprintf("%s%d-patched", prefix, pairs-1), last.Name, "the patch applied after the create it targets")
	})

	t.Run("the body limit is counted across the changes of one change set", func(t *testing.T) {
		ctx.testContextChanged(t)
		cfg := ctx.EdgeController.AppEnv.GetConfig()
		cfg.ChangeSets.MaxBodySize = 300
		defer func() { cfg.ChangeSets.MaxBodySize = api.MaxRequestBodySize }()
		prefix := "cs-" + eid.New() + "-"

		id, err := stream.Start("")
		ctx.Req.NoError(err)
		// each change is well under the limit on its own; together they pass it
		for i := 0; i < 5; i++ {
			ctx.Req.NoError(stream.Change(id, serviceCreateChange(fmt.Sprintf("s%d", i), fmt.Sprintf("%s%d", prefix, i))))
		}

		aborted := stream.requireAborted(ctx, id)
		apiErr := decodeChannelApiError(aborted.Error)
		ctx.Req.Equal(apierror.RequestEntityTooLargeCode, apiErr.Code)
		ctx.Req.True(strings.HasPrefix(apiErr.Message, "change "), "the change that passed the limit is named: %s", apiErr.Message)
		_, err = stream.Complete(id, 5)
		var completeErr *channelApiError
		ctx.Req.True(errors.As(err, &completeErr), "got %T: %v", err, err)
		ctx.Req.Equal(apierror.RequestEntityTooLargeCode, completeErr.Code)
		services, err := admin.ListServicesByFilter(fmt.Sprintf(`name contains "%s"`, prefix))
		ctx.Req.NoError(err)
		ctx.Req.Empty(services)
	})

	t.Run("a change set body limit below the HTTP body limit does not lower the read limit", func(t *testing.T) {
		ctx.testContextChanged(t)
		cfg := ctx.EdgeController.AppEnv.GetConfig()
		cfg.ChangeSets.MaxBodySize = 1024
		defer func() { cfg.ChangeSets.MaxBodySize = api.MaxRequestBodySize }()
		// the read limit is set when the connection is upgraded, from the configuration at that moment
		other, err := newChangeSetStream(ctx)
		ctx.Req.NoError(err)
		defer func() { _ = other.Close() }()
		id, err := other.Start("")
		ctx.Req.NoError(err)

		ctx.Req.NoError(other.ChangeJson(id, bytes.Repeat([]byte("x"), 100*1024)))

		aborted := other.requireAborted(ctx, id)
		ctx.Req.Equal(apierror.RequestEntityTooLargeCode, decodeChannelApiError(aborted.Error).Code)
		_, err = other.Start("")
		ctx.Req.NoError(err, "the change was read and refused, and the connection is still open")
	})

	t.Run("the change limit applies to a streamed change set", func(t *testing.T) {
		ctx.testContextChanged(t)
		cfg := ctx.EdgeController.AppEnv.GetConfig()
		cfg.ChangeSets.MaxChanges = 1
		defer func() { cfg.ChangeSets.MaxChanges = 0 }()
		name := "cs-" + eid.New()

		id, err := stream.Start("")
		ctx.Req.NoError(err)
		ctx.Req.NoError(stream.Change(id, serviceCreateChange("a", name+"-a")))
		ctx.Req.NoError(stream.Change(id, serviceCreateChange("b", name+"-b")))

		aborted := stream.requireAborted(ctx, id)
		apiErr := decodeChannelApiError(aborted.Error)
		ctx.Req.NotNil(apiErr.Cause)
		ctx.Req.Equal("changes", apiErr.Cause.Field)
		ctx.Req.Contains(apiErr.Cause.Reason, "maximum is 1")
		_, err = stream.Complete(id, 2)
		ctx.Req.Error(err)
		services, err := admin.ListServicesByFilter(fmt.Sprintf(`name contains "%s"`, name))
		ctx.Req.NoError(err)
		ctx.Req.Empty(services)
	})

	t.Run("a change that is not valid JSON is reported as that change", func(t *testing.T) {
		ctx.testContextChanged(t)

		id, err := stream.Start("")
		ctx.Req.NoError(err)
		ctx.Req.NoError(stream.ChangeJson(id, []byte(`{"action": "create", "entityType": `)))

		aborted := stream.requireAborted(ctx, id)
		apiErr := decodeChannelApiError(aborted.Error)
		ctx.Req.Equal(apierror.CouldNotParseBodyCode, apiErr.Code)
		ctx.Req.True(strings.HasPrefix(apiErr.Message, "change 0: "), "got %s", apiErr.Message)
		_, err = stream.Complete(id, 1)
		ctx.Req.Error(err)
	})

	t.Run("a start after the session is gone is refused and the connection is closed", func(t *testing.T) {
		ctx.testContextChanged(t)
		sess, err := ctx.AdminAuthenticator.AuthenticateManagementApi(ctx)
		ctx.Req.NoError(err)
		other, err := newChangeSetStreamWithToken(ctx, *sess.AuthResponse.Token)
		ctx.Req.NoError(err)
		id, err := other.Start("")
		ctx.Req.NoError(err, "the connection is authorized while its session lives")
		ctx.Req.NoError(other.Abort(id))
		resp := ctx.AdminManagementSession.deleteEntityOfType("api-sessions", *sess.AuthResponse.ID)
		ctx.Req.Equal(http.StatusOK, resp.StatusCode(), string(resp.Body()))

		_, err = other.Start("")

		var apiErr *channelApiError
		ctx.Req.True(errors.As(err, &apiErr), "got %T: %v", err, err)
		ctx.Req.Equal(errorz.UnauthorizedCode, apiErr.Code)
		other.requireClosed(ctx)
	})

	t.Run("a complete after the caller loses admission is refused and nothing is written", func(t *testing.T) {
		ctx.testContextChanged(t)
		identity, auth := ctx.AdminManagementSession.requireCreateIdentityWithUpdbEnrollment(eid.New(), eid.New(), true)
		sess, err := auth.AuthenticateManagementApi(ctx)
		ctx.Req.NoError(err)
		other, err := newChangeSetStreamWithToken(ctx, *sess.AuthResponse.Token)
		ctx.Req.NoError(err)
		name := "cs-" + eid.New()
		id, err := other.Start("")
		ctx.Req.NoError(err)
		ctx.Req.NoError(other.Change(id, serviceCreateChange("svc", name)))
		_, err = admin.PatchIdentity(identity.Id, &rest_model.IdentityPatch{IsAdmin: ToPtr(false)})
		ctx.Req.NoError(err)

		_, err = other.Complete(id, 1)

		var apiErr *channelApiError
		ctx.Req.True(errors.As(err, &apiErr), "got %T: %v", err, err)
		ctx.Req.Equal(errorz.UnauthorizedCode, apiErr.Code)
		other.requireClosed(ctx)
		services, err := admin.ListServicesByFilter(fmt.Sprintf(`name = "%s"`, name))
		ctx.Req.NoError(err)
		ctx.Req.Empty(services)
	})

	t.Run("a start that does not decode is answered and closes the connection", func(t *testing.T) {
		ctx.testContextChanged(t)
		gauge := ctx.EdgeController.AppEnv.GetMetricsRegistry().Gauge(handler_mgmt.OpenChangeSetsGauge)
		before := gauge.Value()
		other, err := newChangeSetStream(ctx)
		ctx.Req.NoError(err)
		_, err = other.Start("")
		ctx.Req.NoError(err)

		reply, err := other.RequestUndecodable(mgmt_pb.ContentType_StartChangeSetRequestType)

		ctx.Req.NoError(err)
		response := &mgmt_pb.StartChangeSetResponse{}
		ctx.Req.NoError(proto.Unmarshal(reply.Body, response))
		ctx.Req.False(response.Success)
		ctx.Req.Equal(apierror.CouldNotParseBodyCode, decodeChannelApiError(response.Error).Code)
		other.requireClosed(ctx)
		ctx.Req.Equal(before, awaitGaugeValue(gauge, before), "the change set open on the connection is discarded")
	})

	t.Run("a change that does not decode closes the connection", func(t *testing.T) {
		ctx.testContextChanged(t)
		gauge := ctx.EdgeController.AppEnv.GetMetricsRegistry().Gauge(handler_mgmt.OpenChangeSetsGauge)
		before := gauge.Value()
		other, err := newChangeSetStream(ctx)
		ctx.Req.NoError(err)
		_, err = other.Start("")
		ctx.Req.NoError(err)

		ctx.Req.NoError(other.SendUndecodable(mgmt_pb.ContentType_ChangeSetChangeType))

		other.requireClosed(ctx)
		ctx.Req.Equal(before, awaitGaugeValue(gauge, before), "the change set open on the connection is discarded")
	})

	t.Run("a complete that does not decode is answered with the parse error", func(t *testing.T) {
		ctx.testContextChanged(t)
		other, err := newChangeSetStream(ctx)
		ctx.Req.NoError(err)
		_, err = other.Start("")
		ctx.Req.NoError(err)

		reply, err := other.RequestUndecodable(mgmt_pb.ContentType_CompleteChangeSetRequestType)

		ctx.Req.NoError(err)
		response := &mgmt_pb.CompleteChangeSetResponse{}
		ctx.Req.NoError(proto.Unmarshal(reply.Body, response))
		ctx.Req.False(response.Success)
		ctx.Req.Equal(apierror.CouldNotParseBodyCode, decodeChannelApiError(response.Error).Code)
		other.requireClosed(ctx)
	})

	t.Run("a complete that does not decode closes the connection and commits nothing", func(t *testing.T) {
		ctx.testContextChanged(t)
		gauge := ctx.EdgeController.AppEnv.GetMetricsRegistry().Gauge(handler_mgmt.OpenChangeSetsGauge)
		before := gauge.Value()
		other, err := newChangeSetStream(ctx)
		ctx.Req.NoError(err)
		name := "cs-" + eid.New()
		id, err := other.Start("")
		ctx.Req.NoError(err)
		ctx.Req.NoError(other.Change(id, serviceCreateChange("svc", name)))

		// the well-formed complete is queued right behind the bad one, so it is usually read before
		// the close lands; when the close wins, this passes without reaching the inline discard
		ctx.Req.NoError(other.SendUndecodable(mgmt_pb.ContentType_CompleteChangeSetRequestType))
		_, err = other.Complete(id, 1)

		ctx.Req.Error(err, "the change set was discarded with the undecodable complete")
		other.requireClosed(ctx)
		ctx.Req.Equal(before, awaitGaugeValue(gauge, before), "the change set open on the connection is discarded")
		// a complete that was dispatched commits after the connection is gone, so wait for one
		ctx.Req.Never(func() bool {
			services, err := admin.ListServicesByFilter(fmt.Sprintf(`name = "%s"`, name))
			return err != nil || len(services) > 0
		}, time.Second, 50*time.Millisecond, "the service is not created, nor is the service list unreadable")
	})

	t.Run("an abort that does not decode closes the connection", func(t *testing.T) {
		ctx.testContextChanged(t)
		gauge := ctx.EdgeController.AppEnv.GetMetricsRegistry().Gauge(handler_mgmt.OpenChangeSetsGauge)
		before := gauge.Value()
		other, err := newChangeSetStream(ctx)
		ctx.Req.NoError(err)
		_, err = other.Start("")
		ctx.Req.NoError(err)

		ctx.Req.NoError(other.SendUndecodable(mgmt_pb.ContentType_AbortChangeSetRequestType))

		other.requireClosed(ctx)
		ctx.Req.Equal(before, awaitGaugeValue(gauge, before), "the change set open on the connection is discarded")
	})

	t.Run("a complete after the caller loses a change's permission is refused as that change", func(t *testing.T) {
		ctx.testContextChanged(t)
		identity, auth := ctx.AdminManagementSession.requireCreateIdentityWithUpdbEnrollment(eid.New(), eid.New(), false)
		_, err := admin.PatchIdentity(identity.Id, &rest_model.IdentityPatch{Permissions: &rest_model.Permissions{permissions.Ops, "service.create"}})
		ctx.Req.NoError(err)
		sess, err := auth.AuthenticateManagementApi(ctx)
		ctx.Req.NoError(err)
		other, err := newChangeSetStreamWithToken(ctx, *sess.AuthResponse.Token)
		ctx.Req.NoError(err)
		defer func() { _ = other.Close() }()
		name := "cs-" + eid.New()
		id, err := other.Start("")
		ctx.Req.NoError(err)
		ctx.Req.NoError(other.Change(id, serviceCreateChange("svc", name)))
		_, err = admin.PatchIdentity(identity.Id, &rest_model.IdentityPatch{Permissions: &rest_model.Permissions{permissions.Ops}})
		ctx.Req.NoError(err)

		_, err = other.Complete(id, 1)

		var apiErr *channelApiError
		ctx.Req.True(errors.As(err, &apiErr), "got %T: %v", err, err)
		ctx.Req.Equal(errorz.UnauthorizedCode, apiErr.Code)
		ctx.Req.True(strings.HasPrefix(apiErr.Message, "change 0 (svc): "), "got %s", apiErr.Message)
		services, err := admin.ListServicesByFilter(fmt.Sprintf(`name = "%s"`, name))
		ctx.Req.NoError(err)
		ctx.Req.Empty(services)
		_, err = other.Start("")
		ctx.Req.NoError(err, "the caller is still admitted, so the connection stays open")
	})

	t.Run("a message past the read limit closes the connection", func(t *testing.T) {
		ctx.testContextChanged(t)
		cfg := ctx.EdgeController.AppEnv.GetConfig()
		cfg.ChangeSets.MaxBodySize = 2 * api.MaxRequestBodySize
		defer func() { cfg.ChangeSets.MaxBodySize = api.MaxRequestBodySize }()
		// the limit is set when the connection is upgraded, from the configuration at that moment
		other, err := newChangeSetStream(ctx)
		ctx.Req.NoError(err)
		id, err := other.Start("")
		ctx.Req.NoError(err)

		// the frame reader refuses the message before any handler runs, so there is no reply, and
		// whether the write completes before the connection drops is not the point
		_ = other.ChangeJson(id, bytes.Repeat([]byte("x"), int(handler_mgmt.MaxMessageSize(ctx.EdgeController.AppEnv))+1))

		other.requireClosed(ctx)
	})
}

// changeSetStream drives the change set protocol over one management channel. Every method
// returns its error for the test to check, and abort notifications the server sends arrive on
// Aborted.
type changeSetStream struct {
	ch      channel.Channel
	Aborted chan *mgmt_pb.ChangeSetAborted
	Closed  chan struct{}
}

// Test_ChangeSetChannelAcrossFabricListeners checks that change sets open over management channels
// to different web listeners are counted on the one open change set gauge.
func Test_ChangeSetChannelAcrossFabricListeners(t *testing.T) {
	ctx := NewTestContextWithConfigSet(t, DualFabricListeners)
	defer ctx.Teardown()
	ctx.StartServer()
	ctx.RequireAdminManagementApiLogin()
	token := *ctx.AdminManagementSession.AuthResponse.Token
	gauge := ctx.EdgeController.AppEnv.GetMetricsRegistry().Gauge(handler_mgmt.OpenChangeSetsGauge)
	before := gauge.Value()

	primary, err := newChangeSetStreamAt(ctx, "127.0.0.1:1281", token)
	ctx.Req.NoError(err)
	secondary, err := newChangeSetStreamAt(ctx, "127.0.0.1:1282", token)
	ctx.Req.NoError(err)
	_, err = primary.Start("")
	ctx.Req.NoError(err)
	_, err = secondary.Start("")
	ctx.Req.NoError(err)

	ctx.Req.Equal(before+2, gauge.Value(), "a change set open over each listener is counted")
	ctx.Req.NoError(primary.Close())
	ctx.Req.NoError(secondary.Close())
}

// newChangeSetStream opens a management channel as the admin, listening for abort notifications.
func newChangeSetStream(ctx *TestContext) (*changeSetStream, error) {
	return newChangeSetStreamWithToken(ctx, *ctx.AdminManagementSession.AuthResponse.Token)
}

// newChangeSetStreamWithToken opens a management channel with the given session token, listening
// for abort notifications and for the connection closing.
func newChangeSetStreamWithToken(ctx *TestContext, token string) (*changeSetStream, error) {
	return newChangeSetStreamAt(ctx, ctx.ApiHost, token)
}

// newChangeSetStreamAt is newChangeSetStreamWithToken against the web listener at host.
func newChangeSetStreamAt(ctx *TestContext, host, token string) (*changeSetStream, error) {
	stream := &changeSetStream{Aborted: make(chan *mgmt_pb.ChangeSetAborted, 16), Closed: make(chan struct{})}
	ch, err := ctx.NewWsMgmtChannelAt(host, token, channel.BindHandlerF(func(binding channel.Binding) error {
		binding.AddReceiveHandlerF(int32(mgmt_pb.ContentType_ChangeSetAbortedType), stream.handleAborted)
		binding.AddCloseHandler(channel.CloseHandlerF(stream.handleClose))
		return nil
	}))
	if err != nil {
		return nil, err
	}
	stream.ch = ch
	return stream, nil
}

func (s *changeSetStream) handleAborted(msg *channel.Message, _ channel.Channel) {
	aborted := &mgmt_pb.ChangeSetAborted{}
	if err := proto.Unmarshal(msg.Body, aborted); err != nil {
		pfxlog.Logger().WithError(err).Error("undecodable change set abort notification")
		return
	}
	s.Aborted <- aborted
}

func (s *changeSetStream) handleClose(channel.Channel) {
	close(s.Closed)
}

// requireClosed asserts that the connection is closed within a few seconds.
func (s *changeSetStream) requireClosed(ctx *TestContext) {
	ctx.T().Helper()
	select {
	case <-s.Closed:
	case <-time.After(5 * time.Second):
		ctx.Req.Fail("timed out waiting for the connection to be closed")
	}
}

// requireAborted waits for the notification aborting the change set with the given id.
func (s *changeSetStream) requireAborted(ctx *TestContext, id string) *mgmt_pb.ChangeSetAborted {
	ctx.T().Helper()
	select {
	case aborted := <-s.Aborted:
		ctx.Req.Equal(id, aborted.ChangeSetId, "the notification names the aborted change set")
		return aborted
	case <-time.After(5 * time.Second):
		ctx.Req.Fail("timed out waiting for the change set to be aborted")
		return nil
	}
}

func (s *changeSetStream) Start(traceId string) (string, error) {
	reply, err := protobufs.MarshalTyped(&mgmt_pb.StartChangeSetRequest{TraceId: traceId}).WithTimeout(5 * time.Second).SendForReply(s.ch)
	if err != nil {
		return "", err
	}
	response := &mgmt_pb.StartChangeSetResponse{}
	if err = proto.Unmarshal(reply.Body, response); err != nil {
		return "", err
	}
	if !response.Success {
		return "", decodeChannelApiError(response.Error)
	}
	return response.ChangeSetId, nil
}

// Change sends one change for the change set with the given id, as the HTTP endpoint would
// receive it in its list, and returns once it is on the wire.
func (s *changeSetStream) Change(id string, change *rest_model.ChangeSetChange) error {
	body, err := json.Marshal(change)
	if err != nil {
		return err
	}
	return s.ChangeJson(id, body)
}

func (s *changeSetStream) ChangeJson(id string, body []byte) error {
	return protobufs.MarshalTyped(&mgmt_pb.ChangeSetChange{ChangeSetId: id, Change: body}).WithTimeout(5 * time.Second).SendAndWaitForWire(s.ch)
}

func (s *changeSetStream) Complete(id string, count uint32) ([]*mgmt_pb.ChangeSetResult, error) {
	reply, err := protobufs.MarshalTyped(&mgmt_pb.CompleteChangeSetRequest{ChangeSetId: id, ChangeCount: count}).WithTimeout(15 * time.Second).SendForReply(s.ch)
	if err != nil {
		return nil, err
	}
	response := &mgmt_pb.CompleteChangeSetResponse{}
	if err = proto.Unmarshal(reply.Body, response); err != nil {
		return nil, err
	}
	if !response.Success {
		return nil, decodeChannelApiError(response.Error)
	}
	return response.Results, nil
}

func (s *changeSetStream) Abort(id string) error {
	return protobufs.MarshalTyped(&mgmt_pb.AbortChangeSetRequest{ChangeSetId: id}).WithTimeout(5 * time.Second).SendAndWaitForWire(s.ch)
}

func (s *changeSetStream) Close() error {
	return s.ch.Close()
}

// undecodableBody is a protobuf field tag cut short, which no change set message decodes.
var undecodableBody = []byte{0xff}

// SendUndecodable queues undecodableBody as a message of contentType and returns without waiting
// for the wire, so a message sent next follows it closely.
func (s *changeSetStream) SendUndecodable(contentType mgmt_pb.ContentType) error {
	return channel.NewMessage(int32(contentType), undecodableBody).WithTimeout(5 * time.Second).Send(s.ch)
}

// RequestUndecodable sends undecodableBody as a message of contentType and returns the reply.
func (s *changeSetStream) RequestUndecodable(contentType mgmt_pb.ContentType) (*channel.Message, error) {
	return channel.NewMessage(int32(contentType), undecodableBody).WithTimeout(5 * time.Second).SendForReply(s.ch)
}

// awaitGaugeValue polls gauge until it reads want, for up to five seconds, and returns the last
// value read. Change sets on a closed connection are discarded on their own goroutine, so the
// gauge settles after the close.
func awaitGaugeValue(gauge metrics.Gauge, want int64) int64 {
	deadline := time.Now().Add(5 * time.Second)
	value := gauge.Value()
	for value != want && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
		value = gauge.Value()
	}
	return value
}

// channelApiError is the management API error a change set message carried, decoded from its
// error envelope.
type channelApiError struct {
	*rest_model.APIError
}

func (e *channelApiError) Error() string {
	return e.Code + ": " + e.Message
}

// decodeChannelApiError decodes an error envelope as the management API renders it. An envelope
// that does not decode is itself the error, so a test reads what the server actually sent.
func decodeChannelApiError(data []byte) *channelApiError {
	envelope := &rest_model.APIErrorEnvelope{}
	if err := json.Unmarshal(data, envelope); err != nil || envelope.Error == nil {
		return &channelApiError{APIError: &rest_model.APIError{Code: "UNDECODABLE", Message: string(data)}}
	}
	return &channelApiError{APIError: envelope.Error}
}
