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
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/openziti/edge-api/rest_model"
	"github.com/openziti/sdk-golang/v2/ziti"
	"github.com/openziti/ziti/v2/common/eid"
	"github.com/openziti/ziti/v2/common/pb/cmd_pb"
	fabricRouter "github.com/openziti/ziti/v2/controller/rest_client/router"
	fabricService "github.com/openziti/ziti/v2/controller/rest_client/service"
	fabricTerminator "github.com/openziti/ziti/v2/controller/rest_client/terminator"
	fabricRestModel "github.com/openziti/ziti/v2/controller/rest_model"
	"github.com/openziti/ziti/v2/router/enroll"
	routerEnv "github.com/openziti/ziti/v2/router/env"
)

const (
	tlsDialersRouter1Link = "127.0.0.1:6004"
	tlsDialersRouter2Link = "127.0.0.1:6005"

	tlsDialersRouter2WssLink = "127.0.0.1:6006"

	tlsEnrollmentApiProxy = "127.0.0.1:6316"

	// tlsEnrollmentCallsBeforeRequest is the number of connections router enrollment opens before the
	// enrollment request: one to read the controller's certificate and one to fetch its CA bundle.
	tlsEnrollmentCallsBeforeRequest = 2

	tlsDialersWait = 15 * time.Second

	tlsTunnelerHostConfigTypeId = "NH5p4FpGR"
)

// tlsDialerTargets holds a config set and the proxy addresses its routers dial. Each config set has
// its own proxy addresses, so a router still running from another config set cannot reach them.
type tlsDialerTargets struct {
	configSet        ConfigSet
	ctrlProxy        string
	router1LinkProxy string
	router2LinkProxy string
	wssLinkProxy     string
	amqpBroker       string
	serviceBus       string
	jwksEndpoint     string
	ctrlChanListener string

	transportProxyListener     string
	transportTerminator        string
	edgeTransportProxyListener string
	edgeTransportTerminator    string
}

