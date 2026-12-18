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

	"github.com/openziti/ziti/v2/common/pb/edge_ctrl_pb"
	"github.com/stretchr/testify/require"
)

type externalFilterTest struct {
	t     *testing.T
	rdm   *RouterDataModelSender
	index uint64
}

func newExternalFilterTest(t *testing.T) *externalFilterTest {
	return &externalFilterTest{t: t, rdm: NewRouterDataModelSender(fixedTimelineSource{}, 100, 0)}
}

// apply applies events as one change set and returns its index.
func (self *externalFilterTest) apply(events ...*edge_ctrl_pb.DataState_Event) uint64 {
	self.index++
	self.rdm.ApplyChangeSet(&edge_ctrl_pb.DataState_ChangeSet{Index: self.index, Changes: events})
	require.Equal(self.t, self.index, self.rdm.CurrentIndex())
	return self.index
}

func externalCheckEvent(id string, action edge_ctrl_pb.DataState_Action) *edge_ctrl_pb.DataState_Event {
	return &edge_ctrl_pb.DataState_Event{Action: action, Model: &edge_ctrl_pb.DataState_Event_PostureCheck{
		PostureCheck: &edge_ctrl_pb.DataState_PostureCheck{Id: id, TypeId: "EXTERNAL",
			Subtype: &edge_ctrl_pb.DataState_PostureCheck_External_{External: &edge_ctrl_pb.DataState_PostureCheck_External{
				ProviderId: "provider1", Rule: `{"path":"/a","op":"exists"}`, MaxAgeSeconds: 60}}},
	}}
}

func macCheckEvent(id string) *edge_ctrl_pb.DataState_Event {
	return &edge_ctrl_pb.DataState_Event{Action: edge_ctrl_pb.DataState_Create, Model: &edge_ctrl_pb.DataState_Event_PostureCheck{
		PostureCheck: &edge_ctrl_pb.DataState_PostureCheck{Id: id, TypeId: "MAC",
			Subtype: &edge_ctrl_pb.DataState_PostureCheck_Mac_{Mac: &edge_ctrl_pb.DataState_PostureCheck_Mac{}}},
	}}
}

func policyEvent(id string, action edge_ctrl_pb.DataState_Action) *edge_ctrl_pb.DataState_Event {
	return &edge_ctrl_pb.DataState_Event{Action: action, Model: &edge_ctrl_pb.DataState_Event_ServicePolicy{
		ServicePolicy: &edge_ctrl_pb.DataState_ServicePolicy{Id: id, PolicyType: edge_ctrl_pb.PolicyType_DialPolicy},
	}}
}

func policyChange(policyId string, relatedType edge_ctrl_pb.ServicePolicyRelatedEntityType, add bool, ids ...string) *edge_ctrl_pb.DataState_Event {
	return &edge_ctrl_pb.DataState_Event{Model: &edge_ctrl_pb.DataState_Event_ServicePolicyChange{
		ServicePolicyChange: &edge_ctrl_pb.DataState_ServicePolicyChange{
			PolicyId: policyId, RelatedEntityIds: ids, RelatedEntityType: relatedType, Add: add},
	}}
}

func eventIds(events []*edge_ctrl_pb.DataState_Event) []string {
	var result []string
	for _, event := range events {
		switch m := event.Model.(type) {
		case *edge_ctrl_pb.DataState_Event_PostureCheck:
			result = append(result, "check:"+m.PostureCheck.Id)
		case *edge_ctrl_pb.DataState_Event_ServicePolicy:
			result = append(result, "policy:"+m.ServicePolicy.Id)
		case *edge_ctrl_pb.DataState_Event_ServicePolicyChange:
			result = append(result, "change:"+m.ServicePolicyChange.PolicyId)
		}
	}
	return result
}

