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
	"testing"

	"github.com/openziti/sdk-golang/v2/ziti/edge"
	"github.com/openziti/sdk-golang/v2/ziti/edge/e2ee"
	"github.com/stretchr/testify/require"
)

func Test_ApplyE2EEOffer(t *testing.T) {
	t.Run("writes the supported modes and the dial nonce of a dial", func(t *testing.T) {
		req := require.New(t)
		negotiation := &e2ee.Negotiation{SupportedModes: []string{"libsodium", "tls13"}, AllowLegacy: true}
		offer, err := negotiation.NewOffer(e2ee.RoleDialer, true)
		req.NoError(err)
		peerData := map[uint32][]byte{}

		applyE2EEOffer(offer, peerData)

		req.Equal("libsodium,tls13", string(peerData[uint32(edge.E2EESupportedModesHeader)]))
		req.Equal(offer.DialNonce(), string(peerData[uint32(edge.E2EEDialNonceHeader)]))
	})

	t.Run("does not write headers for an offer without modes", func(t *testing.T) {
		req := require.New(t)
		negotiation := &e2ee.Negotiation{AllowLegacy: true}
		offer, err := negotiation.NewOffer(e2ee.RoleDialer, true)
		req.NoError(err)
		peerData := map[uint32][]byte{}

		applyE2EEOffer(offer, peerData)

		req.Empty(peerData)
	})
}
