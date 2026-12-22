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

package xgress_common

import (
	"crypto/tls"
	"crypto/x509"
	"testing"

	"github.com/openziti/identity"
	"github.com/stretchr/testify/require"
)

type terminatorDialTestIdentity struct {
	identity.Identity
	clientTlsConfig *tls.Config
}

func (self terminatorDialTestIdentity) ClientTLSConfig() *tls.Config {
	return self.clientTlsConfig
}

func returnTerminatorDialTestCert(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
	return &tls.Certificate{}, nil
}

func Test_NewTerminatorDialId(t *testing.T) {
	t.Run("keeps the router's client certificate and verifies with the system CA bundle", func(t *testing.T) {
		req := require.New(t)
		routerId := &identity.TokenId{
			Token: "router",
			Identity: terminatorDialTestIdentity{clientTlsConfig: &tls.Config{
				RootCAs:              x509.NewCertPool(),
				GetClientCertificate: returnTerminatorDialTestCert,
				MinVersion:           tls.VersionTLS13,
			}},
		}
		circuitId := &identity.TokenId{Token: "circuit"}

		tlsConfig := NewTerminatorDialId(routerId, circuitId).ClientTLSConfig()

		req.NotNil(tlsConfig)
		req.Nil(tlsConfig.RootCAs, "a nil RootCAs makes crypto/tls verify with the system CA bundle")
		req.NotNil(tlsConfig.GetClientCertificate, "the router's client certificate is offered")
		req.Equal(uint16(tls.VersionTLS13), tlsConfig.MinVersion, "the router's TLS settings are kept")
	})

	t.Run("does not change the router's own client TLS config", func(t *testing.T) {
		req := require.New(t)
		routerTlsConfig := &tls.Config{RootCAs: x509.NewCertPool()}
		routerId := &identity.TokenId{Token: "router", Identity: terminatorDialTestIdentity{clientTlsConfig: routerTlsConfig}}
		circuitId := &identity.TokenId{Token: "circuit"}

		_ = NewTerminatorDialId(routerId, circuitId).ClientTLSConfig()

		req.NotNil(routerTlsConfig.RootCAs, "the router's CA bundle still verifies its other dials")
	})

	t.Run("carries the circuit's token and data", func(t *testing.T) {
		req := require.New(t)
		routerId := &identity.TokenId{Token: "router", Identity: terminatorDialTestIdentity{clientTlsConfig: &tls.Config{}}}
		circuitId := &identity.TokenId{Token: "circuit", Data: map[uint32][]byte{1: {2}}}

		dialId := NewTerminatorDialId(routerId, circuitId)

		req.Equal("circuit", dialId.Token)
		req.Equal(circuitId.Data, dialId.Data)
	})

	t.Run("a router with no client TLS config still yields one", func(t *testing.T) {
		req := require.New(t)
		routerId := &identity.TokenId{Token: "router", Identity: terminatorDialTestIdentity{}}
		circuitId := &identity.TokenId{Token: "circuit"}

		tlsConfig := NewTerminatorDialId(routerId, circuitId).ClientTLSConfig()

		req.NotNil(tlsConfig, "a nil config panics the TLS dial")
		req.Nil(tlsConfig.RootCAs)
	})
}
