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

package capabilities

import (
	"github.com/openziti/sdk-golang/v2/pb/edge_client_pb"
)

// ControllerCapability is the type for capabilities the controller advertises to
// routers on the control channel. It is a separate namespace from
// RouterCapability: the controller sends a ControllerCapabilityMask on the
// control channel, routers act on the bits they recognize and ignore the rest.
type ControllerCapability int

const (
	// ControllerCreateTerminatorV2 deprecated, assumed to be supported
	// indicates support for create terminator v2
	// still advertised for pre-2.0 routers
	ControllerCreateTerminatorV2 ControllerCapability = 1

	// ControllerSingleRouterLinkSource deprecated, assumed to be supported
	// indicates that it supports routers reporting only dialed links
	// still advertised for pre-2.0 routers
	ControllerSingleRouterLinkSource ControllerCapability = 2

	// ControllerCreateCircuitV2 deprecated, assumed to be supported
	// indicates support for the CreateCircuitV2 method
	// still advertised for pre-2.0 routers
	ControllerCreateCircuitV2 ControllerCapability = 3

	// ControllerRouterDataModel deprecated, assumed to be supported
	// indicates support for the CreateCircuitV2 method
	// still advertised for pre-2.0 routers
	ControllerRouterDataModel ControllerCapability = 4

	// ControllerGroupedCtrlChan indicates support for grouped-underlay control channels
	ControllerGroupedCtrlChan ControllerCapability = 5

	// ControllerSupportsJWTLegacySessions indicates that the controller generates legacy
	// session tokens as JWTs, carrying identity and service information
	ControllerSupportsJWTLegacySessions ControllerCapability = 6

	// ControllerAsyncTerminatorRemove indicates the controller accepts RemoveTerminatorsV2Request
	// and answers it asynchronously with a RemoveTerminatorsV2Response, letting routers remove
	// terminators without holding a request slot open waiting for a synchronous reply
	ControllerAsyncTerminatorRemove ControllerCapability = 7

	// ControllerRouterCertSpiffeId indicates the controller issues router client and server certs
	// with the router's SPIFFE ID
	ControllerRouterCertSpiffeId ControllerCapability = 8

	// ControllerE2EE indicates the controller picks an E2EE mode for each circuit and issues
	// the Circuit JWT
	ControllerE2EE ControllerCapability = 9
)

// RouterCapability is the type for capabilities a router advertises. Router
// capabilities form a single bit-position namespace shared across both channels a
// router advertises on: the edge channel to the SDK, and the control channel to
// the controller. The same bit means the same thing on both; each consumer acts
// on the bits it recognizes and ignores the rest.
//
// Capabilities the SDK cares about are defined once in sdk-golang as
// edge_client_pb.RouterCapability and referenced here with their (non-negative)
// bit positions, numbered upward from bit 1. RouterCapability is a distinct type
// from edge_client_pb.RouterCapability (the SDK enum); every router capability
// constant carries this type.
//
// A control-plane-only capability — one only the controller and router need, e.g.
// a quick fix that shouldn't wait on an SDK proto release — is defined here with
// a NEGATIVE value. Negative capabilities index down from the top of the mask (-1
// is the top bit; see Mask), so they never collide with the SDK's upward-numbered
// bits, and they are intentionally invisible to the SDK and the edge-api, showing
// up there as unknown bit positions. The distinct type and the sign convention
// are what let the provenance unit test scope exactly the router capabilities,
// require every non-negative one to be SDK-sourced, and verify no two overlap.
type RouterCapability int

// RouterCapabilityMask is a capability mask over the router capability namespace.
type RouterCapabilityMask = Mask[RouterCapability]

// ControllerCapabilityMask is a capability mask over the controller capability
// namespace.
type ControllerCapabilityMask = Mask[ControllerCapability]

