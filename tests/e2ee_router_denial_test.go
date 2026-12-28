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
	"testing"
	"time"

	"github.com/openziti/channel/v5"
	"github.com/openziti/edge-api/rest_model"
	"github.com/openziti/sdk-golang/v2/ziti"
	"github.com/openziti/sdk-golang/v2/ziti/edge"
	"github.com/openziti/ziti/v2/common/eid"
	"github.com/openziti/ziti/v2/common/netsettings"
)

func Test_E2EE_RouterDenial(t *testing.T) {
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

	t.Run("a connect with an E2EE Supported Modes header over 256 KiB is denied with E2eeHeaderTooLarge", func(t *testing.T) {
		ctx.NextTest(t)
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
		dialer, err := NewEdgeRouterChannelHelper(dialContext, serviceName, rest_model.DialBindDial, 10*time.Second)
		ctx.Req.NoError(err)
		defer func() { _ = dialer.Close() }()
		headers := channel.Headers{
			edge.E2EESupportedModesHeader: bytes.Repeat([]byte("a"), 256*1024+1),
		}

		reply, err := dialer.Connect(headers, 10*time.Second)

		ctx.Req.NoError(err)
		ctx.Req.Equal(edge.ContentTypeStateClosed, reply.ContentType, "the edge router should refuse the connect")
		edgeErr := edge.ErrorFromMsg(reply)
		ctx.Req.NotNil(edgeErr, "the refusal should have a structured error")
		ctx.Req.Equal(edge.ErrorCodeE2eeHeaderTooLarge, edgeErr.Code, "got: %s", edgeErr.Message)
		ctx.Req.Contains(edgeErr.Message, "the limit is 262144 bytes")
	})

	t.Run("a bind with an E2EE mode that the network does not allow is denied with E2eeNoSupportedMode", func(t *testing.T) {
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
		host, err := NewEdgeRouterChannelHelper(hostContext, serviceName, rest_model.DialBindBind, 10*time.Second)
		ctx.Req.NoError(err)
		defer func() { _ = host.Close() }()
		headers := channel.Headers{
			edge.E2EESupportedModesHeader: []byte("mode-not-allowed"),
		}

		reply, err := host.Bind(headers, 10*time.Second)

		ctx.Req.NoError(err)
		ctx.Req.Equal(edge.ContentTypeStateClosed, reply.ContentType, "the edge router should refuse the bind")
		edgeErr := edge.ErrorFromMsg(reply)
		ctx.Req.NotNil(edgeErr, "the refusal should have a structured error")
		ctx.Req.Equal(edge.ErrorCodeE2eeNoSupportedMode, edgeErr.Code, "got: %s", edgeErr.Message)
		ctx.Req.Contains(edgeErr.Message, "the host supports no end-to-end encryption mode this network allows")
	})

	t.Run("a connect with a dial nonce of 5 characters is denied with E2eeInvalidDialNonce", func(t *testing.T) {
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
		host, err := NewEdgeRouterChannelHelper(hostContext, serviceName, rest_model.DialBindBind, 10*time.Second)
		ctx.Req.NoError(err)
		defer func() { _ = host.Close() }()
		bindReply, err := host.Bind(channel.Headers{edge.E2EESupportedModesHeader: []byte("tls13")}, 10*time.Second)
		ctx.Req.NoError(err)
		ctx.Req.Equal(edge.ContentTypeStateConnected, bindReply.ContentType, "the bind should be accepted: %s", string(bindReply.Body))
		ctx.Req.NoError(host.WaitForBindSuccess(10 * time.Second))
		_, dialCreds, err := mgmtClient.CreateAndEnrollOttIdentity(false)
		ctx.Req.NoError(err)
		dialCreds.CaPool = ctx.ControllerCaPool()
		dialContext, err := ziti.NewContext(&ziti.Config{
			ZtAPI:       "https://" + ctx.ApiHost + EdgeClientApiPath,
			Credentials: dialCreds,
		})
		ctx.Req.NoError(err)
		defer dialContext.Close()
		dialer, err := NewEdgeRouterChannelHelper(dialContext, serviceName, rest_model.DialBindDial, 10*time.Second)
		ctx.Req.NoError(err)
		defer func() { _ = dialer.Close() }()
		headers := channel.Headers{
			edge.E2EESupportedModesHeader: []byte("tls13"),
			edge.E2EEDialNonceHeader:      []byte("short"),
		}

		reply, err := dialer.Connect(headers, 10*time.Second)

		ctx.Req.NoError(err)
		ctx.Req.Equal(edge.ContentTypeStateClosed, reply.ContentType, "the connect should be refused")
		edgeErr := edge.ErrorFromMsg(reply)
		ctx.Req.NotNil(edgeErr, "the refusal should have a structured error")
		ctx.Req.Equal(edge.ErrorCodeE2eeInvalidDialNonce, edgeErr.Code, "got: %s", edgeErr.Message)
	})

	t.Run("a host receives the E2EE Determined Mode and Circuit JWT of the controller when the dialer sends its own", func(t *testing.T) {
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
		host, err := NewEdgeRouterChannelHelper(hostContext, serviceName, rest_model.DialBindBind, 10*time.Second)
		ctx.Req.NoError(err)
		defer func() { _ = host.Close() }()
		bindReply, err := host.Bind(channel.Headers{edge.E2EESupportedModesHeader: []byte("tls13")}, 10*time.Second)
		ctx.Req.NoError(err)
		ctx.Req.Equal(edge.ContentTypeStateConnected, bindReply.ContentType, "the bind should be accepted: %s", string(bindReply.Body))
		ctx.Req.NoError(host.WaitForBindSuccess(10 * time.Second))
		_, dialCreds, err := mgmtClient.CreateAndEnrollOttIdentity(false)
		ctx.Req.NoError(err)
		dialCreds.CaPool = ctx.ControllerCaPool()
		dialContext, err := ziti.NewContext(&ziti.Config{
			ZtAPI:       "https://" + ctx.ApiHost + EdgeClientApiPath,
			Credentials: dialCreds,
		})
		ctx.Req.NoError(err)
		defer dialContext.Close()
		dialer, err := NewEdgeRouterChannelHelper(dialContext, serviceName, rest_model.DialBindDial, 10*time.Second)
		ctx.Req.NoError(err)
		defer func() { _ = dialer.Close() }()
		forgedJwt := []byte("forged-circuit-jwt")
		headers := channel.Headers{
			edge.E2EESupportedModesHeader: []byte("tls13"),
			edge.E2EEDialNonceHeader:      []byte("0123456789abcdef0123456789abcdef"),
			edge.E2EEDeterminedModeHeader: []byte("legacy"),
			edge.E2EECircuitJWTHeader:     forgedJwt,
		}

		reply, err := dialer.Connect(headers, 10*time.Second)

		ctx.Req.NoError(err)
		ctx.Req.Equal(edge.ContentTypeStateConnected, reply.ContentType, "the connect should be accepted: %s", string(reply.Body))
		dial, err := host.WaitForDial(10 * time.Second)
		ctx.Req.NoError(err)
		ctx.Req.Equal("tls13", string(dial.Headers[edge.E2EEDeterminedModeHeader]), "the host should get the mode the controller determined, not the dialer's legacy")
		ctx.Req.NotEmpty(dial.Headers[edge.E2EECircuitJWTHeader], "the host should get a Circuit JWT")
		ctx.Req.NotEqual(forgedJwt, dial.Headers[edge.E2EECircuitJWTHeader], "the host should not get the Circuit JWT the dialer sent")
		ctx.Req.Equal("tls13", string(reply.Headers[edge.E2EEDeterminedModeHeader]), "the dialer should get the mode the controller determined")
		ctx.Req.NotEqual(forgedJwt, reply.Headers[edge.E2EECircuitJWTHeader], "the dialer should not get back the Circuit JWT it sent")
	})

	t.Run("a bind without E2EE Supported Modes is denied with E2eeLegacyNotAllowed when e2ee.allowLegacy is false", func(t *testing.T) {
		ctx.NextTest(t)
		notAllowed := netsettings.Value{Type: netsettings.TypeBool, Bool: false}
		ctx.Req.NoError(mgmtClient.UpdateNetworkSetting(allowLegacyPath, false))
		defer func() { _ = mgmtClient.UpdateNetworkSetting(allowLegacyPath, true) }()
		ctx.Req.True(router.WaitForNetworkSetting(allowLegacyPath, notAllowed, netsettings.SourceStored, 10*time.Second),
			"the router should hold e2ee.allowLegacy = false before the bind")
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
		host, err := NewEdgeRouterChannelHelper(hostContext, serviceName, rest_model.DialBindBind, 10*time.Second)
		ctx.Req.NoError(err)
		defer func() { _ = host.Close() }()

		reply, err := host.Bind(nil, 10*time.Second)

		ctx.Req.NoError(err)
		ctx.Req.Equal(edge.ContentTypeStateClosed, reply.ContentType, "the edge router should refuse the bind")
		edgeErr := edge.ErrorFromMsg(reply)
		ctx.Req.NotNil(edgeErr, "the refusal should have a structured error")
		ctx.Req.Equal(edge.ErrorCodeE2eeLegacyNotAllowed, edgeErr.Code, "got: %s", edgeErr.Message)
		ctx.Req.Contains(edgeErr.Message, "the host sent no end-to-end encryption modes")
	})
}
