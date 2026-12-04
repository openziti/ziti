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

package xgress_edge

import (
	"errors"
	"testing"
	"time"

	"github.com/openziti/sdk-golang/v2/pb/edge_client_pb"
	"github.com/openziti/ziti/v2/common"
	"github.com/openziti/ziti/v2/common/pb/edge_ctrl_pb"
	"github.com/stretchr/testify/require"
)

type midChangeSetSnapshot struct {
	rdm          *common.RouterDataModel
	identityId   string
	eventsBefore int
	wait         time.Duration
	snapshots    chan *edge_client_pb.ServiceChangeSet
	early        *edge_client_pb.ServiceChangeSet
}

func (self *midChangeSetSnapshot) build() {
	self.snapshots <- buildServiceSnapshot(self.rdm, self.identityId)
}

func (self *midChangeSetSnapshot) apply(index uint64, changeSet *edge_ctrl_pb.DataState_ChangeSet) {
	for _, event := range changeSet.Changes[:self.eventsBefore] {
		self.rdm.Handle(index, event)
	}

	go self.build()
	select {
	case self.early = <-self.snapshots:
	case <-time.After(self.wait):
	}

	for _, event := range changeSet.Changes[self.eventsBefore:] {
		self.rdm.Handle(index, event)
	}
}

func (self *midChangeSetSnapshot) snapshot(timeout time.Duration) (*edge_client_pb.ServiceChangeSet, error) {
	if self.early != nil {
		return self.early, nil
	}
	select {
	case snapshot := <-self.snapshots:
		return snapshot, nil
	case <-time.After(timeout):
		return nil, errors.New("timed out waiting for the service snapshot")
	}
}

func snapshotIdentityCreateEvent(identityId string) *edge_ctrl_pb.DataState_Event {
	return &edge_ctrl_pb.DataState_Event{
		Action: edge_ctrl_pb.DataState_Create,
		Model: &edge_ctrl_pb.DataState_Event_Identity{
			Identity: &edge_ctrl_pb.DataState_Identity{Id: identityId, Name: identityId},
		},
	}
}

func snapshotServiceCreateEvent(serviceId string) *edge_ctrl_pb.DataState_Event {
	return &edge_ctrl_pb.DataState_Event{
		Action: edge_ctrl_pb.DataState_Create,
		Model: &edge_ctrl_pb.DataState_Event_Service{
			Service: &edge_ctrl_pb.DataState_Service{Id: serviceId, Name: serviceId},
		},
	}
}

func snapshotServicePolicyCreateEvent(policyId string, policyType edge_ctrl_pb.PolicyType) *edge_ctrl_pb.DataState_Event {
	return &edge_ctrl_pb.DataState_Event{
		Action: edge_ctrl_pb.DataState_Create,
		Model: &edge_ctrl_pb.DataState_Event_ServicePolicy{
			ServicePolicy: &edge_ctrl_pb.DataState_ServicePolicy{Id: policyId, Name: policyId, PolicyType: policyType},
		},
	}
}

func snapshotServicePolicyAddEvent(policyId string, relatedEntityType edge_ctrl_pb.ServicePolicyRelatedEntityType, relatedEntityId string) *edge_ctrl_pb.DataState_Event {
	return &edge_ctrl_pb.DataState_Event{
		Action: edge_ctrl_pb.DataState_Create,
		Model: &edge_ctrl_pb.DataState_Event_ServicePolicyChange{
			ServicePolicyChange: &edge_ctrl_pb.DataState_ServicePolicyChange{
				PolicyId:          policyId,
				RelatedEntityIds:  []string{relatedEntityId},
				RelatedEntityType: relatedEntityType,
				Add:               true,
			},
		},
	}
}

func Test_ServiceSnapshot_BuiltDuringChangeSetCarriesWholeChangeSet(t *testing.T) {
	req := require.New(t)

	rdm := common.NewBareRouterDataModel("r1")
	rdm.Handle(1, snapshotIdentityCreateEvent("identity1"))
	rdm.Handle(1, snapshotServicePolicyCreateEvent("dial1", edge_ctrl_pb.PolicyType_DialPolicy))
	rdm.Handle(1, snapshotServicePolicyCreateEvent("bind1", edge_ctrl_pb.PolicyType_BindPolicy))
	rdm.Handle(1, snapshotServicePolicyAddEvent("dial1", edge_ctrl_pb.ServicePolicyRelatedEntityType_RelatedIdentity, "identity1"))
	rdm.Handle(1, snapshotServicePolicyAddEvent("bind1", edge_ctrl_pb.ServicePolicyRelatedEntityType_RelatedIdentity, "identity1"))
	rdm.SetCurrentIndex(6)
	changeSet := &edge_ctrl_pb.DataState_ChangeSet{
		Index: 7,
		Changes: []*edge_ctrl_pb.DataState_Event{
			snapshotServiceCreateEvent("service1"),
			snapshotServicePolicyAddEvent("dial1", edge_ctrl_pb.ServicePolicyRelatedEntityType_RelatedService, "service1"),
			snapshotServicePolicyAddEvent("bind1", edge_ctrl_pb.ServicePolicyRelatedEntityType_RelatedService, "service1"),
		},
	}
	subscribe := &midChangeSetSnapshot{
		rdm:          rdm,
		identityId:   "identity1",
		eventsBefore: 2,
		wait:         250 * time.Millisecond,
		snapshots:    make(chan *edge_client_pb.ServiceChangeSet, 1),
	}

	req.NoError(rdm.Store(changeSet, subscribe.apply))
	snapshot, err := subscribe.snapshot(5 * time.Second)

	req.NoError(err)
	req.Equal(int64(7), snapshot.Index)
	req.Len(snapshot.Services, 1)
	req.Equal("service1", snapshot.Services[0].Id)
	req.ElementsMatch([]string{"dial1", "bind1"}, snapshot.Services[0].PolicyIds,
		"a snapshot at the change set's index must carry the dial and bind grants the change set made")
}
