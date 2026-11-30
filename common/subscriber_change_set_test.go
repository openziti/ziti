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
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/openziti/ziti/v2/common/pb/edge_ctrl_pb"
	"github.com/stretchr/testify/require"
)

type changeSetRecord struct {
	service   *IdentityService
	eventType ServiceEventType
}

type changeSetSubscriber struct {
	records chan changeSetRecord
}

var _ IdentityEventSubscriber = (*changeSetSubscriber)(nil)

func (self *changeSetSubscriber) NotifyIdentityEvent(*IdentityState, IdentityEventType) {
}

func (self *changeSetSubscriber) NotifyServiceChange(_ *IdentityState, _, service *IdentityService, eventType ServiceEventType) {
	self.records <- changeSetRecord{service: service, eventType: eventType}
}

type recordedIdentityEvent struct {
	state     *IdentityState
	eventType IdentityEventType
}

type recordingIdentitySubscriber struct {
	events chan recordedIdentityEvent
}

var _ IdentityEventSubscriber = (*recordingIdentitySubscriber)(nil)

func (self *recordingIdentitySubscriber) NotifyIdentityEvent(state *IdentityState, eventType IdentityEventType) {
	self.events <- recordedIdentityEvent{state: state, eventType: eventType}
}

func (self *recordingIdentitySubscriber) NotifyServiceChange(*IdentityState, *IdentityService, *IdentityService, ServiceEventType) {
}

type changeSetObservation struct {
	partialServices []string
	updatedServices []string
}

func servicePolicyCreateEvent(policyId string, policyType edge_ctrl_pb.PolicyType) *edge_ctrl_pb.DataState_Event {
	return &edge_ctrl_pb.DataState_Event{
		Action: edge_ctrl_pb.DataState_Create,
		Model: &edge_ctrl_pb.DataState_Event_ServicePolicy{
			ServicePolicy: &edge_ctrl_pb.DataState_ServicePolicy{
				Id:         policyId,
				Name:       policyId,
				PolicyType: policyType,
			},
		},
	}
}