// Test_TlsConfig_Dialers verifies what each dialer offers in its TLS ClientHello when only TLS 1.3 with
// the X25519MLKEM768 key exchange is configured, once through the root tls sections and once through
// each dialer's own tls section. Each dial passes through a proxy that records the ClientHello.
func Test_TlsConfig_Dialers(t *testing.T) {
	targets := []tlsDialerTargets{
		{
			configSet:        TlsDialersRoot,
			ctrlProxy:        "127.0.0.1:6272",
			router1LinkProxy: "127.0.0.1:6014",
			router2LinkProxy: "127.0.0.1:6015",
			wssLinkProxy:     "127.0.0.1:6018",
			amqpBroker:       "127.0.0.1:5681",
			serviceBus:       "127.0.0.1:5683",
			jwksEndpoint:     "127.0.0.1:6283",
			ctrlChanListener: "127.0.0.1:6285",

			transportProxyListener:     "127.0.0.1:6291",
			transportTerminator:        "127.0.0.1:6293",
			edgeTransportProxyListener: "127.0.0.1:6297",
			edgeTransportTerminator:    "127.0.0.1:6299",
		},
		{
			configSet:        TlsDialersSections,
			ctrlProxy:        "127.0.0.1:6273",
			router1LinkProxy: "127.0.0.1:6016",
			router2LinkProxy: "127.0.0.1:6017",
			wssLinkProxy:     "127.0.0.1:6019",
			amqpBroker:       "127.0.0.1:5682",
			serviceBus:       "127.0.0.1:5684",
			jwksEndpoint:     "127.0.0.1:6284",
			ctrlChanListener: "127.0.0.1:6286",

			transportProxyListener:     "127.0.0.1:6292",
			transportTerminator:        "127.0.0.1:6294",
			edgeTransportProxyListener: "127.0.0.1:6298",
			edgeTransportTerminator:    "127.0.0.1:6300",
		},
	}

	for _, target := range targets {
		t.Run(target.configSet.Name, func(t *testing.T) {
			ctx := NewTestContextWithConfigSet(t, target.configSet)
			defer ctx.Teardown()

			amqpBroker, err := startClientHelloProxy(target.amqpBroker, "")
			ctx.Req.NoError(err)
			defer amqpBroker.Close()

			serviceBus, err := startClientHelloProxy(target.serviceBus, "")
			ctx.Req.NoError(err)
			defer serviceBus.Close()

			jwksEndpoint, err := startClientHelloProxy(target.jwksEndpoint, "")
			ctx.Req.NoError(err)
			defer jwksEndpoint.Close()

			ctx.StartServer()
			ctx.RequireAdminManagementApiLogin()

			t.Run("the amqp event handler's dial offers only TLS 1.3 and X25519MLKEM768", func(t *testing.T) {
				ctx.testContextChanged(t)

				ctx.Req.Eventually(amqpBroker.HasTls12Refusal, tlsDialersWait, 100*time.Millisecond, "the amqp event handler dials its url")
				hellos := amqpBroker.ClientHellos()
				refusals := amqpBroker.Tls12Refusals()

				for _, hello := range hellos {
					ctx.Req.Equal([]uint16{tls.VersionTLS13}, hello.versions, "the amqp dial offers TLS 1.3 only")
					ctx.Req.Equal([]tls.CurveID{tls.X25519MLKEM768}, hello.curves, "the amqp dial offers X25519MLKEM768 only")
				}
				for _, refusal := range refusals {
					ctx.Req.ErrorContains(refusal, tls12RefusalReason, "the amqp dial fails against a TLS 1.2 only server")
				}
			})

			t.Run("the servicebus event handler's dial offers only TLS 1.3 and X25519MLKEM768", func(t *testing.T) {
				ctx.testContextChanged(t)

				ctx.Req.Eventually(serviceBus.HasTls12Refusal, tlsDialersWait, 100*time.Millisecond, "the servicebus event handler dials its endpoint to send the api session event")
				hellos := serviceBus.ClientHellos()
				refusals := serviceBus.Tls12Refusals()

				for _, hello := range hellos {
					ctx.Req.Equal([]uint16{tls.VersionTLS13}, hello.versions, "the servicebus dial offers TLS 1.3 only")
					ctx.Req.Equal([]tls.CurveID{tls.X25519MLKEM768}, hello.curves, "the servicebus dial offers X25519MLKEM768 only")
				}
				for _, refusal := range refusals {
					ctx.Req.ErrorContains(refusal, tls12RefusalReason, "the servicebus dial fails against a TLS 1.2 only server")
				}
			})

			t.Run("the JWKS fetch offers only TLS 1.3 and X25519MLKEM768", func(t *testing.T) {
				ctx.testContextChanged(t)
				adminManClient := ctx.NewEdgeManagementApi(nil)
				_, err := adminManClient.Authenticate(ctx.NewAdminCredentials(), nil)
				ctx.Req.NoError(err)
				signer := newJwksSignerCreate("https://" + target.jwksEndpoint + "/jwks")
				_, err = adminManClient.CreateExtJwtSigner(signer)
				ctx.Req.NoError(err)
				_, signingKey := newSelfSignedCert("tls dialer test signer")
				jwtToken := jwt.New(jwt.SigningMethodES256)
				jwtToken.Claims = jwt.RegisteredClaims{
					Audience:  []string{*signer.Audience},
					ExpiresAt: &jwt.NumericDate{Time: time.Now().Add(time.Hour)},
					Issuer:    *signer.Issuer,
					Subject:   eid.New(),
				}
				jwtToken.Header["kid"] = eid.New()
				signedJwt, err := jwtToken.SignedString(signingKey)
				ctx.Req.NoError(err)

				_, err = ctx.newAnonymousClientApiRequest().SetHeader("Authorization", "Bearer "+signedJwt).Post("/authenticate?method=ext-jwt")

				ctx.Req.NoError(err)
				ctx.Req.Eventually(jwksEndpoint.HasTls12Refusal, tlsDialersWait, 100*time.Millisecond, "the controller fetches the signer's jwksEndpoint to find the JWT's key")
				hellos := jwksEndpoint.ClientHellos()
				refusals := jwksEndpoint.Tls12Refusals()
				for _, hello := range hellos {
					ctx.Req.Equal([]uint16{tls.VersionTLS13}, hello.versions, "the JWKS fetch offers TLS 1.3 only")
					ctx.Req.Equal([]tls.CurveID{tls.X25519MLKEM768}, hello.curves, "the JWKS fetch offers X25519MLKEM768 only")
				}
				for _, refusal := range refusals {
					ctx.Req.ErrorContains(refusal, tls12RefusalReason, "the JWKS fetch fails against a TLS 1.2 only server")
				}
			})

			t.Run("the controller's dial to a router offers only TLS 1.3 and X25519MLKEM768", func(t *testing.T) {
				ctx.testContextChanged(t)
				ctrlChanListener, err := startClientHelloProxy(target.ctrlChanListener, "")
				ctx.Req.NoError(err)
				defer ctrlChanListener.Close()
				routerId := eid.New()
				createRouterParams := &fabricRouter.CreateRouterParams{
					Router: &fabricRestModel.RouterCreate{
						Cost:              ToPtr(int64(0)),
						CtrlChanListeners: map[string][]string{"tls:" + target.ctrlChanListener: {"default"}},
						Fingerprint:       ToPtr(eid.New()),
						ID:                &routerId,
						Name:              ToPtr(eid.New()),
						NoTraversal:       ToPtr(false),
					},
					Context: context.Background(),
				}

				_, err = ctx.RestClients.Fabric.Router.CreateRouter(createRouterParams, nil)

				ctx.Req.NoError(err)
				ctx.Req.Eventually(ctrlChanListener.HasTls12Refusal, tlsDialersWait, 100*time.Millisecond, "the controller dials the router's ctrl channel listener")
				hellos := ctrlChanListener.ClientHellos()
				refusals := ctrlChanListener.Tls12Refusals()
				for _, hello := range hellos {
					ctx.Req.Equal([]uint16{tls.VersionTLS13}, hello.versions, "the dial to the router offers TLS 1.3 only")
					ctx.Req.Equal([]tls.CurveID{tls.X25519MLKEM768}, hello.curves, "the dial to the router offers X25519MLKEM768 only")
				}
				for _, refusal := range refusals {
					ctx.Req.ErrorContains(refusal, tls12RefusalReason, "the dial to the router fails against a TLS 1.2 only server")
				}
			})

			ctrlProxy, err := startClientHelloProxyWithLimits(target.ctrlProxy, tlsConfigCtrlListener, 1, 0)
			ctx.Req.NoError(err)
			defer ctrlProxy.Close()

			router1LinkProxy, err := startClientHelloProxyWithLimits(target.router1LinkProxy, tlsDialersRouter1Link, 1, 0)
			ctx.Req.NoError(err)
			defer router1LinkProxy.Close()

			router2LinkProxy, err := startClientHelloProxyWithLimits(target.router2LinkProxy, tlsDialersRouter2Link, 1, 0)
			ctx.Req.NoError(err)
			defer router2LinkProxy.Close()

			wssLinkProxy, err := startClientHelloProxyWithLimits(target.wssLinkProxy, tlsDialersRouter2WssLink, 1, 0)
			ctx.Req.NoError(err)
			defer wssLinkProxy.Close()

			endpointsFile := filepath.Join(filepath.Dir(target.configSet.FabricRouters[0]), "endpoints.yml")
			ctx.Req.NoError(os.RemoveAll(endpointsFile), "a controller address saved by an earlier run would bypass the proxy")

			ctx.EnrollFabricRouter("001", "router-1", "testdata/pki/ctrl1/certs/001-client.cert")
			ctx.EnrollFabricRouter("002", "router-2", "testdata/pki/ctrl1/certs/002-client.cert")
			ctx.startFabricRouter(1)
			ctx.startFabricRouter(2)

			t.Run("a router's dial to the controller offers only TLS 1.3 and X25519MLKEM768", func(t *testing.T) {
				ctx.testContextChanged(t)

				ctx.Req.Eventually(ctrlProxy.HasTls12Refusal, tlsDialersWait, 100*time.Millisecond, "a router dials the controller through the proxy")
				hellos := ctrlProxy.ClientHellos()
				refusals := ctrlProxy.Tls12Refusals()

				for _, hello := range hellos {
					ctx.Req.Equal([]uint16{tls.VersionTLS13}, hello.versions, "the dial to the controller offers TLS 1.3 only")
					ctx.Req.Equal([]tls.CurveID{tls.X25519MLKEM768}, hello.curves, "the dial to the controller offers X25519MLKEM768 only")
				}
				for _, refusal := range refusals {
					ctx.Req.ErrorContains(refusal, tls12RefusalReason, "the dial to the controller fails against a TLS 1.2 only server")
				}
			})

			t.Run("a router's link dial offers only TLS 1.3 and X25519MLKEM768", func(t *testing.T) {
				ctx.testContextChanged(t)
				linkProxies := clientHelloProxies{router1LinkProxy, router2LinkProxy}

				ctx.Req.Eventually(linkProxies.HasTls12Refusal, tlsDialersWait, 100*time.Millisecond, "one router dials the other's link listener through a proxy")
				hellos := linkProxies.ClientHellos()
				refusals := linkProxies.Tls12Refusals()

				for _, hello := range hellos {
					ctx.Req.Equal([]uint16{tls.VersionTLS13}, hello.versions, "the link dial offers TLS 1.3 only")
					ctx.Req.Equal([]tls.CurveID{tls.X25519MLKEM768}, hello.curves, "the link dial offers X25519MLKEM768 only")
				}
				for _, refusal := range refusals {
					ctx.Req.ErrorContains(refusal, tls12RefusalReason, "the link dial fails against a TLS 1.2 only server")
				}
			})

			t.Run("a router's link dial over wss offers only TLS 1.3 and X25519MLKEM768", func(t *testing.T) {
				ctx.testContextChanged(t)

				ctx.Req.Eventually(wssLinkProxy.HasTls12Refusal, tlsDialersWait, 100*time.Millisecond, "router 1 dials router 2's wss link listener through the proxy")
				hellos := wssLinkProxy.ClientHellos()
				refusals := wssLinkProxy.Tls12Refusals()

				for _, hello := range hellos {
					ctx.Req.Equal([]uint16{tls.VersionTLS13}, hello.versions, "the wss link dial offers TLS 1.3 only")
					ctx.Req.Equal([]tls.CurveID{tls.X25519MLKEM768}, hello.curves, "the wss link dial offers X25519MLKEM768 only")
				}
				for _, refusal := range refusals {
					ctx.Req.ErrorContains(refusal, tls12RefusalReason, "the wss link dial fails against a TLS 1.2 only server")
				}
			})

			t.Run("a router's dial to a transport terminator offers only TLS 1.3 and X25519MLKEM768", func(t *testing.T) {
				ctx.testContextChanged(t)
				terminator, err := startClientHelloProxy(target.transportTerminator, "")
				ctx.Req.NoError(err)
				defer terminator.Close()
				createServiceParams := &fabricService.CreateServiceParams{
					Service: &fabricRestModel.ServiceCreate{Name: ToPtr("tls-dialers-transport")},
					Context: context.Background(),
				}
				created, err := ctx.RestClients.Fabric.Service.CreateService(createServiceParams, nil)
				ctx.Req.NoError(err)
				createTerminatorParams := &fabricTerminator.CreateTerminatorParams{
					Terminator: &fabricRestModel.TerminatorCreate{
						Address: ToPtr("tls:" + target.transportTerminator),
						Binding: ToPtr("transport"),
						Router:  ToPtr("001"),
						Service: &created.Payload.Data.ID,
					},
					Context: context.Background(),
				}
				_, err = ctx.RestClients.Fabric.Terminator.CreateTerminator(createTerminatorParams, nil)
				ctx.Req.NoError(err)

				conn, err := net.Dial("tcp", target.transportProxyListener)

				ctx.Req.NoError(err)
				defer func() { _ = conn.Close() }()
				ctx.Req.Eventually(terminator.HasTls12Refusal, tlsDialersWait, 100*time.Millisecond, "router 1 dials the transport terminator's address")
				hellos := terminator.ClientHellos()
				refusals := terminator.Tls12Refusals()
				for _, hello := range hellos {
					ctx.Req.Equal([]uint16{tls.VersionTLS13}, hello.versions, "the dial to the terminator offers TLS 1.3 only")
					ctx.Req.Equal([]tls.CurveID{tls.X25519MLKEM768}, hello.curves, "the dial to the terminator offers X25519MLKEM768 only")
				}
				for _, refusal := range refusals {
					ctx.Req.ErrorContains(refusal, tls12RefusalReason, "the dial to the terminator fails against a TLS 1.2 only server")
				}
			})

			t.Run("a router's dial to an edge_transport terminator offers only TLS 1.3 and X25519MLKEM768", func(t *testing.T) {
				ctx.testContextChanged(t)
				terminator, err := startClientHelloProxy(target.edgeTransportTerminator, "")
				ctx.Req.NoError(err)
				defer terminator.Close()
				createServiceParams := &fabricService.CreateServiceParams{
					Service: &fabricRestModel.ServiceCreate{Name: ToPtr("tls-dialers-edge-transport")},
					Context: context.Background(),
				}
				created, err := ctx.RestClients.Fabric.Service.CreateService(createServiceParams, nil)
				ctx.Req.NoError(err)
				createTerminatorParams := &fabricTerminator.CreateTerminatorParams{
					Terminator: &fabricRestModel.TerminatorCreate{
						Address: ToPtr("tls:" + target.edgeTransportTerminator),
						Binding: ToPtr("edge_transport"),
						Router:  ToPtr("001"),
						Service: &created.Payload.Data.ID,
					},
					Context: context.Background(),
				}
				_, err = ctx.RestClients.Fabric.Terminator.CreateTerminator(createTerminatorParams, nil)
				ctx.Req.NoError(err)

				conn, err := net.Dial("tcp", target.edgeTransportProxyListener)

				ctx.Req.NoError(err)
				defer func() { _ = conn.Close() }()
				ctx.Req.Eventually(terminator.HasTls12Refusal, tlsDialersWait, 100*time.Millisecond, "router 1 dials the edge_transport terminator's address")
				hellos := terminator.ClientHellos()
				refusals := terminator.Tls12Refusals()
				for _, hello := range hellos {
					ctx.Req.Equal([]uint16{tls.VersionTLS13}, hello.versions, "the dial to the terminator offers TLS 1.3 only")
					ctx.Req.Equal([]tls.CurveID{tls.X25519MLKEM768}, hello.curves, "the dial to the terminator offers X25519MLKEM768 only")
				}
				for _, refusal := range refusals {
					ctx.Req.ErrorContains(refusal, tls12RefusalReason, "the dial to the terminator fails against a TLS 1.2 only server")
				}
			})
		})
	}
}

