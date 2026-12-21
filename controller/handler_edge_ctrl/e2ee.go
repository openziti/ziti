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
	"fmt"
	"slices"

	"github.com/openziti/sdk-golang/v2/ziti/edge"
	"github.com/openziti/ziti/v2/common/netsettings"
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