// Shared router capabilities: non-negative, sourced from the SDK enum, and
// meaningful to the SDK as well as the controller.
const (
	// RouterMultiChannel indicates the router uses new (1000+) ControlHeaders IDs
	// and supports multi-underlay control channels
	RouterMultiChannel RouterCapability = RouterCapability(edge_client_pb.RouterCapability_MultiChannel)

	// RouterConnectV2 indicates the router supports the ConnectV2 message flow
	RouterConnectV2 RouterCapability = RouterCapability(edge_client_pb.RouterCapability_ConnectV2)

	// RouterServiceSubscriptions indicates the router can push service change and posture
	// state notifications to subscribed SDK clients over the edge protocol
	RouterServiceSubscriptions RouterCapability = RouterCapability(edge_client_pb.RouterCapability_ServiceSubscriptions)

	// RouterPostureChecks indicates the router supports posture checks. Also
	// advertised to older SDKs via the deprecated SupportsPostureChecks edge header.
	RouterPostureChecks RouterCapability = RouterCapability(edge_client_pb.RouterCapability_PostureChecks)

	// RouterBindSuccess indicates the router sends bind-success notifications. Also
	// advertised to older SDKs via the deprecated SupportsBindSuccess edge header.
	RouterBindSuccess RouterCapability = RouterCapability(edge_client_pb.RouterCapability_BindSuccess)

	// RouterE2EE indicates the router relays the E2EE header range, enforces its size limits,
	// and checks the Circuit JWT
	RouterE2EE RouterCapability = RouterCapability(edge_client_pb.RouterCapability_E2EE)
)

// Control-plane-only router capabilities: negative, defined only in this repo,
// and invisible to the SDK and the edge-api (they appear there as unknown bit
// positions). Use one for a capability only the controller and router need, or
// one that shouldn't wait on an SDK proto release.
//
// Negative values index down from the top of the mask, so -1 is bit 63, -2 is
// bit 62, and so on. **-1 is unusable**: bit 63 is the sign bit of the
// controller's persisted int64 capabilities mask, and the hello path masks it
// off before storing (see sync_strats). A capability there would negotiate
// correctly on the control channel and then silently vanish from the persisted
// mask and the edge-router API. Side-local values therefore start at -2.
//
// To add one: take the next value below the lowest in use, define it here, and
// add it to GetRouterCapabilitiesMask to advertise it.
const (
	// RouterDataModel indicates the router supports the router data model. Its
	// former SDK-shared value 3 is reserved.
	RouterDataModel RouterCapability = -2

	// RouterStaleLinkCheck indicates the router answers CheckStaleLinks requests.
	// A router without it never replies, so the controller skips it rather than
	// waiting out the request timeout.
	RouterStaleLinkCheck RouterCapability = -3

	// RouterE2EELibsodium indicates the router implements the libsodium E2EE mode for the
	// circuits it dials or hosts itself.
	RouterE2EELibsodium RouterCapability = -4

	// RouterE2EETLS13 indicates the router implements the tls13 E2EE mode for the circuits it
	// dials or hosts itself.
	RouterE2EETLS13 RouterCapability = -5

	// Next free slot is -6.
	//
	// RouterExampleControlOnly RouterCapability = -6
)

// RouterE2EEModeCapability returns the capability a router reports when it implements the given
// E2EE mode for the circuits it dials or hosts itself. found is false when the mode does not have
// a capability.
func RouterE2EEModeCapability(mode string) (capability RouterCapability, found bool) {
	switch mode {
	case "libsodium":
		return RouterE2EELibsodium, true
	case "tls13":
		return RouterE2EETLS13, true
	}
	return 0, false
}

// GetRouterCapabilitiesMask returns the router capability bitmask every router advertises on both
// the control channel and the edge channel. Routers add RouterE2EELibsodium and RouterE2EETLS13
// themselves because they depend on the router's certs.
func GetRouterCapabilitiesMask() *RouterCapabilityMask {
	return NewMask(
		RouterMultiChannel,
		RouterConnectV2,
		RouterServiceSubscriptions,
		RouterPostureChecks,
		RouterBindSuccess,
		RouterE2EE,

		RouterDataModel,
		RouterStaleLinkCheck,
	)
}

// GetControllerCapabilitiesMask returns the full controller capability bitmask
// advertised to routers on the control channel.
func GetControllerCapabilitiesMask() *ControllerCapabilityMask {
	return NewMask(
		ControllerCreateTerminatorV2,
		ControllerSingleRouterLinkSource,
		ControllerCreateCircuitV2,
		ControllerRouterDataModel,
		ControllerGroupedCtrlChan,
		ControllerSupportsJWTLegacySessions,
		ControllerAsyncTerminatorRemove,
		ControllerRouterCertSpiffeId,
		ControllerE2EE,
	)
}
