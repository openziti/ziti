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
	"testing"

	"github.com/stretchr/testify/require"
)

// TestRouterCapabilityBitNumbering locks the shared router capability bit
// positions. MultiChannel must stay bit 1 for control-channel back-compat with
// released routers/controllers; ConnectV2 is bit 2 in the unified namespace.
func TestRouterCapabilityBitNumbering(t *testing.T) {
	req := require.New(t)
	req.Equal(RouterCapability(1), RouterMultiChannel)
	req.Equal(RouterCapability(2), RouterConnectV2)
	req.Equal(RouterCapability(4), RouterServiceSubscriptions)
	// RouterDataModel is side-local (controller<->router only): negative position, off the
	// SDK-shared namespace; its former shared value 3 is reserved in the proto enum. -2 because
	// -1 (bit 63) cannot ride the persisted int64 mask.
	req.Equal(RouterCapability(-2), RouterDataModel)
}

func TestGetRouterCapabilitiesMask(t *testing.T) {
	req := require.New(t)
	mask := GetRouterCapabilitiesMask()
	req.True(mask.IsSet(RouterMultiChannel))
	req.True(mask.IsSet(RouterConnectV2))
	req.True(mask.IsSet(RouterPostureChecks))
	req.True(mask.IsSet(RouterBindSuccess))
	req.True(mask.IsSet(RouterServiceSubscriptions))
	req.True(mask.IsSet(RouterDataModel))
	req.True(mask.IsSet(RouterE2EE))
	req.False(mask.IsSet(0))
}

func TestE2EECapabilityBitNumbering(t *testing.T) {
	req := require.New(t)

	req.Equal(RouterCapability(7), RouterE2EE)
	req.Equal(ControllerCapability(9), ControllerE2EE)
	req.True(GetControllerCapabilitiesMask().IsSet(ControllerE2EE))
	req.Equal(RouterCapability(-4), RouterE2EELibsodium)
	req.Equal(RouterCapability(-5), RouterE2EETLS13)
}

func TestGetRouterCapabilitiesMaskDoesNotHaveE2EEModes(t *testing.T) {
	req := require.New(t)

	mask := GetRouterCapabilitiesMask()

	req.False(mask.IsSet(RouterE2EELibsodium))
	req.False(mask.IsSet(RouterE2EETLS13))
}

func TestRouterE2EEModeCapability(t *testing.T) {
	t.Run("returns RouterE2EELibsodium for libsodium", func(t *testing.T) {
		req := require.New(t)

		capability, found := RouterE2EEModeCapability("libsodium")

		req.True(found)
		req.Equal(RouterE2EELibsodium, capability)
	})

	t.Run("returns RouterE2EETLS13 for tls13", func(t *testing.T) {
		req := require.New(t)

		capability, found := RouterE2EEModeCapability("tls13")

		req.True(found)
		req.Equal(RouterE2EETLS13, capability)
	})

	t.Run("does not return a capability for legacy", func(t *testing.T) {
		req := require.New(t)

		_, found := RouterE2EEModeCapability("legacy")

		req.False(found)
	})
}
