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
	"strings"
	"testing"

	sdkEdge "github.com/openziti/sdk-golang/v2/ziti/edge"
	"github.com/openziti/ziti/v2/common/ctrl_msg"
	"github.com/stretchr/testify/require"
)

// The value goes under the ctrl key of the pair, not under the edge header id it came in on.
func TestCopyUnderlayAddrs_usesCtrlKey(t *testing.T) {
	headers := map[int32][]byte{7: []byte("10.0.0.5:80")}
	peerData := map[uint32][]byte{}

	copyUnderlayAddrs(headers, []underlayAddrKey{{edgeId: 7, ctrlKey: 9}}, peerData)

	require.Equal(t, map[uint32][]byte{9: []byte("10.0.0.5:80")}, peerData)
}

func TestCopyUnderlayAddrs_copiesSet(t *testing.T) {
	headers := map[int32][]byte{
		sdkEdge.InitiatorLocalAddressHeader:  []byte("10.0.0.5:80"),
		sdkEdge.InitiatorRemoteAddressHeader: []byte("192.168.1.10:51234"),
	}
	peerData := map[uint32][]byte{}

	copyUnderlayAddrs(headers, initiatorUnderlayAddrHeaders, peerData)

	require.Equal(t, map[uint32][]byte{
		ctrl_msg.InitiatorLocalAddressHeader:  []byte("10.0.0.5:80"),
		ctrl_msg.InitiatorRemoteAddressHeader: []byte("192.168.1.10:51234"),
	}, peerData)
}

func TestCopyUnderlayAddrs_skipsMissingAndEmpty(t *testing.T) {
	headers := map[int32][]byte{
		sdkEdge.InitiatorLocalAddressHeader: {},
	}
	peerData := map[uint32][]byte{}

	copyUnderlayAddrs(headers, initiatorUnderlayAddrHeaders, peerData)

	require.Empty(t, peerData)
}

func TestCopyUnderlayAddrs_lengthCap(t *testing.T) {
	atCap := strings.Repeat("a", maxUnderlayAddrLen)
	overCap := strings.Repeat("b", maxUnderlayAddrLen+1)
	headers := map[int32][]byte{
		sdkEdge.TerminatorLocalAddressHeader:  []byte(atCap),
		sdkEdge.TerminatorRemoteAddressHeader: []byte(overCap),
	}
	peerData := map[uint32][]byte{}

	copyUnderlayAddrs(headers, terminatorUnderlayAddrHeaders, peerData)

	require.Equal(t, 128, maxUnderlayAddrLen)
	require.Equal(t, map[uint32][]byte{
		ctrl_msg.TerminatorLocalAddressHeader: []byte(atCap),
	}, peerData)
}

func TestCopyUnderlayAddrs_onlyRequestedIds(t *testing.T) {
	headers := map[int32][]byte{
		sdkEdge.TerminatorLocalAddressHeader: []byte("127.0.0.1:40000"),
		sdkEdge.InitiatorLocalAddressHeader:  []byte("10.0.0.5:80"),
	}

	initiator := map[uint32][]byte{}
	copyUnderlayAddrs(headers, initiatorUnderlayAddrHeaders, initiator)
	require.Equal(t, map[uint32][]byte{
		ctrl_msg.InitiatorLocalAddressHeader: []byte("10.0.0.5:80"),
	}, initiator)

	terminator := map[uint32][]byte{}
	copyUnderlayAddrs(headers, terminatorUnderlayAddrHeaders, terminator)
	require.Equal(t, map[uint32][]byte{
		ctrl_msg.TerminatorLocalAddressHeader: []byte("127.0.0.1:40000"),
	}, terminator)
}
