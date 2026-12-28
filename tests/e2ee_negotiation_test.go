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
	"io"
	"net"
	"testing"
	"time"

	"github.com/openziti/edge-api/rest_model"
	"github.com/openziti/sdk-golang/v2/ziti"
	"github.com/openziti/sdk-golang/v2/ziti/edge"
	"github.com/openziti/sdk-golang/v2/ziti/edge/e2ee"
	"github.com/openziti/ziti/v2/common/eid"
	"github.com/openziti/ziti/v2/common/netsettings"
)

// connE2EEMode returns the e2eeMode field of the state conn reports.
func connE2EEMode(conn edge.Conn) (string, error) {
	state := struct {
		E2eeMode string `json:"e2eeMode"`
	}{}
	if err := json.Unmarshal([]byte(conn.GetState()), &state); err != nil {
		return "", err
	}
	return state.E2eeMode, nil
}

// dialUntil dials serviceName every 250 milliseconds until a dial succeeds. It returns the error
// of the last dial when none succeeds within timeout.
func dialUntil(context ziti.Context, serviceName string, timeout time.Duration) (edge.Conn, error) {
	deadline := time.Now().Add(timeout)
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()

	for {
		conn, err := context.Dial(serviceName)
		if err == nil {
			return conn, nil
		}
		if time.Now().After(deadline) {
			return nil, err
		}
		<-ticker.C
	}
}