// tlsClusterDialerTarget holds a clustered controller config set and the address of the peer it is
// told to add.
type tlsClusterDialerTarget struct {
	configSet ConfigSet
	peer      string
}

// Test_TlsConfig_ClusterDialer verifies what a clustered controller offers in its TLS ClientHello when
// it dials a peer controller and only TLS 1.3 with the X25519MLKEM768 key exchange is configured, once
// through the root tls section and once through the cluster.dialer.tls section.
func Test_TlsConfig_ClusterDialer(t *testing.T) {
	targets := []tlsClusterDialerTarget{
		{configSet: TlsClusterDialerRoot, peer: "127.0.0.1:6287"},
		{configSet: TlsClusterDialerSections, peer: "127.0.0.1:6288"},
	}

	for _, target := range targets {
		t.Run(target.configSet.Name, func(t *testing.T) {
			ctx := NewTestContextWithConfigSet(t, target.configSet)
			defer ctx.Teardown()
			ctx.StartHaCluster(TlsClusterDialerDataDir)
			raftCtrl := ctx.requireRaftController(ctx.fabricController)
			peer, err := startClientHelloProxy(target.peer, "")
			ctx.Req.NoError(err)
			defer peer.Close()

			err = raftCtrl.HandleAddPeer(&cmd_pb.AddPeerRequest{Addr: "tls:" + target.peer, IsVoter: true})

			ctx.Req.Error(err, "the peer accepts TLS 1.2 only")
			ctx.Req.Eventually(peer.HasTls12Refusal, tlsDialersWait, 100*time.Millisecond, "the controller dials the peer it is told to add")
			hellos := peer.ClientHellos()
			refusals := peer.Tls12Refusals()
			for _, hello := range hellos {
				ctx.Req.Equal([]uint16{tls.VersionTLS13}, hello.versions, "the dial to the peer offers TLS 1.3 only")
				ctx.Req.Equal([]tls.CurveID{tls.X25519MLKEM768}, hello.curves, "the dial to the peer offers X25519MLKEM768 only")
			}
			for _, refusal := range refusals {
				ctx.Req.ErrorContains(refusal, tls12RefusalReason, "the dial to the peer fails against a TLS 1.2 only server")
			}
		})
	}
}

