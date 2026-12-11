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

package handler_mgmt

import (
	"math/rand/v2"
	"time"

	"github.com/michaelquigley/pfxlog"
	"github.com/openziti/channel/v5"
	"github.com/openziti/channel/v5/protobufs"
	"github.com/openziti/ziti/v2/common/pb/mgmt_pb"
	"github.com/sirupsen/logrus"
	"google.golang.org/protobuf/proto"
)

// DefaultCallerCheckInterval is how often a management channel connection's caller is rechecked
// when the fabric API binding doesn't set callerCheckInterval.
const DefaultCallerCheckInterval = 30 * time.Second

// MinCallerCheckInterval is the shortest callerCheckInterval the fabric API binding accepts.
const MinCallerCheckInterval = time.Second

const updateTokenSendTimeout = 5 * time.Second

// callerCheck keeps a management channel connection authorized. It applies UpdateTokenRequests,
// rechecks the caller every interval and when the access token expires, and closes the connection
// when an update is refused or a recheck fails. Rechecks run one at a time, so a slow one, such as
// one waiting on an external JWT signer's JWKS fetch, delays the close at expiry until it returns.
// That is rare and the extra time costs little, so expiry has no loop of its own.
type callerCheck struct {
	source   *CallerSource
	interval time.Duration
	updated  chan struct{}
	closed   chan struct{}
}

func newCallerCheck(source *CallerSource, interval time.Duration) *callerCheck {
	return &callerCheck{
		source:   source,
		interval: interval,
		updated:  make(chan struct{}, 1),
		closed:   make(chan struct{}),
	}
}

func (self *callerCheck) BindChannel(binding channel.Binding) error {
	channel.AddReceiveHandlers(binding, self)
	binding.AddCloseHandler(self)
	go self.run(binding.GetChannel())
	return nil
}

func (self *callerCheck) ContentType() int32 {
	return int32(mgmt_pb.ContentType_UpdateTokenRequestType)
}

// HandleReceive applies an UpdateTokenRequest on the read goroutine, so updates apply in the order
// they were sent.
func (self *callerCheck) HandleReceive(msg *channel.Message, ch channel.Channel) {
	request := &mgmt_pb.UpdateTokenRequest{}
	err := proto.Unmarshal(msg.Body, request)
	if err == nil {
		err = self.source.Update(request.Tokens)
	}
	if err != nil {
		self.log().WithError(err).Warn("closing the management channel: token update refused")
	} else {
		select {
		case self.updated <- struct{}{}:
		default:
		}
	}
	go self.reply(ch, msg, err)
}

func (self *callerCheck) HandleClose(channel.Channel) {
	close(self.closed)
}

// reply answers an UpdateTokenRequest with the outcome of applying it, closing the connection
// once a refusal is on the wire.
func (self *callerCheck) reply(ch channel.Channel, request *channel.Message, updateErr error) {
	response := &mgmt_pb.UpdateTokenResponse{Success: updateErr == nil}
	if updateErr != nil {
		response.Message = updateErr.Error()
	}
	envelope := protobufs.MarshalTyped(response).ReplyTo(request).WithTimeout(updateTokenSendTimeout)
	if err := envelope.SendAndWaitForWire(ch); err != nil {
		self.log().WithError(err).Error("failed to send token update response")
	}
	if updateErr != nil {
		self.close(ch)
	}
}

// run rechecks the caller until the connection closes, and closes it when a recheck fails.
func (self *callerCheck) run(ch channel.Channel) {
	timer := time.NewTimer(self.nextCheck())
	defer timer.Stop()

	for {
		select {
		case <-self.closed:
			return
		case <-self.updated:
		case <-timer.C:
			if _, err := self.source.Resolve(); err != nil {
				self.log().WithError(err).Info("closing the management channel: its caller is no longer authorized")
				self.close(ch)
				return
			}
		}
		timer.Reset(self.nextCheck())
	}
}

// nextCheck returns the time until the next recheck: the interval less up to a tenth of it, or
// until the access token expires if that is sooner.
func (self *callerCheck) nextCheck() time.Duration {
	delay := self.interval - rand.N(self.interval/10+1)
	if expiresAt := self.source.ExpiresAt(); !expiresAt.IsZero() {
		delay = min(delay, time.Until(expiresAt))
	}
	return delay
}

func (self *callerCheck) close(ch channel.Channel) {
	if err := ch.Close(); err != nil {
		self.log().WithError(err).Warn("failed to close the management channel")
	}
}

func (self *callerCheck) log() *logrus.Entry {
	return pfxlog.Logger().
		WithField("identityId", self.source.identityId).
		WithField("apiSessionId", self.source.apiSessionId)
}
