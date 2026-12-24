//go:build dataflow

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
	"testing"
	"time"

	restservice "github.com/openziti/edge-api/rest_management_api_client/service"
	"github.com/openziti/edge-api/rest_model"
	"github.com/openziti/foundation/v2/util"
	edge_apis "github.com/openziti/sdk-golang/v2/edge-apis"
	"github.com/openziti/sdk-golang/v2/ziti"
	"github.com/openziti/sdk-golang/v2/ziti/edge"
	"github.com/openziti/ziti/v2/common/eid"
)

// sdkServiceEvent is a service added or removed event reported by an SDK context.
type sdkServiceEvent struct {
	added bool
	name  string
}

// Test_ServiceDisabledSdk checks what SDK clients and hosts see when a service they use is disabled,
// and that the service can be hosted and dialed again once it's re-enabled.
func Test_ServiceDisabledSdk(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Teardown()
	ctx.StartServer()
	ctx.RequireAdminManagementApiLogin()

	managementHelper := ctx.NewEdgeManagementApi(nil)
	_, err := managementHelper.Authenticate(ctx.NewAdminCredentials(), nil)
	ctx.Req.NoError(err)

	edgeRouter := ctx.CreateEnrollAndStartEdgeRouter()
	_, err = managementHelper.CreateEdgeRouterPolicy(s("#all"), s("#all"))
	ctx.Req.NoError(err)
	_, err = managementHelper.CreateServiceEdgeRouterPolicy(s("#all"), s("#all"))
	ctx.Req.NoError(err)

	hostRole := eid.New()
	clientRole := eid.New()

	serviceName := eid.New()
	serviceLoc, err := managementHelper.CreateService(serviceName, true, nil)
	ctx.Req.NoError(err)
	serviceId := serviceLoc.ID

	_, err = managementHelper.CreateServicePolicy(rest_model.DialBindBind, s("@"+serviceId), s("#"+hostRole), nil)
	ctx.Req.NoError(err)
	_, err = managementHelper.CreateServicePolicy(rest_model.DialBindDial, s("@"+serviceId), s("#"+clientRole), nil)
	ctx.Req.NoError(err)

	watcher := ctx.AdminManagementSession.newTerminatorWatcher(serviceId, 1)
	defer watcher.Close()

	_, hostContext := ctx.AdminManagementSession.RequireCreateSdkContext(hostRole)
	defer hostContext.Close()

	listener, err := hostContext.Listen(serviceName)
	ctx.Req.NoError(err)
	defer func() { _ = listener.Close() }()

	watcher.waitForTerminators(10 * time.Second)
	newTestServer(listener, tcpEchoHandler).start()

	// The subscriber takes service changes from the router's push; its 5 minute poll won't run during
	// the test.
	subscriberIdentity, subscriberIface := ctx.AdminManagementSession.RequireCreateSdkContext(clientRole)
	defer subscriberIface.Close()

	subscriberContext, ok := subscriberIface.(*ziti.ContextImpl)
	ctx.Req.True(ok)
	ctx.Req.NoError(subscriberContext.Authenticate())
	ctx.Req.True(edgeRouter.WaitForIdentityWithServices(subscriberIdentity.Id, 10*time.Second),
		"timed out waiting for the subscriber's service policies to reach the router")

	serviceEvents := make(chan sdkServiceEvent, 16)
	subscriberIface.Events().AddServiceAddedListener(func(_ ziti.Context, svc *rest_model.ServiceDetail) {
		serviceEvents <- sdkServiceEvent{added: true, name: *svc.Name}
	})
	subscriberIface.Events().AddServiceRemovedListener(func(_ ziti.Context, svc *rest_model.ServiceDetail) {
		serviceEvents <- sdkServiceEvent{added: false, name: *svc.Name}
	})
	ctx.Req.NoError(subscriberContext.SubscribeToServiceUpdatesFromRouter())
	ctx.Req.True(subscriberContext.IsPushSubscriptionActive(), "push should be active after subscribing")

	_, clientContext := ctx.AdminManagementSession.RequireCreateSdkContext(clientRole)
	defer clientContext.Close()

	conn, err := clientContext.Dial(serviceName)
	ctx.Req.NoError(err)
	defer func() { _ = conn.Close() }()
	requireTcpEcho(ctx, conn)

	// A legacy API session dials through a service session rather than connect-v2.
	_, legacyClientIface := ctx.AdminManagementSession.RequireCreateSdkContext(clientRole)
	defer legacyClientIface.Close()

	legacyClientContext, ok := legacyClientIface.(*ziti.ContextImpl)
	ctx.Req.True(ok)
	legacyClientContext.CtrlClt.SetAllowOidcDynamicallyEnabled(false)

	legacyConn, err := legacyClientContext.Dial(serviceName)
	ctx.Req.NoError(err)
	defer func() { _ = legacyConn.Close() }()
	ctx.Req.Equal(edge_apis.ApiSessionTypeLegacy, legacyClientContext.CtrlClt.GetCurrentApiSession().GetType())
	requireTcpEcho(ctx, legacyConn)

	// The late dialer caches the service and its edge routers now and doesn't refresh them during the
	// test, so once the service is disabled its next dial still goes to the router.
	_, lateDialerContext := ctx.AdminManagementSession.RequireCreateSdkContext(clientRole)
	defer lateDialerContext.Close()

	lateConn, err := lateDialerContext.Dial(serviceName)
	ctx.Req.NoError(err)
	ctx.Req.NoError(lateConn.Close())

	t.Run("disabling the service", func(t *testing.T) {
		ctx.NextTest(t)

		_, err := managementHelper.API.Service.PatchService(&restservice.PatchServiceParams{
			ID:      serviceId,
			Service: &rest_model.ServicePatch{Disabled: util.Ptr(true)},
		}, nil)
		ctx.Req.NoError(err)

		t.Run("closes the client's open connection", func(t *testing.T) {
			ctx.NextTest(t)

			requireNetConnClosed(ctx, conn, 15*time.Second)
		})

		t.Run("closes a legacy session client's open connection", func(t *testing.T) {
			ctx.NextTest(t)

			requireNetConnClosed(ctx, legacyConn, 15*time.Second)
		})

		t.Run("pushes a service removal to the subscriber", func(t *testing.T) {
			ctx.NextTest(t)

			timeout := time.After(10 * time.Second)
			for removed := false; !removed; {
				select {
				case evt := <-serviceEvents:
					removed = !evt.added && evt.name == serviceName
				case <-timeout:
					ctx.Req.Fail("timed out waiting for the router to push the disabled service's removal")
				}
			}
		})

		t.Run("the router refuses a dial as if the service didn't exist", func(t *testing.T) {
			ctx.NextTest(t)

			ctx.Req.Eventually(func() bool {
				svc, found := edgeRouter.GetRouterDataModel().Services.Get(serviceId)
				return found && svc.Disabled
			}, 10*time.Second, 50*time.Millisecond, "the router's data model should mark the service disabled")

			dialEvents := make(chan ziti.DialEvent, 4)
			removeListener := lateDialerContext.Events().AddDialListener(func(_ ziti.Context, evt ziti.DialEvent) {
				dialEvents <- evt
			})
			defer removeListener()

			_, err := lateDialerContext.Dial(serviceName)
			ctx.Req.Error(err)

			// The SDK retries a failed dial with a fresh edge router list, which the controller doesn't
			// give for a disabled service, so the router's answer is on the first attempt.
			var firstAttempt ziti.DialEvent
			select {
			case firstAttempt = <-dialEvents:
			case <-time.After(5 * time.Second):
				ctx.Req.Fail("timed out waiting for the dial event")
			}

			ctx.Req.NotEmpty(firstAttempt.RouterName, "the first attempt should use the cached edge router")
			var connErr *edge.ConnError
			ctx.Req.ErrorAs(firstAttempt.Err, &connErr)
			ctx.Req.Equal(firstAttempt.RouterName, connErr.RouterName, "the router should refuse the dial, not the SDK")
			ctx.Req.Equal(edge.CauseServiceNotAvailable, connErr.Cause)
			ctx.Req.ErrorContains(connErr, "service not found",
				"the router should give the same message as for an unknown service")
		})

		// Nested so the re-enable runs only once the disable has removed the host's terminator;
		// re-enabling sooner could reach the router as no change at all.
		t.Run("removes the host's terminator", func(t *testing.T) {
			ctx.NextTest(t)

			ctx.Req.Eventually(func() bool {
				terminators, err := managementHelper.ListTerminators(fmt.Sprintf(`service = "%s"`, serviceId))
				return err == nil && len(terminators) == 0
			}, 15*time.Second, 100*time.Millisecond, "the host's terminator should be removed when its service is disabled")

			t.Run("re-enabling the service", func(t *testing.T) {
				ctx.NextTest(t)

				_, err := managementHelper.API.Service.PatchService(&restservice.PatchServiceParams{
					ID:      serviceId,
					Service: &rest_model.ServicePatch{Disabled: util.Ptr(false)},
				}, nil)
				ctx.Req.NoError(err)

				ctx.Req.Eventually(func() bool {
					svc, found := edgeRouter.GetRouterDataModel().Services.Get(serviceId)
					return found && !svc.Disabled
				}, 10*time.Second, 50*time.Millisecond, "the router's data model should mark the service enabled")

				t.Run("pushes a service addition to the subscriber", func(t *testing.T) {
					ctx.NextTest(t)

					timeout := time.After(10 * time.Second)
					for added := false; !added; {
						select {
						case evt := <-serviceEvents:
							added = evt.added && evt.name == serviceName
						case <-timeout:
							ctx.Req.Fail("timed out waiting for the router to push the re-enabled service's addition")
						}
					}
				})

				t.Run("a new listener can host it and a client can dial it", func(t *testing.T) {
					ctx.NextTest(t)

					// Whether the original listener recovers is up to the SDK, so a new one hosts the service
					// and the test waits for that host's own terminator.
					newHost, newHostContext := ctx.AdminManagementSession.RequireCreateSdkContext(hostRole)
					defer newHostContext.Close()

					newListener, err := newHostContext.Listen(serviceName)
					ctx.Req.NoError(err)
					defer func() { _ = newListener.Close() }()

					ctx.Req.Eventually(func() bool {
						terminators, err := managementHelper.ListTerminators(fmt.Sprintf(`service = "%s" and hostId = "%s"`, serviceId, newHost.Id))
						return err == nil && len(terminators) > 0
					}, 10*time.Second, 100*time.Millisecond, "the new listener should bind once the service is re-enabled")
					newTestServer(newListener, tcpEchoHandler).start()

					ctx.Req.NoError(clientContext.RefreshServices())
					newConn, err := clientContext.Dial(serviceName)
					ctx.Req.NoError(err)
					defer func() { _ = newConn.Close() }()

					requireTcpEcho(ctx, newConn)
				})
			})
		})
	})
}

