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
	"testing"
	"time"

	"github.com/openziti/channel/v5"
	"github.com/openziti/ziti/v2/common"
	"github.com/openziti/ziti/v2/common/capabilities"
	"github.com/openziti/ziti/v2/common/pb/edge_ctrl_pb"
	"github.com/openziti/ziti/v2/controller/model"
	"github.com/openziti/ziti/v2/controller/models"
	"github.com/stretchr/testify/require"
)

// recordingSender records the content type of each message sent through it.
type recordingSender struct {
	contentTypes []int32
	closeNotify  chan struct{}
}

func (self *recordingSender) Send(s channel.Sendable) error {
	self.contentTypes = append(self.contentTypes, s.Msg().ContentType)
	return nil
}

func (self *recordingSender) TrySend(s channel.Sendable) (bool, error) {
	return true, self.Send(s)
}

func (self *recordingSender) CloseNotify() <-chan struct{} {
	return self.closeNotify
}

// recordingCtrlChannel is a stub control channel whose default sender records what is sent.
type recordingCtrlChannel struct {
	stubCtrlChannel
	sender *recordingSender
}

func (self *recordingCtrlChannel) GetDefaultSender() channel.Sender {
	return self.sender
}

func externalCheckModelEvent(id string) *edge_ctrl_pb.DataState_Event {
	return &edge_ctrl_pb.DataState_Event{Action: edge_ctrl_pb.DataState_Create, Model: &edge_ctrl_pb.DataState_Event_PostureCheck{
		PostureCheck: &edge_ctrl_pb.DataState_PostureCheck{Id: id, TypeId: "EXTERNAL",
			Subtype: &edge_ctrl_pb.DataState_PostureCheck_External_{External: &edge_ctrl_pb.DataState_PostureCheck_External{}}},
	}}
}

type externalSyncTest struct {
	rdm   *common.RouterDataModelSender
	index uint64
}

func (self *externalSyncTest) apply(events ...*edge_ctrl_pb.DataState_Event) uint64 {
	self.index++
	self.rdm.ApplyChangeSet(&edge_ctrl_pb.DataState_ChangeSet{Index: self.index, Changes: events})
	return self.index
}

func (self *externalSyncTest) newRtx(receivesExternalChecks bool, currentIndex uint64) (*RouterSender, *recordingSender) {
	sender := &recordingSender{closeNotify: make(chan struct{})}
	var routerCapabilities *capabilities.RouterCapabilityMask
	if receivesExternalChecks {
		routerCapabilities = capabilities.NewMask(capabilities.RouterExternalPostureChecks)
	}
	return &RouterSender{
		Router: &model.Router{
			BaseEntity:   models.BaseEntity{Id: "r1"},
			Control:      &recordingCtrlChannel{stubCtrlChannel: stubCtrlChannel{id: "r1"}, sender: sender},
			Capabilities: routerCapabilities,
		},
		routerDataModel: self.rdm,
		currentIndex:    currentIndex,
		timelineId:      self.rdm.GetTimelineId(),
		syncRdmUntil:    time.Now().Add(time.Minute),
	}, sender
}

func Test_ExternalCheckTransitionSync(t *testing.T) {
	test := &externalSyncTest{rdm: common.NewRouterDataModelSender(stubTimelineSource("test-timeline"), 100, 1)}
	test.apply(externalCheckModelEvent("ext"))
	beforeTransition := test.apply(&edge_ctrl_pb.DataState_Event{Action: edge_ctrl_pb.DataState_Create,
		Model: &edge_ctrl_pb.DataState_Event_ServicePolicy{ServicePolicy: &edge_ctrl_pb.DataState_ServicePolicy{Id: "gated"}}})
	transition := test.apply(&edge_ctrl_pb.DataState_Event{Model: &edge_ctrl_pb.DataState_Event_ServicePolicyChange{
		ServicePolicyChange: &edge_ctrl_pb.DataState_ServicePolicyChange{PolicyId: "gated", RelatedEntityIds: []string{"ext"},
			RelatedEntityType: edge_ctrl_pb.ServicePolicyRelatedEntityType_RelatedPostureCheck, Add: true}}})
	test.apply(&edge_ctrl_pb.DataState_Event{Action: edge_ctrl_pb.DataState_Update,
		Model: &edge_ctrl_pb.DataState_Event_ServicePolicy{ServicePolicy: &edge_ctrl_pb.DataState_ServicePolicy{Id: "gated"}}})

	dataState := int32(edge_ctrl_pb.ContentType_DataStateType)
	changeSet := int32(edge_ctrl_pb.ContentType_DataStateChangeSetType)

	t.Run("a replay across the transition is a full state for a router without the capability", func(t *testing.T) {
		rtx, sent := test.newRtx(false, beforeTransition)
		rtx.handleModelChange()
		require.Equal(t, []int32{dataState}, sent.contentTypes)
		require.Equal(t, test.index, rtx.currentIndex)
	})

	t.Run("a replay after the transition is change sets", func(t *testing.T) {
		rtx, sent := test.newRtx(false, transition)
		rtx.handleModelChange()
		require.Equal(t, []int32{changeSet}, sent.contentTypes)
	})

	t.Run("a router with the capability always replays", func(t *testing.T) {
		rtx, sent := test.newRtx(true, beforeTransition)
		rtx.handleModelChange()
		require.Equal(t, []int32{changeSet, changeSet}, sent.contentTypes)
	})

	t.Run("a new subscription from a router without the capability is a full state", func(t *testing.T) {
		rtx, sent := test.newRtx(false, 0)
		rtx.handleSyncRequest(&edge_ctrl_pb.SubscribeToDataModelRequest{
			CurrentIndex: test.index - 1, SubscriptionId: "new", SubscriptionDurationSeconds: 60, TimelineId: test.rdm.GetTimelineId(),
		})
		require.Equal(t, []int32{dataState}, sent.contentTypes)

		rtx, sent = test.newRtx(true, 0)
		rtx.handleSyncRequest(&edge_ctrl_pb.SubscribeToDataModelRequest{
			CurrentIndex: test.index - 1, SubscriptionId: "new", SubscriptionDurationSeconds: 60, TimelineId: test.rdm.GetTimelineId(),
		})
		require.Equal(t, []int32{changeSet}, sent.contentTypes, "a router with the capability resumes from its index")
	})
}
