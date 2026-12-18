package xgress_edge

import (
	"testing"

	"github.com/openziti/sdk-golang/v2/pb/edge_client_pb"
	"github.com/openziti/ziti/v2/common"
	"github.com/openziti/ziti/v2/common/pb/edge_ctrl_pb"
	"github.com/stretchr/testify/require"
)

const (
	pushTestIdentityId      = "identity1"
	pushTestEnabledService  = "service-enabled"
	pushTestDisabledService = "service-disabled"
	pushTestServicePolicyId = "policy1"
	pushTestDataModelIndex  = uint64(6)
)

// newServicePushTestModel returns a data model where one dial policy grants pushTestIdentityId
// access to an enabled and a disabled service.
func newServicePushTestModel() *common.RouterDataModel {
	service := func(id string, disabled bool) *edge_ctrl_pb.DataState_Event {
		return &edge_ctrl_pb.DataState_Event{Model: &edge_ctrl_pb.DataState_Event_Service{
			Service: &edge_ctrl_pb.DataState_Service{Id: id, Name: id, Disabled: disabled},
		}}
	}

	policyChange := func(entityType edge_ctrl_pb.ServicePolicyRelatedEntityType, entityIds ...string) *edge_ctrl_pb.DataState_Event {
		return &edge_ctrl_pb.DataState_Event{Model: &edge_ctrl_pb.DataState_Event_ServicePolicyChange{
			ServicePolicyChange: &edge_ctrl_pb.DataState_ServicePolicyChange{
				PolicyId:          pushTestServicePolicyId,
				RelatedEntityIds:  entityIds,
				RelatedEntityType: entityType,
				Add:               true,
			},
		}}
	}

	events := []*edge_ctrl_pb.DataState_Event{
		{Model: &edge_ctrl_pb.DataState_Event_Identity{Identity: &edge_ctrl_pb.DataState_Identity{
			Id:   pushTestIdentityId,
			Name: pushTestIdentityId,
		}}},
		service(pushTestEnabledService, false),
		service(pushTestDisabledService, true),
		{Model: &edge_ctrl_pb.DataState_Event_ServicePolicy{ServicePolicy: &edge_ctrl_pb.DataState_ServicePolicy{
			Id:         pushTestServicePolicyId,
			Name:       pushTestServicePolicyId,
			PolicyType: edge_ctrl_pb.PolicyType_DialPolicy,
		}}},
		policyChange(edge_ctrl_pb.ServicePolicyRelatedEntityType_RelatedIdentity, pushTestIdentityId),
		policyChange(edge_ctrl_pb.ServicePolicyRelatedEntityType_RelatedService, pushTestEnabledService, pushTestDisabledService),
	}

	rdm := common.NewBareRouterDataModel("r1")
	for i, event := range events {
		event.Action = edge_ctrl_pb.DataState_Create
		rdm.Handle(uint64(i+1), event)
	}
	rdm.SetCurrentIndex(pushTestDataModelIndex)
	return rdm
}

func serviceDefOps(cs *edge_client_pb.ServiceChangeSet) map[string]edge_client_pb.Op {
	result := map[string]edge_client_pb.Op{}
	for _, def := range cs.Services {
		result[def.Id] = def.Op
	}
	return result
}

func Test_BuildServiceSnapshot_OmitsDisabledService(t *testing.T) {
	rdm := newServicePushTestModel()

	cs := buildServiceSnapshot(rdm, pushTestIdentityId)

	require.Equal(t, map[string]edge_client_pb.Op{pushTestEnabledService: edge_client_pb.Op_Added}, serviceDefOps(cs))
}

func Test_BuildIncrementalServiceChangeSet_OmitsDisabledService(t *testing.T) {
	rdm := newServicePushTestModel()
	pending := map[string]edge_client_pb.Op{
		pushTestEnabledService:  edge_client_pb.Op_Added,
		pushTestDisabledService: edge_client_pb.Op_Updated,
	}

	cs := buildIncrementalServiceChangeSet(rdm, pushTestIdentityId, pending, nil, 1, int64(pushTestDataModelIndex))

	require.Equal(t, map[string]edge_client_pb.Op{pushTestEnabledService: edge_client_pb.Op_Added}, serviceDefOps(cs))
}

func Test_BuildIncrementalServiceChangeSet_SendsRemovalOfDisabledService(t *testing.T) {
	rdm := newServicePushTestModel()
	pending := map[string]edge_client_pb.Op{pushTestDisabledService: edge_client_pb.Op_Removed}

	cs := buildIncrementalServiceChangeSet(rdm, pushTestIdentityId, pending, nil, 1, int64(pushTestDataModelIndex))

	require.Equal(t, map[string]edge_client_pb.Op{pushTestDisabledService: edge_client_pb.Op_Removed}, serviceDefOps(cs))
}
