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
	"crypto/x509"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/openziti/edge-api/rest_model"
	edge_apis "github.com/openziti/sdk-golang/v2/edge-apis"
	"github.com/openziti/sdk-golang/v2/ziti"
	"github.com/openziti/ziti/v2/common/eid"
	"github.com/openziti/ziti/v2/common/netsettings"
)

// newCredentialsWithoutSpiffeId creates an identity and returns credentials for it whose client certificate
// chains to the network's signing certificate and does not have a SPIFFE ID.
func newCredentialsWithoutSpiffeId(ctx *TestContext, mgmtClient *ManagementHelperClient) (*edge_apis.CertCredentials, error) {
	identityLoc, err := mgmtClient.CreateIdentity(uuid.NewString(), false)
	if err != nil {
		return nil, fmt.Errorf("could not create the identity: %w", err)
	}

	signer := ctx.EdgeController.AppEnv.ApiClientCsrSigner
	clientCert, clientKey, err := generateCaSignedClientCert(signer.Cert(), signer.Signer(), uuid.NewString())
	if err != nil {
		return nil, fmt.Errorf("could not sign the client certificate: %w", err)
	}

	if err = ctx.Managers.CreateCertAuthenticator(identityLoc.ID, clientCert, false); err != nil {
		return nil, fmt.Errorf("could not create the certificate authenticator: %w", err)
	}

	certChain := append([]*x509.Certificate{clientCert}, ctx.EdgeController.AppEnv.GetConfig().Edge.Enrollment.SigningCert.GetX509ActiveClientCertChain()...)
	creds := edge_apis.NewCertCredentials(certChain, clientKey)
	creds.CaPool = ctx.ControllerCaPool()

	return creds, nil
}

func Test_E2EE_ApiSessionCertificate(t *testing.T) {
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
		"the router should hold an e2ee.allowedModes of tls13 alone")

	ztApi := "https://" + ctx.ApiHost + EdgeClientApiPath

	t.Run("a dialer whose client certificate does not have a SPIFFE ID dials in tls13 mode", func(t *testing.T) {
		ctx.NextTest(t)
		serviceName := eid.New()
		_, err := mgmtClient.CreateService(serviceName, false, nil)
		ctx.Req.NoError(err)
		_, hostCreds, err := mgmtClient.CreateAndEnrollOttIdentity(false)
		ctx.Req.NoError(err)
		hostCreds.CaPool = ctx.ControllerCaPool()
		hostContext, err := ziti.NewContext(&ziti.Config{ZtAPI: ztApi, Credentials: hostCreds})
		ctx.Req.NoError(err)
		defer hostContext.Close()
		listener, err := hostContext.Listen(serviceName)
		ctx.Req.NoError(err)
		defer func() { _ = listener.Close() }()
		newTestServer(listener, greetUntilClosed).start()
		dialCreds, err := newCredentialsWithoutSpiffeId(ctx, mgmtClient)
		ctx.Req.NoError(err)
		dialContext, err := ziti.NewContext(&ziti.Config{ZtAPI: ztApi, Credentials: dialCreds})
		ctx.Req.NoError(err)
		defer dialContext.Close()

		conn := ctx.WrapConn(dialContext.Dial(serviceName))

		defer func() { _ = conn.Close() }()
		mode, err := connE2EEMode(conn.Conn)
		ctx.Req.NoError(err)
		ctx.Req.Equal("tls13", mode, "the dialer should present an API Session Certificate, not fall back to Legacy E2EE")
		conn.WriteString("dialer", time.Second)
		conn.ReadExpected("hello, dialer", 5*time.Second)
	})

	t.Run("a host whose client certificate does not have a SPIFFE ID hosts in tls13 mode", func(t *testing.T) {
		ctx.NextTest(t)
		serviceName := eid.New()
		_, err := mgmtClient.CreateService(serviceName, false, nil)
		ctx.Req.NoError(err)
		hostCreds, err := newCredentialsWithoutSpiffeId(ctx, mgmtClient)
		ctx.Req.NoError(err)
		hostContext, err := ziti.NewContext(&ziti.Config{ZtAPI: ztApi, Credentials: hostCreds})
		ctx.Req.NoError(err)
		defer hostContext.Close()
		listener, err := hostContext.Listen(serviceName)
		ctx.Req.NoError(err)
		defer func() { _ = listener.Close() }()
		newTestServer(listener, greetUntilClosed).start()
		_, dialCreds, err := mgmtClient.CreateAndEnrollOttIdentity(false)
		ctx.Req.NoError(err)
		dialCreds.CaPool = ctx.ControllerCaPool()
		dialContext, err := ziti.NewContext(&ziti.Config{ZtAPI: ztApi, Credentials: dialCreds})
		ctx.Req.NoError(err)
		defer dialContext.Close()

		conn := ctx.WrapConn(dialContext.Dial(serviceName))

		defer func() { _ = conn.Close() }()
		mode, err := connE2EEMode(conn.Conn)
		ctx.Req.NoError(err)
		ctx.Req.Equal("tls13", mode, "the host should present an API Session Certificate, not fall back to Legacy E2EE")
		conn.WriteString("host", time.Second)
		conn.ReadExpected("hello, host", 5*time.Second)
	})
}
