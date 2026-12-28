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
	"fmt"
	"sync/atomic"
	"time"

	"github.com/michaelquigley/pfxlog"
	"github.com/openziti/channel/v5"
	"github.com/openziti/channel/v5/protobufs"
	"github.com/openziti/sdk-golang/v2/ziti"
	"github.com/openziti/ziti/v2/common/handler_common"
	"github.com/openziti/ziti/v2/common/inspect"
	"github.com/openziti/ziti/v2/common/pb/ctrl_pb"
	"github.com/openziti/ziti/v2/common/pb/edge_ctrl_pb"
	"github.com/openziti/ziti/v2/controller/apierror"
	"github.com/openziti/ziti/v2/controller/command"
	routerEnv "github.com/openziti/ziti/v2/router/env"
	"github.com/openziti/ziti/v2/router/state"
	"github.com/openziti/ziti/v2/router/xgress_common"
	cmap "github.com/orcaman/concurrent-map/v2"
	"github.com/pkg/errors"
	"github.com/sirupsen/logrus"
	"google.golang.org/protobuf/proto"
)

// establishSettleTime is how long a newly created terminator waits before its first create
// attempt. Hosting starts as soon as a bind policy grants access, which can be before the
// edge router and service edge router policies that the controller also requires are in
// place. Config is usually applied in quick succession, so a short delay lets it settle and
// avoids a failed create followed by a multi-minute wait for the retry scan.
//
// It is intentionally a fixed value rather than a tunable knob: this is a stopgap until edge
// router and service edge router policy visibility lands in the router data model, at which
// point the router can tell it is not yet in a valid hosting situation and this delay can be
// removed entirely.
const establishSettleTime = 2 * time.Second

// establishSettleCheckInterval is how often the run loop re-checks terminators that are still
// inside their settle window. It bounds how long past establishSettleTime the first create
// attempt can be delayed.
const establishSettleCheckInterval = 500 * time.Millisecond

func newHostedServicesRegistry(env routerEnv.RouterEnv, stateManager state.Manager) *HostedServiceRegistry {
	result := &HostedServiceRegistry{
		terminators:  cmap.New[*tunnelTerminator](),
		events:       make(chan terminatorEvent),
		env:          env,
		stateManager: stateManager,
		triggerEvalC: make(chan struct{}, 1),
		establishSet: map[string]*tunnelTerminator{},
		deleteSet:    map[string]*tunnelTerminator{},
	}

	return result
}

type HostedServiceRegistry struct {
	terminators  cmap.ConcurrentMap[string, *tunnelTerminator]
	events       chan terminatorEvent
	env          routerEnv.RouterEnv
	stateManager state.Manager
	establishSet map[string]*tunnelTerminator
	deleteSet    map[string]*tunnelTerminator
	triggerEvalC chan struct{}

	// establishNotify wakes the run loop to re-check terminators still inside their settle
	// window. It is a shared nudge for the whole establish queue, not per-terminator state, and
	// is only touched from the run loop.
	establishNotify <-chan time.Time

	connectedToLeader atomic.Bool
	started           atomic.Bool

	reestablishRequired atomic.Bool
	reestablishRunning  atomic.Bool
}

type terminatorEvent interface {
	handle(registry *HostedServiceRegistry)
}

func (self *HostedServiceRegistry) Start() {
	if self.started.CompareAndSwap(false, true) {
		self.env.GetNetworkControllers().AddChangeListener(routerEnv.CtrlEventListenerFunc(self.NotifyOfCtrlChange))
		go self.run()
	}
}

