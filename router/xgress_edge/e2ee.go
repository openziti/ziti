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

package xgress_edge

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/michaelquigley/pfxlog"
	"github.com/openziti/channel/v5"
	sdkedge "github.com/openziti/sdk-golang/v2/ziti/edge"
	"github.com/openziti/ziti/v2/common"
	"github.com/openziti/ziti/v2/common/ctrl_msg"
	"github.com/openziti/ziti/v2/common/netsettings"
	"github.com/openziti/ziti/v2/common/pb/ctrl_pb"
)

const (
	e2eeSideDialer = "dialer"
	e2eeSideHost   = "host"

	// e2eeHeaderMin and e2eeHeaderMax bound the E2EE header range.
	e2eeHeaderMin = sdkedge.E2EESupportedModesHeader
	e2eeHeaderMax = sdkedge.E2EEPeerDataHeaderMax

	// e2eeReservedHeaderLimit is the most bytes one header below E2EEPeerDataHeaderMin can hold.
	e2eeReservedHeaderLimit = 256 * 1024

	// e2eePeerDataLimit is the most bytes the peer data headers can hold together.
	e2eePeerDataLimit = 256 * 1024
)

var e2eeHeaderNames = map[int32]string{
	sdkedge.E2EESupportedModesHeader: "E2EE Supported Modes",
	sdkedge.E2EEDeterminedModeHeader: "E2EE Determined Mode",
	sdkedge.E2EECircuitJWTHeader:     "E2EE Circuit JWT",
	sdkedge.E2EEDialNonceHeader:      "E2EE Dial Nonce",
}

// isE2EEHeader reports whether id is in the E2EE header range.
func isE2EEHeader(id int32) bool {
	return id >= e2eeHeaderMin && id <= e2eeHeaderMax
}

// isE2EEPeerDataHeader reports whether id is in the part of the E2EE header range that an SDK
// sends to its peer.
func isE2EEPeerDataHeader(id int32) bool {
	return id >= sdkedge.E2EEPeerDataHeaderMin && id <= sdkedge.E2EEPeerDataHeaderMax
}

// isE2EEHeaderRelayedFromSdk reports whether a router relays the E2EE header id when an SDK
// sends it. Only the controller writes the E2EE Determined Mode and the E2EE Circuit JWT.
func isE2EEHeaderRelayedFromSdk(id int32) bool {
	if !isE2EEHeader(id) {
		return false
	}
	switch id {
	case sdkedge.E2EEDeterminedModeHeader, sdkedge.E2EECircuitJWTHeader:
		return false
	}
	return true
}

// NewE2eeHeaderTooLargeError creates an EdgeError with the ErrorCodeE2eeHeaderTooLarge code and
// the provided message.
func NewE2eeHeaderTooLargeError(msg string) *EdgeError {
	return &EdgeError{
		Message:   msg,
		Code:      sdkedge.ErrorCodeE2eeHeaderTooLarge,
		RetryHint: sdkedge.RetryNotRetriable,
	}
}

// NewE2eeNoSupportedModeError creates an EdgeError with the ErrorCodeE2eeNoSupportedMode code.
// side is "dialer" or "host". allowed holds the modes the network allows.
func NewE2eeNoSupportedModeError(side string, allowed []netsettings.E2EEMode) *EdgeError {
	return &EdgeError{
		Message:   fmt.Sprintf("the %s supports no end-to-end encryption mode this network allows, allowed modes: %v", side, allowed),
		Code:      sdkedge.ErrorCodeE2eeNoSupportedMode,
		RetryHint: sdkedge.RetryNotRetriable,
	}
}

// NewE2eeLegacyNotAllowedError creates an EdgeError with the ErrorCodeE2eeLegacyNotAllowed code.
// side is "dialer" or "host".
func NewE2eeLegacyNotAllowedError(side string) *EdgeError {
	return &EdgeError{
		Message:   fmt.Sprintf("the %s sent no end-to-end encryption modes and this network does not allow Legacy E2EE", side),
		Code:      sdkedge.ErrorCodeE2eeLegacyNotAllowed,
		RetryHint: sdkedge.RetryNotRetriable,
	}
}

