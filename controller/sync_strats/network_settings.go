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
	"time"

	"github.com/michaelquigley/pfxlog"
	"github.com/openziti/ziti/v2/common"
	"github.com/openziti/ziti/v2/common/netsettings"
	"github.com/openziti/ziti/v2/common/pb/edge_ctrl_pb"
	"github.com/openziti/ziti/v2/controller/db"
	"github.com/openziti/ziti/v2/controller/model"
	"github.com/openziti/ziti/v2/controller/storage/boltz"
	"go.etcd.io/bbolt"
	"google.golang.org/protobuf/types/known/timestamppb"
)

var _ boltz.EntityConstraint[*db.NetworkSetting] = (*networkSettingToIndexedEvents)(nil)

// networkSettingToIndexedEvents publishes a committed Network Setting change to routers when the
// path is registered with PublishToRouters.
type networkSettingToIndexedEvents struct {
	strategy *InstantStrategy
}

func (h *networkSettingToIndexedEvents) ProcessPreCommit(*boltz.EntityChangeState[*db.NetworkSetting]) error {
	return nil
}

// ProcessPostCommit sends the value in effect after the change. A delete sends the registered
// default with the default source, since a router needs the value in force.
func (h *networkSettingToIndexedEvents) ProcessPostCommit(state *boltz.EntityChangeState[*db.NetworkSetting]) {
	entry := netsettings.Lookup(state.EntityId)
	if entry == nil || !entry.PublishToRouters {
		return
	}

	index, err := h.strategy.indexProvider.NextIndex(state.Ctx)
	if err != nil {
		pfxlog.Logger().WithError(err).Errorf("could not process post commit change for network setting %s, could not acquire index", state.EntityId)
		return
	}

	var setting *edge_ctrl_pb.DataState_NetworkSetting
	if state.ChangeType.IsDelete() {
		setting = newNetworkSetting(entry.Path, entry.Default, netsettings.SourceDefault, model.NetworkSettingChangedAt(state.Ctx))
	} else {
		setting = newNetworkSetting(entry.Path, state.FinalState.Value.Dedupe(), netsettings.SourceStored, state.FinalState.UpdatedAt)
	}

	h.strategy.addToChangeSet(index, &edge_ctrl_pb.DataState_Event{
		Action: edge_ctrl_pb.DataState_Create,
		Model: &edge_ctrl_pb.DataState_Event_NetworkSetting{
			NetworkSetting: setting,
		},
	})
}

func newNetworkSetting(path string, value netsettings.Value, source netsettings.Source, changedAt time.Time) *edge_ctrl_pb.DataState_NetworkSetting {
	return &edge_ctrl_pb.DataState_NetworkSetting{
		Path:      path,
		Value:     edge_ctrl_pb.EncodeNetworkSettingValue(value),
		Source:    edge_ctrl_pb.EncodeNetworkSettingSource(source),
		ChangedAt: timestamppb.New(changedAt),
	}
}

// effectiveNetworkSetting returns the published form of the value in effect for a registered
// path: the stored value, or the registered default stamped with the current time.
func (strategy *InstantStrategy) effectiveNetworkSetting(tx *bbolt.Tx, entry *netsettings.Entry) (*edge_ctrl_pb.DataState_NetworkSetting, error) {
	stored, found, err := strategy.ae.GetStores().NetworkSetting.FindById(tx, entry.Path)
	if err != nil {
		return nil, err
	}
	if found {
		return newNetworkSetting(entry.Path, stored.Value.Dedupe(), netsettings.SourceStored, stored.UpdatedAt), nil
	}
	return newNetworkSetting(entry.Path, entry.Default, netsettings.SourceDefault, time.Now()), nil
}

// BuildNetworkSettings loads the value in effect of every Network Setting registered with
// PublishToRouters into rdm, defaults included.
func (strategy *InstantStrategy) BuildNetworkSettings(tx *bbolt.Tx, rdm *common.RouterDataModelSender) error {
	for _, entry := range netsettings.All() {
		if !entry.PublishToRouters {
			continue
		}

		setting, err := strategy.effectiveNetworkSetting(tx, entry)
		if err != nil {
			return err
		}
		rdm.HandleNetworkSettingEvent(&edge_ctrl_pb.DataState_Event_NetworkSetting{NetworkSetting: setting})
	}
	return nil
}

// ValidatePublishedNetworkSettings compares the value in effect and the source of every Network
// Setting registered with PublishToRouters against the network settings in rdm. It does not
// compare changedAt, which a path at its default stamps when rdm is built.
func (strategy *InstantStrategy) ValidatePublishedNetworkSettings(tx *bbolt.Tx, rdm *common.RouterDataModelSender) []error {
	var result []error
	for _, entry := range netsettings.All() {
		if !entry.PublishToRouters {
			continue
		}

		expected, err := strategy.effectiveNetworkSetting(tx, entry)
		if err != nil {
			result = append(result, err)
			continue
		}

		published, found := rdm.NetworkSettings.Get(entry.Path)
		if !found {
			result = append(result, fmt.Errorf("network setting %s is not in the rdm", entry.Path))
			continue
		}

		expectedValue, _ := edge_ctrl_pb.DecodeNetworkSettingValue(expected.Value)
		publishedValue, _ := edge_ctrl_pb.DecodeNetworkSettingValue(published.Value)
		if !expectedValue.Equal(publishedValue) {
			result = append(result, fmt.Errorf("for network setting %s: value %v do not match rdm value: %v",
				entry.Path, expectedValue.ToJSON(), publishedValue.ToJSON()))
		}
		result = diffVals("network setting", entry.Path, "source", expected.Source, published.Source, result)
	}
	return result
}
