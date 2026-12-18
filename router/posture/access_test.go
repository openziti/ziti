package posture

import (
	"testing"

	"github.com/openziti/ziti/v2/common"
	"github.com/openziti/ziti/v2/common/pb/edge_ctrl_pb"
	"github.com/stretchr/testify/require"
)

func TestHasAccessDeniesThroughAPolicyWhoseCheckIsMissing(t *testing.T) {
	rdm := common.NewBareRouterDataModel("r1")
	rdm.Handle(1, &edge_ctrl_pb.DataState_Event{Action: edge_ctrl_pb.DataState_Create, Model: &edge_ctrl_pb.DataState_Event_Identity{
		Identity: &edge_ctrl_pb.DataState_Identity{Id: "identity1", Name: "identity1"},
	}})
	rdm.Handle(2, &edge_ctrl_pb.DataState_Event{Action: edge_ctrl_pb.DataState_Create, Model: &edge_ctrl_pb.DataState_Event_Service{
		Service: &edge_ctrl_pb.DataState_Service{Id: "service1", Name: "service1"},
	}})
	rdm.Handle(3, &edge_ctrl_pb.DataState_Event{Action: edge_ctrl_pb.DataState_Create, Model: &edge_ctrl_pb.DataState_Event_ServicePolicy{
		ServicePolicy: &edge_ctrl_pb.DataState_ServicePolicy{Id: "policy1", Name: "policy1", PolicyType: edge_ctrl_pb.PolicyType_DialPolicy},
	}})
	for i, link := range []*edge_ctrl_pb.DataState_ServicePolicyChange{
		{PolicyId: "policy1", RelatedEntityType: edge_ctrl_pb.ServicePolicyRelatedEntityType_RelatedIdentity, RelatedEntityIds: []string{"identity1"}, Add: true},
		{PolicyId: "policy1", RelatedEntityType: edge_ctrl_pb.ServicePolicyRelatedEntityType_RelatedService, RelatedEntityIds: []string{"service1"}, Add: true},
		// A link to a check the model was never sent, as when a link arrives ahead of its check.
		{PolicyId: "policy1", RelatedEntityType: edge_ctrl_pb.ServicePolicyRelatedEntityType_RelatedPostureCheck, RelatedEntityIds: []string{"missing-check"}, Add: true},
	} {
		rdm.Handle(uint64(4+i), &edge_ctrl_pb.DataState_Event{Model: &edge_ctrl_pb.DataState_Event_ServicePolicyChange{ServicePolicyChange: link}})
	}

	accessPolicies, err := rdm.GetServiceAccessPolicies("identity1", "service1", edge_ctrl_pb.PolicyType_DialPolicy)
	require.NoError(t, err)
	require.Len(t, accessPolicies.Policies, 1)
	check, found := accessPolicies.PostureChecks["missing-check"]
	require.True(t, found, "a check the policy names is listed even when the model doesn't hold it")
	require.Nil(t, check)

	policy, err := HasAccess(rdm, "identity1", "service1", nil, edge_ctrl_pb.PolicyType_DialPolicy)
	require.Nil(t, policy, "a policy whose check is missing grants nothing")
	require.ErrorContains(t, err, "missing-check")
}
