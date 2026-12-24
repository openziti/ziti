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

package posture

import (
	"testing"

	"github.com/openziti/ziti/v2/common"
	"github.com/openziti/ziti/v2/common/pb/edge_ctrl_pb"
	"github.com/stretchr/testify/require"
)

// newAccessTestRdm returns a data model with an identity, a service, and a dial policy linking
// them. The policy references each of postureCheckIds; none of them are added to the model.
func newAccessTestRdm(postureCheckIds ...string) *common.RouterDataModel {
	policyChange := func(entityType edge_ctrl_pb.ServicePolicyRelatedEntityType, entityIds ...string) *edge_ctrl_pb.DataState_Event {
		return &edge_ctrl_pb.DataState_Event{Model: &edge_ctrl_pb.DataState_Event_ServicePolicyChange{
			ServicePolicyChange: &edge_ctrl_pb.DataState_ServicePolicyChange{
				PolicyId:          "policy1",
				RelatedEntityIds:  entityIds,
				RelatedEntityType: entityType,
				Add:               true,
			},
		}}
	}

	events := []*edge_ctrl_pb.DataState_Event{
		{Model: &edge_ctrl_pb.DataState_Event_Identity{Identity: &edge_ctrl_pb.DataState_Identity{Id: "identity1", Name: "identity1"}}},
		{Model: &edge_ctrl_pb.DataState_Event_Service{Service: &edge_ctrl_pb.DataState_Service{Id: "service1", Name: "service1"}}},
		{Model: &edge_ctrl_pb.DataState_Event_ServicePolicy{ServicePolicy: &edge_ctrl_pb.DataState_ServicePolicy{Id: "policy1", Name: "policy1", PolicyType: edge_ctrl_pb.PolicyType_DialPolicy}}},
		policyChange(edge_ctrl_pb.ServicePolicyRelatedEntityType_RelatedIdentity, "identity1"),
		policyChange(edge_ctrl_pb.ServicePolicyRelatedEntityType_RelatedService, "service1"),
	}

	if len(postureCheckIds) > 0 {
		events = append(events, policyChange(edge_ctrl_pb.ServicePolicyRelatedEntityType_RelatedPostureCheck, postureCheckIds...))
	}

	rdm := common.NewBareRouterDataModel("router1")
	for i, event := range events {
		event.Action = edge_ctrl_pb.DataState_Create
		rdm.Handle(uint64(i+1), event)
	}
	return rdm
}

func TestHasAccessGrantsPolicyWithoutPostureChecks(t *testing.T) {
	policy, err := HasAccess(newAccessTestRdm(), "identity1", "service1", nil, edge_ctrl_pb.PolicyType_DialPolicy)
	require.NoError(t, err)
	require.Equal(t, "policy1", policy.Id)
}

func TestHasAccessDeniesPostureCheckMissingFromModel(t *testing.T) {
	policy, err := HasAccess(newAccessTestRdm("missing-check"), "identity1", "service1", nil, edge_ctrl_pb.PolicyType_DialPolicy)
	require.Nil(t, policy)

	var policyErrs *PolicyAccessErrors
	require.ErrorAs(t, err, &policyErrs, "a policy whose posture check isn't in the model must not grant access")
	require.Len(t, *policyErrs, 1)
	require.Equal(t, []string{"missing-check"}, (*policyErrs)[0].FailingCheckIds)
}

func disableAccessTestService(rdm *common.RouterDataModel) {
	rdm.Handle(100, &edge_ctrl_pb.DataState_Event{
		Action: edge_ctrl_pb.DataState_Update,
		Model: &edge_ctrl_pb.DataState_Event_Service{
			Service: &edge_ctrl_pb.DataState_Service{Id: "service1", Name: "service1", Disabled: true},
		},
	})
}

func TestHasAccessDeniesDisabledService(t *testing.T) {
	rdm := newAccessTestRdm()
	disableAccessTestService(rdm)

	policy, err := HasAccess(rdm, "identity1", "service1", nil, edge_ctrl_pb.PolicyType_DialPolicy)
	require.Nil(t, policy)
	require.ErrorIs(t, err, ErrServiceDisabled)
}

// TestHasAccessReportsNoPoliciesForDisabledService checks that an identity with no granting policy
// is denied for that reason, so it can't tell a disabled service from one it has no access to.
func TestHasAccessReportsNoPoliciesForDisabledService(t *testing.T) {
	rdm := newAccessTestRdm()
	disableAccessTestService(rdm)

	policy, err := HasAccess(rdm, "identity1", "service1", nil, edge_ctrl_pb.PolicyType_BindPolicy)
	require.Nil(t, policy)

	var noPolicies *NoPoliciesError
	require.ErrorAs(t, err, &noPolicies)
	require.NotErrorIs(t, err, ErrServiceDisabled)
}

// TestHasAccessReportsDisabledBeforePostureChecks checks that a disabled service is refused before
// posture is evaluated, so the client isn't asked to satisfy checks for a service it can't use.
func TestHasAccessReportsDisabledBeforePostureChecks(t *testing.T) {
	rdm := newAccessTestRdm("missing-check")
	disableAccessTestService(rdm)

	policy, err := HasAccess(rdm, "identity1", "service1", nil, edge_ctrl_pb.PolicyType_DialPolicy)
	require.Nil(t, policy)
	require.ErrorIs(t, err, ErrServiceDisabled)
}
