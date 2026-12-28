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

package xgress_edge

import (
	"fmt"
	"strings"
	"time"

	"github.com/michaelquigley/pfxlog"
	"github.com/openziti/channel/v5"
	"github.com/openziti/sdk-golang/v2/xgress"
	edgeSdk "github.com/openziti/sdk-golang/v2/ziti/edge"
	"github.com/openziti/ziti/v2/common"
	"github.com/openziti/ziti/v2/common/ctrl_msg"
	"github.com/openziti/ziti/v2/common/inspect"
	"github.com/openziti/ziti/v2/common/logcontext"
	"github.com/openziti/ziti/v2/controller/xt"
	"github.com/openziti/ziti/v2/router/xgress_router"
	"github.com/pkg/errors"
)

type dialer struct {
	factory *Factory
	options *Options
}

func (dialer *dialer) IsTerminatorValid(id string, destination string) bool {
	valid, _, _ := dialer.InspectTerminator(id, destination, true, false)
	return valid
}

func (dialer *dialer) InspectTerminator(id string, destination string, fixInvalid bool, postCreate bool) (bool, bool, string) {
	terminatorAddress := strings.TrimPrefix(destination, "hosted:")
	pfxlog.Logger().Debug("looking up hosted service conn")
	terminator, found := dialer.factory.hostedServices.Get(terminatorAddress)
	if found && terminator.terminatorId == id {
		dialer.factory.hostedServices.markEstablished(terminator, "validation message received")

		// For post-create validation, we only need to confirm the router still has
		// the terminator. The router's own post-create inspect handles SDK-level validation.
		if postCreate {
			return true, false, "terminator present"
		}

		if terminator.supportsInspect {
			result, err := terminator.inspect()

			if err != nil {
				return true, true, err.Error()
			}

			if fixInvalid && result.Type != edgeSdk.ConnTypeBind {
				notifyCtrl, fixErr := terminator.fixInvalid(dialer.factory.hostedServices)

				// if we had a timeout, try again later
				if fixErr != nil {
					return true, true, fixErr.Error()
				}

				// If the terminator was replaced, try again later
				if !notifyCtrl {
					return true, true, ""
				}
			}

			return result.Type == edgeSdk.ConnTypeBind, false, result.Detail
		}
		return true, false, ""
	}

	return false, false, "terminator not found"
}

// lookupHost returns the hosted terminator registered for terminatorAddress, or the error a dial to
// it should fail with: xgress.InvalidTerminatorError if nothing is registered, and
// xgress_router.UnusableTerminatorError if the registered terminator is Deleting or its SDK channel
// has closed. If a new bind takes over the address during the lookup, the replacement is returned.
// No bind takes over an address after it has been reported unusable.
func (dialer *dialer) lookupHost(terminatorAddress string) (*edgeTerminator, error) {
	terminator, found := dialer.factory.hostedServices.Get(terminatorAddress)
	if !found {
		return nil, xgress.InvalidTerminatorError{InnerError: fmt.Errorf("host for terminator address '%v' not found", terminatorAddress)}
	}
	if err := terminator.checkUsable(); err != nil {
		if current, found := dialer.factory.hostedServices.getAfterTakeover(terminatorAddress); found && current != terminator && current.checkUsable() == nil {
			return current, nil
		}
		return nil, err
	}
	return terminator, nil
}

func newDialer(factory *Factory, options *Options) xgress_router.Dialer {
	txd := &dialer{
		factory: factory,
		options: options,
	}
	return txd
}