// tlsTunnelerTarget holds a tunneler router config set and the address its hosted service's health
// check requests.
type tlsTunnelerTarget struct {
	configSet   ConfigSet
	healthCheck string
}

// Test_TlsConfig_TunnelerHealthCheck verifies what a tunneler router offers in its TLS ClientHello when
// it runs an https health check and only TLS 1.3 with the X25519MLKEM768 key exchange is configured,
// once through the root tls section and once through the tunnel listener's options.tls section.
func Test_TlsConfig_TunnelerHealthCheck(t *testing.T) {
	targets := []tlsTunnelerTarget{
		{configSet: TlsTunnelerRoot, healthCheck: "127.0.0.1:6295"},
		{configSet: TlsTunnelerSections, healthCheck: "127.0.0.1:6296"},
	}

	for _, target := range targets {
		t.Run(target.configSet.Name, func(t *testing.T) {
			ctx := NewTestContextWithConfigSet(t, target.configSet)
			defer ctx.Teardown()
			ctx.StartServer()
			ctx.RequireAdminManagementApiLogin()
			adminManClient := ctx.NewEdgeManagementApi(nil)
			_, err := adminManClient.Authenticate(ctx.NewAdminCredentials(), nil)
			ctx.Req.NoError(err)
			_, err = adminManClient.CreateServicePolicy(rest_model.DialBindBind, []string{"#all"}, []string{"#all"}, nil)
			ctx.Req.NoError(err)
			_, err = adminManClient.CreateEdgeRouterPolicy([]string{"#all"}, []string{"#all"})
			ctx.Req.NoError(err)
			_, err = adminManClient.CreateServiceEdgeRouterPolicy([]string{"#all"}, []string{"#all"})
			ctx.Req.NoError(err)
			healthCheck, err := startClientHelloProxy(target.healthCheck, "")
			ctx.Req.NoError(err)
			defer healthCheck.Close()
			hostConfig, err := adminManClient.CreateConfig(tlsTunnelerHostConfigTypeId, map[string]interface{}{
				"address":  "127.0.0.1",
				"port":     8171,
				"protocol": "tcp",
				"httpChecks": []map[string]interface{}{
					{"interval": "1s", "timeout": "500ms", "url": "https://" + target.healthCheck + "/"},
				},
			})
			ctx.Req.NoError(err)
			_, err = adminManClient.CreateService(eid.New(), true, []string{hostConfig.ID})
			ctx.Req.NoError(err)

			ctx.CreateEnrollAndStartTunnelerEdgeRouter()

			ctx.Req.Eventually(healthCheck.HasTls12Refusal, tlsDialersWait, 100*time.Millisecond, "the tunneler runs the hosted service's https health check")
			hellos := healthCheck.ClientHellos()
			refusals := healthCheck.Tls12Refusals()
			for _, hello := range hellos {
				ctx.Req.Equal([]uint16{tls.VersionTLS13}, hello.versions, "the health check offers TLS 1.3 only")
				ctx.Req.Equal([]tls.CurveID{tls.X25519MLKEM768}, hello.curves, "the health check offers X25519MLKEM768 only")
			}
			for _, refusal := range refusals {
				ctx.Req.ErrorContains(refusal, tls12RefusalReason, "the health check fails against a TLS 1.2 only server")
			}
		})
	}
}

