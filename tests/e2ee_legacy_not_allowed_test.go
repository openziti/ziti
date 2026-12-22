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
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/openziti/edge-api/rest_model"
	"github.com/openziti/sdk-golang/v2/ziti"
	"github.com/openziti/sdk-golang/v2/ziti/edge"
	"github.com/openziti/ziti/v2/common/eid"
	"github.com/openziti/ziti/v2/common/netsettings"
)

func Test_E2EE_LegacyNotAllowed(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Teardown()
	ctx.StartServer()
	ctx.RequireAdminManagementApiLogin()

	mgmtClient := ctx.NewEdgeManagementApi(nil)
	_, err := mgmtClient.Authenticate(ctx.NewAdminCredentials(), nil)
	ctx.Req.NoError(err)

	_, err = mgmtClient.CreateServicePolicy(rest_model.DialBindDial, []string{"#all"}, []string{"#all"}, nil)
	ctx.Req.NoError(err)
	_, err = mgmtClient.CreateServicePolicy(rest_model.DialBindBind, []string{"#all"}, []string{"#all"}, nil)
	ctx.Req.NoError(err)
	_, err = mgmtClient.CreateEdgeRouterPolicy([]string{"#all"}, []string{"#all"})
	ctx.Req.NoError(err)
	_, err = mgmtClient.CreateServiceEdgeRouterPolicy([]string{"#all"}, []string{"#all"})
	ctx.Req.NoError(err)

	serviceName := eid.New()
	serviceLoc, err := mgmtClient.CreateService(serviceName, true, nil)
	ctx.Req.NoError(err)

	router := ctx.CreateEnrollAndStartEdgeRouter()

	customMode := "mode-" + uuid.NewString()[:8]
	_, err = mgmtClient.CreateE2EEMode(customMode)
	ctx.Req.NoError(err)
	onlyCustom := netsettings.Value{Type: netsettings.TypeStringList, StringList: []string{customMode}}
	ctx.Req.NoError(mgmtClient.UpdateNetworkSetting(allowedModesPath, []string{customMode}))
	ctx.Req.True(router.WaitForNetworkSetting(allowedModesPath, onlyCustom, netsettings.SourceStored, 10*time.Second),
		"the router should hold an e2ee.allowedModes with no mode the SDK implements, so the SDK sends no E2EE Supported Modes")

	_, hostCreds, err := mgmtClient.CreateAndEnrollOttIdentity(false)
	ctx.Req.NoError(err)
	hostCreds.CaPool = ctx.ControllerCaPool()
	hostContext, err := ziti.NewContext(&ziti.Config{
		ZtAPI:       "https://" + ctx.ApiHost + EdgeClientApiPath,
		Credentials: hostCreds,
	})
	ctx.Req.NoError(err)
	defer hostContext.Close()

	listener, err := hostContext.Listen(serviceName)
	ctx.Req.NoError(err)
	defer func() { _ = listener.Close() }()

	testServer := newTestServer(listener, func(conn *testServerConn) error {
		for {
			name, eof := conn.ReadString(1024, time.Minute)
			if eof {
				return conn.server.close()
			}
			conn.WriteString("hello, "+name, time.Second)
		}
	})
	testServer.start()

	_, dialCreds, err := mgmtClient.CreateAndEnrollOttIdentity(false)
	ctx.Req.NoError(err)
	dialCreds.CaPool = ctx.ControllerCaPool()
	dialContext, err := ziti.NewContext(&ziti.Config{
		ZtAPI:       "https://" + ctx.ApiHost + EdgeClientApiPath,
		Credentials: dialCreds,
	})
	ctx.Req.NoError(err)
	defer dialContext.Close()

	t.Run("a dial without E2EE Supported Modes succeeds while Legacy E2EE is allowed", func(t *testing.T) {
		ctx.NextTest(t)

		conn, err := dialContext.Dial(serviceName)

		ctx.Req.NoError(err, "Legacy E2EE is allowed by default")
		ctx.Req.NoError(conn.Close())
	})

	t.Run("a dial without E2EE Supported Modes is denied once Legacy E2EE is not allowed", func(t *testing.T) {
		ctx.NextTest(t)
		notAllowed := netsettings.Value{Type: netsettings.TypeBool, Bool: false}
		ctx.Req.NoError(mgmtClient.UpdateNetworkSetting(allowLegacyPath, false))
		ctx.Req.True(router.WaitForNetworkSetting(allowLegacyPath, notAllowed, netsettings.SourceStored, 10*time.Second),
			"the router should hold e2ee.allowLegacy = false before the dial")

		_, err := dialContext.Dial(serviceName)

		ctx.Req.Error(err)
		ctx.Req.True(errors.Is(err, edge.ErrE2eeLegacyNotAllowed), "the dial failure must match edge.ErrE2eeLegacyNotAllowed, got: %v", err)
		var connErr *ziti.ConnError
		ctx.Req.True(errors.As(err, &connErr), "the dial failure must expose a ConnError, got: %v", err)
		ctx.Req.Equal(serviceLoc.ID, connErr.ServiceId)
		ctx.Req.NotEmpty(connErr.RouterId, "the id of the router that refused the dial must be on the error")
		ctx.Req.ErrorContains(err, "the dialer sent no end-to-end encryption modes")
	})
}