func (dialer *dialer) Dial(params xgress_router.DialParams) (xt.PeerData, error) {
	terminatorAddress := params.GetDestination()
	circuitId := params.GetCircuitId()
	log := pfxlog.ChannelLogger(logcontext.EstablishPath).Wire(params.GetLogContext()).
		WithField("binding", "edge").
		WithField("terminatorAddress", terminatorAddress)

	terminatorAddress = strings.TrimPrefix(terminatorAddress, "hosted:")

	log.Debugf("looking up hosted service conn for address %v", terminatorAddress)
	terminator, err := dialer.lookupHost(terminatorAddress)
	if err != nil {
		return nil, err
	}
	log = log.WithField("bindConnId", terminator.MsgChannel.Id())

	jwtErr := checkCircuitJwt(dialer.factory.stateManager, circuitId.Data, circuitJwtCheck{
		circuitId: circuitId.Token,
		serviceId: terminator.serviceSessionToken.ServiceId,
		side:      e2eeSideHost,
		endpoint:  common.CircuitEndpoint(common.CircuitEndpointKindIdentity, terminator.edgeClientConn.getIdentityId()),
	})
	if jwtErr != nil {
		log.WithError(jwtErr).Error("rejecting dial, circuit JWT check failed")
		return nil, NewE2eeInvalidCircuitJwtError(jwtErr)
	}

	if !terminator.assignIds {
		return dialer.dialLegacy(terminator, params)
	}

	if terminator.useSdkXgress {
		log.Info("use sdk xgress set, setting up sdk flow-control connection")
		return dialer.dialSdkXgress(terminator, params)
	}

	callerId := ""
	if circuitId.Data != nil {
		if callerIdBytes, found := circuitId.Data[uint32(edgeSdk.CallerIdHeader)]; found {
			callerId = string(callerIdBytes)
		}
	}

	log.Debug("dialing sdk client hosting service")
	dialRequest := edgeSdk.NewDialMsg(terminator.Id(), terminator.serviceSessionToken.JwtToken.Raw, callerId)
	dialRequest.PutStringHeader(edgeSdk.CircuitIdHeader, params.GetCircuitId().Token)

	if pk, ok := circuitId.Data[uint32(edgeSdk.PublicKeyHeader)]; ok {
		dialRequest.Headers[edgeSdk.PublicKeyHeader] = pk
	}

	if marker, ok := circuitId.Data[uint32(edgeSdk.ConnectionMarkerHeader)]; ok {
		dialRequest.Headers[edgeSdk.ConnectionMarkerHeader] = marker
	}

	appData, hasAppData := circuitId.Data[uint32(edgeSdk.AppDataHeader)]
	if hasAppData {
		dialRequest.Headers[edgeSdk.AppDataHeader] = appData
	}

	if dialerIdentityId, ok := circuitId.Data[ctrl_msg.DialerIdentityIdHeader]; ok {
		dialRequest.Headers[edgeSdk.DialerIdentityId] = dialerIdentityId
	}

	if dialerIdentityName, ok := circuitId.Data[ctrl_msg.DialerIdentityNameHeader]; ok {
		dialRequest.Headers[edgeSdk.DialerIdentityName] = dialerIdentityName
	}

	addE2EEHeadersForSdk(dialRequest.Headers, circuitId.Data)

	connId := terminator.nextDialConnId()
	log = log.WithField("connId", connId)
	log.Debugf("router assigned connId %v for dial", connId)
	dialRequest.PutUint32Header(edgeSdk.RouterProvidedConnId, connId)

	conn, err := terminator.newConnection(connId)
	if err != nil {
		if _, goneErr := dialer.lookupHost(terminatorAddress); goneErr != nil {
			return nil, goneErr
		}
		return nil, errors.Wrapf(err, "failed to create edge xgress conn for terminator address %v", terminatorAddress)
	}

	// On the terminator, which this is, this only starts the txer, which pulls data from the link
	// Since the opposing xgress doesn't start until this call returns, nothing should be coming this way yet
	x := xgress.NewXgress(circuitId.Token, params.GetCtrlId(), params.GetAddress(), conn, xgress.Terminator, &dialer.options.Options, params.GetCircuitTags())
	params.GetBindHandler().HandleXgressBind(x)
	conn.x.Store(x)
	x.Start()

	log.Debug("xgress start, sending dial to SDK")
	to := 5 * time.Second

	timeToDeadline := time.Until(params.GetDeadline())
	if timeToDeadline > 0 && timeToDeadline < to {
		to = timeToDeadline
	}
	log.Info("sending dial request to sdk")
	reply, err := dialRequest.WithTimeout(to).SendForReply(terminator.GetControlSender())
	if err != nil {
		conn.close(false, err.Error())
		x.Close()
		return nil, err
	}
	result, err := edgeSdk.UnmarshalDialResult(reply)

	if err != nil {
		conn.close(false, err.Error())
		x.Close()
		return nil, err
	}

	if !result.Success {
		msg := fmt.Sprintf("failed to establish connection with terminator address %v. error: (%v)", terminatorAddress, result.Message)
		log.Info(msg)
		conn.close(false, msg)
		x.Close()
		return nil, errors.New(msg)
	}

	if sizeErr := rejectOversizedDialReply(terminator, connId, reply); sizeErr != nil {
		log.WithError(sizeErr).Error("rejecting dial reply, E2EE header too large")
		conn.close(false, sizeErr.Message)
		x.Close()
		return nil, sizeErr
	}

	log.Debug("dial success")

	return newDialReplyPeerData(reply), nil
}

// newDialReplyPeerData returns the peer data a host's dial reply sends to the dialer: its Legacy
// E2EE public key and the E2EE headers a router relays.
func newDialReplyPeerData(reply *channel.Message) xt.PeerData {
	peerData := xt.PeerData{}
	if pk := reply.Headers[edgeSdk.PublicKeyHeader]; len(pk) > 0 {
		peerData[uint32(edgeSdk.PublicKeyHeader)] = pk
	}
	copyUnderlayAddrs(reply.Headers, terminatorUnderlayAddrHeaders, peerData)
	addE2EEPeerDataFromSdk(peerData, reply.Headers)
	return peerData
}

