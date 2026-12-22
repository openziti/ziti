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
	"testing"
	"time"

	"github.com/openziti/edge-api/rest_model"
	"github.com/openziti/sdk-golang/v2/ziti"
	"github.com/openziti/sdk-golang/v2/ziti/edge"
	"github.com/openziti/ziti/v2/common/eid"
	"github.com/openziti/ziti/v2/common/netsettings"
)

// greetUntilClosed answers each name a dialer sends with a greeting until the dialer closes.
func greetUntilClosed(conn *testServerConn) error {
	for {
		name, eof := conn.ReadString(1024, time.Minute)
		if eof {
			return nil
		}
		conn.WriteString("hello, "+name, time.Second)
	}
}

// connIsEncrypted reports the encrypted field of the state conn reports.
func connIsEncrypted(conn edge.Conn) (bool, error) {
	state := struct {
		Encrypted bool `json:"encrypted"`
	}{}
	if err := json.Unmarshal([]byte(conn.GetState()), &state); err != nil {
		return false, err
	}
	return state.Encrypted, nil
}

func Test_E2EE_Libsodium(t *testing.T) {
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

	router := ctx.CreateEnrollAndStartEdgeRouter()

	onlyLibsodium := netsettings.Value{Type: netsettings.TypeStringList, StringList: []string{"libsodium"}}
	ctx.Req.NoError(mgmtClient.UpdateNetworkSetting(allowedModesPath, []string{"libsodium"}))
	ctx.Req.True(router.WaitForNetworkSetting(allowedModesPath, onlyLibsodium, netsettings.SourceStored, 10*time.Second),
		"the router should hold an e2ee.allowedModes of libsodium alone, so no circuit runs tls13")

	t.Run("a dial and a bind that both offer libsodium", func(t *testing.T) {
		ctx.NextTest(t)
		serviceName := eid.New()
		_, err := mgmtClient.CreateService(serviceName, false, nil)
		ctx.Req.NoError(err)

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
		newTestServer(listener, greetUntilClosed).start()

		_, dialCreds, err := mgmtClient.CreateAndEnrollOttIdentity(false)
		ctx.Req.NoError(err)
		dialCreds.CaPool = ctx.ControllerCaPool()
		dialContext, err := ziti.NewContext(&ziti.Config{
			ZtAPI:       "https://" + ctx.ApiHost + EdgeClientApiPath,
			Credentials: dialCreds,
		})
		ctx.Req.NoError(err)
		defer dialContext.Close()

		t.Run("exchange data on a service that does not require encryption, encrypted", func(t *testing.T) {
			ctx.NextTest(t)

			conn := ctx.WrapConn(dialContext.Dial(serviceName))
			defer func() { _ = conn.Close() }()

			encrypted, err := connIsEncrypted(conn.Conn)
			ctx.Req.NoError(err)
			ctx.Req.True(encrypted, "Legacy E2EE leaves this service unencrypted, so an encrypted conn ran libsodium")
			conn.WriteString("first", time.Second)
			conn.ReadExpected("hello, first", 5*time.Second)
			conn.WriteString("second", time.Second)
			conn.ReadExpected("hello, second", 5*time.Second)
		})

		t.Run("exchange data once Legacy E2EE is not allowed", func(t *testing.T) {
			ctx.NextTest(t)
			notAllowed := netsettings.Value{Type: netsettings.TypeBool, Bool: false}
			ctx.Req.NoError(mgmtClient.UpdateNetworkSetting(allowLegacyPath, false))
			ctx.Req.True(router.WaitForNetworkSetting(allowLegacyPath, notAllowed, netsettings.SourceStored, 10*time.Second),
				"the router should hold e2ee.allowLegacy = false before the dial")

			conn := ctx.WrapConn(dialContext.Dial(serviceName))
			defer func() { _ = conn.Close() }()

			conn.WriteString("third", time.Second)
			conn.ReadExpected("hello, third", 5*time.Second)

			t.Run("and so do contexts that start after the change", func(t *testing.T) {
				ctx.NextTest(t)
				lateServiceName := eid.New()
				_, err := mgmtClient.CreateService(lateServiceName, true, nil)
				ctx.Req.NoError(err)
				_, lateHostCreds, err := mgmtClient.CreateAndEnrollOttIdentity(false)
				ctx.Req.NoError(err)
				lateHostCreds.CaPool = ctx.ControllerCaPool()
				lateHostContext, err := ziti.NewContext(&ziti.Config{
					ZtAPI:       "https://" + ctx.ApiHost + EdgeClientApiPath,
					Credentials: lateHostCreds,
				})
				ctx.Req.NoError(err)
				defer lateHostContext.Close()
				lateListener, err := lateHostContext.Listen(lateServiceName)
				ctx.Req.NoError(err, "a bind that sends no Legacy E2EE public key should be accepted")
				defer func() { _ = lateListener.Close() }()
				newTestServer(lateListener, greetUntilClosed).start()
				_, lateDialCreds, err := mgmtClient.CreateAndEnrollOttIdentity(false)
				ctx.Req.NoError(err)
				lateDialCreds.CaPool = ctx.ControllerCaPool()
				lateDialContext, err := ziti.NewContext(&ziti.Config{
					ZtAPI:       "https://" + ctx.ApiHost + EdgeClientApiPath,
					Credentials: lateDialCreds,
				})
				ctx.Req.NoError(err)
				defer lateDialContext.Close()

				lateConn := ctx.WrapConn(lateDialContext.Dial(lateServiceName))
				defer func() { _ = lateConn.Close() }()

				lateConn.WriteString("fourth", time.Second)
				lateConn.ReadExpected("hello, fourth", 5*time.Second)
			})
		})
	})
}
