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

package xgress_edge_tunnel

import (
	"crypto/tls"
	"errors"
	"fmt"
	"slices"

	"github.com/michaelquigley/pfxlog"
	"github.com/openziti/identity"
	"github.com/openziti/sdk-golang/v2/ziti/edge/e2ee"
	"github.com/openziti/ziti/v2/common"
	"github.com/openziti/ziti/v2/common/netsettings"
	routerEnv "github.com/openziti/ziti/v2/router/env"
	"github.com/openziti/ziti/v2/router/state"
)

// implementedE2EEModes holds the E2EE modes the router's tunneler implements.
var implementedE2EEModes = []string{e2ee.ModeLibsodium}

// hostedE2EEModes holds the E2EE modes the router's tunneler hosts circuits in. They are the
// modes the router reports to the controller as capabilities.
var hostedE2EEModes []string

// newE2EENegotiation returns the e2ee.Negotiation of the router's tunneler for a circuit of
// serviceId. SupportedModes holds the modes of implemented that the Network Settings allow. It is
// empty while the router's client cert or server cert does not have the router's SPIFFE ID.
func newE2EENegotiation(env routerEnv.RouterEnv, stateManager state.Manager, implemented []string, serviceId string, role e2ee.Role) *e2ee.Negotiation {
	settings := env.GetNetworkSettings()

	negotiation := &e2ee.Negotiation{
		AllowLegacy: netsettings.E2EEAllowLegacy.Load(settings),
		ServiceId:   serviceId,
	}

	var supported []string
	for _, mode := range netsettings.E2EEAllowedModes.Load(settings) {
		if slices.Contains(implemented, string(mode)) {
			supported = append(supported, string(mode))
		}
	}

	if len(supported) == 0 {
		return negotiation
	}

	routerId := env.GetRouterId()

	certificate, trustDomain, err := routerE2EECertificate(routerId, role)
	if err != nil {
		pfxlog.Logger().WithError(err).WithField("serviceId", serviceId).Debug("router tunneler does not send E2EE supported modes")
		return negotiation
	}

	negotiation.SupportedModes = supported
	negotiation.Endpoint = common.CircuitEndpoint(common.CircuitEndpointKindRouter, routerId.Token)
	negotiation.Certificate = certificate
	negotiation.Roots = routerId.CA()
	negotiation.TrustDomains = []string{trustDomain}
	negotiation.Keyfunc = stateManager.PubKeyLookup

	return negotiation
}

// routerE2EECertificate returns the certificate the router's tunneler presents to its peer for
// role, the client cert for a dialer and the server cert for a host, and the trust domain of the
// SPIFFE ID in the client cert. It returns an error unless both certs have the SPIFFE ID
// spiffe://<trust domain>/router/<router id>.
func routerE2EECertificate(routerId *identity.TokenId, role e2ee.Role) (*tls.Certificate, string, error) {
	if routerId == nil || routerId.Identity == nil {
		return nil, "", errors.New("the router does not have certificates")
	}

	clientCert := routerId.Cert()
	if clientCert == nil || clientCert.Leaf == nil {
		return nil, "", errors.New("the router does not have a client cert")
	}

	serverCerts := routerId.ServerCert()
	if len(serverCerts) == 0 || serverCerts[0] == nil || serverCerts[0].Leaf == nil {
		return nil, "", errors.New("the router does not have a server cert")
	}
	serverCert := serverCerts[0]

	spiffeId, err := e2ee.CertificateSpiffeId(clientCert.Leaf)
	if err != nil {
		return nil, "", fmt.Errorf("client cert: %w", err)
	}
	trustDomain := spiffeId.Host

	endpoint := common.CircuitEndpoint(common.CircuitEndpointKindRouter, routerId.Token)

	named, err := e2ee.CertificateEndpoint(clientCert.Leaf, []string{trustDomain})
	if err != nil {
		return nil, "", fmt.Errorf("client cert: %w", err)
	}
	if named != endpoint {
		return nil, "", fmt.Errorf("the client cert names %q, expected %q", named, endpoint)
	}

	named, err = e2ee.CertificateEndpoint(serverCert.Leaf, []string{trustDomain})
	if err != nil {
		return nil, "", fmt.Errorf("server cert: %w", err)
	}
	if named != endpoint {
		return nil, "", fmt.Errorf("the server cert names %q, expected %q", named, endpoint)
	}

	if role == e2ee.RoleHost {
		return serverCert, trustDomain, nil
	}
	return clientCert, trustDomain, nil
}

// applyE2EEOffer writes the E2EE headers of offer to the peer data of a create circuit request.
func applyE2EEOffer(offer *e2ee.Offer, peerData map[uint32][]byte) {
	headers := map[int32][]byte{}
	offer.ApplyTo(headers)
	for k, v := range headers {
		peerData[uint32(k)] = v
	}
}

// checkE2EECircuit checks the E2EE mode and the Circuit JWT in the peer data of circuitId
// against offer. It returns an error for a mode the router's tunneler does not implement.
func checkE2EECircuit(offer *e2ee.Offer, peerData map[uint32][]byte, circuitId string) (*e2ee.Circuit, error) {
	headers := make(map[int32][]byte, len(peerData))
	for k, v := range peerData {
		headers[int32(k)] = v
	}

	circuit, err := offer.Check(headers, circuitId)
	if err != nil {
		return nil, err
	}

	if circuit.Mode != e2ee.ModeLegacy && !slices.Contains(implementedE2EEModes, circuit.Mode) {
		return nil, fmt.Errorf("the router tunneler does not implement the E2EE mode %q", circuit.Mode)
	}

	return circuit, nil
}