// rejectOversizedDialReply checks the E2EE headers of a host's dial reply against their size
// limits. When one is over its limit it sends the host a state-closed for connId carrying the
// structured error and returns that error. It returns nil when every header is within its limit.
func rejectOversizedDialReply(terminator *edgeTerminator, connId uint32, reply *channel.Message) *EdgeError {
	sizeErr := checkE2EEHeaderSizes(reply.Headers)
	if sizeErr == nil {
		return nil
	}

	closeMsg := edgeSdk.NewStateClosedMsg(connId, sizeErr.Message)
	sizeErr.ApplyToMsg(closeMsg)
	if err := terminator.SendState(closeMsg); err != nil {
		pfxlog.Logger().WithError(err).WithField("connId", connId).Warn("unable to send state closed to hosting sdk")
	}

	return sizeErr
}

func (dialer *dialer) dialSdkXgress(terminator *edgeTerminator, params xgress_router.DialParams) (xt.PeerData, error) {
	terminatorAddress := params.GetDestination()
	circuitId := params.GetCircuitId()

	log := pfxlog.ChannelLogger(logcontext.EstablishPath).Wire(params.GetLogContext()).
		WithField("binding", "edge").
		WithField("terminatorAddress", terminatorAddress)

	callerId := ""
	if circuitId.Data != nil {
		if callerIdBytes, found := circuitId.Data[uint32(edgeSdk.CallerIdHeader)]; found {
			callerId = string(callerIdBytes)
		}
	}

	log.Debug("dialing sdk client hosting service")
	dialRequest := edgeSdk.NewDialMsg(terminator.Id(), terminator.serviceSessionToken.JwtToken.Raw, callerId)
	dialRequest.PutStringHeader(edgeSdk.CircuitIdHeader, params.GetCircuitId().Token)
	dialRequest.PutBoolHeader(edgeSdk.UseXgressToSdkHeader, true)
	dialRequest.PutStringHeader(edgeSdk.XgressCtrlIdHeader, params.GetCtrlId())
	dialRequest.PutStringHeader(edgeSdk.XgressAddressHeader, string(params.GetAddress()))

	if pk, ok := circuitId.Data[uint32(edgeSdk.PublicKeyHeader)]; ok {
		dialRequest.Headers[edgeSdk.PublicKeyHeader] = pk
	}

	if marker, ok := circuitId.Data[uint32(edgeSdk.ConnectionMarkerHeader)]; ok {
		dialRequest.Headers[edgeSdk.ConnectionMarkerHeader] = marker
	}

	appData, hasAppData := circuitId.Data[uint32(edgeSdk.AppDataHeader)]
	if hasAppData {
		dialRequest.Headers[edgeSdk.AppDataHeader] = appData
	}

	if dialerIdentityId, ok := circuitId.Data[ctrl_msg.DialerIdentityIdHeader]; ok {
		dialRequest.Headers[edgeSdk.DialerIdentityId] = dialerIdentityId
	}

	if dialerIdentityName, ok := circuitId.Data[ctrl_msg.DialerIdentityNameHeader]; ok {
		dialRequest.Headers[edgeSdk.DialerIdentityName] = dialerIdentityName
	}

	addE2EEHeadersForSdk(dialRequest.Headers, circuitId.Data)

	connId := terminator.nextDialConnId()
	log = log.WithField("connId", connId)
	log.Debugf("router assigned connId %v for dial", connId)
	dialRequest.PutUint32Header(edgeSdk.RouterProvidedConnId, connId)

	edgeForwarder := &xgEdgeForwarder{
		edgeClientConn: terminator.edgeClientConn,
		circuitId:      circuitId.Token,
		originator:     xgress.Terminator,
		ctrlId:         params.GetCtrlId(),
		address:        params.GetAddress(),
		connId:         connId,
		metrics:        dialer.factory.env.GetXgressMetrics(),
		tags:           params.GetCircuitTags(),
	}

	edgeForwarder.RegisterRouting()

	log.Debug("xgress start, sending dial to SDK")
	to := 5 * time.Second

	timeToDeadline := time.Until(params.GetDeadline())
	if timeToDeadline > 0 && timeToDeadline < to {
		to = timeToDeadline
	}
	log.Info("sending dial request to sdk")
	reply, err := dialRequest.WithTimeout(to).SendForReply(terminator.GetControlSender())
	if err != nil {
		edgeForwarder.UnregisterRouting()
		return nil, err
	}
	result, err := edgeSdk.UnmarshalDialResult(reply)

	if err != nil {
		edgeForwarder.UnregisterRouting()
		return nil, err
	}

	if !result.Success {
		edgeForwarder.UnregisterRouting()

		msg := fmt.Sprintf("failed to establish connection with terminator address %v. error: (%v)", terminatorAddress, result.Message)
		log.Info(msg)
		return nil, errors.New(msg)
	}

	if sizeErr := rejectOversizedDialReply(terminator, connId, reply); sizeErr != nil {
		edgeForwarder.UnregisterRouting()
		log.WithError(sizeErr).Error("rejecting dial reply, E2EE header too large")
		return nil, sizeErr
	}

	log.Debug("dial success")

	return newDialReplyPeerData(reply), nil
}

