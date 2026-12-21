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
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/openziti/sdk-golang/v2/ziti/edge"
	"github.com/openziti/ziti/v2/common"
	"github.com/openziti/ziti/v2/common/netsettings"
	"github.com/openziti/ziti/v2/controller/db"
	"github.com/openziti/ziti/v2/controller/jwtsigner"
	"github.com/openziti/ziti/v2/controller/model"
)

const (
	e2eeSideDialer = "dialer"
	e2eeSideHost   = "host"

	e2eeDialNonceMinLength = 16
	e2eeDialNonceMaxLength = 64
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

// e2eeCircuit holds what a Circuit JWT states about a circuit.
type e2eeCircuit struct {
	issuer    string
	dialer    *model.Identity
	host      *model.Identity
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
	if circuit.dialer == nil || circuit.dialer.Id == "" {
		return "", errors.New("circuit JWT has no dialer")
	}
	if circuit.host == nil || circuit.host.Id == "" {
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

	dialer := e2eeCircuitEndpoint(circuit.dialer)
	host := e2eeCircuitEndpoint(circuit.host)

	return signer.Generate(common.CircuitClaims{
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    circuit.issuer,
			Audience:  jwt.ClaimStrings{dialer, host},
			IssuedAt:  jwt.NewNumericDate(issuedAt),
			ExpiresAt: jwt.NewNumericDate(issuedAt.Add(common.CircuitJWTDuration)),
		},
		InitiatingIdentity:  dialer,
		TerminatingIdentity: host,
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