// Test_TlsConfig_RouterEnrollment verifies what router enrollment offers in its TLS ClientHello when
// the router's config allows only TLS 1.3 with the X25519MLKEM768 key exchange, once through the root
// tls section and once through the edge.enrollment.tls section. The enrollment JWT names the
// controller's advertised API address, which is a proxy that records each ClientHello.
func Test_TlsConfig_RouterEnrollment(t *testing.T) {
	for _, configSet := range []ConfigSet{TlsEnrollmentRoot, TlsEnrollmentSections} {
		t.Run(configSet.Name, func(t *testing.T) {
			ctx := NewTestContextWithConfigSet(t, configSet)
			defer ctx.Teardown()
			ctx.StartServer()
			ctx.RequireAdminManagementApiLogin()

			t.Run("enrollment offers only TLS 1.3 and X25519MLKEM768", func(t *testing.T) {
				ctx.testContextChanged(t)
				apiProxy, err := startClientHelloProxy(tlsEnrollmentApiProxy, tlsConfigPrimaryWebListener)
				ctx.Req.NoError(err)
				defer apiProxy.Close()

				ctx.createAndEnrollEdgeRouter(false)

				ctx.Req.True(apiProxy.HasClientHello(), "enrollment calls the API address in the enrollment JWT")
				hellos := apiProxy.ClientHellos()
				for _, hello := range hellos {
					ctx.Req.Equal([]uint16{tls.VersionTLS13}, hello.versions, "enrollment offers TLS 1.3 only")
					ctx.Req.Equal([]tls.CurveID{tls.X25519MLKEM768}, hello.curves, "enrollment offers X25519MLKEM768 only")
				}
			})

			t.Run("the enrollment request fails against a TLS 1.2 only server", func(t *testing.T) {
				ctx.testContextChanged(t)
				apiProxy, err := startClientHelloProxyWithLimits(tlsEnrollmentApiProxy, tlsConfigPrimaryWebListener, 0, tlsEnrollmentCallsBeforeRequest)
				ctx.Req.NoError(err)
				defer apiProxy.Close()
				created := ctx.requireCreateEdgeRouter(false)
				enrollmentJwt := ctx.AdminManagementSession.getEdgeRouterJwt(created.id)
				routerConfig, err := routerEnv.LoadConfigWithOptions(ctx.configSet.EdgeRouter, false)
				ctx.Req.NoError(err)
				enroller := enroll.NewRestEnroller(routerConfig)
				var keyAlg ziti.KeyAlgVar
				ctx.Req.NoError(keyAlg.Set("RSA"))

				err = enroller.Enroll([]byte(enrollmentJwt), true, "", keyAlg)

				ctx.Req.Error(err, "the enrollment request reaches a TLS 1.2 only server")
				refusals := apiProxy.Tls12Refusals()
				ctx.Req.NotEmpty(refusals, "the proxy answers the enrollment request as a TLS 1.2 only server")
				for _, refusal := range refusals {
					ctx.Req.ErrorContains(refusal, tls12RefusalReason, "the enrollment request fails against a TLS 1.2 only server")
				}
			})
		})
	}
}