func servicePolicyAddEvent(policyId string, relatedEntityType edge_ctrl_pb.ServicePolicyRelatedEntityType, relatedEntityId string) *edge_ctrl_pb.DataState_Event {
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

func serviceCreateEvent(serviceId string) *edge_ctrl_pb.DataState_Event {
	return &edge_ctrl_pb.DataState_Event{
		Action: edge_ctrl_pb.DataState_Create,
		Model: &edge_ctrl_pb.DataState_Event_Service{
			Service: &edge_ctrl_pb.DataState_Service{
				Id:   serviceId,
				Name: serviceId,
			},
		},
	}
}

func dialAndBindServiceEvents(serviceId, dialPolicyId, bindPolicyId string) []*edge_ctrl_pb.DataState_Event {
	return []*edge_ctrl_pb.DataState_Event{
		serviceCreateEvent(serviceId),
		servicePolicyAddEvent(dialPolicyId, edge_ctrl_pb.ServicePolicyRelatedEntityType_RelatedService, serviceId),
		servicePolicyAddEvent(bindPolicyId, edge_ctrl_pb.ServicePolicyRelatedEntityType_RelatedService, serviceId),
	}
}

func newDialAndBindIdentityModel(closeNotify <-chan struct{}, identityId, dialPolicyId, bindPolicyId string) *RouterDataModel {
	rdm := NewReceiverRouterDataModel(closeNotify)

	createIdentity(rdm, 1, identityId)
	rdm.Handle(1, servicePolicyCreateEvent(dialPolicyId, edge_ctrl_pb.PolicyType_DialPolicy))
	rdm.Handle(1, servicePolicyCreateEvent(bindPolicyId, edge_ctrl_pb.PolicyType_BindPolicy))
	rdm.Handle(1, servicePolicyAddEvent(dialPolicyId, edge_ctrl_pb.ServicePolicyRelatedEntityType_RelatedIdentity, identityId))
	rdm.Handle(1, servicePolicyAddEvent(bindPolicyId, edge_ctrl_pb.ServicePolicyRelatedEntityType_RelatedIdentity, identityId))

	return rdm
}

func observeChangeSets(records <-chan changeSetRecord, serviceCount int, timeout time.Duration) (*changeSetObservation, error) {
	result := &changeSetObservation{}
	wholeServices := map[string]struct{}{}
	deadline := time.After(timeout)

	for len(wholeServices) < serviceCount {
		select {
		case record := <-records:
			serviceId := record.service.Service.Id
			if record.eventType == ServiceUpdatedEvent {
				result.updatedServices = append(result.updatedServices, serviceId)
			}
			if record.service.DialAllowed && record.service.BindAllowed {
				wholeServices[serviceId] = struct{}{}
			} else {
				result.partialServices = append(result.partialServices, serviceId)
			}
		case <-deadline:
			return nil, fmt.Errorf("timed out with %d of %d services reported with dial and bind access", len(wholeServices), serviceCount)
		}
	}

	return result, nil
}

type midChangeSetSubscribe struct {
	rdm          *RouterDataModel
	identityId   string
	eventsBefore int
	wait         time.Duration
	subscriber   *recordingIdentitySubscriber
	errs         chan error
	early        *recordedIdentityEvent
}

func (self *midChangeSetSubscribe) subscribe() {
	if err := self.rdm.SubscribeToIdentityChanges(self.identityId, self.subscriber, false); err != nil {
		self.errs <- err
	}
}

func (self *midChangeSetSubscribe) apply(index uint64, changeSet *edge_ctrl_pb.DataState_ChangeSet) {
	for _, event := range changeSet.Changes[:self.eventsBefore] {
		self.rdm.Handle(index, event)
	}

	go self.subscribe()
	select {
	case evt := <-self.subscriber.events:
		self.early = &evt
	case <-time.After(self.wait):
	}

	for _, event := range changeSet.Changes[self.eventsBefore:] {
		self.rdm.Handle(index, event)
	}
}

func (self *midChangeSetSubscribe) firstEvent(timeout time.Duration) (*recordedIdentityEvent, error) {
	if self.early != nil {
		return self.early, nil
	}
	select {
	case evt := <-self.subscriber.events:
		return &evt, nil
	case err := <-self.errs:
		return nil, err
	case <-time.After(timeout):
		return nil, errors.New("timed out waiting for the subscriber's first identity event")
	}
}

func Test_SubscribeToIdentityChanges_DuringChangeSetSeesWholeChangeSet(t *testing.T) {
	req := require.New(t)
	closeNotify := make(chan struct{})
	defer close(closeNotify)

	rdm := newDialAndBindIdentityModel(closeNotify, "identity1", "dial1", "bind1")
	rdm.SetCurrentIndex(6)
	changeSet := &edge_ctrl_pb.DataState_ChangeSet{
		Index:   7,
		Changes: dialAndBindServiceEvents("service1", "dial1", "bind1"),
	}
	subscribe := &midChangeSetSubscribe{
		rdm:          rdm,
		identityId:   "identity1",
		eventsBefore: 2,
		wait:         250 * time.Millisecond,
		subscriber:   &recordingIdentitySubscriber{events: make(chan recordedIdentityEvent, 16)},
		errs:         make(chan error, 1),
	}

	req.NoError(rdm.Store(changeSet, subscribe.apply))
	evt, err := subscribe.firstEvent(5 * time.Second)

	req.NoError(err)
	req.Equal(IdentityFullState, evt.eventType)
	req.Contains(evt.state.Services, "service1")
	req.True(evt.state.Services["service1"].DialAllowed, "the first state must carry the dial access the change set granted")
	req.True(evt.state.Services["service1"].BindAllowed, "the first state must carry the bind access the change set granted")
}

func Test_ApplyChangeSet_NotifiesSubscriberOncePerChangeSet(t *testing.T) {
	req := require.New(t)
	closeNotify := make(chan struct{})
	defer close(closeNotify)

	const serviceCount = 500
	rdm := newDialAndBindIdentityModel(closeNotify, "identity1", "dial1", "bind1")
	sub := &changeSetSubscriber{records: make(chan changeSetRecord, serviceCount*8)}
	req.NoError(rdm.SubscribeToIdentityChanges("identity1", sub, false))
	changeSet := &edge_ctrl_pb.DataState_ChangeSet{Index: 2}
	for i := range serviceCount {
		changeSet.Changes = append(changeSet.Changes, dialAndBindServiceEvents(fmt.Sprintf("service%d", i), "dial1", "bind1")...)
	}

	req.NoError(rdm.ApplyChangeSet(changeSet))
	observed, err := observeChangeSets(sub.records, serviceCount, 10*time.Second)

	req.NoError(err)
	req.Empty(observed.partialServices, "services reported before the change set granted both dial and bind access")
	req.Empty(observed.updatedServices, "services reported as updated after an earlier partial report")
}

func Test_ApplyChangeSet_SubscriberNeverSeesPartOfNextChangeSet(t *testing.T) {
	req := require.New(t)
	closeNotify := make(chan struct{})
	defer close(closeNotify)

	const serviceCount = 2000
	rdm := newDialAndBindIdentityModel(closeNotify, "identity1", "dial1", "bind1")
	sub := &changeSetSubscriber{records: make(chan changeSetRecord, serviceCount*8)}
	req.NoError(rdm.SubscribeToIdentityChanges("identity1", sub, false))
	changeSets := make([]*edge_ctrl_pb.DataState_ChangeSet, 0, serviceCount)
	for i := range serviceCount {
		changeSets = append(changeSets, &edge_ctrl_pb.DataState_ChangeSet{
			Index:   uint64(i + 2),
			Changes: dialAndBindServiceEvents(fmt.Sprintf("service%d", i), "dial1", "bind1"),
		})
	}

	for _, changeSet := range changeSets {
		req.NoError(rdm.ApplyChangeSet(changeSet))
	}
	observed, err := observeChangeSets(sub.records, serviceCount, 10*time.Second)

	req.NoError(err)
	req.Empty(observed.partialServices, "services reported before their change set granted both dial and bind access")
	req.Empty(observed.updatedServices, "services reported as updated after an earlier partial report")
}
