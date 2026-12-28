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

package handler_edge_ctrl

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/michaelquigley/pfxlog"
	"github.com/openziti/sdk-golang/v2/ziti/edge"
	"github.com/openziti/ziti/v2/common"
	"github.com/openziti/ziti/v2/common/capabilities"
	"github.com/openziti/ziti/v2/common/netsettings"
	"github.com/openziti/ziti/v2/controller/db"
	"github.com/openziti/ziti/v2/controller/env"
	"github.com/openziti/ziti/v2/controller/jwtsigner"
	"github.com/openziti/ziti/v2/controller/model"
	"github.com/openziti/ziti/v2/controller/storage/boltz"
	"github.com/openziti/ziti/v2/controller/xt"
)

const (
	e2eeSideDialer = "dialer"
	e2eeSideHost   = "host"

	e2eeDialNonceMinLength = 16
	e2eeDialNonceMaxLength = 64

	// e2eeModeCircuitTag is the circuit tag that holds the E2EE mode the controller picked for
	// the circuit.
	e2eeModeCircuitTag = "e2eeMode"
)

// pickE2EEMode returns the E2EE mode for a circuit: the first entry of allowed that the dialer
// and the host both sent in their E2EE Supported Modes header. It returns legacy when a side sent
// no header and allowLegacy is true. A side whose header holds no allowed mode is denied before
// any mode is picked. Two sides that both sent a header and share no allowed mode are denied
// whatever allowLegacy is.
func pickE2EEMode(allowed []netsettings.E2EEMode, allowLegacy bool, dialerPeerData, hostPeerData map[uint32][]byte) (netsettings.E2EEMode, controllerError) {
	dialerModes, dialerSent, err := allowedE2EEModes(allowed, dialerPeerData, e2eeSideDialer)
	if err != nil {
		return "", err
	}
	hostModes, hostSent, err := allowedE2EEModes(allowed, hostPeerData, e2eeSideHost)
	if err != nil {
		return "", err
	}

	if dialerSent && hostSent {
		for _, mode := range dialerModes {
			if slices.Contains(hostModes, mode) {
				return mode, nil
			}
		}
		return "", E2eeNoCommonModeError{Dialer: dialerModes, Host: hostModes}
	}

	if !allowLegacy {
		if !dialerSent {
			return "", E2eeLegacyNotAllowedError{Side: e2eeSideDialer}
		}
		return "", E2eeLegacyNotAllowedError{Side: e2eeSideHost}
	}
	return netsettings.E2EEModeLegacy, nil
}

// allowedE2EEModes returns the entries of allowed, in the order of allowed, that the E2EE
// Supported Modes header in peerData names. sent is false when peerData holds no such header. A
// header that can't be parsed or names no entry of allowed is an E2eeNoSupportedModeError.
func allowedE2EEModes(allowed []netsettings.E2EEMode, peerData map[uint32][]byte, side string) (modes []netsettings.E2EEMode, sent bool, err controllerError) {
	header, sent := peerData[uint32(edge.E2EESupportedModesHeader)]
	if !sent {
		return nil, false, nil
	}

	supported, parseErr := netsettings.ParseE2EESupportedModes(header)
	if parseErr == nil {
		for _, mode := range allowed {
			if slices.Contains(supported, mode) {
				modes = append(modes, mode)
			}
		}
	}
	if len(modes) == 0 {
		return nil, true, E2eeNoSupportedModeError{Side: side, Allowed: allowed}
	}
	return modes, true, nil
}

// e2eeConnectedRouters reads a connected Router by id.
type e2eeConnectedRouters interface {
	GetConnectedRouter(routerId string) *model.Router
}