// errClientHelloRecorded ends the proxy's own handshake once the ClientHello is recorded.
var errClientHelloRecorded = errors.New("client hello recorded")

// recordedClientHello holds the TLS versions and key exchange names one ClientHello offered.
type recordedClientHello struct {
	versions []uint16
	curves   []tls.CurveID
}

// errTls12HandshakeCompleted is recorded as a refusal when a dialer completes a TLS 1.2 handshake.
var errTls12HandshakeCompleted = errors.New("the TLS 1.2 handshake completed")

// tls12RefusalReason is the text of the error a TLS 1.2 only server returns for a ClientHello that
// does not offer TLS 1.2.
const tls12RefusalReason = "client offered only unsupported versions"

// clientHelloProxy is a TCP proxy that records the ClientHello of each connection. It answers a
// connection either as a TLS 1.2 only server, recording why that handshake failed, or by forwarding
// the connection, ClientHello included, to its backend. With no backend it answers every connection
// as a TLS 1.2 only server.
type clientHelloProxy struct {
	listener     net.Listener
	backend      string
	refuseFirst  int
	forwardLimit int
	certificate  tls.Certificate
	lock         sync.Mutex
	accepted     int
	hellos       []recordedClientHello
	refusals     []error
}

// startClientHelloProxy listens on address and forwards each connection to backend.
func startClientHelloProxy(address string, backend string) (*clientHelloProxy, error) {
	return startClientHelloProxyWithLimits(address, backend, 0, 0)
}

