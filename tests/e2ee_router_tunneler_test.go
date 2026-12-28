//go:build apitests && dataflow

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
	"fmt"
	"io"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/openziti/edge-api/rest_model"
	"github.com/openziti/sdk-golang/v2/ziti"
	"github.com/openziti/sdk-golang/v2/ziti/edge"
	"github.com/openziti/ziti/v2/common/eid"
	"github.com/openziti/ziti/v2/common/netsettings"
	routerEnv "github.com/openziti/ziti/v2/router/env"
)

// e2eeTunnelerIntercepts replaces the services that the tunnel listener of a router intercepts.
// It runs as a router config tweak, which can't return an error, so it keeps the error in err.
type e2eeTunnelerIntercepts struct {
	services []interface{}
	err      error
}

func (self *e2eeTunnelerIntercepts) configureRouter(cfg *routerEnv.Config) {
	for _, listener := range cfg.Listeners {
		if listener.Name != "tunnel" {
			continue
		}
		options, ok := listener.Options["options"].(map[interface{}]interface{})
		if !ok {
			self.err = errors.New("tunnel listener has no options map")
			return
		}
		options["services"] = self.services
		return
	}
	self.err = errors.New("the router config has no tunnel listener")
}

// e2eeAcceptResult is what one AcceptEdge call returned.
type e2eeAcceptResult struct {
	conn edge.Conn
	err  error
}

func e2eeAcceptEdgeTo(listener edge.Listener, result chan<- e2eeAcceptResult) {
	conn, err := listener.AcceptEdge()
	result <- e2eeAcceptResult{conn: conn, err: err}
}

