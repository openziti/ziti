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
	"strings"
	"testing"
	"time"

	"github.com/openziti/channel/v5"
	idlib "github.com/openziti/identity"
	"github.com/openziti/sdk-golang/v2/ziti/edge"
	"github.com/openziti/transport/v2"
)

// Test_Revocation_Cert_Router_Connect tests that an edge router refuses a new SDK connection once
// the presented certificate, or the certificate that authenticated the API session, has a CERTFP
// revocation.
func Test_Revocation_Cert_Router_Connect(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Teardown()
	ctx.StartServer()
	ctx.RequireAdminManagementApiLogin()
	edgeRouter := ctx.CreateEnrollAndStartEdgeRouter()

	adminClient := ctx.NewEdgeManagementApi(nil)
	_, err := adminClient.Authenticate(ctx.NewAdminCredentials(), nil)
	ctx.Req.NoError(err)
	_, err = adminClient.CreateEdgeRouterPolicy([]string{"#all"}, []string{"#all"})
	ctx.Req.NoError(err)

	t.Run("a connection presenting the authenticating certificate is refused after it is revoked", func(t *testing.T) {
		ctx.testContextChanged(t)

		_, creds, err := adminClient.CreateAndEnrollOttIdentity(false)
		ctx.Req.NoError(err)
		creds.CaPool = ctx.ControllerCaPool()
		accessToken, _, err := ctx.NewEdgeClientApi(nil).OidcAccessToken(creds)
		ctx.Req.NoError(err)
		client := ctx.NewEdgeClientApiWithToken(accessToken)
		tlsCfg := client.Components.TlsAwareTransport.GetTlsClientConfig()
		tlsCfg.Certificates = creds.TlsCerts()
		client.Components.TlsAwareTransport.SetTlsClientConfig(tlsCfg)
		routers, err := client.ListCurrentIdentityEdgeRouters()
		ctx.Req.NoError(err)
		ctx.Req.Len(routers, 1)
		routerAddress, err := transport.ParseAddress(strings.Replace(routers[0].SupportedProtocols["tls"], "//", "", 1))
		ctx.Req.NoError(err)
		dialer := channel.NewClassicDialer(channel.DialerConfig{
			Identity: idlib.NewIdentity(creds.GetIdentity()),
			Endpoint: routerAddress,
			Headers:  map[int32][]byte{edge.SessionTokenHeader: []byte(accessToken)},
		})
		underlay, err := dialer.Create(5 * time.Second)
		ctx.Req.NoError(err, "the connection must succeed before the revocation")
		ctx.Req.NoError(underlay.Close())
		revocation, err := adminClient.CreateRevocationWithCredentials(creds)
		ctx.Req.NoError(err)
		ctx.Req.True(edgeRouter.WaitForRevocation(revocation.ID, 10*time.Second), "the router data model should receive the CERTFP revocation")

		_, err = dialer.Create(5 * time.Second)

		ctx.Req.Error(err, "the router must refuse a connection that presents a revoked certificate")
	})

	t.Run("a connection presenting a valid API session certificate is closed after the authenticating certificate is revoked", func(t *testing.T) {
		ctx.testContextChanged(t)

		_, creds, err := adminClient.CreateAndEnrollOttIdentity(false)
		ctx.Req.NoError(err)
		creds.CaPool = ctx.ControllerCaPool()
		accessToken, _, err := ctx.NewEdgeClientApi(nil).OidcAccessToken(creds)
		ctx.Req.NoError(err)
		client := ctx.NewEdgeClientApiWithToken(accessToken)
		tlsCfg := client.Components.TlsAwareTransport.GetTlsClientConfig()
		tlsCfg.Certificates = creds.TlsCerts()
		client.Components.TlsAwareTransport.SetTlsClientConfig(tlsCfg)
		routers, err := client.ListCurrentIdentityEdgeRouters()
		ctx.Req.NoError(err)
		ctx.Req.Len(routers, 1)
		routerAddress, err := transport.ParseAddress(strings.Replace(routers[0].SupportedProtocols["tls"], "//", "", 1))
		ctx.Req.NoError(err)
		_, apiSessionTlsCerts, err := client.CreateCurrentApiSessionCertificateWithKey()
		ctx.Req.NoError(err)
		apiSessionCert, err := x509.ParseCertificate(apiSessionTlsCerts[0].Certificate[0])
		ctx.Req.NoError(err)
		dialer := channel.NewClassicDialer(channel.DialerConfig{
			Identity: idlib.NewIdentity(idlib.NewClientTokenIdentityWithPool([]*x509.Certificate{apiSessionCert}, apiSessionTlsCerts[0].PrivateKey, ctx.ControllerCaPool())),
			Endpoint: routerAddress,
			Headers:  map[int32][]byte{edge.SessionTokenHeader: []byte(accessToken)},
		})
		acceptedUnderlay, err := dialer.Create(5 * time.Second)
		ctx.Req.NoError(err, "the connection presenting the API session certificate must succeed before the revocation")
		acceptedRxErr := make(chan error, 1)
		go func() {
			_, rxErr := acceptedUnderlay.Rx()
			acceptedRxErr <- rxErr
		}()
		select {
		case rxErr := <-acceptedRxErr:
			ctx.Req.Failf("the router closed the connection before the revocation", "%v", rxErr)
		case <-time.After(time.Second):
		}
		ctx.Req.NoError(acceptedUnderlay.Close())
		revocation, err := adminClient.CreateRevocationWithCredentials(creds)
		ctx.Req.NoError(err)
		ctx.Req.True(edgeRouter.WaitForRevocation(revocation.ID, 10*time.Second), "the router data model should receive the CERTFP revocation")

		underlay, err := dialer.Create(5 * time.Second)

		if err == nil {
			rxErrs := make(chan error, 1)
			go func() {
				_, rxErr := underlay.Rx()
				rxErrs <- rxErr
			}()
			select {
			case rxErr := <-rxErrs:
				ctx.Req.Error(rxErr, "the router must close the connection instead of sending on it")
			case <-time.After(2 * time.Second):
				ctx.Req.Fail("the router must close a connection whose API session was authenticated by a revoked certificate")
			}
		}
	})
}
