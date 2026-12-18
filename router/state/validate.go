package state

import (
	"github.com/michaelquigley/pfxlog"
	"github.com/openziti/channel/v5"
	"github.com/openziti/channel/v5/protobufs"
	"github.com/openziti/ziti/v2/common"
	"github.com/openziti/ziti/v2/common/pb/edge_ctrl_pb"
	controllerEnv "github.com/openziti/ziti/v2/controller/env"
	"github.com/openziti/ziti/v2/router/env"
	log "github.com/sirupsen/logrus"
	"google.golang.org/protobuf/proto"
)

type ValidateDataStateRequestHandler struct {
	state Manager
	env   env.RouterEnv
}

func NewValidateDataStateRequestHandler(state Manager, env env.RouterEnv) *ValidateDataStateRequestHandler {
	return &ValidateDataStateRequestHandler{
		state: state,
		env:   env,
	}
}

func (*ValidateDataStateRequestHandler) ContentType() int32 {
	return controllerEnv.ValidateDataStateType
}

func (self *ValidateDataStateRequestHandler) HandleReceive(msg *channel.Message, ch channel.Channel) {
	request := &edge_ctrl_pb.RouterDataModelValidateRequest{}

	if err := proto.Unmarshal(msg.Body, request); err != nil {
		pfxlog.Logger().WithError(err).Errorf("could not unmarshal validate data state request")
		return
	}

	newState := request.State
	// The "model" here represents the controller's expected state (decoded from
	// the validate request), not the local receiver's state. selfRouterId is
	// irrelevant for this view.
	model := common.NewBareRouterDataModel("")
	model.WhileLocked(func(u uint64) {
		for _, event := range newState.Events {
			model.Handle(newState.EndIndex, event)
		}
		model.SetCurrentIndex(newState.EndIndex)
	})

	current := self.state.RouterDataModel()
	model.InheritLocalData(current)

	response := &edge_ctrl_pb.RouterDataModelValidateResponse{
		OrigEntityCounts: model.GetEntityCounts(),
		CopyEntityCounts: current.GetEntityCounts(),
	}

	reportedF := func(entityType string, id string, diffType common.DiffType, detail string) {
		response.Diffs = append(response.Diffs, &edge_ctrl_pb.RouterDataModelDiff{
			EntityType: entityType,
			EntityId:   id,
			DiffType:   string(diffType),
			Detail:     detail,
		})
	}

	current.Validate(model, reportedF)

	if len(response.Diffs) > 0 && request.Fix {
		routerId := ""
		if id := self.env.GetRouterId(); id != nil {
			routerId = id.Token
		}
		model.SetModelFeatures(common.RouterDataModelFeatures)
		model = common.NewReceiverRouterDataModelFromExisting(routerId, model, self.state.GetEnv().GetCloseNotify())
		self.state.SetRouterDataModel(model, true)
	}

	go func() {
		err := protobufs.MarshalTyped(response).
			ReplyTo(msg).
			WithTimeout(self.env.DefaultRequestTimeout()).
			SendAndWaitForWire(ch)

		if err != nil {
			log.WithError(err).Error("failed to send validate router data model response")
		}
	}()
}