// checkE2EESupportedModes decides whether a router denies a connect or a bind from the E2EE
// Supported Modes header alone. A request without the header is denied when allowLegacy is false.
// A header that can't be parsed or names no entry of allowed is denied. It returns nil when the
// controller is left to decide.
func checkE2EESupportedModes(allowed []netsettings.E2EEMode, allowLegacy bool, headers channel.Headers, side string) *EdgeError {
	header, sent := headers[sdkedge.E2EESupportedModesHeader]
	if !sent {
		if !allowLegacy {
			return NewE2eeLegacyNotAllowedError(side)
		}
		return nil
	}

	supported, err := netsettings.ParseE2EESupportedModes(header)
	if err == nil {
		for _, mode := range supported {
			if slices.Contains(allowed, mode) {
				return nil
			}
		}
	}

	return NewE2eeNoSupportedModeError(side, allowed)
}

// NewE2eeModeNoLongerAllowedError creates an EdgeError with the ErrorCodeE2eeModeNoLongerAllowed
// code and the provided message, for a bind that a router closes because the network stopped
// allowing its E2EE modes.
func NewE2eeModeNoLongerAllowedError(msg string) *EdgeError {
	return &EdgeError{
		Message:   msg,
		Code:      sdkedge.ErrorCodeE2eeModeNoLongerAllowed,
		RetryHint: sdkedge.RetryDefault,
	}
}

// checkE2EEModesOfBind decides whether a router closes a bind after the Network Settings
// changed. hostData is the peer data of the bind. It returns an E2eeModeNoLongerAllowed error
// when a new bind with the same E2EE Supported Modes header would be denied, nil when the bind
// is kept.
func checkE2EEModesOfBind(allowed []netsettings.E2EEMode, allowLegacy bool, hostData map[uint32][]byte) *EdgeError {
	headers := channel.Headers{}
	if header, sent := hostData[uint32(sdkedge.E2EESupportedModesHeader)]; sent {
		headers[sdkedge.E2EESupportedModesHeader] = header
	}

	denial := checkE2EESupportedModes(allowed, allowLegacy, headers, e2eeSideHost)
	if denial == nil {
		return nil
	}
	return NewE2eeModeNoLongerAllowedError("the network settings changed: " + denial.Message)
}

// closeBindsWithE2EEModesNotAllowed closes the binds whose E2EE modes the router's copy of the
// Network Settings does not allow. Each SDK gets an E2eeModeNoLongerAllowed error and the
// terminator is removed from the controller. This ensures that a host binds again with modes
// the network allows.
func (self *hostedServiceRegistry) closeBindsWithE2EEModesNotAllowed() {
	settings := self.stateManager.GetNetworkSettings()
	allowed := netsettings.E2EEAllowedModes.Load(settings)
	allowLegacy := netsettings.E2EEAllowLegacy.Load(settings)

	denials := map[*edgeTerminator]*EdgeError{}
	self.terminators.IterCb(func(_ string, terminator *edgeTerminator) {
		if terminator.IsDeleting() {
			return
		}
		terminator.lock.Lock()
		hostData := terminator.hostData
		terminator.lock.Unlock()

		if edgeErr := checkE2EEModesOfBind(allowed, allowLegacy, hostData); edgeErr != nil {
			denials[terminator] = edgeErr
		}
	})

	reason := "end-to-end encryption modes no longer allowed"
	for terminator, edgeErr := range denials {
		pfxlog.Logger().
			WithField("terminatorId", terminator.terminatorId).
			WithField("identityId", terminator.getIdentityId()).
			WithField("connId", terminator.MsgChannel.Id()).
			Infof("closing a bind, %s", edgeErr.Message)
		self.ensureSdkCloseSent(terminator, reason, edgeErr)
		terminator.close(self, true, reason)
	}
}