func Test_ExternalCheckFilter(t *testing.T) {
	test := newExternalFilterTest(t)
	rdm := test.rdm
	req := require.New(t)

	test.apply(macCheckEvent("mac"), externalCheckEvent("ext", edge_ctrl_pb.DataState_Create),
		&edge_ctrl_pb.DataState_Event{Action: edge_ctrl_pb.DataState_Create, Model: &edge_ctrl_pb.DataState_Event_Identity{
			Identity: &edge_ctrl_pb.DataState_Identity{Id: "identity1", Name: "identity1"},
		}})
	req.False(rdm.HasExternalCheckPolicies(), "a check no policy references withholds no policy")

	plain := test.apply(policyEvent("plain", edge_ctrl_pb.DataState_Create),
		policyChange("plain", edge_ctrl_pb.ServicePolicyRelatedEntityType_RelatedPostureCheck, true, "mac"))
	req.Zero(rdm.currentExternalCheckFilter().transitionIndex, "a policy without an EXTERNAL check is no transition")

	attached := test.apply(policyEvent("gated", edge_ctrl_pb.DataState_Create),
		policyChange("gated", edge_ctrl_pb.ServicePolicyRelatedEntityType_RelatedIdentity, true, "identity1"),
		policyChange("gated", edge_ctrl_pb.ServicePolicyRelatedEntityType_RelatedPostureCheck, true, "mac", "ext"))
	req.True(rdm.HasExternalCheckPolicies())
	req.Equal(attached, rdm.currentExternalCheckFilter().transitionIndex)

	t.Run("a router without the capability isn't sent the check or the policy", func(t *testing.T) {
		events := []*edge_ctrl_pb.DataState_Event{
			externalCheckEvent("ext", edge_ctrl_pb.DataState_Update), macCheckEvent("mac"),
			policyEvent("gated", edge_ctrl_pb.DataState_Update), policyEvent("plain", edge_ctrl_pb.DataState_Update),
			policyChange("gated", edge_ctrl_pb.ServicePolicyRelatedEntityType_RelatedService, true, "service1"),
			policyChange("plain", edge_ctrl_pb.ServicePolicyRelatedEntityType_RelatedService, true, "service1"),
		}
		without, changed := rdm.FilterEventsForRouter(rdm.FilterForRouter("r1", false), events, false)
		require.True(t, changed)
		require.Equal(t, []string{"check:mac", "policy:plain", "change:plain"}, eventIds(without))

		with, changed := rdm.FilterEventsForRouter(rdm.FilterForRouter("r1", true), events, false)
		require.False(t, changed, "a router with the capability is sent everything")
		require.Len(t, with, len(events))
	})

	t.Run("a full state for a router without the capability leaves them out", func(t *testing.T) {
		without := eventIds(rdm.GetDataStateForRouter("r1", false).Events)
		require.Contains(t, without, "check:mac")
		require.Contains(t, without, "policy:plain")
		require.NotContains(t, without, "check:ext")
		require.NotContains(t, without, "policy:gated")
		require.NotContains(t, without, "change:gated")

		with := eventIds(rdm.GetDataStateForRouter("r1", true).Events)
		require.Contains(t, with, "check:ext")
		require.Contains(t, with, "policy:gated")
		require.Contains(t, with, "change:gated")
	})

	t.Run("a replay across a transition needs a full sync", func(t *testing.T) {
		filter := rdm.FilterForRouter("r1", false)
		require.True(t, filter.RequiresFullSync(plain), "the range after plain includes the transition")
		require.False(t, filter.RequiresFullSync(attached), "the range after the transition doesn't")
		require.False(t, rdm.FilterForRouter("r1", true).RequiresFullSync(plain), "a router with the capability never does")

		test.apply(policyChange("plain", edge_ctrl_pb.ServicePolicyRelatedEntityType_RelatedService, true, "service2"))
		require.False(t, filter.RequiresFullSync(attached), "a change set that leaves the set alone is no transition")

		test.apply(policyChange("plain", edge_ctrl_pb.ServicePolicyRelatedEntityType_RelatedPostureCheck, true, "ext"))
		require.True(t, filter.RequiresFullSync(attached), "a filter taken before a transition is stale")
	})

	t.Run("each way a policy leaves the set is a transition", func(t *testing.T) {
		removed := test.apply(policyChange("plain", edge_ctrl_pb.ServicePolicyRelatedEntityType_RelatedPostureCheck, false, "ext"))
		require.False(t, rdm.currentExternalCheckFilter().withholds("plain"))
		require.Equal(t, removed, rdm.currentExternalCheckFilter().transitionIndex, "the check detached")

		deleted := test.apply(externalCheckEvent("ext", edge_ctrl_pb.DataState_Delete))
		require.False(t, rdm.HasExternalCheckPolicies())
		require.Equal(t, deleted, rdm.currentExternalCheckFilter().transitionIndex, "the check deleted")

		test.apply(externalCheckEvent("ext", edge_ctrl_pb.DataState_Create))
		require.True(t, rdm.currentExternalCheckFilter().withholds("gated"), "recreating the check puts the policy back")

		policyDeleted := test.apply(policyEvent("gated", edge_ctrl_pb.DataState_Delete))
		require.False(t, rdm.HasExternalCheckPolicies())
		require.Equal(t, policyDeleted, rdm.currentExternalCheckFilter().transitionIndex, "the policy deleted")
	})
}

func Test_RebuildExternalCheckFilter(t *testing.T) {
	req := require.New(t)
	rdm := NewRouterDataModelSender(fixedTimelineSource{}, 100, 0)
	for _, event := range []*edge_ctrl_pb.DataState_Event{
		externalCheckEvent("ext", edge_ctrl_pb.DataState_Create),
		policyEvent("gated", edge_ctrl_pb.DataState_Create),
		policyChange("gated", edge_ctrl_pb.ServicePolicyRelatedEntityType_RelatedPostureCheck, true, "ext"),
		policyEvent("plain", edge_ctrl_pb.DataState_Create),
	} {
		rdm.Handle(event)
	}

	rdm.RebuildExternalCheckFilter(42)
	req.True(rdm.currentExternalCheckFilter().withholds("gated"))
	req.False(rdm.currentExternalCheckFilter().withholds("plain"))
	req.Equal(uint64(42), rdm.currentExternalCheckFilter().transitionIndex, "a model of unknown history counts as a transition")

	empty := NewRouterDataModelSender(fixedTimelineSource{}, 100, 0)
	empty.RebuildExternalCheckFilter(42)
	req.Zero(empty.currentExternalCheckFilter().transitionIndex, "with nothing withheld there is nothing to resync")
}
