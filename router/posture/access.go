package posture

import (
	"fmt"

	"github.com/michaelquigley/pfxlog"
	"github.com/openziti/ziti/v2/common"
	"github.com/openziti/ziti/v2/common/eid"
	"github.com/openziti/ziti/v2/common/pb/edge_ctrl_pb"
)

// HasAccess returns the policy granting identityId policyType access to serviceId, evaluating posture
// checks against data. Denials are checked in order: NoPoliciesError when no policy of that type grants
// access, ErrServiceDisabled when one does but the service is disabled, and PolicyAccessErrors when every
// granting policy fails its posture checks. Any other error means the identity or service isn't in the model.
func HasAccess(rdm *common.RouterDataModel, identityId string, serviceId string, data *InstanceData, policyType edge_ctrl_pb.PolicyType) (*common.ServicePolicy, error) {
	log := pfxlog.Logger().WithField("instance", eid.New()).WithField("identityId", identityId).WithField("serviceId", serviceId)

	accessPolicies, err := rdm.GetServiceAccessPolicies(identityId, serviceId, policyType)

	if err != nil {
		log.WithError(err).Debug("could not find access path for authorization checks")
		return nil, err
	}

	if accessPolicies == nil || len(accessPolicies.Policies) == 0 {
		return nil, &NoPoliciesError{}
	}

	if accessPolicies.Service.Disabled {
		log.Debug("policies provide access but the service is disabled")
		return nil, ErrServiceDisabled
	}

	grantingPolicy, errs := IsPassing(accessPolicies, data)

	if errs != nil && len(*errs) > 0 {
		log.Debug("policies provided access but posture checks failed")
		return nil, errs
	}

	log.Debugf("access provided via policy %s [%s]", grantingPolicy.Name, grantingPolicy.Id)
	return grantingPolicy, nil
}

func IsPassing(accessPolicies *common.AccessPolicies, data *InstanceData) (*common.ServicePolicy, *PolicyAccessErrors) {
	errs := &PolicyAccessErrors{}

	for _, policy := range accessPolicies.Policies {
		policyErr := &PolicyAccessError{
			Id:     policy.Id,
			Name:   policy.Name,
			Errors: []error{},
		}

		policy.PostureChecks.IterCb(func(postureCheckId string, _ struct{}) {
			postureCheck, ok := accessPolicies.PostureChecks[postureCheckId]

			if !ok || postureCheck == nil {
				policyErr.Errors = append(policyErr.Errors, fmt.Errorf("posture check id %s not found model", postureCheckId))
				policyErr.FailingCheckIds = append(policyErr.FailingCheckIds, postureCheckId)
				return
			}

			if err := EvaluatePostureCheck(postureCheck, data); err != nil {
				policyErr.Errors = append(policyErr.Errors, err)
				policyErr.FailingCheckIds = append(policyErr.FailingCheckIds, postureCheckId)
			}
		})

		if len(policyErr.Errors) == 0 {
			return policy, nil
		} else {
			*errs = append(*errs, policyErr)
		}
	}

	return nil, errs
}
