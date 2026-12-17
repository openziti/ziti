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
	"time"

	"github.com/openziti/ziti/v2/common/ctrl_msg"
	"github.com/openziti/ziti/v2/router/xgress_router"
	"github.com/pkg/errors"

	"github.com/michaelquigley/pfxlog"
	"github.com/openziti/identity"
	"github.com/openziti/sdk-golang/v2/xgress"
	"github.com/openziti/sdk-golang/v2/ziti/edge"
	"github.com/openziti/transport/v2"
	"github.com/openziti/ziti/v2/common/logcontext"
	"github.com/openziti/ziti/v2/controller/xt"
	"github.com/openziti/ziti/v2/router/xgress_common"
)

type dialer struct {
	// id is the router's identity. Its client certificate is offered on a TLS dial to a terminator.
	id      *identity.TokenId
	options *xgress.Options
	// tcfg is the transport configuration of every dial. Nil unless the dialer has an options.tls section.
	tcfg transport.Configuration
}

func (txd *dialer) IsTerminatorValid(string, string) bool {
	return true
}

func newDialer(id *identity.TokenId, options *xgress.Options, tcfg transport.Configuration) (xgress_router.Dialer, error) {
	txd := &dialer{
		id:      id,
		options: options,
		tcfg:    tcfg,
	}
	return txd, nil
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

	log.Debug("dialing")
	to := txd.options.ConnectTimeout
	timeToDeadline := time.Until(params.GetDeadline())
	if timeToDeadline > 0 && timeToDeadline < to {
		to = timeToDeadline
	}
	conn, err := txDestination.Dial("x/"+circuitId.Token, xgress_common.NewTerminatorDialId(txd.id, circuitId), to, txd.tcfg)
	if err != nil {
		return nil, err
	}

	log.Debugf("successful connection to %v from %v (s/%v)", destination, conn.LocalAddr(), circuitId.Token)

	xgConn := xgress_common.NewXgressConn(conn, true, xgress_common.ConnTypeEdgeTransport)
	peerData := make(xt.PeerData, 3)
	if peerKey, ok := circuitId.Data[uint32(edge.PublicKeyHeader)]; ok {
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