func (self *HostedServiceRegistry) run() {
	terminatorIdCacheTicker := time.NewTicker(4 * time.Hour)
	defer terminatorIdCacheTicker.Stop()

	longQueueCheckTicker := time.NewTicker(time.Minute)
	defer longQueueCheckTicker.Stop()

	quickTick := time.NewTicker(10 * time.Millisecond)
	defer quickTick.Stop()

	for {
		var rateLimitedTick <-chan time.Time
		if self.env.GetCtrlRateLimiter().IsRateLimited() {
			rateLimitedTick = quickTick.C
		}

		select {
		case <-self.env.GetCloseNotify():
			return
		case event := <-self.events:
			event.handle(self)
		case <-longQueueCheckTicker.C:
			self.scanForRetries()
		case <-self.triggerEvalC:
		case <-rateLimitedTick:
		case <-terminatorIdCacheTicker.C:
			self.pruneTerminatorIdCache()
		case <-self.establishNotify:
			self.establishNotify = nil
		}

		// events should be quick to handle, so make sure we do all them before we
		// try the establish/delete queues
		allEventsHandled := false
		for !allEventsHandled {
			select {
			case event := <-self.events:
				event.handle(self)
			default:
				allEventsHandled = true
			}
		}

		if !self.env.GetCtrlRateLimiter().IsRateLimited() {
			self.evaluateEstablishQueue()
		}

		if !self.env.GetCtrlRateLimiter().IsRateLimited() {
			self.evaluateDeleteQueue()
		}
	}
}

func (self *HostedServiceRegistry) pruneTerminatorIdCache() {
	cache := self.env.GetRouterDataModel().GetTerminatorIdCache()

	var toRemove []string
	cache.IterCb(func(key string, v string) {
		if !self.terminators.Has(v) {
			toRemove = append(toRemove, key)
		}
	})

	for _, key := range toRemove {
		cache.Remove(key)
	}
}

func (self *HostedServiceRegistry) triggerEvaluates() {
	select {
	case self.triggerEvalC <- struct{}{}:
	default:
	}
}

func (self *HostedServiceRegistry) evaluateEstablishQueue() {
	for id, terminator := range self.establishSet {
		dequeue := func() {
			delete(self.establishSet, id)
		}

		log := logrus.
			WithField("terminatorId", terminator.id).
			WithField("state", terminator.state.Load())

		if terminator.state.Load() != xgress_common.TerminatorStateEstablishing {
			dequeue()
			continue
		}

		// only delays the first attempt; retries and re-establishes reuse the terminator,
		// so their createTime is already outside the settle window
		if settleDeadline := terminator.createTime.Add(establishSettleTime); settleDeadline.After(time.Now()) {
			if self.establishNotify == nil {
				self.establishNotify = time.After(establishSettleCheckInterval)
			}
			continue
		}

		label := fmt.Sprintf("establish terminator %s", terminator.id)
		rateLimitCtrl, err := self.env.GetCtrlRateLimiter().RunRateLimited(label)
		if err != nil {
			log.Info("rate limiter hit, waiting for a slot to open")
			return
		}

		if !terminator.operationActive.CompareAndSwap(false, true) && time.Since(terminator.lastAttempt) < xgress_common.EstablishmentTimeout {
			rateLimitCtrl.Failed()
			continue
		}

		log.Info("queuing terminator to send create")

		dequeue()
		// A re-attempt here means the previous attempt exceeded EstablishmentTimeout without
		// completing. Resolve its outstanding rate-limit control with Backoff so the stall is
		// signaled as congestion and its slot is reclaimed, rather than orphaning it.
		terminator.replaceRateLimitCallback(rateLimitCtrl)
		terminator.lastAttempt = time.Now()

		if err = self.establishTerminator(terminator); err != nil {
			log.WithError(err).Error("error establishing terminator")
			self.queueEstablishTerminatorSync(terminator)
			rateLimitCtrl.Failed()
			return // if we had an error it's because the channel was busy or a controller wasn't available
		}
	}
}

