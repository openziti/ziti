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

package tests

import (
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/openziti/channel/v5"
	"github.com/openziti/edge-api/rest_model"
	idlib "github.com/openziti/identity"
	"github.com/openziti/sdk-golang/v2/ziti"
	"github.com/openziti/sdk-golang/v2/ziti/edge"
	"github.com/openziti/transport/v2"
)

// EdgeRouterChannelHelper is a channel to an edge router, opened as the identity of an SDK context
// with a session for one service. A test uses it to send Connect and Bind messages with headers
// that the SDK does not send. No method accepts *testing.T.
type EdgeRouterChannelHelper struct {
	channel.Channel
	sessionToken  string
	nextConnId    atomic.Uint32
	dials         chan *channel.Message
	bindSuccesses chan *channel.Message
}

// NewEdgeRouterChannelHelper authenticates context, creates a session of sessionType for
// serviceName, and opens a channel to the first edge router of that session. It tries the edge
// router until the channel opens or timeout passes.
func NewEdgeRouterChannelHelper(context ziti.Context, serviceName string, sessionType rest_model.DialBind, timeout time.Duration) (*EdgeRouterChannelHelper, error) {
	impl, ok := context.(*ziti.ContextImpl)
	if !ok {
		return nil, fmt.Errorf("expected a *ziti.ContextImpl, got %T", context)
	}
	if err := impl.Authenticate(); err != nil {
		return nil, err
	}

	service, err := impl.CtrlClt.GetService(serviceName)
	if err != nil {
		return nil, err
	}
	if service == nil {
		return nil, fmt.Errorf("service %s not found", serviceName)
	}

	session, err := impl.CtrlClt.CreateSession(*service.ID, ziti.SessionType(sessionType))
	if err != nil {
		return nil, err
	}

	var routerUrl string
	for _, edgeRouter := range session.EdgeRouters {
		if url, found := edgeRouter.SupportedProtocols["tls"]; found {
			routerUrl = url
			break
		}
	}
	if routerUrl == "" {
		return nil, fmt.Errorf("the session for service %s lists no edge router with a tls address", serviceName)
	}

	address, err := transport.ParseAddress(routerUrl)
	if err != nil {
		return nil, err
	}

	id, err := impl.CtrlClt.GetIdentity()
	if err != nil {
		return nil, err
	}

	helper := &EdgeRouterChannelHelper{
		sessionToken:  *session.Token,
		dials:         make(chan *channel.Message, 16),
		bindSuccesses: make(chan *channel.Message, 16),
	}

	deadline := time.Now().Add(timeout)
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()

	for {
		dialer := channel.NewClassicDialer(channel.DialerConfig{
			Identity: idlib.NewIdentity(id),
			Endpoint: address,
			Headers: map[int32][]byte{
				edge.SessionTokenHeader: impl.CtrlClt.GetCurrentApiSession().GetToken(),
			},
		})

		ch, err := channel.NewSingleChannel("edge-router-channel-helper", dialer, channel.BindHandlerF(helper.bindHandlers), nil)
		if err == nil {
			helper.Channel = ch
			return helper, nil
		}
		if time.Now().After(deadline) {
			return nil, err
		}
		<-ticker.C
	}
}

func (helper *EdgeRouterChannelHelper) bindHandlers(binding channel.Binding) error {
	binding.AddReceiveHandlerF(edge.ContentTypeDial, helper.handleDial)
	binding.AddReceiveHandlerF(edge.ContentTypeBindSuccess, helper.handleBindSuccess)
	return nil
}

func (helper *EdgeRouterChannelHelper) handleDial(msg *channel.Message, ch channel.Channel) {
	connId, _ := msg.GetUint32Header(edge.ConnIdHeader)
	reply := edge.NewDialSuccessMsg(connId, helper.nextConnId.Add(1)+1000)
	reply.ReplyTo(msg)
	_ = reply.WithTimeout(5 * time.Second).Send(ch)

	select {
	case helper.dials <- msg:
	default:
	}
}

func (helper *EdgeRouterChannelHelper) handleBindSuccess(msg *channel.Message, _ channel.Channel) {
	select {
	case helper.bindSuccesses <- msg:
	default:
	}
}

// Connect sends a Connect message for the session with headers added and returns the edge
// router's reply.
func (helper *EdgeRouterChannelHelper) Connect(headers channel.Headers, timeout time.Duration) (*channel.Message, error) {
	msg := edge.NewConnectMsg(helper.nextConnId.Add(1), helper.sessionToken, nil, &edge.DialOptions{})
	for id, value := range headers {
		msg.Headers[id] = value
	}
	return msg.WithTimeout(timeout).SendForReply(helper.Channel)
}

// Bind sends a Bind message for the session with headers added and returns the edge router's
// reply.
func (helper *EdgeRouterChannelHelper) Bind(headers channel.Headers, timeout time.Duration) (*channel.Message, error) {
	msg := edge.NewBindMsg(helper.nextConnId.Add(1), helper.sessionToken, nil, edge.NewListenOptions())
	for id, value := range headers {
		msg.Headers[id] = value
	}
	return msg.WithTimeout(timeout).SendForReply(helper.Channel)
}

// WaitForBindSuccess returns nil once the edge router reports that the controller holds the
// terminator of a bind.
func (helper *EdgeRouterChannelHelper) WaitForBindSuccess(timeout time.Duration) error {
	select {
	case <-helper.bindSuccesses:
		return nil
	case <-time.After(timeout):
		return errors.New("timed out waiting for a BindSuccess message")
	}
}

// WaitForDial returns the next Dial message the edge router sent for a bind. Each Dial message
// is answered with DialSuccess when it arrives.
func (helper *EdgeRouterChannelHelper) WaitForDial(timeout time.Duration) (*channel.Message, error) {
	select {
	case msg := <-helper.dials:
		return msg, nil
	case <-time.After(timeout):
		return nil, errors.New("timed out waiting for a Dial message")
	}
}
