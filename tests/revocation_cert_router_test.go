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
	"testing"
	"time"

	"github.com/openziti/edge-api/rest_model"
	"github.com/openziti/sdk-golang/v2/ziti"
	"github.com/openziti/ziti/v2/common/eid"
)

// Test_Revocation_Cert_Router tests that an edge router closes the open connection of an SDK whose
// authenticating certificate gets a CERTFP revocation, and leaves other identities connected.
func Test_Revocation_Cert_Router(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Teardown()
	ctx.StartServer()
	ctx.RequireAdminManagementApiLogin()
	edgeRouter := ctx.CreateEnrollAndStartEdgeRouter()

	adminClient := ctx.NewEdgeManagementApi(nil)
	_, err := adminClient.Authenticate(ctx.NewAdminCredentials(), nil)
	ctx.Req.NoError(err)

	dialRole := eid.New()
	hostRole := eid.New()
	serviceName := eid.New()
	clientApiUrl := "https://" + ctx.ApiHost + EdgeClientApiPath

	_, err = adminClient.CreateEdgeRouterPolicy([]string{"#all"}, []string{"#all"})
	ctx.Req.NoError(err)
	serviceLoc, err := adminClient.CreateService(serviceName, true, nil)
	ctx.Req.NoError(err)
	_, err = adminClient.CreateServiceEdgeRouterPolicy([]string{"#all"}, []string{"@" + serviceLoc.ID})
	ctx.Req.NoError(err)
	_, err = adminClient.CreateServicePolicy(rest_model.DialBindDial, []string{"@" + serviceLoc.ID}, []string{"#" + dialRole}, nil)
	ctx.Req.NoError(err)
	_, err = adminClient.CreateServicePolicy(rest_model.DialBindBind, []string{"@" + serviceLoc.ID}, []string{"#" + hostRole}, nil)
	ctx.Req.NoError(err)

	_, hostCreds, err := adminClient.CreateAndEnrollOttIdentity(false, hostRole)
	ctx.Req.NoError(err)
	hostCreds.CaPool = ctx.ControllerCaPool()
	hostContext, err := ziti.NewContext(&ziti.Config{ZtAPI: clientApiUrl, Credentials: hostCreds})
	ctx.Req.NoError(err)
	defer hostContext.Close()
	listener, err := hostContext.Listen(serviceName)
	ctx.Req.NoError(err)
	defer func() { _ = listener.Close() }()
	newTestServer(listener, echoServerHandler).start()

	t.Run("OIDC API session", func(t *testing.T) {
		ctx.testContextChanged(t)

		_, otherCreds, err := adminClient.CreateAndEnrollOttIdentity(false, dialRole)
		ctx.Req.NoError(err)
		otherCreds.CaPool = ctx.ControllerCaPool()
		otherZtx, err := ziti.NewContext(&ziti.Config{ZtAPI: clientApiUrl, Credentials: otherCreds})
		ctx.Req.NoError(err)
		defer otherZtx.Close()
		otherZtx.(*ziti.ContextImpl).CtrlClt.SetUseOidc(true)
		ctx.Req.NoError(otherZtx.Authenticate())
		otherConn := ctx.WrapConn(otherZtx.Dial(serviceName))
		requireDataFlows(ctx, otherConn)
		_, creds, err := adminClient.CreateAndEnrollOttIdentity(false, dialRole)
		ctx.Req.NoError(err)
		creds.CaPool = ctx.ControllerCaPool()
		clientZtx, err := ziti.NewContext(&ziti.Config{ZtAPI: clientApiUrl, Credentials: creds})
		ctx.Req.NoError(err)
		defer clientZtx.Close()
		clientZtx.(*ziti.ContextImpl).CtrlClt.SetUseOidc(true)
		ctx.Req.NoError(clientZtx.Authenticate())
		clientConn := ctx.WrapConn(clientZtx.Dial(serviceName))
		requireDataFlows(ctx, clientConn)

		revocation, err := adminClient.CreateRevocationWithCredentials(creds)

		ctx.Req.NoError(err)
		ctx.Req.True(edgeRouter.WaitForRevocation(revocation.ID, 10*time.Second), "the router data model should receive the CERTFP revocation")
		ctx.Req.True(edgeRouter.GetRouterDataModel().IsCertRevoked(revocation.ID))
		requireConnClosedByReaper(ctx, clientConn)

		t.Run("the connection of an identity whose certificate is not revoked stays open", func(t *testing.T) {
			ctx.testContextChanged(t)

			requireConnSurvivesReaper(ctx, otherConn)
		})
	})

	t.Run("legacy API session", func(t *testing.T) {
		ctx.testContextChanged(t)

		_, creds, err := adminClient.CreateAndEnrollOttIdentity(false, dialRole)
		ctx.Req.NoError(err)
		creds.CaPool = ctx.ControllerCaPool()
		clientZtx, err := ziti.NewContext(&ziti.Config{ZtAPI: clientApiUrl, Credentials: creds})
		ctx.Req.NoError(err)
		defer clientZtx.Close()
		clientZtx.(*ziti.ContextImpl).CtrlClt.SetUseOidc(false)
		clientZtx.(*ziti.ContextImpl).CtrlClt.SetAllowOidcDynamicallyEnabled(false)
		ctx.Req.NoError(clientZtx.Authenticate())
		clientConn := ctx.WrapConn(clientZtx.Dial(serviceName))
		requireDataFlows(ctx, clientConn)
		apiSessionToken := string(clientZtx.(*ziti.ContextImpl).CtrlClt.GetCurrentApiSession().GetToken())

		revocation, err := adminClient.CreateRevocationWithCredentials(creds)

		ctx.Req.NoError(err)
		ctx.Req.True(edgeRouter.WaitForRevocation(revocation.ID, 10*time.Second), "the router data model should receive the CERTFP revocation")
		requireConnClosedByReaper(ctx, clientConn)

		t.Run("the router holds the fingerprint of the certificate that authenticated the API session", func(t *testing.T) {
			ctx.testContextChanged(t)

			routerApiSession := edgeRouter.GetStateManager().GetApiSessionTokenWithTimeout(apiSessionToken, 5*time.Second)

			ctx.Req.NotNil(routerApiSession, "the router should hold the legacy API session")
			ctx.Req.NotNil(routerApiSession.ApiSession)
			ctx.Req.Equal(revocation.ID, routerApiSession.ApiSession.AuthCertFingerprint, "the controller should sync the fingerprint of the login certificate, not another certificate authenticator fingerprint")
		})
	})
}