// e2eeHostPeerData returns the peer data that the mode pick reads for the host of a circuit to
// terminator. An edge terminator has the peer data of its bind. A tunnel or edge_transport
// terminator is hosted by the Router it is on. Its E2EE Supported Modes header holds the entries
// of allowed that the Router reported as capabilities when it connected. A terminator of any
// other binding does not have the header.
//
// This ensures that a circuit to a Router gets a mode the Router implements now. A Router can
// reconnect with other modes than it had when the terminator was created.
func e2eeHostPeerData(terminator xt.Terminator, allowed []netsettings.E2EEMode, routers e2eeConnectedRouters) map[uint32][]byte {
	binding := terminator.GetBinding()
	if binding == common.EdgeBinding {
		return terminator.GetPeerData()
	}

	result := make(map[uint32][]byte, len(terminator.GetPeerData())+1)
	for k, v := range terminator.GetPeerData() {
		result[k] = v
	}
	delete(result, uint32(edge.E2EESupportedModesHeader))

	if binding != common.TunnelBinding && binding != common.EdgeTransportBinding {
		return result
	}

	router := routers.GetConnectedRouter(terminator.GetRouterId())
	if router == nil {
		return result
	}

	var modes []string
	for _, mode := range allowed {
		capability, found := capabilities.RouterE2EEModeCapability(string(mode))
		if found && router.HasCapability(capability) {
			modes = append(modes, string(mode))
		}
	}
	if len(modes) > 0 {
		result[uint32(edge.E2EESupportedModesHeader)] = []byte(strings.Join(modes, ","))
	}

	return result
}

// e2eeDecision is what the controller decided about the end-to-end encryption of a circuit.
type e2eeDecision struct {
	mode netsettings.E2EEMode

	// issueJWT is true when the dialer or the host sent an E2EE Supported Modes header.
	issueJWT bool

	// dialNonce is the dialer's dial nonce, empty when it sent none.
	dialNonce string

	// circuitJWT is the signed Circuit JWT, empty when none was issued.
	circuitJWT string
}

// decideE2EE picks the E2EE mode of a circuit and checks the dialer's dial nonce. A dial nonce
// is required unless the mode is legacy. One that is present is checked whatever the mode.
func decideE2EE(allowed []netsettings.E2EEMode, allowLegacy bool, dialerPeerData, hostPeerData map[uint32][]byte) (*e2eeDecision, controllerError) {
	nonce, nonceSent := dialerPeerData[uint32(edge.E2EEDialNonceHeader)]
	if nonceSent {
		if err := validateE2EEDialNonce(dialerPeerData); err != nil {
			return nil, err
		}
	}

	mode, err := pickE2EEMode(allowed, allowLegacy, dialerPeerData, hostPeerData)
	if err != nil {
		return nil, err
	}

	if !nonceSent && mode != netsettings.E2EEModeLegacy {
		return nil, validateE2EEDialNonce(dialerPeerData)
	}

	_, dialerSent := dialerPeerData[uint32(edge.E2EESupportedModesHeader)]
	_, hostSent := hostPeerData[uint32(edge.E2EESupportedModesHeader)]

	return &e2eeDecision{
		mode:      mode,
		issueJWT:  dialerSent || hostSent,
		dialNonce: string(nonce),
	}, nil
}

// addCircuitTag sets the e2eeMode tag in tags to the mode of the decision and returns tags. It
// sets nothing when there is no decision.
func (self *e2eeDecision) addCircuitTag(tags map[string]string) map[string]string {
	if self != nil {
		tags[e2eeModeCircuitTag] = string(self.mode)
	}
	return tags
}

// peerData returns a copy of peerData with the decision applied. It removes any E2EE Determined
// Mode and E2EE Circuit JWT header a peer supplied. When a side sent an E2EE Supported Modes
// header it writes the picked mode and the Circuit JWT. It drops the Legacy E2EE public key
// unless the mode is legacy.
func (self *e2eeDecision) peerData(peerData map[uint32][]byte) map[uint32][]byte {
	result := make(map[uint32][]byte, len(peerData)+2)
	for k, v := range peerData {
		result[k] = v
	}

	delete(result, uint32(edge.E2EEDeterminedModeHeader))
	delete(result, uint32(edge.E2EECircuitJWTHeader))

	if self.mode != netsettings.E2EEModeLegacy {
		delete(result, uint32(edge.PublicKeyHeader))
	}

	if self.issueJWT {
		result[uint32(edge.E2EEDeterminedModeHeader)] = []byte(self.mode)
		if self.circuitJWT != "" {
			result[uint32(edge.E2EECircuitJWTHeader)] = []byte(self.circuitJWT)
		}
	}

	return result
}