func (self *HostedServiceRegistry) evaluateDeleteQueue() {
	var deleteList []*tunnelTerminator

	for terminatorId, terminator := range self.deleteSet {
		// Leave the terminator queued until it is actually batched. The in-flight check below skips it
		// for now rather than discarding it, and dequeuing before that check would drop the delete
		// until the retry scan noticed it minutes later.
		if terminator.operationActive.Load() {
			if time.Since(terminator.lastAttempt) <= xgress_common.EstablishmentTimeout {
				// A create or an earlier remove is still outstanding. Sending the delete now would race
				// it, and the controller cannot tell an id that is gone from one whose create has not
				// applied yet, so it waits.
				continue
			}
			terminator.operationActive.Store(false) // presumed stuck, so stop waiting on it
		}

		delete(self.deleteSet, terminatorId)

		if terminator.state.Load() != xgress_common.TerminatorStateDeleting {
			continue
		}

		if current, exists := self.terminators.Get(terminatorId); exists && current != terminator {
			continue
		}

		logrus.
			WithField("terminatorId", terminator.id).
			WithField("state", terminator.state.Load()).
			Info("added terminator to batch delete")
		deleteList = append(deleteList, terminator)
		if len(deleteList) >= 50 {
			if !self.RemoveTerminatorsRateLimited(deleteList) {
				return
			}
			deleteList = nil
		}
	}

	if len(deleteList) != 0 {
		self.RemoveTerminatorsRateLimited(deleteList)
	}
}

func (self *HostedServiceRegistry) RemoveTerminatorsRateLimited(terminators []*tunnelTerminator) bool {
	if self.env.GetCtrlRateLimiter().IsRateLimited() {
		self.requeueForDeleteSync(terminators)
		return false
	}

	for _, terminator := range terminators {
		terminator.operationActive.Store(true)
	}

	err := self.env.GetRateLimiterPool().QueueOrError(func() {
		rateLimitCtrl, err := self.env.GetCtrlRateLimiter().RunRateLimited("remove terminator batch")
		if err != nil {
			pfxlog.Logger().Debug("rate limiter hit, waiting for a slot to open before doing sdk terminator deletes")

			for _, terminator := range terminators {
				pfxlog.Logger().WithError(err).WithField("terminatorId", terminator.id).
					Error("remove terminator failed")
				self.requeueRemoveTerminatorAsync(terminator)
			}
			return
		}

		var terminatorIds []string
		for _, terminator := range terminators {
			terminatorIds = append(terminatorIds, terminator.id)
		}

		if ctrlId, err := self.RemoveTerminators(terminatorIds); err != nil {
			// Backoff on anything meaning the controller couldn't keep up: an explicit rate-limit
			// rejection, or a timeout, whether that was waiting for send-queue room, for the wire,
			// or for the reply. Other errors say nothing about load, so they report Failed.
			if command.WasRateLimited(err) || channel.IsTimeout(err) {
				rateLimitCtrl.Backoff()
			} else {
				rateLimitCtrl.Failed()
			}

			for _, terminator := range terminators {
				pfxlog.Logger().WithError(err).WithField("terminatorId", terminator.id).
					WithField("ctrlId", ctrlId).
					Error("remove terminator failed")
				self.requeueRemoveTerminatorAsync(terminator)
			}
		} else {
			rateLimitCtrl.Success()
			for _, terminator := range terminators {
				pfxlog.Logger().WithField("terminatorId", terminator.id).
					WithField("ctrlId", ctrlId).
					Info("remove terminator succeeded")
				terminator.operationActive.Store(false)
				if !self.Remove(terminator, "controller delete success") {
					pfxlog.Logger().WithField("terminatorId", terminator.id).
						Error("terminator was replaced after being put into deleting state?!")
				}
			}
		}
	})

	if err != nil {
		pfxlog.Logger().WithError(err).Error("unable to queue remove terminators operation")
		self.requeueForDeleteSync(terminators)
		return false
	}

	return true
}

func (self *HostedServiceRegistry) requeueForDeleteSync(terminators []*tunnelTerminator) {
	for _, terminator := range terminators {
		existing, _ := self.terminators.Get(terminator.id)
		if existing == nil || existing == terminator { // make sure we're still the current terminator
			terminator.setState(xgress_common.TerminatorStateDeleting, "deleting")
			terminator.operationActive.Store(false)
			self.deleteSet[terminator.id] = terminator
		}
	}
}

