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
	"sync"
	"testing"
	"time"

	"github.com/openziti/ziti/v2/common/pb/edge_ctrl_pb"
	"github.com/stretchr/testify/require"
)

// recordedBatch is one completed scan pass: its index and the services it reported as gained.
type recordedBatch struct {
	index  uint64
	gained []string
}

// batchRecordingSubscriber records each scan pass's gained services as a batch.
type batchRecordingSubscriber struct {
	lock    sync.Mutex
	gained  []string
	batches chan recordedBatch
}

var _ IdentityEventSubscriber = (*batchRecordingSubscriber)(nil)

func (self *batchRecordingSubscriber) NotifyIdentityEvent(*IdentityState, IdentityEventType) {}

func (self *batchRecordingSubscriber) NotifyServiceChange(_ *IdentityState, _ *IdentityService, service *IdentityService, eventType ServiceEventType) {
	if eventType != ServiceAccessGainedEvent {
		return
	}
	self.lock.Lock()
	defer self.lock.Unlock()
	self.gained = append(self.gained, service.GetId())
}

func (self *batchRecordingSubscriber) NotifyBatchComplete(_ *RouterDataModel, index uint64) {
	self.lock.Lock()
	gained := self.gained
	self.gained = nil
	self.lock.Unlock()
	self.batches <- recordedBatch{index: index, gained: gained}
}

// A scan that starts while a change set is being applied waits for it, so the change set's services
// arrive in one batch. Split across two batches with the same index, the second would be dropped by
// a subscriber that has already sent that index.
func Test_SubscriptionScanWaitsForChangeSetBeingApplied(t *testing.T) {
	model := newDisabledTestModel(t, false)
	sub := &batchRecordingSubscriber{batches: make(chan recordedBatch, 16)}
	model.rdm.SubscribeToIdentityChanges(disabledTestIdentityId, sub, false)

	grantService := func(serviceId string) []*edge_ctrl_pb.DataState_Event {
		return []*edge_ctrl_pb.DataState_Event{
			{Action: edge_ctrl_pb.DataState_Create, Model: &edge_ctrl_pb.DataState_Event_Service{Service: &edge_ctrl_pb.DataState_Service{
				Id:   serviceId,
				Name: serviceId,
			}}},
			{Action: edge_ctrl_pb.DataState_Create, Model: &edge_ctrl_pb.DataState_Event_ServicePolicyChange{
				ServicePolicyChange: &edge_ctrl_pb.DataState_ServicePolicyChange{
					PolicyId:          disabledTestPolicyId,
					RelatedEntityIds:  []string{serviceId},
					RelatedEntityType: edge_ctrl_pb.ServicePolicyRelatedEntityType_RelatedService,
					Add:               true,
				},
			}},
		}
	}
	firstGrant := grantService("service-a")
	grant := &edge_ctrl_pb.DataState_ChangeSet{
		Index:         model.index + 1,
		PreviousIndex: model.index,
		Changes:       append(firstGrant, grantService("service-b")...),
	}

	var batches []recordedBatch
	err := model.rdm.Store(grant, func(index uint64, changeSet *edge_ctrl_pb.DataState_ChangeSet) {
		for _, change := range changeSet.Changes[:len(firstGrant)] {
			model.rdm.Handle(index, change)
		}
		// The first grant queued a scan. One that doesn't wait for the rest of the change set
		// reports a batch here; one that waits can't be seen waiting, so it gets a bounded chance.
		select {
		case batch := <-sub.batches:
			batches = append(batches, batch)
		case <-time.After(100 * time.Millisecond):
		}
		for _, change := range changeSet.Changes[len(firstGrant):] {
			model.rdm.Handle(index, change)
		}
	})
	require.NoError(t, err)

	gained := map[string]bool{}
	for _, batch := range batches {
		for _, serviceId := range batch.gained {
			gained[serviceId] = true
		}
	}
	for !gained["service-a"] || !gained["service-b"] {
		select {
		case batch := <-sub.batches:
			batches = append(batches, batch)
			for _, serviceId := range batch.gained {
				gained[serviceId] = true
			}
		case <-time.After(5 * time.Second):
			require.FailNow(t, "timed out waiting for both services to be reported", "batches: %+v", batches)
		}
	}

	reportedAt := map[uint64]recordedBatch{}
	for _, batch := range batches {
		if len(batch.gained) == 0 {
			continue
		}
		earlier, seen := reportedAt[batch.index]
		require.False(t, seen, "index %d reported in two batches: %v and %v", batch.index, earlier.gained, batch.gained)
		reportedAt[batch.index] = batch
	}
}
