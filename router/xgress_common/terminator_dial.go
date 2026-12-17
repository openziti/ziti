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

	"github.com/openziti/foundation/v2/tlz"
	"github.com/openziti/identity"
)

var _ identity.Identity = (*terminatorDialIdentity)(nil)

// terminatorDialIdentity is a router's identity for a dial to a terminator. It offers the router's
// client certificate and verifies the server with the system CA bundle.
type terminatorDialIdentity struct {
	identity.Identity
}

// ClientTLSConfig returns the router's client TLS config with no RootCAs, or the process-wide TLS
// settings when the router has no client TLS config.
func (self *terminatorDialIdentity) ClientTLSConfig() *tls.Config {
	var tlsConfig *tls.Config
	if self.Identity != nil {
		tlsConfig = self.Identity.ClientTLSConfig()
	}
	if tlsConfig == nil {
		return tlz.NewTlsConfig()
	}
	tlsConfig = tlsConfig.Clone()
	tlsConfig.RootCAs = nil
	return tlsConfig
}

// NewTerminatorDialId returns the identity a router dials a terminator with. It carries the circuit's
// token and data, offers the router's client certificate, and verifies the server with the system CA
// bundle.
func NewTerminatorDialId(routerId *identity.TokenId, circuitId *identity.TokenId) *identity.TokenId {
	dialIdentity := &terminatorDialIdentity{}
	if routerId != nil {
		dialIdentity.Identity = routerId.Identity
	}
	return &identity.TokenId{
		Identity: dialIdentity,
		Token:    circuitId.Token,
		Data:     circuitId.Data,
	}
}