func Test_E2EE_RouterTunneler(t *testing.T) {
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

	namePrefix := "e2ee-tunneler-" + eid.New()
	modes := []string{"tls13", "libsodium"}
	ports, err := xgConnReservePorts(len(modes))
	ctx.Req.NoError(err)
	sdkHostedNames := map[string]string{}
	sdkHostedIds := map[string]string{}
	sdkHostedPorts := map[string]int{}
	intercepts := &e2eeTunnelerIntercepts{}
	for i, mode := range modes {
		sdkHostedName := namePrefix + "-sdk-hosted-" + mode
		sdkHosted, err := mgmtClient.CreateService(sdkHostedName, true, nil)
		ctx.Req.NoError(err)
		sdkHostedNames[mode] = sdkHostedName
		sdkHostedIds[mode] = sdkHosted.ID
		sdkHostedPorts[mode] = ports[i]
		intercepts.services = append(intercepts.services, fmt.Sprintf("%s:%d", sdkHostedName, ports[i]))
	}

	echoServer, err := newTcpEchoServer()
	ctx.Req.NoError(err)
	defer echoServer.close()
	hostConfig, err := mgmtClient.CreateConfig("NH5p4FpGR" /* host.v1 */, map[string]interface{}{
		"address":  "127.0.0.1",
		"port":     echoServer.listener.Addr().(*net.TCPAddr).Port,
		"protocol": "tcp",
	})
	ctx.Req.NoError(err)
	routerHostedName := namePrefix + "-router-hosted"
	routerHosted, err := mgmtClient.CreateService(routerHostedName, true, []string{hostConfig.ID})
	ctx.Req.NoError(err)

	router := ctx.CreateEnrollAndStartTunnelerEdgeRouterWithCfgTweaks(intercepts.configureRouter)
	ctx.Req.NoError(intercepts.err)

	watcher := &xgConnServiceWatcher{prefix: namePrefix, want: len(modes) + 1, done: make(chan struct{})}
	routerId := router.GetRouterId().Token
	router.GetRouterDataModel().SubscribeToIdentityChanges(routerId, watcher, true)
	defer router.GetRouterDataModel().UnsubscribeFromIdentityChanges(routerId, watcher)
	select {
	case <-watcher.done:
	case <-time.After(10 * time.Second):
		ctx.Req.Fail("the router identity did not get access to the services")
	}

	for _, mode := range modes {
		t.Run("with an e2ee.allowedModes of "+mode, func(t *testing.T) {
			ctx.NextTest(t)
			onlyMode := netsettings.Value{Type: netsettings.TypeStringList, StringList: []string{mode}}
			ctx.Req.NoError(mgmtClient.UpdateNetworkSetting(allowedModesPath, []string{mode}))
			ctx.Req.True(router.WaitForNetworkSetting(allowedModesPath, onlyMode, netsettings.SourceStored, 10*time.Second),
				"the router should hold an e2ee.allowedModes of "+mode+" alone")

			t.Run("an SDK dials a Router tunneler host in "+mode+" mode", func(t *testing.T) {
				ctx.NextTest(t)
				terminators := ctx.AdminManagementSession.newTerminatorWatcher(routerHosted.ID, 1)
				terminators.waitForTerminators(10 * time.Second)
				terminators.Close()
				_, dialCreds, err := mgmtClient.CreateAndEnrollOttIdentity(false)
				ctx.Req.NoError(err)
				dialCreds.CaPool = ctx.ControllerCaPool()
				dialContext, err := ziti.NewContext(&ziti.Config{
					ZtAPI:       "https://" + ctx.ApiHost + EdgeClientApiPath,
					Credentials: dialCreds,
				})
				ctx.Req.NoError(err)
				defer dialContext.Close()

				conn, err := dialContext.Dial(routerHostedName)

				ctx.Req.NoError(err)
				defer func() { _ = conn.Close() }()
				connMode, err := connE2EEMode(conn)
				ctx.Req.NoError(err)
				ctx.Req.Equal(mode, connMode)
				ctx.Req.NoError(conn.SetDeadline(time.Now().Add(10 * time.Second)))
				_, err = conn.Write([]byte("hello"))
				ctx.Req.NoError(err)
				echoed := make([]byte, 5)
				_, err = io.ReadFull(conn, echoed)
				ctx.Req.NoError(err)
				ctx.Req.Equal("hello", string(echoed))
			})

			t.Run("the Router tunneler dials an SDK host in "+mode+" mode", func(t *testing.T) {
				ctx.NextTest(t)
				_, hostCreds, err := mgmtClient.CreateAndEnrollOttIdentity(false)
				ctx.Req.NoError(err)
				hostCreds.CaPool = ctx.ControllerCaPool()
				hostContext, err := ziti.NewContext(&ziti.Config{
					ZtAPI:       "https://" + ctx.ApiHost + EdgeClientApiPath,
					Credentials: hostCreds,
				})
				ctx.Req.NoError(err)
				defer hostContext.Close()
				listener, err := hostContext.Listen(sdkHostedNames[mode])
				ctx.Req.NoError(err)
				defer func() { _ = listener.Close() }()
				terminators := ctx.AdminManagementSession.newTerminatorWatcher(sdkHostedIds[mode], 1)
				terminators.waitForTerminators(10 * time.Second)
				terminators.Close()
				accepted := make(chan e2eeAcceptResult, 1)
				go e2eeAcceptEdgeTo(listener, accepted)

				client, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(sdkHostedPorts[mode]), 5*time.Second)

				ctx.Req.NoError(err)
				defer func() { _ = client.Close() }()
				var host edge.Conn
				select {
				case result := <-accepted:
					ctx.Req.NoError(result.err)
					host = result.conn
				case <-time.After(10 * time.Second):
					ctx.Req.Fail("the SDK host did not accept a connection")
				}
				defer func() { _ = host.Close() }()
				connMode, err := connE2EEMode(host)
				ctx.Req.NoError(err)
				ctx.Req.Equal(mode, connMode)

				ctx.Req.NoError(client.SetDeadline(time.Now().Add(10 * time.Second)))
				ctx.Req.NoError(host.SetDeadline(time.Now().Add(10 * time.Second)))
				_, err = client.Write([]byte("from the client"))
				ctx.Req.NoError(err)
				received := make([]byte, len("from the client"))
				_, err = io.ReadFull(host, received)
				ctx.Req.NoError(err)
				ctx.Req.Equal("from the client", string(received))

				_, err = host.Write([]byte("from the host"))
				ctx.Req.NoError(err)
				received = make([]byte, len("from the host"))
				_, err = io.ReadFull(client, received)
				ctx.Req.NoError(err)
				ctx.Req.Equal("from the host", string(received))
			})
		})
	}
}