// closeBindsOnE2EESettingsChange runs closeBindsWithE2EEModesNotAllowed each time the
// e2ee.allowedModes or the e2ee.allowLegacy Network Setting changes in this router. It returns
// when the router closes.
func (self *hostedServiceRegistry) closeBindsOnE2EESettingsChange() {
	settings := self.stateManager.GetNetworkSettings()
	changed := make(chan struct{}, 1)

	_, removeAllowedModes := netsettings.E2EEAllowedModes.Subscribe(settings, func(netsettings.Change[[]netsettings.E2EEMode]) {
		select {
		case changed <- struct{}{}:
		default:
		}
	})
	defer removeAllowedModes()

	_, removeAllowLegacy := netsettings.E2EEAllowLegacy.Subscribe(settings, func(netsettings.Change[bool]) {
		select {
		case changed <- struct{}{}:
		default:
		}
	})
	defer removeAllowLegacy()

	for {
		select {
		case <-changed:
			self.closeBindsWithE2EEModesNotAllowed()
		case <-self.env.GetCloseNotify():
			return
		}
	}
}

// NewE2eeInvalidCircuitJwtError creates an EdgeError with the ErrorCodeE2eeInvalidCircuitJwt code
// for a circuit whose Circuit JWT failed a router check.
func NewE2eeInvalidCircuitJwtError(cause error) *EdgeError {
	return &EdgeError{
		Message: "circuit JWT check failed: " + cause.Error(),
		Code:    sdkedge.ErrorCodeE2eeInvalidCircuitJwt,
		Cause:   cause,
	}
}

// circuitJwtParser verifies the signature of a Circuit JWT and returns its claims.
type circuitJwtParser interface {
	ParseCircuitJwt(jwtStr string) (*common.CircuitClaims, error)
}

// circuitJwtCheck holds what a router knows about one end of a circuit.
type circuitJwtCheck struct {
	circuitId string
	serviceId string

	// side is "dialer" when the router holds the dialer and "host" when it holds the host.
	side string

	// endpoint is the attached dialer or host, in the form common.CircuitEndpoint returns.
	endpoint string
}

// checkCircuitJwt checks the Circuit JWT in a circuit's peer data against what the router knows
// about its end of the circuit. A Circuit JWT is required unless the E2EE Determined Mode is
// legacy or absent. One that is present is checked whatever the mode: its signature, its circuit
// id, its service id, and the endpoint claim for the router's side.
func checkCircuitJwt(parser circuitJwtParser, peerData map[uint32][]byte, check circuitJwtCheck) error {
	mode, hasMode := peerData[uint32(sdkedge.E2EEDeterminedModeHeader)]
	circuitJwt, hasJwt := peerData[uint32(sdkedge.E2EECircuitJWTHeader)]

	if !hasJwt {
		if hasMode && netsettings.E2EEMode(mode) != netsettings.E2EEModeLegacy {
			return fmt.Errorf("the controller sent no circuit JWT for end-to-end encryption mode '%s'", mode)
		}
		return nil
	}

	claims, err := parser.ParseCircuitJwt(string(circuitJwt))
	if err != nil {
		return fmt.Errorf("the circuit JWT could not be verified: %w", err)
	}

	if claims.CircuitId != check.circuitId {
		return fmt.Errorf("the circuit JWT is for circuit '%s', expected '%s'", claims.CircuitId, check.circuitId)
	}

	if claims.ServiceId != check.serviceId {
		return fmt.Errorf("the circuit JWT is for service '%s', expected '%s'", claims.ServiceId, check.serviceId)
	}

	endpoint := claims.InitiatingIdentity
	if check.side == e2eeSideHost {
		endpoint = claims.TerminatingIdentity
	}

	if endpoint != check.endpoint {
		return fmt.Errorf("the circuit JWT names the %s '%s', expected '%s'", check.side, endpoint, check.endpoint)
	}

	return nil
}