func (dialer *dialer) dialLegacy(terminator *edgeTerminator, params xgress_router.DialParams) (xt.PeerData, error) {
	terminatorAddress := params.GetDestination()
	circuitId := params.GetCircuitId()
	log := pfxlog.ChannelLogger(logcontext.EstablishPath).Wire(params.GetLogContext()).
		WithField("binding", "edge").
		WithField("terminatorAddress", terminatorAddress)

	terminatorAddress = strings.TrimPrefix(terminatorAddress, "hosted:")

	log = log.WithField("bindConnId", terminator.MsgChannel.Id())

	callerId := ""
	if circuitId.Data != nil {
		if callerIdBytes, found := circuitId.Data[uint32(edgeSdk.CallerIdHeader)]; found {
			callerId = string(callerIdBytes)
		}
	}

	log.Debug("dialing sdk client hosting service")
	dialRequest := edgeSdk.NewDialMsg(terminator.Id(), terminator.serviceSessionToken.JwtToken.Raw, callerId)
	dialRequest.PutStringHeader(edgeSdk.CircuitIdHeader, params.GetCircuitId().Token)

	if pk, ok := circuitId.Data[uint32(edgeSdk.PublicKeyHeader)]; ok {
		dialRequest.Headers[edgeSdk.PublicKeyHeader] = pk
	}

	if marker, ok := circuitId.Data[uint32(edgeSdk.ConnectionMarkerHeader)]; ok {
		dialRequest.Headers[edgeSdk.ConnectionMarkerHeader] = marker
	}

	appData, hasAppData := circuitId.Data[uint32(edgeSdk.AppDataHeader)]
	if hasAppData {
		dialRequest.Headers[edgeSdk.AppDataHeader] = appData
	}

	if dialerIdentityId, ok := circuitId.Data[ctrl_msg.DialerIdentityIdHeader]; ok {
		dialRequest.Headers[edgeSdk.DialerIdentityId] = dialerIdentityId
	}

	if dialerIdentityName, ok := circuitId.Data[ctrl_msg.DialerIdentityNameHeader]; ok {
		dialRequest.Headers[edgeSdk.DialerIdentityName] = dialerIdentityName
	}

	addE2EEHeadersForSdk(dialRequest.Headers, circuitId.Data)

	log.Debug("router not assigning connId for dial")
	reply, err := dialRequest.WithTimeout(5 * time.Second).SendForReply(terminator.GetControlSender())
	if err != nil {
		return nil, err
	}

	result, err := edgeSdk.UnmarshalDialResult(reply)
	if err != nil {
		return nil, err
	}

	if !result.Success {
		return nil, fmt.Errorf("failed to establish connection with terminator address %v. error: (%v)", terminatorAddress, result.Message)
	}

	if sizeErr := rejectOversizedDialReply(terminator, result.NewConnId, reply); sizeErr != nil {
		log.WithError(sizeErr).Error("rejecting dial reply, E2EE header too large")
		return nil, sizeErr
	}

	conn, err := terminator.newConnection(result.NewConnId)
	if err != nil {
		startFail := edgeSdk.NewStateConnectedMsg(result.ConnId)
		startFail.ReplyTo(reply)

		if sendErr := terminator.SendState(startFail); sendErr != nil {
			log.Debug("failed to send state disconnected")
		}

		if _, goneErr := dialer.lookupHost(terminatorAddress); goneErr != nil {
			return nil, goneErr
		}
		return nil, errors.Wrapf(err, "failed to create edge xgress conn for terminator address %v", terminatorAddress)
	}

	x := xgress.NewXgress(circuitId.Token, params.GetCtrlId(), params.GetAddress(), conn, xgress.Terminator, &dialer.options.Options, params.GetCircuitTags())
	params.GetBindHandler().HandleXgressBind(x)
	conn.x.Store(x)
	x.Start()

	start := edgeSdk.NewStateConnectedMsg(result.ConnId)
	start.ReplyTo(reply)
	err = terminator.SendState(start)
	if err != nil {
		return nil, err
	}

	return newDialReplyPeerData(reply), nil
}

func (dialer *dialer) Inspect(key string, timeout time.Duration) any {
	if key == inspect.SdkTerminatorsKey {
		return dialer.factory.hostedServices.Inspect(timeout)
	}
	return nil
}
