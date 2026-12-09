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

package sync_strats

import (
	"fmt"
	"slices"

	"github.com/michaelquigley/pfxlog"
	"github.com/openziti/ziti/v2/common"
	"github.com/openziti/ziti/v2/common/pb/edge_ctrl_pb"
	"github.com/openziti/ziti/v2/controller/db"
	"github.com/openziti/ziti/v2/controller/storage/ast"
	"github.com/openziti/ziti/v2/controller/storage/boltz"
	"go.etcd.io/bbolt"
	"google.golang.org/protobuf/proto"
)

// newPostureProvider projects a stored provider onto what routers see. Nothing an adapter needs
// to reach the provider is included.
func newPostureProvider(provider *db.PostureProvider) *edge_ctrl_pb.DataState_PostureProvider {
	enforcement := edge_ctrl_pb.PostureProviderEnforcement_Enforce
	if provider.Enforcement == db.PostureProviderEnforcementObserve {
		enforcement = edge_ctrl_pb.PostureProviderEnforcement_Observe
	}

	result := &edge_ctrl_pb.DataState_PostureProvider{
		Id:              provider.Id,
		Name:            provider.Name,
		Enabled:         provider.Enabled,
		Enforcement:     enforcement,
		GenerationFloor: provider.GenerationFloor,
	}

	for _, end := range provider.GenerationEnds {
		result.GenerationEnds = append(result.GenerationEnds, &edge_ctrl_pb.DataState_PostureProviderGenerationEnd{
			Generation: end.Generation,
			EndedAt:    end.EndedAt.UnixNano(),
		})
	}

	return result
}

// postureProviderEvents turns provider changes into RDM events. An update that leaves the projection
// unchanged, such as an endpoint or config edit, emits nothing.
type postureProviderEvents struct {
	strategy *InstantStrategy
}

func (self *postureProviderEvents) ProcessPreCommit(*boltz.EntityChangeState[*db.PostureProvider]) error {
	return nil
}

func (self *postureProviderEvents) ProcessPostCommit(state *boltz.EntityChangeState[*db.PostureProvider]) {
	var action edge_ctrl_pb.DataState_Action
	var projection *edge_ctrl_pb.DataState_PostureProvider

	switch state.ChangeType {
	case boltz.EntityCreated:
		action = edge_ctrl_pb.DataState_Create
		projection = newPostureProvider(state.FinalState)
	case boltz.EntityUpdated:
		action = edge_ctrl_pb.DataState_Update
		projection = newPostureProvider(state.FinalState)
		if proto.Equal(newPostureProvider(state.InitialState), projection) {
			return
		}
	case boltz.EntityDeleted:
		action = edge_ctrl_pb.DataState_Delete
		projection = newPostureProvider(state.InitialState)
	default:
		return
	}

	index, err := self.strategy.indexProvider.NextIndex(state.Ctx)
	if err != nil {
		pfxlog.Logger().WithError(err).WithField("providerId", state.EntityId).
			Error("could not process post commit posture provider change, could not acquire index")
		return
	}

	self.strategy.addToChangeSet(index, &edge_ctrl_pb.DataState_Event{
		Action: action,
		Model: &edge_ctrl_pb.DataState_Event_PostureProvider{
			PostureProvider: projection,
		},
	})
}

// HandlePostureProviderChange adds a provider mapping change to the change set of the transaction
// that made it, split into events of at most common.PostureProviderChangeMaxIds ids.
func (strategy *InstantStrategy) HandlePostureProviderChange(ctx boltz.MutateContext, change *edge_ctrl_pb.DataState_PostureProviderChange) {
	index, err := strategy.indexProvider.NextIndex(ctx)
	if err != nil {
		pfxlog.Logger().WithError(err).WithField("providerId", change.ProviderId).
			Error("could not process post commit posture provider mapping change, could not acquire index")
		return
	}

	for _, chunk := range common.PostureProviderChanges(change.ProviderId, change.IdentityIds, change.Add) {
		strategy.addToChangeSet(index, &edge_ctrl_pb.DataState_Event{
			Model: &edge_ctrl_pb.DataState_Event_PostureProviderChange{
				PostureProviderChange: chunk,
			},
		})
	}
}

func (strategy *InstantStrategy) BuildPostureProviders(tx *bbolt.Tx, rdm *common.RouterDataModelSender) error {
	store := strategy.ae.GetStores().PostureProvider
	for cursor := store.IterateIds(tx, ast.BoolNodeTrue); cursor.IsValid(); cursor.Next() {
		provider, err := store.LoadById(tx, string(cursor.Current()))
		if err != nil {
			return err
		}

		rdm.HandlePostureProviderEvent(&edge_ctrl_pb.DataState_Event{Action: edge_ctrl_pb.DataState_Create},
			&edge_ctrl_pb.DataState_Event_PostureProvider{PostureProvider: newPostureProvider(provider)})

		var identityIds []string
		store.IterateMappings(tx, provider.Id, "", func(identityId, _ string) bool {
			identityIds = append(identityIds, identityId)
			return true
		})

		rdm.HandlePostureProviderChange(&edge_ctrl_pb.DataState_PostureProviderChange{
			ProviderId:  provider.Id,
			IdentityIds: identityIds,
			Add:         true,
		})
	}
	return nil
}

// ValidatePostureProviders compares the stored providers and their mappings with the model.
func (strategy *InstantStrategy) ValidatePostureProviders(tx *bbolt.Tx, rdm *common.RouterDataModelSender) []error {
	store := strategy.ae.GetStores().PostureProvider
	var result []error
	seen := map[string]struct{}{}

	for cursor := store.IterateIds(tx, ast.BoolNodeTrue); cursor.IsValid(); cursor.Next() {
		provider, err := store.LoadById(tx, string(cursor.Current()))
		if err != nil {
			result = append(result, err)
			continue
		}
		seen[provider.Id] = struct{}{}

		rdmProvider, found := rdm.PostureProviders.Get(provider.Id)
		if !found {
			result = append(result, fmt.Errorf("no posture provider found with id: %s", provider.Id))
			continue
		}

		if !proto.Equal(newPostureProvider(provider), rdmProvider.DataStatePostureProvider) {
			result = append(result, fmt.Errorf("posture provider %s projection mismatch: db: %v, rdm: %v",
				provider.Id, newPostureProvider(provider), rdmProvider.DataStatePostureProvider))
		}

		var mapped []string
		store.IterateMappings(tx, provider.Id, "", func(identityId, _ string) bool {
			mapped = append(mapped, identityId)
			return true
		})
		result = diffSets("posture provider", provider.Id, "mapped identity",
			stringSet(mapped), common.CMapToMap(rdmProvider.Identities), result)
	}

	rdm.PostureProviders.IterCb(func(id string, _ *common.PostureProvider) {
		if _, ok := seen[id]; !ok {
			result = append(result, fmt.Errorf("posture provider %s is in the router data model but not the db", id))
		}
	})

	return result
}

func stringSet(values []string) map[string]struct{} {
	result := make(map[string]struct{}, len(values))
	for _, v := range slices.Compact(slices.Sorted(slices.Values(values))) {
		result[v] = struct{}{}
	}
	return result
}