// e2eeCircuit holds what a Circuit JWT states about a circuit. dialer is the z_ii value and host
// is the z_ti value: identity/<id> or router/<id>.
type e2eeCircuit struct {
	issuer    string
	dialer    string
	host      string
	serviceId string
	circuitId string
	dialNonce string
	mode      netsettings.E2EEMode
}

// newE2EECircuitJWT returns the signed Circuit JWT for circuit, issued at issuedAt and valid for
// common.CircuitJWTDuration. Only a legacy circuit may have no dial nonce.
func newE2EECircuitJWT(signer jwtsigner.Signer, circuit *e2eeCircuit, issuedAt time.Time) (string, error) {
	if circuit.issuer == "" {
		return "", errors.New("circuit JWT has no issuer")
	}
	if circuit.dialer == "" {
		return "", errors.New("circuit JWT has no dialer")
	}
	if circuit.host == "" {
		return "", errors.New("circuit JWT has no host")
	}
	if circuit.serviceId == "" {
		return "", errors.New("circuit JWT has no service id")
	}
	if circuit.circuitId == "" {
		return "", errors.New("circuit JWT has no circuit id")
	}
	if circuit.mode == "" {
		return "", errors.New("circuit JWT has no end-to-end encryption mode")
	}
	if circuit.dialNonce == "" && circuit.mode != netsettings.E2EEModeLegacy {
		return "", errors.New("circuit JWT has no dial nonce")
	}

	return signer.Generate(common.CircuitClaims{
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    circuit.issuer,
			Audience:  jwt.ClaimStrings{circuit.dialer, circuit.host},
			IssuedAt:  jwt.NewNumericDate(issuedAt),
			ExpiresAt: jwt.NewNumericDate(issuedAt.Add(common.CircuitJWTDuration)),
		},
		InitiatingIdentity:  circuit.dialer,
		TerminatingIdentity: circuit.host,
		ServiceId:           circuit.serviceId,
		CircuitId:           circuit.circuitId,
		DialNonce:           circuit.dialNonce,
		E2EEMode:            string(circuit.mode),
	})
}

// e2eeCircuitEndpoint returns the z_ii or z_ti value for identity: router/<id> for a Router-type
// identity, identity/<id> for any other.
func e2eeCircuitEndpoint(identity *model.Identity) string {
	if identity.IdentityTypeId == db.RouterIdentityType {
		return common.CircuitEndpoint(common.CircuitEndpointKindRouter, identity.Id)
	}
	return common.CircuitEndpoint(common.CircuitEndpointKindIdentity, identity.Id)
}

// e2eeIdentityReader reads an identity by id.
type e2eeIdentityReader interface {
	Read(id string) (*model.Identity, error)
}

// e2eeCircuitHost returns the z_ti value of the Circuit JWT for a circuit to terminator. For an
// edge or tunnel terminator it names the identity of the terminator's hostId, and returns an
// empty string when that identity does not exist. Any other terminator is a manually created
// terminator.
//
// A hostId submitted for a manually created terminator is ignored. The fabric Management API
// still accepts hostId for backwards compatibility. The Router that the terminator is on is
// always the host named in the Circuit JWT. This ensures that end-to-end encryption has an
// identifiable host that client SDKs and tunnelers can validate as their peer.
func e2eeCircuitHost(terminator xt.Terminator, identities e2eeIdentityReader) (string, error) {
	binding := terminator.GetBinding()
	if binding != common.EdgeBinding && binding != common.TunnelBinding {
		return common.CircuitEndpoint(common.CircuitEndpointKindRouter, terminator.GetRouterId()), nil
	}

	hostId := terminator.GetHostId()
	if hostId == "" {
		return "", nil
	}
	host, err := identities.Read(hostId)
	if boltz.IsErrNotFoundErr(err) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("could not read the hosting identity for the circuit JWT (%w)", err)
	}
	return e2eeCircuitEndpoint(host), nil
}

