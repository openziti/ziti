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

package common

import (
	"fmt"
	"path/filepath"
	"sort"
	"testing"

	"github.com/openziti/ziti/v2/common/pb/edge_ctrl_pb"
	"github.com/stretchr/testify/require"
)

func postureProviderEvent(action edge_ctrl_pb.DataState_Action, provider *edge_ctrl_pb.DataState_PostureProvider) *edge_ctrl_pb.DataState_Event {
	return &edge_ctrl_pb.DataState_Event{
		Action: action,
		Model:  &edge_ctrl_pb.DataState_Event_PostureProvider{PostureProvider: provider},
	}
}

func postureProviderChangeEvent(providerId string, add bool, identityIds ...string) *edge_ctrl_pb.DataState_Event {
	return &edge_ctrl_pb.DataState_Event{
		Model: &edge_ctrl_pb.DataState_Event_PostureProviderChange{
			PostureProviderChange: &edge_ctrl_pb.DataState_PostureProviderChange{
				ProviderId:  providerId,
				IdentityIds: identityIds,
				Add:         add,
			},
		},
	}
}

func testPostureProvider(id string) *edge_ctrl_pb.DataState_PostureProvider {
	return &edge_ctrl_pb.DataState_PostureProvider{
		Id:              id,
		Name:            "provider-" + id,
		Enabled:         true,
		Enforcement:     edge_ctrl_pb.PostureProviderEnforcement_Observe,
		GenerationFloor: 2,
		GenerationEnds: []*edge_ctrl_pb.DataState_PostureProviderGenerationEnd{
			{Generation: 1, EndedAt: 1000},
			{Generation: 2, EndedAt: 2000},
		},
	}
}

func TestRouterDataModel_PostureProviderEvents(t *testing.T) {
	req := require.New(t)
	rdm := NewBareRouterDataModel("")

	rdm.Handle(1, postureProviderEvent(edge_ctrl_pb.DataState_Create, testPostureProvider("p1")))
	rdm.Handle(2, postureProviderChangeEvent("p1", true, "i1", "i2", "i3"))
	rdm.Handle(3, postureProviderChangeEvent("p1", false, "i2"))

	provider, found := rdm.GetPostureProvider("p1")
	req.True(found)
	req.True(provider.IsMapped("i1"))
	req.False(provider.IsMapped("i2"))
	req.True(provider.IsMapped("i3"))

	// an update replaces the projection and keeps the mapped set
	updated := testPostureProvider("p1")
	updated.Enabled = false
	updated.GenerationFloor = 3
	rdm.Handle(4, postureProviderEvent(edge_ctrl_pb.DataState_Update, updated))
	provider, _ = rdm.GetPostureProvider("p1")
	req.False(provider.Enabled)
	req.Equal(uint32(3), provider.GenerationFloor)
	req.True(provider.IsMapped("i1"))
	req.True(provider.IsMapped("i3"))

	// a change for an unknown provider is ignored
	rdm.Handle(5, postureProviderChangeEvent("p2", true, "i1"))
	_, found = rdm.GetPostureProvider("p2")
	req.False(found)

	rdm.Handle(6, postureProviderEvent(edge_ctrl_pb.DataState_Delete, updated))
	_, found = rdm.GetPostureProvider("p1")
	req.False(found)
}

func TestRouterDataModel_PostureProviderDataStateRoundTrip(t *testing.T) {
	req := require.New(t)
	rdm := NewBareRouterDataModel("")

	var identityIds []string
	for i := 0; i < PostureProviderChangeMaxIds+5; i++ {
		identityIds = append(identityIds, fmt.Sprintf("id-%05d", i))
	}

	rdm.Handle(1, postureProviderEvent(edge_ctrl_pb.DataState_Create, testPostureProvider("p1")))
	rdm.Handle(1, postureProviderChangeEvent("p1", true, identityIds...))
	rdm.Handle(1, postureProviderEvent(edge_ctrl_pb.DataState_Create, testPostureProvider("p2")))
	rdm.SetCurrentIndex(1)

	state := rdm.GetDataState()

	var changeSizes []int
	for _, event := range state.Events {
		if change, ok := event.Model.(*edge_ctrl_pb.DataState_Event_PostureProviderChange); ok {
			req.Equal("p1", change.PostureProviderChange.ProviderId)
			changeSizes = append(changeSizes, len(change.PostureProviderChange.IdentityIds))
		}
	}
	sort.Ints(changeSizes)
	req.Equal([]int{5, PostureProviderChangeMaxIds}, changeSizes)

	copied := NewBareRouterDataModel("")
	for _, event := range state.Events {
		copied.Handle(state.EndIndex, event)
	}

	var diffs []string
	rdm.Diff(copied, func(entityType string, id string, diffType DiffType, detail string) {
		diffs = append(diffs, fmt.Sprintf("%s %s %s %s", entityType, id, diffType, detail))
	})
	req.Empty(diffs)

	// the diff sees a missing mapping
	copied.Handle(2, postureProviderChangeEvent("p1", false, identityIds[7]))
	rdm.Diff(copied, func(entityType string, id string, diffType DiffType, detail string) {
		diffs = append(diffs, fmt.Sprintf("%s %s %s %s", entityType, id, diffType, detail))
	})
	req.NotEmpty(diffs)
	req.Contains(diffs[0], "posture-provider p1")
}

func TestRouterDataModel_PostureProvidersPersist(t *testing.T) {
	req := require.New(t)
	closeNotify := make(chan struct{})
	defer close(closeNotify)

	path := filepath.Join(t.TempDir(), "rdm.gz")

	rdm := NewReceiverRouterDataModel("r1", closeNotify)
	rdm.Handle(1, postureProviderEvent(edge_ctrl_pb.DataState_Create, testPostureProvider("p1")))
	rdm.Handle(2, postureProviderChangeEvent("p1", true, "i1"))
	rdm.SetCurrentIndex(5)
	rdm.Save(path)

	loaded, err := NewReceiverRouterDataModelFromFile("r1", path, closeNotify)
	req.NoError(err)
	provider, found := loaded.GetPostureProvider("p1")
	req.True(found)
	req.True(provider.IsMapped("i1"))
}

func TestPostureProviderChanges(t *testing.T) {
	req := require.New(t)

	ids := func(n int) []string {
		result := make([]string, n)
		for i := range result {
			result[i] = fmt.Sprintf("i%d", i)
		}
		return result
	}

	req.Nil(PostureProviderChanges("p1", nil, true))

	changes := PostureProviderChanges("p1", ids(PostureProviderChangeMaxIds), true)
	req.Len(changes, 1)
	req.Len(changes[0].IdentityIds, PostureProviderChangeMaxIds)

	changes = PostureProviderChanges("p1", ids(PostureProviderChangeMaxIds+1), false)
	req.Len(changes, 2)
	req.Len(changes[0].IdentityIds, PostureProviderChangeMaxIds)
	req.Equal([]string{fmt.Sprintf("i%d", PostureProviderChangeMaxIds)}, changes[1].IdentityIds)
	req.Equal("p1", changes[1].ProviderId)
	req.False(changes[1].Add)
}
