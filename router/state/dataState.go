package state

import (
	"github.com/michaelquigley/pfxlog"
	"github.com/openziti/channel/v5"
	"github.com/openziti/ziti/v2/common"
	"github.com/openziti/ziti/v2/common/pb/edge_ctrl_pb"
	controllerEnv "github.com/openziti/ziti/v2/controller/env"
	"google.golang.org/protobuf/proto"
)

type DataStateHandler struct {
	state Manager
}

func NewDataStateHandler(state Manager) *DataStateHandler {
	return &DataStateHandler{
		state: state,
	}
}

func (*DataStateHandler) ContentType() int32 {
	return controllerEnv.DataStateType
}

func (self *DataStateHandler) HandleReceive(msg *channel.Message, ch channel.Channel) {
	currentSubscription := self.state.GetCurrentDataModelSubscription()

	logger := pfxlog.Logger().
		WithField("ctrlId", ch.Id()).
		WithField("subscribedCtrlId", currentSubscription.CtrlId).
		WithField("subscriptionId", currentSubscription.SubscriptionId)

	// ignore state from controllers we are not currently subscribed to
	if !currentSubscription.IsCurrentController(ch.Id()) {
		logger.Info("data state received from ctrl other than the one currently subscribed to")
		return
	}

	subscriptionId, ok := msg.GetStringHeader(int32(edge_ctrl_pb.Header_RouterDataModelSubscriptionId))
	if ok && subscriptionId != currentSubscription.SubscriptionId {
		logger.WithField("eventSubscriptionId", subscriptionId).
			Info("data state received from inactive or invalid subscription")
		return
	}

	err := self.state.GetRouterDataModelPool().QueueOrError(func() {
		newState := &edge_ctrl_pb.DataState{}
		if err := proto.Unmarshal(msg.Body, newState); err != nil {
			logger.WithError(err).Errorf("could not unmarshal data state event message")
			return
		}

		identityCount := 0
		policyCount := 0
		identityToPolicyCount := 0
		serviceCount := 0
		for _, evt := range newState.Events {
			switch evt.Model.(type) {
			case *edge_ctrl_pb.DataState_Event_Identity:
				identityCount++
			case *edge_ctrl_pb.DataState_Event_ServicePolicy:
				policyCount++
			case *edge_ctrl_pb.DataState_Event_Service:
				serviceCount++
			case *edge_ctrl_pb.DataState_Event_ServicePolicyChange:
				change := evt.GetServicePolicyChange()
				if change.RelatedEntityType == edge_ctrl_pb.ServicePolicyRelatedEntityType_RelatedIdentity && change.Add {
					identityToPolicyCount += len(change.RelatedEntityIds)
				}
			}
		}
		logger.WithField("index", newState.EndIndex).
			WithField("events", len(newState.Events)).
			WithField("identities", identityCount).
			WithField("services", serviceCount).
			WithField("servicePolicies", policyCount).
			WithField("identityToPolicyAssociations", identityToPolicyCount).
			Info("received full router data model state")

		routerId := ""
		if id := self.state.GetEnv().GetRouterId(); id != nil {
			routerId = id.Token
		}
		model := common.NewReceiverRouterDataModelFromDataState(routerId, newState, self.state.GetEnv().GetCloseNotify())
		model.SetModelFeatures(common.RouterDataModelFeatures)
		self.state.SetRouterDataModel(model, false)

		logger.WithField("index", newState.EndIndex).Info("finished processing full router data model state")
	})

	if err != nil {
		pfxlog.Logger().WithError(err).Error("could not queue processing of full router data model state, requesting re-sync")
		// because we were unable to accept events, we're out of sync and will have to completely resync
		self.state.ResyncRouterDataModel()
	}
}
