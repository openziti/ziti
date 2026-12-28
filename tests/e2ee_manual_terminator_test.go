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
	"io"
	"net"
	"testing"
	"time"

	"github.com/openziti/edge-api/rest_model"
	"github.com/openziti/sdk-golang/v2/ziti"
	"github.com/openziti/ziti/v2/common/eid"
	"github.com/openziti/ziti/v2/common/netsettings"
	fabricTerminator "github.com/openziti/ziti/v2/controller/rest_client/terminator"
	fabricRestModel "github.com/openziti/ziti/v2/controller/rest_model"
)

// tcpEchoServer is a TCP server on a local port that writes back what each connection sends.
type tcpEchoServer struct {
	listener net.Listener
}

// newTcpEchoServer returns a tcpEchoServer that is accepting connections.
func newTcpEchoServer() (*tcpEchoServer, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	server := &tcpEchoServer{listener: listener}
	go server.acceptLoop()
	return server, nil
}

// address returns the address of the server in the form a terminator takes.
func (self *tcpEchoServer) address() string {
	return "tcp:" + self.listener.Addr().String()
}

func (self *tcpEchoServer) acceptLoop() {
	for {
		conn, err := self.listener.Accept()
		if err != nil {
			return
		}
		go self.echo(conn)
	}
}

func (self *tcpEchoServer) echo(conn net.Conn) {
	_, _ = io.Copy(conn, conn)
	_ = conn.Close()
}

func (self *tcpEchoServer) close() {
	_ = self.listener.Close()
}

func Test_E2EE_ManuallyCreatedTerminator(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Teardown()
	ctx.StartServer()
	ctx.RequireAdminManagementApiLogin()

	mgmtClient := ctx.NewEdgeManagementApi(nil)
	_, err := mgmtClient.Authenticate(ctx.NewAdminCredentials(), nil)
	ctx.Req.NoError(err)

	_, err = mgmtClient.CreateServicePolicy(rest_model.DialBindDial, []string{"#all"}, []string{"#all"}, nil)
	ctx.Req.NoError(err)
	_, err = mgmtClient.CreateEdgeRouterPolicy([]string{"#all"}, []string{"#all"})
	ctx.Req.NoError(err)
	_, err = mgmtClient.CreateServiceEdgeRouterPolicy([]string{"#all"}, []string{"#all"})
	ctx.Req.NoError(err)

	router := ctx.CreateEnrollAndStartEdgeRouter()
	routerId := router.GetRouterId().Token

	terminatorModes := []struct {
		binding      string
		allowedModes []string
		mode         string
	}{
		{binding: "transport", allowedModes: []string{"tls13", "libsodium"}, mode: "legacy"},
		{binding: "edge_transport", allowedModes: []string{"tls13", "libsodium"}, mode: "tls13"},
		{binding: "edge_transport", allowedModes: []string{"libsodium"}, mode: "libsodium"},
	}
	for _, terminatorMode := range terminatorModes {
		binding := terminatorMode.binding
		t.Run("an SDK dials a manually created "+binding+" terminator in "+terminatorMode.mode+" mode", func(t *testing.T) {
			ctx.NextTest(t)
			allowedModes := netsettings.Value{Type: netsettings.TypeStringList, StringList: terminatorMode.allowedModes}
			ctx.Req.NoError(mgmtClient.UpdateNetworkSetting(allowedModesPath, terminatorMode.allowedModes))
			ctx.Req.True(router.WaitForNetworkSetting(allowedModesPath, allowedModes, netsettings.SourceStored, 10*time.Second),
				"the router should hold the e2ee.allowedModes of the test")
			server, err := newTcpEchoServer()
			ctx.Req.NoError(err)
			defer server.close()
			serviceName := eid.New()
			service, err := mgmtClient.CreateService(serviceName, false, nil)
			ctx.Req.NoError(err)
			_, err = mgmtClient.CreateTerminator(service.ID, routerId, binding, server.address())
			ctx.Req.NoError(err)
			_, dialCreds, err := mgmtClient.CreateAndEnrollOttIdentity(false)
			ctx.Req.NoError(err)
			dialCreds.CaPool = ctx.ControllerCaPool()
			dialContext, err := ziti.NewContext(&ziti.Config{
				ZtAPI:       "https://" + ctx.ApiHost + EdgeClientApiPath,
				Credentials: dialCreds,
			})
			ctx.Req.NoError(err)
			defer dialContext.Close()

			conn, err := dialContext.Dial(serviceName)

			ctx.Req.NoError(err, "the dialer should receive a Circuit JWT that names the router as the host")
			defer func() { _ = conn.Close() }()
			mode, err := connE2EEMode(conn)
			ctx.Req.NoError(err)
			ctx.Req.Equal(terminatorMode.mode, mode, "a router reports its E2EE modes for an edge_transport terminator only")
			ctx.Req.NoError(conn.SetDeadline(time.Now().Add(10 * time.Second)))
			_, err = conn.Write([]byte("hello"))
			ctx.Req.NoError(err)
			echoed := make([]byte, 5)
			_, err = io.ReadFull(conn, echoed)
			ctx.Req.NoError(err)
			ctx.Req.Equal("hello", string(echoed))
		})
	}

	t.Run("an SDK dials a manually created terminator that has a hostId", func(t *testing.T) {
		ctx.NextTest(t)
		server, err := newTcpEchoServer()
		ctx.Req.NoError(err)
		defer server.close()
		serviceName := eid.New()
		service, err := mgmtClient.CreateService(serviceName, false, nil)
		ctx.Req.NoError(err)
		otherIdentity, _, err := mgmtClient.CreateAndEnrollOttIdentity(false)
		ctx.Req.NoError(err)
		binding := "transport"
		address := server.address()
		_, err = ctx.RestClients.Fabric.Terminator.CreateTerminator(&fabricTerminator.CreateTerminatorParams{
			Terminator: &fabricRestModel.TerminatorCreate{
				Service: &service.ID,
				Router:  &routerId,
				Binding: &binding,
				Address: &address,
				HostID:  *otherIdentity.ID,
			},
		}, nil)
		ctx.Req.NoError(err)
		_, dialCreds, err := mgmtClient.CreateAndEnrollOttIdentity(false)
		ctx.Req.NoError(err)
		dialCreds.CaPool = ctx.ControllerCaPool()
		dialContext, err := ziti.NewContext(&ziti.Config{
			ZtAPI:       "https://" + ctx.ApiHost + EdgeClientApiPath,
			Credentials: dialCreds,
		})
		ctx.Req.NoError(err)
		defer dialContext.Close()

		conn, err := dialContext.Dial(serviceName)

		ctx.Req.NoError(err)
		defer func() { _ = conn.Close() }()
		mode, err := connE2EEMode(conn)
		ctx.Req.NoError(err)
		ctx.Req.Equal("legacy", mode)
		ctx.Req.NoError(conn.SetDeadline(time.Now().Add(10 * time.Second)))
		_, err = conn.Write([]byte("hello"))
		ctx.Req.NoError(err)
		echoed := make([]byte, 5)
		_, err = io.ReadFull(conn, echoed)
		ctx.Req.NoError(err)
		ctx.Req.Equal("hello", string(echoed))
	})
}
