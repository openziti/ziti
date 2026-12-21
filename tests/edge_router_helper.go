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

package tests

import (
	"time"

	"github.com/openziti/ziti/v2/common/netsettings"
	"github.com/openziti/ziti/v2/common/pb/edge_ctrl_pb"
	"github.com/openziti/ziti/v2/router"
)

// EdgeRouterHelper wraps a router.Router with test-oriented helper methods.
// All methods return values; none accept *testing.T.
// Because it embeds *router.Router, all router methods are available directly.
type EdgeRouterHelper struct {
	*router.Router
}

// HasRevocation reports whether the given id is currently present in the
// router's RDM revocations map.
func (h *EdgeRouterHelper) HasRevocation(id string) bool {
	_, ok := h.GetRouterDataModel().Revocations.Get(id)
	return ok
}

// WaitForRevocation polls the router's RDM until id appears in the revocations
// map or timeout elapses. Returns true if the entry is found within the timeout.
func (h *EdgeRouterHelper) WaitForRevocation(id string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if h.HasRevocation(id) {
			return true
		}
		time.Sleep(100 * time.Millisecond)
	}
	return false
}

// WaitForRevocationGone polls the router's RDM until id is absent from the
// revocations map or timeout elapses. Returns true if gone within the timeout.
func (h *EdgeRouterHelper) WaitForRevocationGone(id string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if !h.HasRevocation(id) {
			return true
		}
		time.Sleep(100 * time.Millisecond)
	}
	return false
}

// WaitForNetworkSetting polls until the Network Setting at path holds value with the given
// source in both the router's RDM and the router's Network Setting values, or timeout elapses.
// Returns true if it does within the timeout.
func (h *EdgeRouterHelper) WaitForNetworkSetting(path string, value netsettings.Value, source netsettings.Source, timeout time.Duration) bool {
	entry := netsettings.Lookup(path)
	if entry == nil {
		return false
	}

	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if setting, ok := h.GetRouterDataModel().NetworkSettings.Get(path); ok {
			published, _ := edge_ctrl_pb.DecodeNetworkSettingValue(setting.Value)
			inEffect, inEffectSource, _ := h.GetNetworkSettings().State(entry)
			if published.Equal(value) && edge_ctrl_pb.DecodeNetworkSettingSource(setting.Source) == source &&
				inEffect.Equal(value) && inEffectSource == source {
				return true
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	return false
}

// WaitForIdentityWithServices polls the router's RDM until the identity with the given id
// has at least one service policy matched, which means the controller has fully distributed
// the identity → service-policy relationships. Returns true if found within the timeout.
func (h *EdgeRouterHelper) WaitForIdentityWithServices(identityId string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		rdm := h.GetRouterDataModel()
		if identity, ok := rdm.Identities.Get(identityId); ok {
			found := false
			identity.IterateServicePolicies(func(_ string) {
				found = true
			})
			if found {
				return true
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	return false
}
