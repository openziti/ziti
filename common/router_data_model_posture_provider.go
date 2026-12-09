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
	"sort"

	"github.com/michaelquigley/pfxlog"
	"github.com/openziti/ziti/v2/common/pb/edge_ctrl_pb"
	cmap "github.com/orcaman/concurrent-map/v2"
)

// PostureProviderChangeMaxIds bounds the identity ids in one PostureProviderChange, in incremental
// changes and in a full sync alike.
const PostureProviderChangeMaxIds = 10000

type DataStatePostureProvider = edge_ctrl_pb.DataState_PostureProvider

// PostureProvider is a posture provider as routers see it: its projection and the ids of the
// identities it maps.
type PostureProvider struct {
	*DataStatePostureProvider
	Identities cmap.ConcurrentMap[string, struct{}]
}

// IsMapped reports whether the provider maps the identity.
func (self *PostureProvider) IsMapped(identityId string) bool {
	return self.Identities.Has(identityId)
}

func applyPostureProviderEvent(providers cmap.ConcurrentMap[string, *PostureProvider], event *edge_ctrl_pb.DataState_Event, model *edge_ctrl_pb.DataState_Event_PostureProvider) {
	if event.Action == edge_ctrl_pb.DataState_Delete {
		providers.Remove(model.PostureProvider.Id)
		return
	}

	provider := &PostureProvider{DataStatePostureProvider: model.PostureProvider}
	providers.Upsert(model.PostureProvider.Id, nil, func(exist bool, valueInMap *PostureProvider, _ *PostureProvider) *PostureProvider {
		if valueInMap != nil {
			provider.Identities = valueInMap.Identities
		} else {
			provider.Identities = cmap.New[struct{}]()
		}
		return provider
	})
}

func applyPostureProviderChange(providers cmap.ConcurrentMap[string, *PostureProvider], change *edge_ctrl_pb.DataState_PostureProviderChange) {
	provider, _ := providers.Get(change.ProviderId)
	if provider == nil {
		if change.Add {
			pfxlog.Logger().WithField("providerId", change.ProviderId).
				Error("posture provider not present in router data model, ignoring identity mapping change")
		}
		return
	}

	for _, identityId := range change.IdentityIds {
		if change.Add {
			provider.Identities.Set(identityId, struct{}{})
		} else {
			provider.Identities.Remove(identityId)
		}
	}
}

// postureProviderStateEvents returns the events that recreate the providers: each projection,
// then its mapped identities in sorted chunks of at most PostureProviderChangeMaxIds.
func postureProviderStateEvents(providers cmap.ConcurrentMap[string, *PostureProvider]) []*edge_ctrl_pb.DataState_Event {
	var events []*edge_ctrl_pb.DataState_Event

	for _, v := range providers.Items() {
		events = append(events, &edge_ctrl_pb.DataState_Event{
			Action: edge_ctrl_pb.DataState_Create,
			Model: &edge_ctrl_pb.DataState_Event_PostureProvider{
				PostureProvider: v.DataStatePostureProvider,
			},
		})

		identityIds := v.Identities.Keys()
		sort.Strings(identityIds)
		for _, change := range PostureProviderChanges(v.Id, identityIds, true) {
			events = append(events, &edge_ctrl_pb.DataState_Event{
				Action: edge_ctrl_pb.DataState_Create,
				Model:  &edge_ctrl_pb.DataState_Event_PostureProviderChange{PostureProviderChange: change},
			})
		}
	}

	return events
}

// PostureProviderChanges splits a mapping change into changes of at most PostureProviderChangeMaxIds
// identity ids each, in the order given. It returns nil when identityIds is empty. The changes share
// identityIds' backing array.
func PostureProviderChanges(providerId string, identityIds []string, add bool) []*edge_ctrl_pb.DataState_PostureProviderChange {
	var result []*edge_ctrl_pb.DataState_PostureProviderChange
	for start := 0; start < len(identityIds); start += PostureProviderChangeMaxIds {
		end := min(start+PostureProviderChangeMaxIds, len(identityIds))
		result = append(result, &edge_ctrl_pb.DataState_PostureProviderChange{
			ProviderId:  providerId,
			IdentityIds: identityIds[start:end],
			Add:         add,
		})
	}
	return result
}

func diffPostureProviders(m1, m2 cmap.ConcurrentMap[string, *PostureProvider], sink DiffSink) {
	diffType("posture-provider", m1, m2, sink,
		PostureProvider{}, DataStatePostureProvider{}, edge_ctrl_pb.DataState_PostureProviderGenerationEnd{})
}

// HandlePostureProviderEvent applies a posture provider create, update, or delete. An update keeps
// the provider's mapped identities.
func (rdm *RouterDataModel) HandlePostureProviderEvent(event *edge_ctrl_pb.DataState_Event, model *edge_ctrl_pb.DataState_Event_PostureProvider) {
	applyPostureProviderEvent(rdm.PostureProviders, event, model)
}

// HandlePostureProviderChange adds identities to, or removes them from, a provider's mapped set. A
// change for a provider the model doesn't hold is ignored.
func (rdm *RouterDataModel) HandlePostureProviderChange(change *edge_ctrl_pb.DataState_PostureProviderChange) {
	applyPostureProviderChange(rdm.PostureProviders, change)
}

// GetPostureProvider returns the provider with the given id.
func (rdm *RouterDataModel) GetPostureProvider(id string) (*PostureProvider, bool) {
	return rdm.PostureProviders.Get(id)
}

func (rdm *RouterDataModelSender) HandlePostureProviderEvent(event *edge_ctrl_pb.DataState_Event, model *edge_ctrl_pb.DataState_Event_PostureProvider) {
	applyPostureProviderEvent(rdm.PostureProviders, event, model)
}

func (rdm *RouterDataModelSender) HandlePostureProviderChange(change *edge_ctrl_pb.DataState_PostureProviderChange) {
	applyPostureProviderChange(rdm.PostureProviders, change)
}
