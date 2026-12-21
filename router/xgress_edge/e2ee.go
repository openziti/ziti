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
	"sort"
	"strings"

	"github.com/openziti/channel/v5"
	sdkedge "github.com/openziti/sdk-golang/v2/ziti/edge"
)

const (
	// e2eeHeaderMin and e2eeHeaderMax bound the E2EE header range.
	e2eeHeaderMin = sdkedge.E2EESupportedModesHeader
	e2eeHeaderMax = sdkedge.E2EEPeerDataHeaderMax

	// e2eeReservedHeaderLimit is the most bytes one header below E2EEPeerDataHeaderMin can hold.
	e2eeReservedHeaderLimit = 256 * 1024

	// e2eeFirstMessagesLimit is the most bytes the E2EE First Messages header can hold.
	e2eeFirstMessagesLimit = 64 * 1024

	// e2eePeerDataLimit is the most bytes the peer data headers can hold together.
	e2eePeerDataLimit = 256 * 1024
)

var e2eeHeaderNames = map[int32]string{
	sdkedge.E2EESupportedModesHeader: "E2EE Supported Modes",
	sdkedge.E2EEDeterminedModeHeader: "E2EE Determined Mode",
	sdkedge.E2EECircuitJWTHeader:     "E2EE Circuit JWT",
	sdkedge.E2EEDialNonceHeader:      "E2EE Dial Nonce",
	sdkedge.E2EEFirstMessagesHeader:  "E2EE First Messages",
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
// sends it. Only the controller writes the E2EE Determined Mode and the E2EE Circuit JWT. The
// router that receives the E2EE First Messages keeps them.
func isE2EEHeaderRelayedFromSdk(id int32) bool {
	if !isE2EEHeader(id) {
		return false
	}
	switch id {
	case sdkedge.E2EEDeterminedModeHeader, sdkedge.E2EECircuitJWTHeader, sdkedge.E2EEFirstMessagesHeader:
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

		limit := e2eeReservedHeaderLimit
		if id == sdkedge.E2EEFirstMessagesHeader {
			limit = e2eeFirstMessagesLimit
		}

		if size > limit {
			name := fmt.Sprintf("header %d", id)
			if headerName, found := e2eeHeaderNames[id]; found {
				name = fmt.Sprintf("header %d (%s)", id, headerName)
			}
			return NewE2eeHeaderTooLargeError(fmt.Sprintf("%s holds %d bytes, the limit is %d bytes", name, size, limit))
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
// message to an SDK. The E2EE First Messages are never sent to an SDK.
func addE2EEHeadersForSdk(headers channel.Headers, peerData map[uint32][]byte) {
	for id, value := range peerData {
		if id > uint32(e2eeHeaderMax) {
			continue
		}
		headerId := int32(id)
		if isE2EEHeader(headerId) && headerId != sdkedge.E2EEFirstMessagesHeader {
			headers[headerId] = value
		}
	}
}
