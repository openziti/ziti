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

package router

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openziti/channel/v5"
	"github.com/openziti/identity"
	"github.com/openziti/ziti/v2/common/capabilities"
	"github.com/openziti/ziti/v2/router/env"
	"github.com/openziti/ziti/v2/router/xgress_common"
	"github.com/stretchr/testify/require"
)

const e2eeModesTestRouterId = "test-router"

// e2eeModesTestIdentity supplies the router's client cert and server cert.
type e2eeModesTestIdentity struct {
	identity.Identity
	cert       *tls.Certificate
	serverCert *tls.Certificate
}

func (self *e2eeModesTestIdentity) Cert() *tls.Certificate {
	return self.cert
}

func (self *e2eeModesTestIdentity) ServerCert() []*tls.Certificate {
	return []*tls.Certificate{self.serverCert}
}

// e2eeModesTestChannel is a control channel that records whether it was closed.
type e2eeModesTestChannel struct {
	channel.Channel
	closed atomic.Bool
}

func (self *e2eeModesTestChannel) Id() string {
	return "test-ctrl"
}

func (self *e2eeModesTestChannel) Close() error {
	self.closed.Store(true)
	return nil
}

// newE2EEModesTestCert returns a self-signed certificate. It has the SPIFFE ID
// spiffe://test.trust.domain/router/test-router when withSpiffeId is true.
func newE2EEModesTestCert(withSpiffeId bool) (*tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}

	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "test"},
		NotBefore:    time.Now().Add(-time.Minute),
		NotAfter:     time.Now().Add(time.Hour),
	}
	if withSpiffeId {
		template.URIs = []*url.URL{{Scheme: "spiffe", Host: "test.trust.domain", Path: "/router/" + e2eeModesTestRouterId}}
	}

	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}

	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}

	return &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, nil
}

// newE2EEModesTestRouter returns a router with certs from id and one control channel. Its E2EE
// modes are the modes of the certs, as Create stores them.
func newE2EEModesTestRouter(id *e2eeModesTestIdentity, ctrlCh *e2eeModesTestChannel) *Router {
	router := &Router{
		config: &env.Config{Id: &identity.TokenId{Identity: id, Token: e2eeModesTestRouterId}},
		ctrls:  &env.MockNetworkControllers{Channel: ctrlCh},
	}
	modes := xgress_common.RouterE2EEModes(router.config.Id)
	router.e2eeModes.Store(&modes)
	return router
}

func Test_Router_E2EEModes(t *testing.T) {
	t.Run("a router whose certs have its SPIFFE ID reports a capability for each E2EE mode", func(t *testing.T) {
		req := require.New(t)
		cert, err := newE2EEModesTestCert(true)
		req.NoError(err)
		serverCert, err := newE2EEModesTestCert(true)
		req.NoError(err)
		router := newE2EEModesTestRouter(&e2eeModesTestIdentity{cert: cert, serverCert: serverCert}, &e2eeModesTestChannel{})

		mask := router.GetRouterCapabilities()

		req.Equal([]string{"tls13", "libsodium"}, router.GetE2EEModes())
		req.True(mask.IsSet(capabilities.RouterE2EELibsodium))
		req.True(mask.IsSet(capabilities.RouterE2EETLS13))
		req.True(mask.IsSet(capabilities.RouterE2EE), "the capabilities every router has should stay set")
	})

	t.Run("a router whose certs do not have its SPIFFE ID does not report an E2EE mode capability", func(t *testing.T) {
		req := require.New(t)
		cert, err := newE2EEModesTestCert(false)
		req.NoError(err)
		serverCert, err := newE2EEModesTestCert(false)
		req.NoError(err)
		router := newE2EEModesTestRouter(&e2eeModesTestIdentity{cert: cert, serverCert: serverCert}, &e2eeModesTestChannel{})

		mask := router.GetRouterCapabilities()

		req.Empty(router.GetE2EEModes())
		req.False(mask.IsSet(capabilities.RouterE2EELibsodium))
		req.False(mask.IsSet(capabilities.RouterE2EETLS13))
	})

	t.Run("a router closes its control channels when its certs gain its SPIFFE ID", func(t *testing.T) {
		req := require.New(t)
		cert, err := newE2EEModesTestCert(false)
		req.NoError(err)
		serverCert, err := newE2EEModesTestCert(false)
		req.NoError(err)
		id := &e2eeModesTestIdentity{cert: cert, serverCert: serverCert}
		ctrlCh := &e2eeModesTestChannel{}
		router := newE2EEModesTestRouter(id, ctrlCh)
		id.cert, err = newE2EEModesTestCert(true)
		req.NoError(err)
		id.serverCert, err = newE2EEModesTestCert(true)
		req.NoError(err)

		router.reportE2EEModes()

		req.True(ctrlCh.closed.Load(), "the control channel should be closed for the router to dial again")
		req.Equal([]string{"tls13", "libsodium"}, router.GetE2EEModes())
		req.True(router.GetRouterCapabilities().IsSet(capabilities.RouterE2EETLS13), "the next hello should report tls13")
		req.True(router.GetRouterCapabilities().IsSet(capabilities.RouterE2EELibsodium), "the next hello should report libsodium")
	})

	t.Run("a router keeps its control channels when renewed certs have the same E2EE modes", func(t *testing.T) {
		req := require.New(t)
		cert, err := newE2EEModesTestCert(true)
		req.NoError(err)
		serverCert, err := newE2EEModesTestCert(true)
		req.NoError(err)
		id := &e2eeModesTestIdentity{cert: cert, serverCert: serverCert}
		ctrlCh := &e2eeModesTestChannel{}
		router := newE2EEModesTestRouter(id, ctrlCh)
		id.cert, err = newE2EEModesTestCert(true)
		req.NoError(err)
		id.serverCert, err = newE2EEModesTestCert(true)
		req.NoError(err)

		router.reportE2EEModes()

		req.False(ctrlCh.closed.Load())
		req.Equal([]string{"tls13", "libsodium"}, router.GetE2EEModes())
	})
}