func (self *HostedServiceRegistry) RemoveTerminators(terminatorIds []string) (string, error) {
	log := pfxlog.Logger()
	request := &ctrl_pb.RemoveTerminatorsRequest{
		TerminatorIds: terminatorIds,
	}

	ctrls := self.env.GetNetworkControllers()
	ctrlCh := ctrls.AnyValidCtrlChannel()
	if ctrlCh == nil {
		return "", errors.New("no controller available")
	}

	responseMsg, err := protobufs.MarshalTyped(request).WithTimeout(ctrls.DefaultRequestTimeout()).SendForReply(ctrlCh)
	if err != nil {
		return ctrlCh.Id(), fmt.Errorf("failed to send RemoveTerminatorsRequest message (%w)", err)
	}

	if responseMsg.ContentType != channel.ContentTypeResultType {
		return ctrlCh.Id(), fmt.Errorf("failure deleting terminators (unexpected response content type: %d)", responseMsg.ContentType)
	}

	result := channel.UnmarshalResult(responseMsg)
	if result.Success {
		return ctrlCh.Id(), nil
	}

	if handler_common.WasRateLimited(responseMsg) {
		log.Errorf("failure removing terminators (%v)", result.Message)
		return ctrlCh.Id(), apierror.NewTooManyUpdatesError()
	}

	return ctrlCh.Id(), fmt.Errorf("failure deleting terminators (%s)", result.Message)
}

type queueEstablishTerminator struct {
	terminator *tunnelTerminator
}

func (self *queueEstablishTerminator) handle(registry *HostedServiceRegistry) {
	registry.queueEstablishTerminatorSync(self.terminator)
}

type requeueRemoveTerminator struct {
	terminator *tunnelTerminator
}

func (self *requeueRemoveTerminator) handle(registry *HostedServiceRegistry) {
	registry.requeueRemoveTerminatorSync(self.terminator)
}

type queueRemoveTerminator struct {
	terminator *tunnelTerminator
	reason     string
}

func (self *queueRemoveTerminator) handle(registry *HostedServiceRegistry) {
	registry.queueRemoveTerminatorSync(self.terminator, self.reason)
}

func (self *HostedServiceRegistry) EstablishTerminator(terminator *tunnelTerminator) {
	self.terminators.Set(terminator.id, terminator)
	self.queueEstablishTerminatorAsync(terminator)
}

func (self *HostedServiceRegistry) queue(event terminatorEvent) {
	select {
	case self.events <- event:
	case <-self.env.GetCloseNotify():
		pfxlog.Logger().Error("unable to queue terminator event, hosted service registry has been shutdown")
	}
}

func (self *HostedServiceRegistry) queueEstablishTerminatorSync(terminator *tunnelTerminator) {
	if terminator.IsEstablishing() {
		terminator.operationActive.Store(false)
		self.establishSet[terminator.id] = terminator
	}
}

func (self *HostedServiceRegistry) queueEstablishTerminatorAsync(terminator *tunnelTerminator) {
	self.queue(&queueEstablishTerminator{
		terminator: terminator,
	})
}

func (self *HostedServiceRegistry) queueRemoveTerminatorAsync(terminator *tunnelTerminator, reason string) {
	self.queue(&queueRemoveTerminator{
		terminator: terminator,
		reason:     reason,
	})
}

func (self *HostedServiceRegistry) requeueRemoveTerminatorAsync(terminator *tunnelTerminator) {
	self.queue(&requeueRemoveTerminator{
		terminator: terminator,
	})
}

func (self *HostedServiceRegistry) requeueRemoveTerminatorSync(terminator *tunnelTerminator) {
	existing, _ := self.terminators.Get(terminator.id)
	if existing == nil || existing == terminator && terminator.state.Load() == xgress_common.TerminatorStateDeleting { // make sure we're still the current terminator
		terminator.operationActive.Store(false)
		self.deleteSet[terminator.id] = terminator
	}
}

func (self *HostedServiceRegistry) queueRemoveTerminatorSync(terminator *tunnelTerminator, reason string) {
	existing, _ := self.terminators.Get(terminator.id)
	if existing == nil || existing == terminator { // make sure we're still the current terminator
		self.queueRemoveTerminatorUnchecked(terminator, reason)
	}
}

