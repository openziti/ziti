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

package xgress_edge_transport

import (
	"strings"
	"time"

	"github.com/openziti/ziti/v2/common/ctrl_msg"
	"github.com/openziti/ziti/v2/router/env"
	"github.com/openziti/ziti/v2/router/state"
	"github.com/openziti/ziti/v2/router/xgress_router"
	"github.com/pkg/errors"

	"github.com/michaelquigley/pfxlog"
	"github.com/openziti/sdk-golang/v2/xgress"
	"github.com/openziti/sdk-golang/v2/ziti/edge"
	"github.com/openziti/sdk-golang/v2/ziti/edge/e2ee"
	"github.com/openziti/transport/v2"
	"github.com/openziti/ziti/v2/common/logcontext"
	"github.com/openziti/ziti/v2/controller/xt"
	"github.com/openziti/ziti/v2/router/xgress_common"
)

// serviceIdTag is the circuit tag that holds the id of the service of a circuit.
const serviceIdTag = "serviceId"

type dialer struct {
	env          env.RouterEnv
	stateManager state.Manager
	options      *xgress.Options
}

func (txd *dialer) IsTerminatorValid(string, string) bool {
	return true
}

func newDialer(env env.RouterEnv, stateManager state.Manager, options *xgress.Options) (xgress_router.Dialer, error) {
	txd := &dialer{
		env:          env,
		stateManager: stateManager,
		options:      options,
	}
	return txd, nil
}

// circuitServiceId returns the id of the service of a circuit from its tags. The controller
// writes the serviceId tag as <service id>, or as <terminator instance id>@<service id> for a
// dial to a terminator instance.
func circuitServiceId(tags map[string]string) string {
	serviceId := tags[serviceIdTag]
	if idx := strings.LastIndex(serviceId, "@"); idx >= 0 {
		return serviceId[idx+1:]
	}
	return serviceId
}

func (txd *dialer) Dial(params xgress_router.DialParams) (xt.PeerData, error) {
	destination := params.GetDestination()
	circuitId := params.GetCircuitId()
	log := pfxlog.ChannelLogger(logcontext.EstablishPath).Wire(params.GetLogContext()).
		WithField("binding", "edge_transport").
		WithField("destination", destination)

	txDestination, err := transport.ParseAddress(destination)
	if err != nil {
		return nil, xgress.MisconfiguredTerminatorError{InnerError: errors.Wrapf(err, "cannot dial on invalid address [%s]", destination)}
	}

	e2eeNegotiation := xgress_common.NewE2EENegotiation(txd.env.GetRouterId(), txd.env.GetNetworkSettings(), txd.stateManager.PubKeyLookup,
		txd.env.GetE2EEModes(), circuitServiceId(params.GetCircuitTags()), e2ee.RoleHost)
	ctrlCh := txd.env.GetNetworkControllers().GetChannel(params.GetCtrlId())
	e2eeOffer, err := e2eeNegotiation.NewOffer(e2ee.RoleHost, xgress_common.ControllerHasE2EE(ctrlCh))
	if err != nil {
		return nil, err
	}
	e2eeCircuit, err := xgress_common.CheckE2EECircuit(e2eeOffer, circuitId.Data, circuitId.Token)
	if err != nil {
		return nil, err
	}

	log.Debug("dialing")
	to := txd.options.ConnectTimeout
	timeToDeadline := time.Until(params.GetDeadline())
	if timeToDeadline > 0 && timeToDeadline < to {
		to = timeToDeadline
	}
	conn, err := txDestination.Dial("x/"+circuitId.Token, circuitId, to, nil)
	if err != nil {
		return nil, err
	}

	log.Debugf("successful connection to %v from %v (s/%v)", destination, conn.LocalAddr(), circuitId.Token)

	xgConn := xgress_common.NewXgressConn(conn, true, xgress_common.ConnTypeEdgeTransport)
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

	x := xgress.NewXgress(circuitId.Token, params.GetCtrlId(), params.GetAddress(), xgConn, xgress.Terminator, txd.options, params.GetCircuitTags())
	params.GetBindHandler().HandleXgressBind(x)
	x.Start()

	return peerData, nil
}