// startClientHelloProxyWithLimits listens on address. It answers the first refuseFirst connections as
// a TLS 1.2 only server, forwards the next forwardLimit connections to backend, and answers the rest
// as a TLS 1.2 only server. A forwardLimit of zero forwards every connection after the first
// refuseFirst.
func startClientHelloProxyWithLimits(address string, backend string, refuseFirst int, forwardLimit int) (*clientHelloProxy, error) {
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return nil, err
	}
	cert, key := newSelfSignedCert("tls 1.2 only server")
	proxy := &clientHelloProxy{
		listener:     listener,
		backend:      backend,
		refuseFirst:  refuseFirst,
		forwardLimit: forwardLimit,
		certificate:  tls.Certificate{Certificate: [][]byte{cert.Raw}, PrivateKey: key},
	}
	go proxy.accept()
	return proxy, nil
}

// Close stops the proxy from accepting connections.
func (self *clientHelloProxy) Close() {
	_ = self.listener.Close()
}

// HasClientHello returns true once the proxy has recorded a ClientHello.
func (self *clientHelloProxy) HasClientHello() bool {
	return len(self.ClientHellos()) > 0
}

// ClientHellos returns every ClientHello the proxy has recorded.
func (self *clientHelloProxy) ClientHellos() []recordedClientHello {
	self.lock.Lock()
	defer self.lock.Unlock()
	return append([]recordedClientHello(nil), self.hellos...)
}

// HasTls12Refusal returns true once a dial has failed against the proxy acting as a TLS 1.2 only server.
func (self *clientHelloProxy) HasTls12Refusal() bool {
	return len(self.Tls12Refusals()) > 0
}

// Tls12Refusals returns the handshake error of every connection the proxy answered as a TLS 1.2 only
// server. A handshake that completed is reported as errTls12HandshakeCompleted.
func (self *clientHelloProxy) Tls12Refusals() []error {
	self.lock.Lock()
	defer self.lock.Unlock()
	return append([]error(nil), self.refusals...)
}

func (self *clientHelloProxy) accept() {
	for {
		conn, err := self.listener.Accept()
		if err != nil {
			return
		}
		if self.refuses(self.nextIndex()) {
			go self.refuse(conn)
		} else {
			go self.forward(conn)
		}
	}
}

// nextIndex returns the zero-based position of the connection just accepted.
func (self *clientHelloProxy) nextIndex() int {
	self.lock.Lock()
	defer self.lock.Unlock()
	index := self.accepted
	self.accepted++
	return index
}

// refuses returns true when the connection at index is answered as a TLS 1.2 only server.
func (self *clientHelloProxy) refuses(index int) bool {
	if self.backend == "" || index < self.refuseFirst {
		return true
	}
	return self.forwardLimit > 0 && index >= self.refuseFirst+self.forwardLimit
}

