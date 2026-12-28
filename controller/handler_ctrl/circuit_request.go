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

package handler_ctrl

import (
	"time"

	"github.com/openziti/ziti/v2/controller/model"
	"github.com/openziti/ziti/v2/controller/xt"
	"google.golang.org/protobuf/proto"

	"github.com/michaelquigley/pfxlog"
	"github.com/openziti/channel/v5"
	"github.com/openziti/identity"
	"github.com/openziti/ziti/v2/common/ctrl_msg"
	"github.com/openziti/ziti/v2/common/logcontext"
	"github.com/openziti/ziti/v2/common/pb/ctrl_pb"
	"github.com/openziti/ziti/v2/controller/network"
)

// ListenerCircuitPeerData supplies the peer data sent to the terminating router of a circuit that
// a proxy or transport listener of a router dials.
type ListenerCircuitPeerData interface {
	// GetPeerData returns the peer data for a circuit with id circuitId that a listener of
	// sourceRouter dials to terminator, and tags to add to the circuit. dialerPeerData is the
	// peer data of the circuit request. An error fails the circuit.
	GetPeerData(sourceRouter *model.Router, dialerPeerData map[uint32][]byte, circuitId string, terminator xt.CostedTerminator) (xt.PeerData, map[string]string, error)
}

type circuitRequestHandler struct {
	r        *model.Router
	network  *network.Network
	peerData ListenerCircuitPeerData
}

func newCircuitRequestHandler(r *model.Router, network *network.Network, peerData ListenerCircuitPeerData) *circuitRequestHandler {
	return &circuitRequestHandler{r: r, network: network, peerData: peerData}
}

func (h *circuitRequestHandler) ContentType() int32 {
	return int32(ctrl_pb.ContentType_CircuitRequestType)
}

func (h *circuitRequestHandler) HandleReceive(msg *channel.Message, ch channel.Channel) {
	log := pfxlog.ContextLogger(ch.Label()).Entry

	request := &ctrl_pb.CircuitRequest{}
	if err := proto.Unmarshal(msg.Body, request); err == nil {
		/*
		 * This is running in a goroutine because CreateCircuit does a 'SendAndWait', which cannot be invoked from
		 * inside a ReceiveHandler (without parallel support).
		 */
		go func() {
			id := &identity.TokenId{Token: request.IngressId, Data: request.PeerData}
			service := request.Service
			if _, err := h.network.Managers.Service.Read(service); err != nil {
				if id, _ := h.network.Managers.Service.GetIdForName(service); id != "" {
					service = id
				}
			}
			log = log.WithField("serviceId", service)
			if circuit, err := h.network.CreateCircuit(h.newCircuitCreateParms(service, h.r, id)); err == nil {
				responseMsg := ctrl_msg.NewCircuitSuccessMsg(circuit.Id, circuit.Path.IngressId)
				responseMsg.ReplyTo(msg)

				//static terminator peer data
				for k, v := range circuit.Terminator.GetPeerData() {
					responseMsg.Headers[int32(k)] = v
				}

				//runtime peer data
				for k, v := range circuit.PeerData {
					responseMsg.Headers[int32(k)] = v
				}

				if err := responseMsg.WithTimeout(10 * time.Second).Send(h.r.Control.GetHighPrioritySender()); err != nil {
					log.Errorf("unable to respond with success to create circuit request for circuit %v (%s)", circuit.Id, err)
					if err := h.network.RemoveCircuit(circuit.Id, true); err != nil {
						log.WithError(err).WithField("circuitId", circuit.Id).Error("unable to remove circuit")
					}
				}
			} else {
				responseMsg := ctrl_msg.NewCircuitFailedMsg(err.Error())
				responseMsg.ReplyTo(msg)
				if err := h.r.Control.GetHighPrioritySender().Send(responseMsg); err != nil {
					log.WithError(err).Error("unable to respond with failure to create circuit request for service")
				}
			}
		}()
		/* */

	} else {
		log.Errorf("unexpected error (%s)", err)
	}
}

func (h *circuitRequestHandler) newCircuitCreateParms(serviceId string, sourceRouter *model.Router, clientId *identity.TokenId) model.CreateCircuitParams {
	return &circuitParams{
		serviceId:    serviceId,
		sourceRouter: sourceRouter,
		clientId:     clientId,
		ctx:          logcontext.NewContext(),
		deadline:     time.Now().Add(h.network.GetOptions().RouteTimeout),
		peerData:     h.peerData,
	}
}

var _ model.CircuitPeerDataParams = (*circuitParams)(nil)

type circuitParams struct {
	serviceId    string
	sourceRouter *model.Router
	clientId     *identity.TokenId
	ctx          logcontext.Context
	deadline     time.Time
	peerData     ListenerCircuitPeerData

	// peerDataTags holds the tags that the last GetPeerData call of peerData returned.
	peerDataTags map[string]string
}

// GetPeerData returns the peer data sent to the terminating router of the circuit: what the
// ListenerCircuitPeerData of the handler supplies, the peer data of the circuit request when
// there is none. It keeps the tags that the ListenerCircuitPeerData supplies for GetCircuitTags.
func (self *circuitParams) GetPeerData(circuitId string, terminator xt.CostedTerminator) (xt.PeerData, error) {
	if self.peerData == nil {
		return self.clientId.Data, nil
	}
	peerData, tags, err := self.peerData.GetPeerData(self.sourceRouter, self.clientId.Data, circuitId, terminator)
	self.peerDataTags = tags
	return peerData, err
}

func (self *circuitParams) GetServiceId() string {
	return self.serviceId
}

func (self *circuitParams) GetSourceRouter() *model.Router {
	return self.sourceRouter
}

func (self *circuitParams) GetClientId() *identity.TokenId {
	return self.clientId
}

func (self *circuitParams) GetCircuitTags(t xt.CostedTerminator) map[string]string {
	if t == nil {
		return map[string]string{
			"serviceId": self.serviceId,
		}
	}
	tags := map[string]string{
		"serviceId": self.serviceId,
		"hostId":    t.GetHostId(),
	}
	for name, value := range self.peerDataTags {
		tags[name] = value
	}
	return tags
}

func (self *circuitParams) GetLogContext() logcontext.Context {
	return self.ctx
}

func (self *circuitParams) GetDeadline() time.Time {
	return self.deadline
}

func (self *circuitParams) GetCircuitId() string {
	return ""
}
