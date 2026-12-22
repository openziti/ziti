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
	"github.com/michaelquigley/pfxlog"
	sdkedge "github.com/openziti/sdk-golang/v2/ziti/edge"
	"github.com/openziti/ziti/v2/common/ctrl_msg"
)

// maxUnderlayAddrLen bounds an SDK-supplied underlay address. The values end up in circuit
// events and logs; 128 bytes holds any IPv6 address with a zone and a port.
const maxUnderlayAddrLen = 128

// underlayAddrKey maps an edge header the SDK sends to the ctrl_msg peer-data key the controller
// reads into the circuit path.
type underlayAddrKey struct {
	edgeId  int32
	ctrlKey uint32
}

// An SDK that relays connections (a tunneler) reports the underlay addresses of the relayed
// connection: the initiator pair on Connect, the terminator pair on dial success.
var (
	initiatorUnderlayAddrHeaders = []underlayAddrKey{
		{sdkedge.InitiatorLocalAddressHeader, ctrl_msg.InitiatorLocalAddressHeader},
		{sdkedge.InitiatorRemoteAddressHeader, ctrl_msg.InitiatorRemoteAddressHeader},
	}
	terminatorUnderlayAddrHeaders = []underlayAddrKey{
		{sdkedge.TerminatorLocalAddressHeader, ctrl_msg.TerminatorLocalAddressHeader},
		{sdkedge.TerminatorRemoteAddressHeader, ctrl_msg.TerminatorRemoteAddressHeader},
	}
)

// copyUnderlayAddrs copies each header of keys found in headers with a non-empty value of at most
// maxUnderlayAddrLen bytes into peerData under its ctrl key. Longer values are dropped.
func copyUnderlayAddrs(headers map[int32][]byte, keys []underlayAddrKey, peerData map[uint32][]byte) {
	for _, key := range keys {
		val := headers[key.edgeId]
		if len(val) == 0 {
			continue
		}
		if len(val) > maxUnderlayAddrLen {
			pfxlog.Logger().WithField("header", key.edgeId).WithField("len", len(val)).
				Debug("dropping underlay address header longer than the limit")
			continue
		}
		peerData[key.ctrlKey] = val
	}
}