// addHello stores the versions and key exchange names of a ClientHello.
func (self *clientHelloProxy) addHello(hello *tls.ClientHelloInfo) {
	self.lock.Lock()
	defer self.lock.Unlock()
	self.hellos = append(self.hellos, recordedClientHello{
		versions: append([]uint16(nil), hello.SupportedVersions...),
		curves:   append([]tls.CurveID(nil), hello.SupportedCurves...),
	})
}

// addRefusal stores the result of a handshake the proxy answered as a TLS 1.2 only server.
func (self *clientHelloProxy) addRefusal(err error) {
	if err == nil {
		err = errTls12HandshakeCompleted
	}
	self.lock.Lock()
	defer self.lock.Unlock()
	self.refusals = append(self.refusals, err)
}

// record stores a ClientHello and aborts the proxy's handshake.
func (self *clientHelloProxy) record(hello *tls.ClientHelloInfo) (*tls.Config, error) {
	self.addHello(hello)
	return nil, errClientHelloRecorded
}

// refuse answers conn as a TLS 1.2 only server and records how the handshake ended. A connection that
// sends no ClientHello records nothing.
func (self *clientHelloProxy) refuse(conn net.Conn) {
	defer func() { _ = conn.Close() }()

	responder := &tls12Responder{proxy: self}
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	err := tls.Server(conn, &tls.Config{GetConfigForClient: responder.configForClient}).Handshake()

	if responder.sawClientHello {
		self.addRefusal(err)
	}
}

func (self *clientHelloProxy) forward(conn net.Conn) {
	defer func() { _ = conn.Close() }()

	recorder := &clientHelloRecorder{Conn: conn}
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	_ = tls.Server(recorder, &tls.Config{GetConfigForClient: self.record}).Handshake()
	_ = conn.SetReadDeadline(time.Time{})

	backendConn, err := net.DialTimeout("tcp", self.backend, 5*time.Second)
	if err != nil {
		return
	}
	defer func() { _ = backendConn.Close() }()

	if _, err = backendConn.Write(recorder.received.Bytes()); err != nil {
		return
	}

	go copyAndClose(backendConn, conn)
	_, _ = io.Copy(conn, backendConn)
}

// copyAndClose copies src to dst and closes dst when src ends.
func copyAndClose(dst net.Conn, src net.Conn) {
	_, _ = io.Copy(dst, src)
	_ = dst.Close()
}

// tls12Responder supplies the TLS 1.2 only server settings for one connection and notes whether the
// connection sent a ClientHello.
type tls12Responder struct {
	proxy          *clientHelloProxy
	sawClientHello bool
}

// configForClient records the ClientHello and returns settings that accept TLS 1.2 only.
func (self *tls12Responder) configForClient(hello *tls.ClientHelloInfo) (*tls.Config, error) {
	self.sawClientHello = true
	self.proxy.addHello(hello)
	return &tls.Config{
		Certificates: []tls.Certificate{self.proxy.certificate},
		MinVersion:   tls.VersionTLS12,
		MaxVersion:   tls.VersionTLS12,
	}, nil
}

// clientHelloRecorder keeps the bytes read from a connection and discards writes, so a handshake can
// read a ClientHello without answering it.
type clientHelloRecorder struct {
	net.Conn
	received bytes.Buffer
}

func (self *clientHelloRecorder) Read(p []byte) (int, error) {
	n, err := self.Conn.Read(p)
	self.received.Write(p[:n])
	return n, err
}

func (self *clientHelloRecorder) Write(p []byte) (int, error) {
	return len(p), nil
}

func (self *clientHelloRecorder) Close() error {
	return nil
}

// clientHelloProxies is a group of proxies that stand in front of the listeners one kind of dialer
// can reach.
type clientHelloProxies []*clientHelloProxy

// HasClientHello returns true once any proxy in the group has recorded a ClientHello.
func (self clientHelloProxies) HasClientHello() bool {
	return len(self.ClientHellos()) > 0
}

// ClientHellos returns every ClientHello the proxies in the group have recorded.
func (self clientHelloProxies) ClientHellos() []recordedClientHello {
	var result []recordedClientHello
	for _, proxy := range self {
		result = append(result, proxy.ClientHellos()...)
	}
	return result
}

// HasTls12Refusal returns true once a dial has failed against any proxy in the group acting as a TLS
// 1.2 only server.
func (self clientHelloProxies) HasTls12Refusal() bool {
	return len(self.Tls12Refusals()) > 0
}

// Tls12Refusals returns the handshake error of every connection the proxies in the group answered as
// a TLS 1.2 only server.
func (self clientHelloProxies) Tls12Refusals() []error {
	var result []error
	for _, proxy := range self {
		result = append(result, proxy.Tls12Refusals()...)
	}
	return result
}
