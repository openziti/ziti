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
	"testing"
	"time"

	"github.com/openziti/ziti/v2/common/pb/edge_ctrl_pb"
	"github.com/stretchr/testify/require"
)

const (
	disabledTestIdentityId = "identity1"
	disabledTestServiceId  = "service1"
	disabledTestPolicyId   = "policy1"
)

type recordedServiceEvent struct {
	state     *IdentityState
	service   *IdentityService
	eventType ServiceEventType
}

// recordingServiceSubscriber records identity and service notifications for assertions.
type recordingServiceSubscriber struct {
	identityEvents chan recordedIdentityEvent
	serviceEvents  chan recordedServiceEvent
}

var _ IdentityEventSubscriber = (*recordingServiceSubscriber)(nil)

func newRecordingServiceSubscriber() *recordingServiceSubscriber {
	return &recordingServiceSubscriber{
		identityEvents: make(chan recordedIdentityEvent, 16),
		serviceEvents:  make(chan recordedServiceEvent, 16),
	}
}

func (self *recordingServiceSubscriber) NotifyIdentityEvent(state *IdentityState, eventType IdentityEventType) {
	self.identityEvents <- recordedIdentityEvent{state: state, eventType: eventType}
}

func (self *recordingServiceSubscriber) NotifyServiceChange(state *IdentityState, _ *IdentityService, service *IdentityService, eventType ServiceEventType) {
	self.serviceEvents <- recordedServiceEvent{state: state, service: service, eventType: eventType}
}

func (self *recordingServiceSubscriber) NotifyBatchComplete(*RouterDataModel, uint64) {
}

func (self *recordingServiceSubscriber) nextServiceEvent(t *testing.T) recordedServiceEvent {
	t.Helper()
	select {
	case evt := <-self.serviceEvents:
		return evt
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for a service event")
		return recordedServiceEvent{}
	}
}

// disabledTestModel holds a data model with one identity granted dial access to one service.
type disabledTestModel struct {
	rdm   *RouterDataModel
	index uint64
}

func newDisabledTestModel(t *testing.T, serviceDisabled bool) *disabledTestModel {
	closeNotify := make(chan struct{})
	t.Cleanup(func() { close(closeNotify) })

	result := &disabledTestModel{rdm: NewReceiverRouterDataModel("r1", closeNotify)}

	policyChange := func(entityType edge_ctrl_pb.ServicePolicyRelatedEntityType, entityId string) *edge_ctrl_pb.DataState_Event {
		return &edge_ctrl_pb.DataState_Event{Model: &edge_ctrl_pb.DataState_Event_ServicePolicyChange{
			ServicePolicyChange: &edge_ctrl_pb.DataState_ServicePolicyChange{
				PolicyId:          disabledTestPolicyId,
				RelatedEntityIds:  []string{entityId},
				RelatedEntityType: entityType,
				Add:               true,
			},
		}}
	}

	events := []*edge_ctrl_pb.DataState_Event{
		{Model: &edge_ctrl_pb.DataState_Event_Identity{Identity: &edge_ctrl_pb.DataState_Identity{
			Id:   disabledTestIdentityId,
			Name: disabledTestIdentityId,
		}}},
		{Model: &edge_ctrl_pb.DataState_Event_Service{Service: &edge_ctrl_pb.DataState_Service{
			Id:       disabledTestServiceId,
			Name:     disabledTestServiceId,
			Disabled: serviceDisabled,
		}}},
		{Model: &edge_ctrl_pb.DataState_Event_ServicePolicy{ServicePolicy: &edge_ctrl_pb.DataState_ServicePolicy{
			Id:         disabledTestPolicyId,
			Name:       disabledTestPolicyId,
			PolicyType: edge_ctrl_pb.PolicyType_DialPolicy,
		}}},
		policyChange(edge_ctrl_pb.ServicePolicyRelatedEntityType_RelatedIdentity, disabledTestIdentityId),
		policyChange(edge_ctrl_pb.ServicePolicyRelatedEntityType_RelatedService, disabledTestServiceId),
	}

	for _, event := range events {
		event.Action = edge_ctrl_pb.DataState_Create
		result.handle(event)
	}
	return result
}

