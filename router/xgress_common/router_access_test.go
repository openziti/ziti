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

package xgress_common

import (
	"testing"

	"github.com/openziti/ziti/v2/common"
	"github.com/openziti/ziti/v2/common/pb/edge_ctrl_pb"
	"github.com/openziti/ziti/v2/router/posture"
	"github.com/stretchr/testify/require"
)

const (
	accessTestRouterId  = "router1"
	accessTestServiceId = "service1"
	accessTestPolicyId  = "policy1"
	accessTestCheckId   = "check1"
)

type routerAccessTestModel struct {
	policyType          edge_ctrl_pb.PolicyType
	requirePostureCheck bool
	routerDisabled      bool
	serviceDisabled     bool
}

// build returns a data model holding the router's identity, a service, a MAC posture check, and one
// policy linking the identity to the service.
func (self routerAccessTestModel) build() *common.RouterDataModel {
	policyChange := func(entityType edge_ctrl_pb.ServicePolicyRelatedEntityType, entityId string) *edge_ctrl_pb.DataState_Event {
		return &edge_ctrl_pb.DataState_Event{Model: &edge_ctrl_pb.DataState_Event_ServicePolicyChange{
			ServicePolicyChange: &edge_ctrl_pb.DataState_ServicePolicyChange{
				PolicyId:          accessTestPolicyId,
				RelatedEntityIds:  []string{entityId},
				RelatedEntityType: entityType,
				Add:               true,
			},
		}}
	}

	events := []*edge_ctrl_pb.DataState_Event{
		{Model: &edge_ctrl_pb.DataState_Event_Identity{Identity: &edge_ctrl_pb.DataState_Identity{
			Id:       accessTestRouterId,
			Name:     accessTestRouterId,
			Disabled: self.routerDisabled,
		}}},
		{Model: &edge_ctrl_pb.DataState_Event_Service{Service: &edge_ctrl_pb.DataState_Service{
			Id:       accessTestServiceId,
			Name:     accessTestServiceId,
			Disabled: self.serviceDisabled,
		}}},
		{Model: &edge_ctrl_pb.DataState_Event_PostureCheck{PostureCheck: &edge_ctrl_pb.DataState_PostureCheck{
			Id:      accessTestCheckId,
			Name:    accessTestCheckId,
			TypeId:  "MAC",
			Subtype: &edge_ctrl_pb.DataState_PostureCheck_Mac_{Mac: &edge_ctrl_pb.DataState_PostureCheck_Mac{MacAddresses: []string{"00:11:22:33:44:55"}}},
		}}},
		{Model: &edge_ctrl_pb.DataState_Event_ServicePolicy{ServicePolicy: &edge_ctrl_pb.DataState_ServicePolicy{
			Id:         accessTestPolicyId,
			Name:       accessTestPolicyId,
			PolicyType: self.policyType,
		}}},
		policyChange(edge_ctrl_pb.ServicePolicyRelatedEntityType_RelatedIdentity, accessTestRouterId),
		policyChange(edge_ctrl_pb.ServicePolicyRelatedEntityType_RelatedService, accessTestServiceId),
	}

	if self.requirePostureCheck {
		events = append(events, policyChange(edge_ctrl_pb.ServicePolicyRelatedEntityType_RelatedPostureCheck, accessTestCheckId))
	}

	rdm := common.NewBareRouterDataModel(accessTestRouterId)
	for i, event := range events {
		event.Action = edge_ctrl_pb.DataState_Create
		rdm.Handle(uint64(i+1), event)
	}
	return rdm
}

func TestCheckRouterDialAccessGrantsDialPolicy(t *testing.T) {
	rdm := routerAccessTestModel{policyType: edge_ctrl_pb.PolicyType_DialPolicy}.build()

	require.NoError(t, CheckRouterDialAccess(rdm, accessTestRouterId, accessTestServiceId))
}

func TestCheckRouterDialAccessDeniesBindOnlyAccess(t *testing.T) {
	rdm := routerAccessTestModel{policyType: edge_ctrl_pb.PolicyType_BindPolicy}.build()

	err := CheckRouterDialAccess(rdm, accessTestRouterId, accessTestServiceId)

	var noPolicies *posture.NoPoliciesError
	require.ErrorAs(t, err, &noPolicies, "a router with only bind access must not dial")
}

func TestCheckRouterDialAccessDeniesFailedPostureCheck(t *testing.T) {
	rdm := routerAccessTestModel{policyType: edge_ctrl_pb.PolicyType_DialPolicy, requirePostureCheck: true}.build()

	err := CheckRouterDialAccess(rdm, accessTestRouterId, accessTestServiceId)

	var policyErrs *posture.PolicyAccessErrors
	require.ErrorAs(t, err, &policyErrs, "a router failing the dial policy's posture check must not dial")
	require.Len(t, *policyErrs, 1)
	require.Equal(t, []string{accessTestCheckId}, (*policyErrs)[0].FailingCheckIds)
}

func TestCheckRouterDialAccessDeniesDisabledRouter(t *testing.T) {
	rdm := routerAccessTestModel{policyType: edge_ctrl_pb.PolicyType_DialPolicy, routerDisabled: true}.build()

	err := CheckRouterDialAccess(rdm, accessTestRouterId, accessTestServiceId)
	require.ErrorContains(t, err, "is disabled", "a disabled router must not dial, even with a granting policy")
}

func TestCheckRouterDialAccessDeniesDisabledService(t *testing.T) {
	rdm := routerAccessTestModel{policyType: edge_ctrl_pb.PolicyType_DialPolicy, serviceDisabled: true}.build()

	err := CheckRouterDialAccess(rdm, accessTestRouterId, accessTestServiceId)
	require.ErrorIs(t, err, posture.ErrServiceDisabled, "a disabled service must not be dialed, even with a granting policy")
}

func TestCheckRouterDialAccessDeniesRouterMissingFromModel(t *testing.T) {
	rdm := routerAccessTestModel{policyType: edge_ctrl_pb.PolicyType_DialPolicy}.build()

	err := CheckRouterDialAccess(rdm, "router2", accessTestServiceId)
	require.ErrorContains(t, err, "not present in data model")
}
