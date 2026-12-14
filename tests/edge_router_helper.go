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
	"fmt"
	"time"

	"github.com/openziti/ziti/v2/common"
	"github.com/openziti/ziti/v2/common/pb/edge_ctrl_pb"
	"github.com/openziti/ziti/v2/router"
	"google.golang.org/protobuf/proto"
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

// DataModelDiffs compares the router's data model, including its identity subscriptions, against
// expected, the controller's view of it, as the router does when answering a data model validation
// request. expected goes through a protobuf round trip first, as it would on the wire. It returns
// one entry per difference.
func (h *EdgeRouterHelper) DataModelDiffs(expected *edge_ctrl_pb.DataState) ([]string, error) {
	b, err := proto.Marshal(expected)
	if err != nil {
		return nil, err
	}
	dataState := &edge_ctrl_pb.DataState{}
	if err = proto.Unmarshal(b, dataState); err != nil {
		return nil, err
	}

	model := common.NewBareRouterDataModel("")
	model.WhileLocked(func(uint64) {
		for _, event := range dataState.Events {
			model.Handle(dataState.EndIndex, event)
		}
		model.SetCurrentIndex(dataState.EndIndex)
	})

	current := h.GetRouterDataModel()
	model.InheritLocalData(current)

	var diffs []string
	current.Validate(model, func(entityType string, id string, diffType common.DiffType, detail string) {
		diffs = append(diffs, fmt.Sprintf("%s %s %s: %s", entityType, id, diffType, detail))
	})
	return diffs, nil
}
