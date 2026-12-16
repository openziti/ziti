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
	"github.com/openziti/ziti/v2/common/pb/edge_ctrl_pb"
)

// externalCheckFilter is what a router without RouterExternalPostureChecks isn't sent: EXTERNAL posture
// checks, and the service policies that reference one, with their relationship changes. policyIds
// holds those policies. transitionIndex is the index of the latest change set that changed policyIds.
// A filter is replaced, never changed, so a reader holding one sees a consistent set.
type externalCheckFilter struct {
	policyIds       map[string]struct{}
	transitionIndex uint64
}

var emptyExternalCheckFilter = &externalCheckFilter{policyIds: map[string]struct{}{}}

func (f *externalCheckFilter) withholds(policyId string) bool {
	_, found := f.policyIds[policyId]
	return found
}

// RouterFilter selects the events a router is sent. Get one with FilterForRouter; it holds the
// external check filter as it was then, so every change set filtered with it is filtered alike.
type RouterFilter struct {
	sender                 *RouterDataModelSender
	routerId               string
	receivesExternalChecks bool
	external               *externalCheckFilter
}

// FilterForRouter returns the filter for a router. receivesExternalChecks reports whether the router
// advertises RouterExternalPostureChecks.
func (rdm *RouterDataModelSender) FilterForRouter(routerId string, receivesExternalChecks bool) *RouterFilter {
	return &RouterFilter{
		sender:                 rdm,
		routerId:               routerId,
		receivesExternalChecks: receivesExternalChecks,
		external:               rdm.currentExternalCheckFilter(),
	}
}

// RequiresFullSync reports whether a replay of change sets after fromIndex, filtered with f, could
// differ from the router's correct state, so the router must be sent a full state instead. That is the
// case for a router without RouterExternalPostureChecks when a change set after fromIndex changed the
// policies it isn't sent, or one has since f was taken: a replay filters every change set against one
// set. Call it after reading the replay, so a change applied during the read is seen.
func (f *RouterFilter) RequiresFullSync(fromIndex uint64) bool {
	if f.receivesExternalChecks {
		return false
	}
	return f.external.transitionIndex > fromIndex || f.sender.currentExternalCheckFilter() != f.external
}

func (f *RouterFilter) withholds(event *edge_ctrl_pb.DataState_Event) bool {
	if f.receivesExternalChecks {
		return false
	}
	switch m := event.Model.(type) {
	case *edge_ctrl_pb.DataState_Event_PostureCheck:
		return isExternalPostureCheck(m.PostureCheck)
	case *edge_ctrl_pb.DataState_Event_ServicePolicy:
		return f.external.withholds(m.ServicePolicy.Id)
	case *edge_ctrl_pb.DataState_Event_ServicePolicyChange:
		return f.external.withholds(m.ServicePolicyChange.PolicyId)
	}
	return false
}

// HasExternalCheckPolicies reports whether any service policy references an EXTERNAL posture check.
func (rdm *RouterDataModelSender) HasExternalCheckPolicies() bool {
	return len(rdm.currentExternalCheckFilter().policyIds) > 0
}

func (rdm *RouterDataModelSender) currentExternalCheckFilter() *externalCheckFilter {
	if f := rdm.externalFilter.Load(); f != nil {
		return f
	}
	return emptyExternalCheckFilter
}

// RebuildExternalCheckFilter computes the set of policies that reference an EXTERNAL posture check
// from the whole model. Call it once the model is built, before routers are synced from it. When the
// set isn't empty its transition is the current index, since the model's history isn't known.
func (rdm *RouterDataModelSender) RebuildExternalCheckFilter(currentIndex uint64) {
	policyIds := map[string]struct{}{}
	rdm.ServicePolicies.IterCb(func(policyId string, _ *SenderServicePolicy) {
		if rdm.referencesExternalCheck(policyId) {
			policyIds[policyId] = struct{}{}
		}
	})

	filter := &externalCheckFilter{policyIds: policyIds}
	if len(policyIds) > 0 {
		filter.transitionIndex = currentIndex
	}
	rdm.externalFilter.Store(filter)
}

// updateExternalCheckFilter brings the filter up to date after change has been applied, recording a
// transition at the change set's index when the set of policies changed. It runs under the event
// cache's lock. Synthetic change sets carry no policy or posture check changes.
func (rdm *RouterDataModelSender) updateExternalCheckFilter(change *edge_ctrl_pb.DataState_ChangeSet) {
	touched := map[string]struct{}{}
	for _, event := range change.Changes {
		switch m := event.Model.(type) {
		case *edge_ctrl_pb.DataState_Event_ServicePolicy:
			touched[m.ServicePolicy.Id] = struct{}{}
		case *edge_ctrl_pb.DataState_Event_ServicePolicyChange:
			if m.ServicePolicyChange.RelatedEntityType == edge_ctrl_pb.ServicePolicyRelatedEntityType_RelatedPostureCheck {
				touched[m.ServicePolicyChange.PolicyId] = struct{}{}
			}
		case *edge_ctrl_pb.DataState_Event_PostureCheck:
			if isExternalPostureCheck(m.PostureCheck) {
				checkId := m.PostureCheck.Id
				rdm.ServicePolicies.IterCb(func(policyId string, policy *SenderServicePolicy) {
					if policy.PostureChecks.Has(checkId) {
						touched[policyId] = struct{}{}
					}
				})
			}
		}
	}

	if len(touched) == 0 {
		return
	}

	current := rdm.currentExternalCheckFilter()
	var next map[string]struct{}
	for policyId := range touched {
		if rdm.referencesExternalCheck(policyId) == current.withholds(policyId) {
			continue
		}
		if next == nil {
			next = make(map[string]struct{}, len(current.policyIds)+1)
			for id := range current.policyIds {
				next[id] = struct{}{}
			}
		}
		if current.withholds(policyId) {
			delete(next, policyId)
		} else {
			next[policyId] = struct{}{}
		}
	}

	if next != nil {
		rdm.externalFilter.Store(&externalCheckFilter{policyIds: next, transitionIndex: change.Index})
	}
}

// referencesExternalCheck reports whether the policy exists and one of its posture checks is EXTERNAL.
func (rdm *RouterDataModelSender) referencesExternalCheck(policyId string) bool {
	policy, found := rdm.ServicePolicies.Get(policyId)
	if !found || policy == nil {
		return false
	}
	result := false
	policy.PostureChecks.IterCb(func(checkId string, _ struct{}) {
		if !result {
			check, _ := rdm.PostureChecks.Get(checkId)
			result = isExternalPostureCheck(check)
		}
	})
	return result
}

func isExternalPostureCheck(check *edge_ctrl_pb.DataState_PostureCheck) bool {
	if check == nil {
		return false
	}
	_, isExternal := check.Subtype.(*edge_ctrl_pb.DataState_PostureCheck_External_)
	return isExternal
}