func (self *HostedServiceRegistry) queueRemoveTerminatorUnchecked(terminator *tunnelTerminator, reason string) {
	terminator.setState(xgress_common.TerminatorStateDeleting, reason)
	// operationActive is deliberately left as it is. These callers close a terminator for reasons of
	// their own, and a create may still be outstanding; clearing it here would let the delete be sent
	// while that create is in flight. evaluateDeleteQueue waits for it, with its own timeout.
	self.deleteSet[terminator.id] = terminator
}

func (self *HostedServiceRegistry) markEstablished(terminator *tunnelTerminator, reason string) {
	self.queue(&markEstablishedEvent{
		terminator: terminator,
		reason:     reason,
	})
}

func (self *HostedServiceRegistry) scanForRetries() {
	var retryList []*tunnelTerminator

	self.terminators.IterCb(func(_ string, terminator *tunnelTerminator) {
		currentState := terminator.state.Load()
		if currentState.IsWorkRequired() && time.Since(terminator.lastAttempt) > 2*time.Minute {
			retryList = append(retryList, terminator)
		}
	})

	for _, terminator := range retryList {
		currentState := terminator.state.Load()
		if currentState == xgress_common.TerminatorStateEstablishing {
			self.queueEstablishTerminatorSync(terminator)
		} else if currentState == xgress_common.TerminatorStateDeleting {
			self.requeueRemoveTerminatorSync(terminator)
		}
	}
}

func (self *HostedServiceRegistry) Get(terminatorId string) (*tunnelTerminator, bool) {
	return self.terminators.Get(terminatorId)
}

func (self *HostedServiceRegistry) Remove(terminator *tunnelTerminator, reason string) bool {
	removed := self.terminators.RemoveCb(terminator.id, func(key string, v *tunnelTerminator, exists bool) bool {
		return v == terminator
	})
	if removed {
		pfxlog.Logger().WithField("terminatorId", terminator.id).
			WithField("reason", reason).
			Info("terminator removed from router set")
	}
	return removed
}

func (self *HostedServiceRegistry) establishTerminator(terminator *tunnelTerminator) error {
	// An attempt that overran EstablishmentTimeout may still be unanswered; it is superseded by this one.
	terminator.clearCreateRequest()

	start := time.Now().UnixMilli()
	log := pfxlog.Logger().
		WithField("routerId", self.env.GetRouterId().Token).
		WithField("service", terminator.context.ServiceName()).
		WithField("terminatorId", terminator.id)

	cost, listenPrecedence := terminator.getCostAndPrecedence()
	precedence := edge_ctrl_pb.TerminatorPrecedence_Default
	if listenPrecedence == ziti.PrecedenceRequired {
		precedence = edge_ctrl_pb.TerminatorPrecedence_Required
	} else if listenPrecedence == ziti.PrecedenceFailed {
		precedence = edge_ctrl_pb.TerminatorPrecedence_Failed
	}

	request := &edge_ctrl_pb.CreateTunnelTerminatorRequestV2{
		ServiceId:  terminator.context.ServiceId(),
		Address:    terminator.id,
		Cost:       uint32(cost),
		Precedence: precedence,
		InstanceId: terminator.context.ListenOptions().Identity,
		StartTime:  start,
	}

	ctrlCh := self.env.GetNetworkControllers().GetModelUpdateCtrlChannel()

	if ctrlCh == nil {
		errStr := "no controller available, cannot create terminator"
		log.Error(errStr)
		return errors.New(errStr)
	}

	log = log.WithField("ctrlId", ctrlCh.Id())

	e2eeOffer, err := terminator.getE2EEOffer(self.env, self.stateManager)
	if err != nil {
		return err
	}
	request.PeerData = map[uint32][]byte{}
	applyE2EEOffer(e2eeOffer, request.PeerData)

	log.Info("sending create tunnel terminator v2 request")

	// Sent as an explicit message rather than through protobufs.MarshalTyped so it can be wrapped in a
	// createRequestSendable, which records the attempt as the sequence is assigned.
	body, err := proto.Marshal(request)
	if err != nil {
		return err
	}

	msg := channel.NewMessage(request.GetContentType(), body)
	queued, err := ctrlCh.TrySend(&createRequestSendable{
		Message:    msg,
		terminator: terminator,
		ctrlId:     ctrlCh.Id(),
	})
	if err != nil || !queued {
		// The sequence, and with it the attempt, was recorded before the send failed.
		terminator.clearCreateRequest()
		if err != nil {
			return err
		}
		return errors.New("channel too busy")
	}
	return nil
}