// newTerminatorCircuitJWT returns the signed Circuit JWT for a circuit from dialer to terminator.
// dialer is the z_ii value. It returns an empty string for a legacy circuit to an edge or tunnel
// terminator whose hosting identity does not exist.
func newTerminatorCircuitJWT(appEnv *env.AppEnv, decision *e2eeDecision, dialer string, serviceId string, circuitId string, terminator xt.Terminator) (string, error) {
	host, err := e2eeCircuitHost(terminator, appEnv.GetManagers().Identity)
	if err != nil {
		return "", err
	}

	if host == "" {
		if decision.mode == netsettings.E2EEModeLegacy {
			return "", nil
		}
		return "", fmt.Errorf("terminator %s has no hosting identity for the circuit JWT", terminator.GetId())
	}

	return newE2EECircuitJWT(appEnv.GetRootTlsJwtSigner(), &e2eeCircuit{
		issuer:    appEnv.RootIssuer(),
		dialer:    dialer,
		host:      host,
		serviceId: serviceId,
		circuitId: circuitId,
		dialNonce: decision.dialNonce,
		mode:      decision.mode,
	}, time.Now())
}

// RouterListenerE2EE decides the end-to-end encryption of the circuits that a proxy or transport
// listener of a Router dials.
type RouterListenerE2EE struct {
	appEnv *env.AppEnv
}

// NewRouterListenerE2EE returns a RouterListenerE2EE that reads the Network Settings and signs
// Circuit JWTs with appEnv.
func NewRouterListenerE2EE(appEnv *env.AppEnv) *RouterListenerE2EE {
	return &RouterListenerE2EE{appEnv: appEnv}
}

// GetPeerData returns the peer data sent to the terminating router of a circuit that a listener
// of sourceRouter dials to terminator, and the e2eeMode tag of the circuit. The mode is legacy:
// the E2EE Supported Modes header and the E2EE Dial Nonce header in dialerPeerData are dropped,
// as a client of the listener supplies dialerPeerData and the Router does not implement the
// modes. The Circuit JWT names sourceRouter as the dialer. This ensures that the host of the
// circuit has an identifiable dialer to validate as its peer.
func (self *RouterListenerE2EE) GetPeerData(sourceRouter *model.Router, dialerPeerData map[uint32][]byte, circuitId string, terminator xt.CostedTerminator) (xt.PeerData, map[string]string, error) {
	legacyPeerData := withoutE2EEDialHeaders(dialerPeerData)

	settings := self.appEnv.GetNetworkSettings()
	allowed := netsettings.E2EEAllowedModes.Load(settings)
	hostPeerData := e2eeHostPeerData(terminator, allowed, self.appEnv.GetHostController().GetNetwork())
	decision, decisionErr := decideE2EE(allowed, netsettings.E2EEAllowLegacy.Load(settings), legacyPeerData, hostPeerData)
	if decisionErr != nil {
		return nil, nil, decisionErr
	}

	if decision.issueJWT {
		dialer := common.CircuitEndpoint(common.CircuitEndpointKindRouter, sourceRouter.Id)
		circuitJWT, err := newTerminatorCircuitJWT(self.appEnv, decision, dialer, terminator.GetServiceId(), circuitId, terminator)
		if err != nil {
			return nil, nil, err
		}
		decision.circuitJWT = circuitJWT
	}

	return decision.peerData(legacyPeerData), decision.addCircuitTag(map[string]string{}), nil
}

// e2eeCircuits lists and removes the circuits of a controller.
type e2eeCircuits interface {
	GetAllCircuits() []*model.Circuit
	RemoveCircuit(circuitId string, now bool) error
}

// circuitsWithE2EEModeNotAllowed returns the entries of circuits whose e2eeMode tag names a mode
// that is not in allowed. A circuit tagged legacy is returned when allowLegacy is false. A
// circuit without the tag is never returned.
func circuitsWithE2EEModeNotAllowed(circuits []*model.Circuit, allowed []netsettings.E2EEMode, allowLegacy bool) []*model.Circuit {
	var result []*model.Circuit
	for _, circuit := range circuits {
		mode, tagged := circuit.Tags[e2eeModeCircuitTag]
		if !tagged {
			continue
		}
		if netsettings.E2EEMode(mode) == netsettings.E2EEModeLegacy {
			if !allowLegacy {
				result = append(result, circuit)
			}
			continue
		}
		if !slices.Contains(allowed, netsettings.E2EEMode(mode)) {
			result = append(result, circuit)
		}
	}
	return result
}