// checkDialCircuitJwt checks the Circuit JWT of a circuit the controller created for a dial of
// serviceId by the attached SDK. When the check fails it reports an ingress fault for the circuit
// to the controller and returns an EdgeError.
func (self *edgeClientConn) checkDialCircuitJwt(response *ctrl_msg.CreateCircuitV2Response, serviceId string, ctrlId string) error {
	err := checkCircuitJwt(self.listener.factory.stateManager, response.PeerData, circuitJwtCheck{
		circuitId: response.CircuitId,
		serviceId: serviceId,
		side:      e2eeSideDialer,
		endpoint:  common.CircuitEndpoint(common.CircuitEndpointKindIdentity, self.getIdentityId()),
	})
	if err == nil {
		return nil
	}

	self.forwarder.ReportCircuitEndpointFault(response.CircuitId, ctrlId, ctrl_pb.FaultSubject_IngressFault)
	return NewE2eeInvalidCircuitJwtError(err)
}

// checkE2EEHeaders checks the E2EE headers of a connect or a bind: their size limits first, then
// the E2EE Supported Modes header against the router's copy of the Network Settings. side is
// "dialer" for a connect and "host" for a bind. It returns nil when the request can go on.
func (self *edgeClientConn) checkE2EEHeaders(headers channel.Headers, side string) *EdgeError {
	if err := checkE2EEHeaderSizes(headers); err != nil {
		return err
	}

	settings := self.listener.factory.stateManager.GetNetworkSettings()
	return checkE2EESupportedModes(netsettings.E2EEAllowedModes.Load(settings), netsettings.E2EEAllowLegacy.Load(settings), headers, side)
}

// checkE2EEHeaderSizes checks the E2EE headers an SDK sent against their size limits. It returns
// nil when every header is within its limit.
func checkE2EEHeaderSizes(headers channel.Headers) *EdgeError {
	var ids []int32
	for id := range headers {
		if isE2EEHeader(id) {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })

	peerDataTotal := 0
	var peerDataSizes []string

	for _, id := range ids {
		size := len(headers[id])

		if isE2EEPeerDataHeader(id) {
			peerDataTotal += size
			peerDataSizes = append(peerDataSizes, fmt.Sprintf("header %d holds %d bytes", id, size))
			continue
		}

		if size > e2eeReservedHeaderLimit {
			name := fmt.Sprintf("header %d", id)
			if headerName, found := e2eeHeaderNames[id]; found {
				name = fmt.Sprintf("header %d (%s)", id, headerName)
			}
			return NewE2eeHeaderTooLargeError(fmt.Sprintf("%s holds %d bytes, the limit is %d bytes", name, size, e2eeReservedHeaderLimit))
		}
	}

	if peerDataTotal > e2eePeerDataLimit {
		return NewE2eeHeaderTooLargeError(fmt.Sprintf("headers %d to %d hold %d bytes together, the limit is %d bytes: %s",
			sdkedge.E2EEPeerDataHeaderMin, sdkedge.E2EEPeerDataHeaderMax, peerDataTotal, e2eePeerDataLimit, strings.Join(peerDataSizes, ", ")))
	}

	return nil
}

// addE2EEPeerDataFromSdk copies the E2EE headers an SDK sent that a router relays into peerData.
// It checks no size limit: see checkE2EEHeaderSizes.
func addE2EEPeerDataFromSdk(peerData map[uint32][]byte, headers channel.Headers) {
	for id, value := range headers {
		if isE2EEHeaderRelayedFromSdk(id) {
			peerData[uint32(id)] = value
		}
	}
}

// addE2EEHeadersForSdk copies the E2EE entries of a circuit's peer data into the headers of a
// message to an SDK.
func addE2EEHeadersForSdk(headers channel.Headers, peerData map[uint32][]byte) {
	for id, value := range peerData {
		if id > uint32(e2eeHeaderMax) {
			continue
		}
		headerId := int32(id)
		if isE2EEHeader(headerId) {
			headers[headerId] = value
		}
	}
}