// createRequestSendable records a create terminator request as the outstanding attempt at the moment
// the sender assigns its sequence, which is before the message can reach the tx goroutine. Recording
// after TrySend returns would leave a window in which the response arrives first and is read as
// answering an attempt that is not yet known.
type createRequestSendable struct {
	*channel.Message
	terminator *tunnelTerminator
	ctrlId     string
}

var _ channel.Sendable = (*createRequestSendable)(nil)

func (self *createRequestSendable) SetSequence(seq int32) {
	self.Message.SetSequence(seq)
	self.terminator.noteCreateRequestSent(self.ctrlId, seq)
}

func (self *HostedServiceRegistry) HandleCreateTerminatorResponse(msg *channel.Message, ch channel.Channel) {
	defer self.triggerEvaluates()

	log := pfxlog.Logger().WithField("routerId", self.env.GetRouterId().Token)

	response := &edge_ctrl_pb.CreateTunnelTerminatorResponseV2{}

	if err := proto.Unmarshal(msg.Body, response); err != nil {
		log.WithError(err).Error("error unmarshalling create terminator v2 response")
		return
	}

	log = log.WithField("terminatorId", response.TerminatorId)

	terminator, found := self.Get(response.TerminatorId)
	if !found {
		log.Error("no terminator found for id")
		return
	}

	log = log.WithField("lifetime", time.Since(terminator.createTime))

	// Attempts overlap once one overruns EstablishmentTimeout, and they all carry the same terminator
	// id, so the response is matched to an attempt by reply sequence rather than by id.
	if !terminator.resolveCreateRequest(ch.Id(), msg.ReplyFor()) {
		log.Info("create response answers a superseded attempt; a later create is still outstanding")
	}

	if response.Result == edge_ctrl_pb.CreateTerminatorResult_FailedBusy {
		log.Info("controller too busy to handle create terminator, retrying later")
		if rateLimitCallback := terminator.GetAndClearRateLimitCallback(); rateLimitCallback != nil {
			rateLimitCallback.Backoff()
		}
		self.queueEstablishTerminatorAsync(terminator)
		return
	}

	if response.Result != edge_ctrl_pb.CreateTerminatorResult_Success {
		if rateLimitCallback := terminator.GetAndClearRateLimitCallback(); rateLimitCallback != nil {
			rateLimitCallback.Success()
		}

		// Logged at Warn, not Error: the rejection is recoverable and retried by the periodic
		// scan, so a persistent misconfiguration (e.g. a missing edge router policy) on an ER/T
		// hosting many services would otherwise emit an endless per-service Error stream.
		log.WithField("service", terminator.context.ServiceName()).
			WithField("result", response.Result.String()).
			WithField("errorCode", response.ErrorCode).
			WithField("error", response.Msg).
			Warn("controller rejected create terminator, will retry on the next scan (in 2-3 minutes)")

		terminator.endOperationIfIdle()
		return
	}

	if response.StartTime > 0 {
		elapsedTime := time.Since(time.UnixMilli(response.StartTime))
		self.env.GetMetricsRegistry().Timer("xgress_edge_tunnel.terminator.create_timer").Update(elapsedTime)
	}

	self.markEstablished(terminator, "create notification received")
}

func (self *HostedServiceRegistry) TryReestablish() {
	self.reestablishRequired.Store(true)

	if self.reestablishRunning.CompareAndSwap(false, true) {
		go self.HandleReestablish()
	}
}