func (self *disabledTestModel) handle(event *edge_ctrl_pb.DataState_Event) {
	self.index++
	self.rdm.Handle(self.index, event)
	self.rdm.SetCurrentIndex(self.index)
}

func (self *disabledTestModel) setServiceDisabled(disabled bool) {
	self.handle(&edge_ctrl_pb.DataState_Event{
		Action: edge_ctrl_pb.DataState_Update,
		Model: &edge_ctrl_pb.DataState_Event_Service{Service: &edge_ctrl_pb.DataState_Service{
			Id:       disabledTestServiceId,
			Name:     disabledTestServiceId,
			Disabled: disabled,
		}},
	})
}

func (self *disabledTestModel) subscribe(t *testing.T) (*recordingServiceSubscriber, *IdentityState) {
	t.Helper()
	sub := newRecordingServiceSubscriber()
	self.rdm.SubscribeToIdentityChanges(disabledTestIdentityId, sub, false)

	select {
	case evt := <-sub.identityEvents:
		require.Equal(t, IdentityFullState, evt.eventType)
		return sub, evt.state
	default:
		t.Fatal("expected a synchronous IdentityFullState for a known identity")
		return nil, nil
	}
}

func Test_ServiceDisabled_FullStateOmitsDisabledService(t *testing.T) {
	model := newDisabledTestModel(t, true)

	_, state := model.subscribe(t)

	require.NotContains(t, state.Services, disabledTestServiceId)
}

func Test_ServiceDisabled_SubscriberLosesAndRegainsAccess(t *testing.T) {
	model := newDisabledTestModel(t, false)
	sub, state := model.subscribe(t)
	require.Contains(t, state.Services, disabledTestServiceId)

	model.setServiceDisabled(true)

	evt := sub.nextServiceEvent(t)
	require.Equal(t, ServiceAccessLostEvent, evt.eventType)
	require.Equal(t, disabledTestServiceId, evt.service.GetId())
	require.NotContains(t, evt.state.Services, disabledTestServiceId)

	model.setServiceDisabled(false)

	evt = sub.nextServiceEvent(t)
	require.Equal(t, ServiceAccessGainedEvent, evt.eventType)
	require.Equal(t, disabledTestServiceId, evt.service.GetId())
	require.Contains(t, evt.state.Services, disabledTestServiceId)
}

func Test_ServiceDisabled_AccessPoliciesCarryFlag(t *testing.T) {
	model := newDisabledTestModel(t, false)
	model.setServiceDisabled(true)

	policies, err := model.rdm.GetServiceAccessPolicies(disabledTestIdentityId, disabledTestServiceId, edge_ctrl_pb.PolicyType_DialPolicy)
	require.NoError(t, err)
	require.Len(t, policies.Policies, 1, "the granting policy is still reported, so the caller can deny by policy first")
	require.True(t, policies.Service.Disabled)
}

func Test_ServiceDisabled_ConfigChangeKeepsDisabled(t *testing.T) {
	model := newDisabledTestModel(t, true)

	model.index++
	model.rdm.NotifyServiceOfConfigChange(disabledTestServiceId, model.index)

	service, found := model.rdm.Services.Get(disabledTestServiceId)
	require.True(t, found)
	require.Equal(t, model.index, service.GetIndex(), "the config change must have replaced the service entry")
	require.True(t, service.Disabled)
}

func Test_ServiceDisabled_SurvivesSnapshot(t *testing.T) {
	model := newDisabledTestModel(t, true)

	service, found := model.rdm.Services.Get(disabledTestServiceId)
	require.True(t, found)
	require.True(t, service.ToProtobuf().Disabled)

	closeNotify := make(chan struct{})
	defer close(closeNotify)
	restored := NewReceiverRouterDataModelFromDataState("r1", model.rdm.GetDataState(), closeNotify)

	restoredService, found := restored.Services.Get(disabledTestServiceId)
	require.True(t, found)
	require.True(t, restoredService.Disabled)
}

func Test_ServiceDisabled_ToMapIncludesDisabled(t *testing.T) {
	model := newDisabledTestModel(t, true)

	services := model.rdm.ToMap()["services"].(map[string]interface{})
	service := services[disabledTestServiceId].(map[string]interface{})
	require.Equal(t, true, service["disabled"])
}