// removeCircuitsWithE2EEModeNotAllowed removes the circuits whose E2EE mode the Network Settings
// in settings do not allow.
func removeCircuitsWithE2EEModeNotAllowed(circuits e2eeCircuits, settings *netsettings.Values) {
	allowed := netsettings.E2EEAllowedModes.Load(settings)
	allowLegacy := netsettings.E2EEAllowLegacy.Load(settings)

	for _, circuit := range circuitsWithE2EEModeNotAllowed(circuits.GetAllCircuits(), allowed, allowLegacy) {
		log := pfxlog.Logger().
			WithField("circuitId", circuit.Id).
			WithField("e2eeMode", circuit.Tags[e2eeModeCircuitTag])
		if err := circuits.RemoveCircuit(circuit.Id, true); err != nil {
			log.WithError(err).Error("could not remove a circuit whose end-to-end encryption mode the network stopped allowing")
			continue
		}
		log.Info("removed a circuit whose end-to-end encryption mode the network stopped allowing")
	}
}

// RemoveCircuitsOnE2EESettingsChange removes the circuits of this controller whose E2EE mode is
// not allowed each time the e2ee.allowedModes or the e2ee.allowLegacy Network Setting changes.
// This ensures that a dialer gets a mode the network allows on its next dial. It runs until
// appEnv closes.
func RemoveCircuitsOnE2EESettingsChange(appEnv *env.AppEnv) {
	settings := appEnv.GetNetworkSettings()
	changed := make(chan struct{}, 1)

	_, removeAllowedModes := netsettings.E2EEAllowedModes.Subscribe(settings, func(netsettings.Change[[]netsettings.E2EEMode]) {
		select {
		case changed <- struct{}{}:
		default:
		}
	})
	_, removeAllowLegacy := netsettings.E2EEAllowLegacy.Subscribe(settings, func(netsettings.Change[bool]) {
		select {
		case changed <- struct{}{}:
		default:
		}
	})

	go func() {
		defer removeAllowedModes()
		defer removeAllowLegacy()

		for {
			select {
			case <-changed:
				removeCircuitsWithE2EEModeNotAllowed(appEnv.GetHostController().GetNetwork(), settings)
			case <-appEnv.GetCloseNotifyChannel():
				return
			}
		}
	}()
}

// withoutE2EEDialHeaders returns a copy of peerData without the E2EE Supported Modes header and
// the E2EE Dial Nonce header.
func withoutE2EEDialHeaders(peerData map[uint32][]byte) map[uint32][]byte {
	result := make(map[uint32][]byte, len(peerData))
	for k, v := range peerData {
		result[k] = v
	}
	delete(result, uint32(edge.E2EESupportedModesHeader))
	delete(result, uint32(edge.E2EEDialNonceHeader))
	return result
}

// validateE2EEDialNonce checks the E2EE Dial Nonce header in the dialer's peer data: 16 to 64
// characters from A-Z, a-z, 0-9, '-', and '_'. A dialer that sent none is denied.
func validateE2EEDialNonce(dialerPeerData map[uint32][]byte) controllerError {
	nonce, sent := dialerPeerData[uint32(edge.E2EEDialNonceHeader)]
	if !sent {
		return E2eeInvalidDialNonceError{Reason: "the dialer sent none"}
	}
	if len(nonce) < e2eeDialNonceMinLength || len(nonce) > e2eeDialNonceMaxLength {
		return E2eeInvalidDialNonceError{
			Reason: fmt.Sprintf("it holds %d characters, the range is %d to %d", len(nonce), e2eeDialNonceMinLength, e2eeDialNonceMaxLength),
		}
	}
	for _, c := range nonce {
		if (c < 'A' || c > 'Z') && (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' && c != '_' {
			return E2eeInvalidDialNonceError{Reason: "it holds a character outside A-Z, a-z, 0-9, '-', and '_'"}
		}
	}
	return nil
}