func (self *HostedServiceRegistry) HandleReestablish() {
	defer func() {
		// Release the marker
		self.reestablishRunning.Store(false)
	}()

	for {
		if !self.reestablishRequired.Load() {
			return
		}

		pfxlog.Logger().Info("control channel reconnected, re-establishing hosted services")

		time.Sleep(1 * time.Second) // If there are multiple notifications, let them settle
		self.reestablishRequired.Store(false)

		var reestablishList []*tunnelTerminator
		self.terminators.IterCb(func(_ string, terminator *tunnelTerminator) {
			if terminator.updateState(xgress_common.TerminatorStateEstablished, xgress_common.TerminatorStateEstablishing, "reconnecting") {
				reestablishList = append(reestablishList, terminator)
			}
		})

		if len(reestablishList) == 0 {
			return
		}

		// wait for verify terminator events to come in
		time.Sleep(10 * time.Second)

		for _, terminator := range reestablishList {
			if terminator.state.Load() == xgress_common.TerminatorStateEstablishing {
				self.queueEstablishTerminatorAsync(terminator)
			}
		}
	}
}

func (self *HostedServiceRegistry) NotifyOfCtrlChange(event routerEnv.CtrlEvent) {
	// only re-establish after we lose connection to the leader
	if event.Type == routerEnv.ControllerDisconnected && !self.env.GetNetworkControllers().IsLeaderConnected() {
		self.connectedToLeader.Store(false)
	} else if self.env.GetNetworkControllers().IsLeaderConnected() {
		if !self.connectedToLeader.Load() {
			self.TryReestablish()
			self.connectedToLeader.Store(true)
		}
	} else if event.Type == routerEnv.ControllerReconnected {
		if !self.connectedToLeader.Load() {
			self.TryReestablish()
		}
	}
}

func (self *HostedServiceRegistry) Inspect() *inspect.ErtTerminatorInspectResult {
	var entries []*inspect.ErtTerminatorInspectDetail
	self.terminators.IterCb(func(key string, terminator *tunnelTerminator) {
		cost, precedence := terminator.getCostAndPrecedence()
		detail := &inspect.ErtTerminatorInspectDetail{
			Key:             key,
			Id:              terminator.id,
			State:           terminator.state.Load().String(),
			Instance:        terminator.context.ListenOptions().Identity,
			Cost:            cost,
			Precedence:      precedence.String(),
			OperationActive: terminator.operationActive.Load(),
			CreateTime:      terminator.createTime.Format("2006-01-02 15:04:05"),
			LastAttempt:     terminator.lastAttempt.Format("2006-01-02 15:04:05"),
		}
		entries = append(entries, detail)
	})

	result := &inspect.ErtTerminatorInspectResult{
		Entries: entries,
	}

	return result
}

type markEstablishedEvent struct {
	terminator *tunnelTerminator
	reason     string
}

func (self *markEstablishedEvent) handle(registry *HostedServiceRegistry) {
	log := pfxlog.Logger().
		WithField("routerId", registry.env.GetRouterId().Token).
		WithField("terminatorId", self.terminator.id).
		WithField("lifetime", time.Since(self.terminator.createTime))

	// Congestion signaling is about the create we last sent, so it times this attempt
	// (lastAttempt), not the terminator's lifetime (createTime): a reconnect re-establishes a
	// long-lived terminator without resetting createTime, so createTime would flag every
	// reconnect as slow and back off during recovery.
	self.terminator.resolveRateLimitCallback(time.Since(self.terminator.lastAttempt))

	if !self.terminator.updateState(xgress_common.TerminatorStateEstablishing, xgress_common.TerminatorStateEstablished, self.reason) {
		log.Info("received additional terminator created notification")
	} else {
		log.Info("terminator established")
	}

	// This event also fires for a reply to a superseded create and for a controller validation
	// message, either of which can arrive while a later create is still in flight.
	self.terminator.endOperationIfIdle()
}
