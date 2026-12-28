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
	"io"
	"net"
	"testing"
	"time"

	"github.com/openziti/edge-api/rest_model"
	"github.com/openziti/sdk-golang/v2/ziti"
	"github.com/openziti/sdk-golang/v2/ziti/edge/e2ee"
	"github.com/openziti/ziti/v2/common/eid"
	"github.com/openziti/ziti/v2/common/netsettings"
)

// echoUntilClosed writes each chunk a dialer sends back to it until the dialer closes.
func echoUntilClosed(conn *testServerConn) error {
	buf := make([]byte, 64*1024)
	for {
		n, err := conn.Read(buf)
		if err != nil {
			return nil
		}
		if _, err = conn.Write(buf[:n]); err != nil {
			return err
		}
	}
}

// startConnWrite writes data to conn and returns where the result arrives.
func startConnWrite(conn net.Conn, data []byte) chan error {
	result := make(chan error, 1)
	go func() {
		_, err := conn.Write(data)
		result <- err
	}()
	return result
}

func Test_E2EE_Tls13(t *testing.T) {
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

	onlyTls13 := netsettings.Value{Type: netsettings.TypeStringList, StringList: []string{"tls13"}}
	ctx.Req.NoError(mgmtClient.UpdateNetworkSetting(allowedModesPath, []string{"tls13"}))
	ctx.Req.True(router.WaitForNetworkSetting(allowedModesPath, onlyTls13, netsettings.SourceStored, 10*time.Second),
		"the router should hold an e2ee.allowedModes of tls13 alone, so no circuit runs libsodium")

	t.Run("a dial and a bind that both offer tls13", func(t *testing.T) {
		ctx.NextTest(t)
		greetServiceName := eid.New()
		_, err := mgmtClient.CreateService(greetServiceName, false, nil)
		ctx.Req.NoError(err)
		echoServiceName := eid.New()
		_, err = mgmtClient.CreateService(echoServiceName, false, nil)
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

		greetListener, err := hostContext.Listen(greetServiceName)
		ctx.Req.NoError(err)
		defer func() { _ = greetListener.Close() }()
		newTestServer(greetListener, greetUntilClosed).start()

		echoListener, err := hostContext.Listen(echoServiceName)
		ctx.Req.NoError(err)
		defer func() { _ = echoListener.Close() }()
		newTestServer(echoListener, echoUntilClosed).start()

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

			conn := ctx.WrapConn(dialContext.Dial(greetServiceName))
			defer func() { _ = conn.Close() }()

			encrypted, err := connIsEncrypted(conn.Conn)
			ctx.Req.NoError(err)
			ctx.Req.True(encrypted, "Legacy E2EE leaves this service unencrypted, so an encrypted conn ran tls13")
			conn.WriteString("first", time.Second)
			conn.ReadExpected("hello, first", 5*time.Second)
			conn.WriteString("second", time.Second)
			conn.ReadExpected("hello, second", 5*time.Second)
		})

		t.Run("a read returns one written chunk", func(t *testing.T) {
			ctx.NextTest(t)
			conn, err := dialContext.Dial(echoServiceName)
			ctx.Req.NoError(err)
			defer func() { _ = conn.Close() }()
			ctx.Req.NoError(conn.SetDeadline(time.Now().Add(10 * time.Second)))
			_, err = conn.Write([]byte("one"))
			ctx.Req.NoError(err)
			_, err = conn.Write([]byte("three"))
			ctx.Req.NoError(err)
			buf := make([]byte, 1024)

			first, firstErr := conn.Read(buf)
			second, secondErr := conn.Read(buf[first:])

			ctx.Req.NoError(firstErr)
			ctx.Req.NoError(secondErr)
			ctx.Req.Equal("one", string(buf[:first]), "the first read should return the first chunk alone")
			ctx.Req.Equal("three", string(buf[first:first+second]), "the second read should return the second chunk alone")
		})

		t.Run("a large transfer arrives whole in both directions", func(t *testing.T) {
			ctx.NextTest(t)
			conn, err := dialContext.Dial(echoServiceName)
			ctx.Req.NoError(err)
			defer func() { _ = conn.Close() }()
			ctx.Req.NoError(conn.SetDeadline(time.Now().Add(30 * time.Second)))
			data := bytes.Repeat([]byte("0123456789abcdef"), 64*1024)
			echoed := make([]byte, len(data))
			written := startConnWrite(conn, data)

			_, err = io.ReadFull(conn, echoed)

			ctx.Req.NoError(err)
			ctx.Req.NoError(<-written)
			ctx.Req.True(bytes.Equal(data, echoed), "the echoed megabyte should equal what was written")
		})

		t.Run("two conns at once each read their own data", func(t *testing.T) {
			ctx.NextTest(t)
			firstConn := ctx.WrapConn(dialContext.Dial(greetServiceName))
			defer func() { _ = firstConn.Close() }()
			secondConn := ctx.WrapConn(dialContext.Dial(greetServiceName))
			defer func() { _ = secondConn.Close() }()

			firstConn.WriteString("alice", time.Second)
			secondConn.WriteString("bob", time.Second)

			secondConn.ReadExpected("hello, bob", 5*time.Second)
			firstConn.ReadExpected("hello, alice", 5*time.Second)
		})

		t.Run("a dialer with an idle timeout and a shutdown timeout", func(t *testing.T) {
			ctx.NextTest(t)
			_, timeoutCreds, err := mgmtClient.CreateAndEnrollOttIdentity(false)
			ctx.Req.NoError(err)
			timeoutCreds.CaPool = ctx.ControllerCaPool()
			options := *ziti.DefaultOptions
			options.E2EEIdleTimeout = 2 * time.Second
			options.E2EEShutdownTimeout = 20 * time.Second
			timeoutContext, err := ziti.NewContextWithOpts(&ziti.Config{
				ZtAPI:       "https://" + ctx.ApiHost + EdgeClientApiPath,
				Credentials: timeoutCreds,
			}, &options)
			ctx.Req.NoError(err)
			defer timeoutContext.Close()

			t.Run("a read on a conn that reads and writes no data returns the idle timeout", func(t *testing.T) {
				ctx.NextTest(t)
				conn, err := timeoutContext.Dial(greetServiceName)
				ctx.Req.NoError(err)
				defer func() { _ = conn.Close() }()
				ctx.Req.NoError(conn.SetReadDeadline(time.Now().Add(60 * time.Second)))

				_, err = conn.Read(make([]byte, 64))

				ctx.Req.Equal(e2ee.IdleTimeout, e2ee.NameOf(err), "the read should end with the idle timeout, got: %v", err)
			})

			t.Run("a close returns once the host closed its side", func(t *testing.T) {
				ctx.NextTest(t)
				conn := ctx.WrapConn(timeoutContext.Dial(greetServiceName))
				conn.WriteString("fourth", time.Second)
				conn.ReadExpected("hello, fourth", 5*time.Second)
				start := time.Now()

				err := conn.Close()

				ctx.Req.NoError(err)
				ctx.Req.Less(time.Since(start), 10*time.Second, "the close should end when the host closes, well before the 20 second shutdown timeout")
			})
		})

		t.Run("exchange data once Legacy E2EE is not allowed", func(t *testing.T) {
			ctx.NextTest(t)
			notAllowed := netsettings.Value{Type: netsettings.TypeBool, Bool: false}
			ctx.Req.NoError(mgmtClient.UpdateNetworkSetting(allowLegacyPath, false))
			ctx.Req.True(router.WaitForNetworkSetting(allowLegacyPath, notAllowed, netsettings.SourceStored, 10*time.Second),
				"the router should hold e2ee.allowLegacy = false before the dial")

			conn := ctx.WrapConn(dialContext.Dial(greetServiceName))
			defer func() { _ = conn.Close() }()

			conn.WriteString("third", time.Second)
			conn.ReadExpected("hello, third", 5*time.Second)
		})
	})
}