// Test_ServiceDisabledTunneler checks that an ER/T stops intercepting a service when it's disabled,
// closing its open connections to it, and intercepts it again once it's re-enabled.
func Test_ServiceDisabledTunneler(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Teardown()
	ctx.StartServer()
	ctx.RequireAdminManagementApiLogin()

	managementHelper := ctx.NewEdgeManagementApi(nil)
	_, err := managementHelper.Authenticate(ctx.NewAdminCredentials(), nil)
	ctx.Req.NoError(err)

	f := newTunnelerDialFixture(ctx, false)

	t.Run("disabling a service", func(t *testing.T) {
		ctx.NextTest(t)

		_, err := managementHelper.API.Service.PatchService(&restservice.PatchServiceParams{
			ID:      f.service1.Id,
			Service: &rest_model.ServicePatch{Disabled: util.Ptr(true)},
		}, nil)
		ctx.Req.NoError(err)

		t.Run("closes its connections and refuses new ones, leaving other services alone", func(t *testing.T) {
			ctx.NextTest(t)

			f.requireService1Revoked()
		})

		// Nested so the re-enable runs only once the disable has removed the host's terminator;
		// re-enabling sooner could reach the router as no change at all.
		t.Run("removes the host's terminator", func(t *testing.T) {
			ctx.NextTest(t)

			ctx.Req.Eventually(func() bool {
				terminators, err := managementHelper.ListTerminators(fmt.Sprintf(`service = "%s"`, f.service1.Id))
				return err == nil && len(terminators) == 0
			}, 15*time.Second, 100*time.Millisecond, "the host's terminator should be removed when its service is disabled")

			t.Run("re-enabling the service", func(t *testing.T) {
				ctx.NextTest(t)

				// Whether the fixture's listener recovers is up to the SDK, so a new one hosts the service
				// and the test waits for that host's own terminator.
				host, hostContext := ctx.AdminManagementSession.RequireCreateSdkContext()
				defer hostContext.Close()

				_, err := managementHelper.API.Service.PatchService(&restservice.PatchServiceParams{
					ID:      f.service1.Id,
					Service: &rest_model.ServicePatch{Disabled: util.Ptr(false)},
				}, nil)
				ctx.Req.NoError(err)

				listener, err := hostContext.Listen(f.service1.Name)
				ctx.Req.NoError(err)
				defer func() { _ = listener.Close() }()

				ctx.Req.Eventually(func() bool {
					terminators, err := managementHelper.ListTerminators(fmt.Sprintf(`service = "%s" and hostId = "%s"`, f.service1.Id, host.Id))
					return err == nil && len(terminators) > 0
				}, 10*time.Second, 100*time.Millisecond, "the new listener should bind once the service is re-enabled")
				newTestServer(listener, tcpEchoHandler).start()

				conn := requireDialWithRetry(ctx, f.addr1, 15*time.Second)
				defer func() { _ = conn.Close() }()

				requireTcpEcho(ctx, conn)
			})
		})
	})
}
