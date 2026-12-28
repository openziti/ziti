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

package handler_ctrl

import (
	"errors"
	"testing"

	"github.com/openziti/identity"
	"github.com/openziti/ziti/v2/controller/model"
	"github.com/openziti/ziti/v2/controller/xt"
	"github.com/stretchr/testify/require"
)

// testListenerPeerData is a ListenerCircuitPeerData that records what it is called with and
// returns result and err.
type testListenerPeerData struct {
	result xt.PeerData
	err    error

	sourceRouter   *model.Router
	dialerPeerData map[uint32][]byte
	circuitId      string
	terminator     xt.CostedTerminator
}

func (self *testListenerPeerData) GetPeerData(sourceRouter *model.Router, dialerPeerData map[uint32][]byte, circuitId string, terminator xt.CostedTerminator) (xt.PeerData, error) {
	self.sourceRouter = sourceRouter
	self.dialerPeerData = dialerPeerData
	self.circuitId = circuitId
	self.terminator = terminator
	return self.result, self.err
}

func Test_CircuitParams_GetPeerData(t *testing.T) {
	t.Run("returns the peer data of the circuit request without a ListenerCircuitPeerData", func(t *testing.T) {
		requestPeerData := map[uint32][]byte{1: []byte("request")}
		params := &circuitParams{clientId: &identity.TokenId{Token: "ingress", Data: requestPeerData}}

		peerData, err := params.GetPeerData("circuit-1", nil)

		require.NoError(t, err)
		require.Equal(t, xt.PeerData(requestPeerData), peerData)
	})

	t.Run("returns what the ListenerCircuitPeerData supplies", func(t *testing.T) {
		requestPeerData := map[uint32][]byte{1: []byte("request")}
		source := &testListenerPeerData{result: xt.PeerData{2: []byte("supplied")}}
		router := &model.Router{}
		router.Id = "router-1"
		params := &circuitParams{
			sourceRouter: router,
			clientId:     &identity.TokenId{Token: "ingress", Data: requestPeerData},
			peerData:     source,
		}

		peerData, err := params.GetPeerData("circuit-1", nil)

		require.NoError(t, err)
		require.Equal(t, xt.PeerData{2: []byte("supplied")}, peerData)
		require.Same(t, router, source.sourceRouter)
		require.Equal(t, requestPeerData, source.dialerPeerData)
		require.Equal(t, "circuit-1", source.circuitId)
	})

	t.Run("returns the error of the ListenerCircuitPeerData", func(t *testing.T) {
		source := &testListenerPeerData{err: errors.New("denied")}
		params := &circuitParams{
			sourceRouter: &model.Router{},
			clientId:     &identity.TokenId{Token: "ingress"},
			peerData:     source,
		}

		peerData, err := params.GetPeerData("circuit-1", nil)

		require.ErrorIs(t, err, source.err)
		require.Nil(t, peerData)
	})
}