func Test_E2EE_Negotiation(t *testing.T) {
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

	t.Run("libsodium is determined when e2ee.allowedModes lists it first", func(t *testing.T) {
		ctx.NextTest(t)
		modes := []string{"libsodium", "tls13"}
		ctx.Req.NoError(mgmtClient.UpdateNetworkSetting(allowedModesPath, modes))
		ctx.Req.True(router.WaitForNetworkSetting(allowedModesPath, netsettings.Value{Type: netsettings.TypeStringList, StringList: modes}, netsettings.SourceStored, 10*time.Second),
			"the router should hold the e2ee.allowedModes of this test before the bind")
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
		newTestServer(listener, echoUntilClosed).start()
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
		ctx.Req.Equal("libsodium", mode, "both ends offer both modes, so the first allowed mode should be determined")

		t.Run("a read returns one written chunk", func(t *testing.T) {
			ctx.NextTest(t)
			ctx.Req.NoError(conn.SetDeadline(time.Now().Add(10 * time.Second)))
			_, err := conn.Write([]byte("one"))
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
			largeConn, err := dialContext.Dial(serviceName)
			ctx.Req.NoError(err)
			defer func() { _ = largeConn.Close() }()
			ctx.Req.NoError(largeConn.SetDeadline(time.Now().Add(30 * time.Second)))
			data := bytes.Repeat([]byte("0123456789abcdef"), 64*1024)
			echoed := make([]byte, len(data))
			written := startConnWrite(largeConn, data)

			_, err = io.ReadFull(largeConn, echoed)

			ctx.Req.NoError(err)
			ctx.Req.NoError(<-written)
			ctx.Req.True(bytes.Equal(data, echoed), "the echoed megabyte should equal what was written")
		})
	})

	t.Run("tls13 is determined when e2ee.allowedModes lists it first", func(t *testing.T) {
		ctx.NextTest(t)
		modes := []string{"tls13", "libsodium"}
		ctx.Req.NoError(mgmtClient.UpdateNetworkSetting(allowedModesPath, modes))
		ctx.Req.True(router.WaitForNetworkSetting(allowedModesPath, netsettings.Value{Type: netsettings.TypeStringList, StringList: modes}, netsettings.SourceStored, 10*time.Second),
			"the router should hold the e2ee.allowedModes of this test before the bind")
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
		newTestServer(listener, echoUntilClosed).start()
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
		ctx.Req.Equal("tls13", mode, "both ends offer both modes, so the first allowed mode should be determined")

		t.Run("the connection is closed when e2ee.allowedModes stops listing tls13", func(t *testing.T) {
			ctx.NextTest(t)
			onlyLibsodium := []string{"libsodium"}
			ctx.Req.NoError(conn.SetReadDeadline(time.Now().Add(10 * time.Second)))
			ctx.Req.NoError(mgmtClient.UpdateNetworkSetting(allowedModesPath, onlyLibsodium))

			_, err := conn.Read(make([]byte, 1))

			ctx.Req.Error(err, "the read should end when the controller removes the tls13 circuit")
			var netErr net.Error
			timedOut := errors.As(err, &netErr) && netErr.Timeout()
			ctx.Req.False(timedOut, "the read should end before its 10 second deadline, got: %v", err)
		})
	})

	t.Run("a dial limited to libsodium to a host limited to tls13 is denied with E2eeNoCommonMode", func(t *testing.T) {
		ctx.NextTest(t)
		modes := []string{"tls13", "libsodium"}
		ctx.Req.NoError(mgmtClient.UpdateNetworkSetting(allowedModesPath, modes))
		ctx.Req.True(router.WaitForNetworkSetting(allowedModesPath, netsettings.Value{Type: netsettings.TypeStringList, StringList: modes}, netsettings.SourceStored, 10*time.Second),
			"the router should hold e2ee.allowedModes = [tls13 libsodium] before the bind")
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
		listenOptions := ziti.DefaultListenOptions()
		listenOptions.E2EEModes = []string{e2ee.ModeTls13}
		listener, err := hostContext.ListenWithOptions(serviceName, listenOptions)
		ctx.Req.NoError(err)
		defer func() { _ = listener.Close() }()
		newTestServer(listener, echoUntilClosed).start()
		_, dialCreds, err := mgmtClient.CreateAndEnrollOttIdentity(false)
		ctx.Req.NoError(err)
		dialCreds.CaPool = ctx.ControllerCaPool()
		dialContext, err := ziti.NewContext(&ziti.Config{
			ZtAPI:       "https://" + ctx.ApiHost + EdgeClientApiPath,
			Credentials: dialCreds,
		})
		ctx.Req.NoError(err)
		defer dialContext.Close()
		firstConn, err := dialUntil(dialContext, serviceName, 30*time.Second)
		ctx.Req.NoError(err, "a dial that offers every mode should reach the host once it is bound")
		firstMode, err := connE2EEMode(firstConn)
		ctx.Req.NoError(err)
		ctx.Req.Equal("tls13", firstMode)
		ctx.Req.NoError(firstConn.Close())
		dialOptions := &ziti.DialOptions{
			ConnectTimeout: 10 * time.Second,
			E2EEModes:      []string{e2ee.ModeLibsodium},
		}

		_, err = dialContext.DialWithOptions(serviceName, dialOptions)

		ctx.Req.Error(err)
		ctx.Req.True(errors.Is(err, edge.ErrE2eeNoCommonMode), "the dial failure must match edge.ErrE2eeNoCommonMode, got: %v", err)
	})

	t.Run("a dial limited to a mode the network does not allow fails with E2eeNoSupportedMode", func(t *testing.T) {
		ctx.NextTest(t)
		onlyTls13 := []string{"tls13"}
		ctx.Req.NoError(mgmtClient.UpdateNetworkSetting(allowedModesPath, onlyTls13))
		ctx.Req.True(router.WaitForNetworkSetting(allowedModesPath, netsettings.Value{Type: netsettings.TypeStringList, StringList: onlyTls13}, netsettings.SourceStored, 10*time.Second),
			"the router should hold e2ee.allowedModes = [tls13] before the dial")
		serviceName := eid.New()
		_, err := mgmtClient.CreateService(serviceName, false, nil)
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
		dialOptions := &ziti.DialOptions{
			ConnectTimeout: 10 * time.Second,
			E2EEModes:      []string{e2ee.ModeLibsodium},
		}

		_, err = dialContext.DialWithOptions(serviceName, dialOptions)

		ctx.Req.Error(err)
		ctx.Req.True(errors.Is(err, edge.ErrE2eeNoSupportedMode), "the dial failure must match edge.ErrE2eeNoSupportedMode, got: %v", err)
		ctx.Req.ErrorContains(err, "the E2EE modes are limited to [libsodium]")
	})

	t.Run("a host limited to a mode the network does not allow starts hosting once the network allows it", func(t *testing.T) {
		ctx.NextTest(t)
		onlyTls13 := []string{"tls13"}
		ctx.Req.NoError(mgmtClient.UpdateNetworkSetting(allowedModesPath, onlyTls13))
		ctx.Req.True(router.WaitForNetworkSetting(allowedModesPath, netsettings.Value{Type: netsettings.TypeStringList, StringList: onlyTls13}, netsettings.SourceStored, 10*time.Second),
			"the router should hold e2ee.allowedModes = [tls13] before the bind")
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
		listenOptions := ziti.DefaultListenOptions()
		listenOptions.E2EEModes = []string{e2ee.ModeLibsodium}
		listener, err := hostContext.ListenWithOptions(serviceName, listenOptions)
		ctx.Req.NoError(err)
		defer func() { _ = listener.Close() }()
		newTestServer(listener, echoUntilClosed).start()
		_, dialCreds, err := mgmtClient.CreateAndEnrollOttIdentity(false)
		ctx.Req.NoError(err)
		dialCreds.CaPool = ctx.ControllerCaPool()
		dialContext, err := ziti.NewContext(&ziti.Config{
			ZtAPI:       "https://" + ctx.ApiHost + EdgeClientApiPath,
			Credentials: dialCreds,
		})
		ctx.Req.NoError(err)
		defer dialContext.Close()
		_, err = dialContext.Dial(serviceName)
		ctx.Req.Error(err, "the host should not be hosting while the network allows only tls13")
		modes := []string{"tls13", "libsodium"}
		ctx.Req.NoError(mgmtClient.UpdateNetworkSetting(allowedModesPath, modes))

		conn, err := dialUntil(dialContext, serviceName, 30*time.Second)

		ctx.Req.NoError(err, "the host should bind with libsodium after the network allows it")
		defer func() { _ = conn.Close() }()
		mode, err := connE2EEMode(conn)
		ctx.Req.NoError(err)
		ctx.Req.Equal("libsodium", mode)
	})

	t.Run("a host bound with a mode the network stopped allowing binds again with an allowed mode", func(t *testing.T) {
		ctx.NextTest(t)
		onlyLibsodium := []string{"libsodium"}
		ctx.Req.NoError(mgmtClient.UpdateNetworkSetting(allowedModesPath, onlyLibsodium))
		ctx.Req.True(router.WaitForNetworkSetting(allowedModesPath, netsettings.Value{Type: netsettings.TypeStringList, StringList: onlyLibsodium}, netsettings.SourceStored, 10*time.Second),
			"the router should hold e2ee.allowedModes = [libsodium] before the bind")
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
		newTestServer(listener, echoUntilClosed).start()
		_, dialCreds, err := mgmtClient.CreateAndEnrollOttIdentity(false)
		ctx.Req.NoError(err)
		dialCreds.CaPool = ctx.ControllerCaPool()
		dialContext, err := ziti.NewContext(&ziti.Config{
			ZtAPI:       "https://" + ctx.ApiHost + EdgeClientApiPath,
			Credentials: dialCreds,
		})
		ctx.Req.NoError(err)
		defer dialContext.Close()
		firstConn, err := dialContext.Dial(serviceName)
		ctx.Req.NoError(err, "the dialer should read e2ee.allowedModes = [libsodium] on its first dial")
		ctx.Req.NoError(firstConn.Close())
		onlyTls13 := []string{"tls13"}
		ctx.Req.NoError(mgmtClient.UpdateNetworkSetting(allowedModesPath, onlyTls13))
		ctx.Req.True(router.WaitForNetworkSetting(allowedModesPath, netsettings.Value{Type: netsettings.TypeStringList, StringList: onlyTls13}, netsettings.SourceStored, 10*time.Second),
			"the router should hold e2ee.allowedModes = [tls13] before the dial")

		conn, err := dialUntil(dialContext, serviceName, 30*time.Second)

		ctx.Req.NoError(err, "the router should close the [libsodium] bind and the host should bind again with tls13")
		defer func() { _ = conn.Close() }()
		mode, err := connE2EEMode(conn)
		ctx.Req.NoError(err)
		ctx.Req.Equal("tls13", mode)
	})
}
