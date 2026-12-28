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

package xgress_edge_tunnel

import (
	"time"

	"github.com/michaelquigley/pfxlog"
	"github.com/openziti/sdk-golang/v2/xgress"
	"github.com/openziti/sdk-golang/v2/ziti/edge"
	"github.com/openziti/sdk-golang/v2/ziti/edge/e2ee"
	"github.com/openziti/ziti/v2/common/ctrl_msg"
	"github.com/openziti/ziti/v2/common/inspect"
	"github.com/openziti/ziti/v2/common/logcontext"
	"github.com/openziti/ziti/v2/controller/xt"
	"github.com/openziti/ziti/v2/router/xgress_common"
	"github.com/openziti/ziti/v2/router/xgress_router"
	"github.com/openziti/ziti/v2/tunnel"
	"github.com/pkg/errors"
)

func (self *tunneler) IsTerminatorValid(id string, destination string) bool {
	self.WaitForInitialized()
	terminator, found := self.hostedServices.Get(id)
	if found {
		self.hostedServices.markEstablished(terminator, "validation message received")
	}
	return found
}

// lookupHost returns the tunnel terminator hosted for destination, or the error a dial to it should
// fail with: xgress.InvalidTerminatorError if nothing is hosted under that id, and
// xgress_router.UnusableTerminatorError if the hosted terminator is closing or Deleting.
func (self *tunneler) lookupHost(destination string) (*tunnelTerminator, error) {
	terminator, found := self.hostedServices.Get(destination)
	if !found {
		return nil, xgress.InvalidTerminatorError{InnerError: errors.Errorf("tunnel terminator for destination %v not found", destination)}
	}
	if terminator.closed.Load() || terminator.IsDeleting() {
		return nil, xgress_router.UnusableTerminatorError{InnerError: errors.Errorf("tunnel terminator for destination %v is being removed", destination)}
	}
	return terminator, nil
}

func (self *tunneler) Dial(params xgress_router.DialParams) (xt.PeerData, error) {
	destination := params.GetDestination()
	circuitId := params.GetCircuitId()

	log := pfxlog.ChannelLogger(logcontext.EstablishPath).Wire(params.GetLogContext()).
		WithField("binding", "tunnel").
		WithField("destination", destination)

	terminator, err := self.lookupHost(destination)
	if err != nil {
		return nil, err
	}

	env := self.hostedServices.env
	e2eeNegotiation := xgress_common.NewE2EENegotiation(env.GetRouterId(), env.GetNetworkSettings(), self.hostedServices.stateManager.PubKeyLookup,
		env.GetE2EEModes(), terminator.context.ServiceId(), e2ee.RoleHost)
	ctrlCh := env.GetNetworkControllers().GetChannel(params.GetCtrlId())
	e2eeOffer, err := e2eeNegotiation.NewOffer(e2ee.RoleHost, xgress_common.ControllerHasE2EE(ctrlCh))
	if err != nil {
		return nil, err
	}
	e2eeCircuit, err := xgress_common.CheckE2EECircuit(e2eeOffer, circuitId.Data, circuitId.Token)
	if err != nil {
		return nil, err
	}

	options, err := tunnel.AppDataToMap(circuitId.Data[uint32(edge.AppDataHeader)])
	if err != nil {
		return nil, err
	}

	//TODO: Figure out timeout
	conn, halfClose, err := terminator.context.Dial(options)
	if err != nil {
		return nil, err
	}

	log.Debugf("successful connection %v->%v for destination %v", conn.LocalAddr(), conn.RemoteAddr(), destination)

	xgConn := xgress_common.NewXgressConn(conn, halfClose, xgress_common.ConnTypeTunnel)
	peerData := make(xt.PeerData, 3)
	if e2eeCircuit.Mode == e2ee.ModeTls13 {
		if err = xgConn.SetupTls13(e2eeCircuit); err != nil {
			_ = conn.Close()
			return nil, err
		}
	} else if e2eeCircuit.Mode == e2ee.ModeLibsodium {
		xgConn.SetupLibsodiumServer(e2eeCircuit)
	} else if peerKey, ok := circuitId.Data[uint32(edge.PublicKeyHeader)]; ok {
		if publicKey, err := xgConn.SetupServerCrypto(peerKey); err != nil {
			return nil, err
		} else {
			peerData[uint32(edge.PublicKeyHeader)] = publicKey
		}
	}

	peerData[uint32(ctrl_msg.TerminatorLocalAddressHeader)] = []byte(conn.LocalAddr().String())
	peerData[uint32(ctrl_msg.TerminatorRemoteAddressHeader)] = []byte(conn.RemoteAddr().String())

	x := xgress.NewXgress(circuitId.Token, params.GetCtrlId(), params.GetAddress(), xgConn, xgress.Terminator, self.dialOptions.Options, params.GetCircuitTags())
	params.GetBindHandler().HandleXgressBind(x)
	x.Start()

	return peerData, nil
}

func (self *tunneler) Inspect(key string, _ time.Duration) any {
	if key == inspect.ErtTerminatorsKey {
		return self.hostedServices.Inspect()
	}
	return nil
}
