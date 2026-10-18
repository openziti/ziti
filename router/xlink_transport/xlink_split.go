/*
	(c) Copyright NetFoundry Inc.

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

package xlink_transport

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/michaelquigley/pfxlog"
	"github.com/openziti/channel/v5"
	"github.com/openziti/foundation/v2/concurrenz"
	"github.com/openziti/metrics"
	"github.com/openziti/sdk-golang/v2/xgress"
	"github.com/openziti/ziti/v2/common/inspect"
	"github.com/openziti/ziti/v2/common/pb/ctrl_pb"
	"github.com/openziti/ziti/v2/router/xlink"
	"github.com/pkg/errors"
)

type splitImpl struct {
	id string
	// payloadCh and ackCh are each bound once, and are held atomically rather than under lock because
	// the two arrive independently: the link exists, and is readable, while only one of them is set.
	// Readers include the link registry's event loop, which must not block, and lock is held across
	// channel binding.
	payloadCh     concurrenz.AtomicValue[channel.Channel]
	ackCh         concurrenz.AtomicValue[channel.Channel]
	routerId      string
	routerVersion string
	linkProtocol  string
	dialAddress   string
	// linkKey is the structured identity of this link, captured at
	// establishment. Key() returns its canonical string form (the
	// registry map key); individual components are used by the
	// stale-link check to compare against the current configuration.
	linkKey      xlink.LinkKey
	closed       atomic.Bool
	faultsSent   atomic.Bool
	dialed       bool
	iteration    uint32
	dupsRejected uint32
	lock         sync.Mutex
	heartbeatControl

	droppedMsgMeter    metrics.Meter
	droppedXgMsgMeter  metrics.Meter
	droppedRtxMsgMeter metrics.Meter
	droppedFwdMsgMeter metrics.Meter
}

func (self *splitImpl) Id() string {
	return self.id
}

func (self *splitImpl) Key() string {
	return self.linkKey.String()
}

func (self *splitImpl) Iteration() uint32 {
	return self.iteration
}

func (self *splitImpl) GetDestinationType() string {
	return "link"
}

func (self *splitImpl) Init(metricsRegistry metrics.Registry) error {
	if self.droppedMsgMeter == nil {
		self.droppedMsgMeter = metricsRegistry.Meter("link.dropped_msgs:" + self.id)
		self.droppedXgMsgMeter = metricsRegistry.Meter("link.dropped_xg_msgs:" + self.id)
		self.droppedRtxMsgMeter = metricsRegistry.Meter("link.dropped_rtx_msgs:" + self.id)
		self.droppedFwdMsgMeter = metricsRegistry.Meter("link.dropped_fwd_msgs:" + self.id)
	}
	return nil
}

func (self *splitImpl) syncInit(f func() error) error {
	self.lock.Lock()
	defer self.lock.Unlock()
	return f()
}

func (self *splitImpl) SendPayload(msg *xgress.Payload, timeout time.Duration, payloadType xgress.PayloadType) error {
	if timeout == 0 {
		sent, err := self.payloadCh.Load().TrySend(msg.Marshall())
		if err == nil && !sent {
			pfxlog.Logger().WithField("circuitId", msg.CircuitId).Info("dropped payload")
			self.droppedMsgMeter.Mark(1)
			if payloadType == xgress.PayloadTypeXg {
				self.droppedXgMsgMeter.Mark(1)
			} else if payloadType == xgress.PayloadTypeRtx {
				self.droppedRtxMsgMeter.Mark(1)
			} else if payloadType == xgress.PayloadTypeFwd {
				self.droppedFwdMsgMeter.Mark(1)
			}
		}
		return err
	}

	return msg.Marshall().WithTimeout(timeout).Send(self.payloadCh.Load())
}

func (self *splitImpl) SendAcknowledgement(msg *xgress.Acknowledgement) error {
	sent, err := self.ackCh.Load().TrySend(msg.Marshall())
	if err == nil && !sent {
		self.droppedMsgMeter.Mark(1)
	}
	return err
}

func (self *splitImpl) SendControl(msg *xgress.Control) error {
	sent, err := self.payloadCh.Load().TrySend(msg.Marshall())
	if err == nil && !sent {
		self.droppedMsgMeter.Mark(1)
	}
	return err
}

func (self *splitImpl) CloseNotified() error {
	self.faultsSent.Store(true)
	return self.Close()
}

func (self *splitImpl) AreFaultsSent() bool {
	return self.faultsSent.Load()
}

// disposeMetrics releases every metric registered in Init. Keep this in sync
// with Init: a meter left out stays registered, and reported under a closed
// link's id, until the link registry's metric GC finds it orphaned. Call it once
// per instance, as CloseOnce does: a replacement link with the same id shares
// these meters by name, and a second release takes its reference.
func (self *splitImpl) disposeMetrics() {
	if self.droppedMsgMeter != nil {
		self.droppedMsgMeter.Dispose()
		self.droppedXgMsgMeter.Dispose()
		self.droppedRtxMsgMeter.Dispose()
		self.droppedFwdMsgMeter.Dispose()
	}
}

func (self *splitImpl) Close() error {
	self.lock.Lock()
	defer self.lock.Unlock()

	var err, err2 error
	if ch := self.payloadCh.Load(); ch != nil {
		err = ch.Close()
	}

	if ch := self.ackCh.Load(); ch != nil {
		err2 = ch.Close()
	}
	if err == nil {
		return err2
	}
	if err2 == nil {
		return err
	}
	return errors.Errorf("multiple failures while closing transport link (%v) (%v)", err, err2)
}

func (self *splitImpl) DestinationId() string {
	return self.routerId
}

func (self *splitImpl) DestVersion() string {
	return self.routerVersion
}

func (self *splitImpl) LinkProtocol() string {
	return self.linkProtocol
}

func (self *splitImpl) DialAddress() string {
	return self.dialAddress
}

func (self *splitImpl) LinkKey() xlink.LinkKey {
	return self.linkKey
}

func (self *splitImpl) CloseOnce(f func()) {
	if self.closed.CompareAndSwap(false, true) {
		self.disposeMetrics()
		f()
	}
}

// IsClosed reports whether either channel of the link has closed. A channel that is not yet bound counts as
// open: the listener side sets the two independently as each binds, so a link is briefly half-built, and
// Close skips a nil channel for the same reason.
func (self *splitImpl) IsClosed() bool {
	if ch := self.payloadCh.Load(); ch != nil && ch.IsClosed() {
		return true
	}
	if ch := self.ackCh.Load(); ch != nil && ch.IsClosed() {
		return true
	}
	return false
}

func (self *splitImpl) IsDialed() bool {
	return self.dialed
}

func (self *splitImpl) InspectCircuit(detail *xgress.CircuitInspectDetail) {
	detail.AddRelatedEntity("link", self.id, self.InspectLink())
}

func (self *splitImpl) InspectLink() *inspect.LinkInspectDetail {
	result := GetLinkInspectDetail(self)
	result.Split = true
	result.Underlays = map[string]int{
		"ack":     1,
		"payload": 1,
	}
	return result
}

func (self *splitImpl) GetLinkConnState() *ctrl_pb.LinkConnState {
	ackLocalAddr := self.ackCh.Load().Underlay().GetLocalAddr()
	ackRemoteAddr := self.ackCh.Load().Underlay().GetRemoteAddr()

	plLocalAddr := self.payloadCh.Load().Underlay().GetLocalAddr()
	plRemoteAddr := self.payloadCh.Load().Underlay().GetRemoteAddr()

	return &ctrl_pb.LinkConnState{
		StateIteration: 1,
		Conns: []*ctrl_pb.LinkConn{
			{
				Type:       "ack",
				LocalAddr:  ackLocalAddr.Network() + ":" + ackLocalAddr.String(),
				RemoteAddr: ackRemoteAddr.Network() + ":" + ackRemoteAddr.String(),
			},
			{
				Type:       "payload",
				LocalAddr:  plLocalAddr.Network() + ":" + plLocalAddr.String(),
				RemoteAddr: plRemoteAddr.Network() + ":" + plRemoteAddr.String(),
			},
		},
	}
}

func (self *splitImpl) DuplicatesRejected() uint32 {
	return atomic.AddUint32(&self.dupsRejected, 1)
}
