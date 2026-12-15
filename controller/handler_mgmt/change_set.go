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
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-openapi/strfmt"
	"github.com/michaelquigley/pfxlog"
	"github.com/openziti/channel/v5"
	"github.com/openziti/channel/v5/protobufs"
	"github.com/openziti/edge-api/rest_model"
	"github.com/openziti/foundation/v2/errorz"
	"github.com/openziti/ziti/v2/common/eid"
	"github.com/openziti/ziti/v2/common/pb/mgmt_pb"
	"github.com/openziti/ziti/v2/controller/apierror"
	"github.com/openziti/ziti/v2/controller/changeset"
	"github.com/openziti/ziti/v2/controller/command"
	"github.com/openziti/ziti/v2/controller/env"
	"github.com/openziti/ziti/v2/controller/models"
	"github.com/openziti/ziti/v2/controller/response"
	"github.com/sirupsen/logrus"
	"google.golang.org/protobuf/proto"
)

// changeSetSendTimeout bounds every send the change set handlers make.
const changeSetSendTimeout = 5 * time.Second

// newChangeSetBindHandler registers the change set handlers of one management channel
// connection, whose caller is resolved from source for each change set. At most one change set
// is open per connection; the ones open are counted on bind.
func newChangeSetBindHandler(bind *BindHandler, source *CallerSource) channel.BindHandler {
	return channel.BindHandlerF(func(binding channel.Binding) error {
		h := &changeSetHandler{ae: bind.env, openCount: &bind.openChangeSets.count, source: source}
		binding.AddReceiveHandlerF(int32(mgmt_pb.ContentType_StartChangeSetRequestType), h.handleStart)
		binding.AddReceiveHandlerF(int32(mgmt_pb.ContentType_ChangeSetChangeType), h.handleChange)
		binding.AddReceiveHandlerF(int32(mgmt_pb.ContentType_CompleteChangeSetRequestType), h.handleComplete)
		binding.AddReceiveHandlerF(int32(mgmt_pb.ContentType_AbortChangeSetRequestType), h.handleAbort)
		binding.AddCloseHandler(h)
		return nil
	})
}

// changeSetHandler is one connection's change set state. Its receive handlers run inline on the
// channel's read goroutine, which is what keeps the changes in wire order; nothing is sent from
// that goroutine. The caller is resolved afresh when a change set starts and again before it
// dispatches, so a session that has expired or lost admission since the upgrade cannot write.
type changeSetHandler struct {
	ae        *env.AppEnv
	openCount *atomic.Int64
	source    *CallerSource
	mu        sync.Mutex
	open      *openChangeSet
	// closing is set once the handler has decided to close the connection; nothing opens after it
	closing bool
}

// openChangeSet is the change set open on a connection. Once aborted, builder is nil and err is
// what the abort was reported with; the entry stays until the client completes, aborts or starts
// over, so a Complete already in flight gets the same error.
type openChangeSet struct {
	id           string
	builder      *changeset.Builder
	received     uint32
	bodySize     int64
	lastActivity time.Time
	timer        *time.Timer
	err          error
}

func (cs *openChangeSet) aborted() bool {
	return cs.err != nil
}

func (h *changeSetHandler) log(ch channel.Channel) *logrus.Entry {
	return pfxlog.ContextLogger(ch.Label()).WithField("identityId", h.source.identityId)
}

// handleStart resolves the caller and opens a change set inline, on the read goroutine. Resolving
// can wait on a key fetch for an external signer, bounded by the fetch timeout; that stalls only
// this connection, whose client is waiting on the reply anyway.
func (h *changeSetHandler) handleStart(msg *channel.Message, ch channel.Channel) {
	request := &mgmt_pb.StartChangeSetRequest{}
	if err := proto.Unmarshal(msg.Body, request); err != nil {
		h.closeUndecodable(ch, msg, err, startReply(msg, "", apierror.NewCouldNotParseBody(err)))
		return
	}
	caller, err := h.source.Resolve()
	if err != nil {
		h.sendAndClose(ch, startReply(msg, "", err))
		return
	}
	id, err := h.start(ch, caller, request.TraceId)
	h.send(ch, startReply(msg, id, err))
}

// start opens a change set for caller and returns its id. An aborted change set still on the
// connection is replaced; one still open is an error, as is a connection closed or closing.
func (h *changeSetHandler) start(ch channel.Channel, caller *Caller, traceId string) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	// HandleClose discards under h.mu, so a close after this check still discards what opens here
	if h.closing || ch.IsClosed() {
		return "", channel.ClosedError{}
	}
	if h.open != nil && !h.open.aborted() {
		return "", errorz.NewFieldApiError(&errorz.FieldError{
			Reason:     "a change set is already open on this connection",
			FieldName:  "changeSetId",
			FieldValue: h.open.id,
		})
	}
	h.discardLocked()

	cs := &openChangeSet{
		id:           eid.New(),
		builder:      changeset.NewBuilder(h.ae, h.ae.ChangeSetRegistry, caller, caller.newChangeContext(traceId)),
		lastActivity: time.Now(),
	}
	idleTimeout := h.ae.GetChangeSetConfig().IdleTimeout
	cs.timer = time.AfterFunc(idleTimeout, func() { h.idle(ch, cs, idleTimeout) })
	h.open = cs
	h.openCount.Add(1)
	h.log(ch).WithField("changeSetId", cs.id).Debug("change set started")
	return cs.id, nil
}

// handleChange parses, validates and collects one change inline, on the read goroutine. That is
// deliberate: changes must be collected in wire order, and a server slower than its client slows
// the client through the connection itself. A failure aborts the change set and is reported off
// this goroutine.
func (h *changeSetHandler) handleChange(msg *channel.Message, ch channel.Channel) {
	request := &mgmt_pb.ChangeSetChange{}
	if err := proto.Unmarshal(msg.Body, request); err != nil {
		h.closeUndecodable(ch, msg, err, nil)
		return
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	cs := h.open
	if cs == nil || cs.id != request.ChangeSetId {
		// the id the client sent is bounded only by the read limit, so the open one is logged instead
		log := h.log(ch)
		if cs != nil {
			log = log.WithField("openChangeSetId", cs.id)
		}
		log.Warn("dropping a change for a change set that is not open on this connection")
		return
	}
	if cs.aborted() {
		return
	}
	cs.lastActivity = time.Now()

	index := int(cs.received)
	cs.received++
	if err := h.add(cs, index, request.Change); err != nil {
		h.abortLocked(ch, cs, err)
	}
}

// add validates one change the way the HTTP endpoint's request binding does and hands it to the
// builder. A failure before the builder sees the change is attributed to the change here; the
// builder attributes its own.
func (h *changeSetHandler) add(cs *openChangeSet, index int, body []byte) error {
	cs.bodySize += int64(len(body))
	if cs.bodySize > h.ae.GetChangeSetConfig().MaxBodySize {
		return command.NewChangeSetError(index, "", apierror.NewRequestEntityTooLarge(), nil)
	}

	restChange := &rest_model.ChangeSetChange{}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if err := decoder.Decode(restChange); err != nil {
		return command.NewChangeSetError(index, "", apierror.NewCouldNotParseBody(apierror.GetJsonParseError(err, body)), nil)
	}
	if err := restChange.Validate(strfmt.Default); err != nil {
		return command.NewChangeSetError(index, restChange.ReferenceID, errorz.NewCouldNotValidate(err), nil)
	}
	if err := restChange.ContextValidate(context.Background(), strfmt.Default); err != nil {
		return command.NewChangeSetError(index, restChange.ReferenceID, errorz.NewCouldNotValidate(err), nil)
	}

	c, err := changeset.ChangeFromRestModel(restChange)
	if err != nil {
		return command.NewChangeSetError(index, restChange.ReferenceID, err, nil)
	}
	return cs.builder.Add(c)
}

func (h *changeSetHandler) handleComplete(msg *channel.Message, ch channel.Channel) {
	request := &mgmt_pb.CompleteChangeSetRequest{}
	if err := proto.Unmarshal(msg.Body, request); err != nil {
		h.closeUndecodable(ch, msg, err, completeReply(msg, "", nil, apierror.NewCouldNotParseBody(err)))
		return
	}

	builder, err := h.claim(request.ChangeSetId, request.ChangeCount)
	if err != nil {
		h.send(ch, completeReply(msg, request.ChangeSetId, nil, err))
		return
	}

	// the dispatch waits on raft, so it runs off the read goroutine; the change set is already
	// off the connection, so nothing that arrives after this message can touch it. The caller is
	// resolved again first: the change set may have been open for a while, and a session that
	// died, lost admission or lost a permission in the meantime must not commit it.
	go func() {
		caller, err := h.source.Resolve()
		if err != nil {
			builder.Abort()
			h.sendAndClose(ch, completeReply(msg, request.ChangeSetId, nil, err))
			return
		}
		results, err := builder.Complete(caller)
		h.send(ch, completeReply(msg, request.ChangeSetId, results, err))
	}()
}

// claim takes the open change set with the given id off the connection and returns its builder,
// ready to complete, or the error the change set ends with: not open, already aborted, or a
// declared count that disagrees with the changes received.
func (h *changeSetHandler) claim(id string, count uint32) (*changeset.Builder, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	cs := h.open
	if cs == nil || cs.id != id {
		return nil, errorz.NewFieldApiError(&errorz.FieldError{
			Reason:     "no change set with this id is open on this connection",
			FieldName:  "changeSetId",
			FieldValue: id,
		})
	}
	h.open = nil
	cs.timer.Stop()
	if cs.aborted() {
		return nil, cs.err
	}
	h.openCount.Add(-1)
	if cs.received != count {
		cs.builder.Abort()
		return nil, errorz.NewFieldApiError(&errorz.FieldError{
			Reason:     fmt.Sprintf("%d changes were received, %d were declared", cs.received, count),
			FieldName:  "changeCount",
			FieldValue: count,
		})
	}
	return cs.builder, nil
}

func (h *changeSetHandler) handleAbort(msg *channel.Message, ch channel.Channel) {
	request := &mgmt_pb.AbortChangeSetRequest{}
	if err := proto.Unmarshal(msg.Body, request); err != nil {
		h.closeUndecodable(ch, msg, err, nil)
		return
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	if h.open != nil && h.open.id == request.ChangeSetId {
		h.discardLocked()
		h.log(ch).WithField("changeSetId", request.ChangeSetId).Debug("change set aborted by the client")
	}
}

// closeUndecodable ends a connection that sent a change set message whose body does not decode.
// The open change set is discarded and the connection marked closing inline, so no message read
// after this one can complete or open one; then reply, if not nil, is sent and the connection
// closed.
func (h *changeSetHandler) closeUndecodable(ch channel.Channel, msg *channel.Message, err error, reply channel.Envelope) {
	h.mu.Lock()
	h.discardLocked()
	h.closing = true
	h.mu.Unlock()
	h.log(ch).WithError(err).WithField("contentType", msg.ContentType).Warn("closing the connection: a change set message could not be decoded")
	h.sendAndClose(ch, reply)
}

// HandleClose discards whatever is open. It runs under the channel's lock, so the work, which
// waits on the handler's lock, runs on its own goroutine.
func (h *changeSetHandler) HandleClose(channel.Channel) {
	go func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.discardLocked()
	}()
}

// idle runs when cs's idle timer fires. A message since the timer was armed re-arms it for the
// remainder; cs is compared with the open change set under the lock, so a callback that starts
// after cs was completed, aborted or replaced does nothing.
func (h *changeSetHandler) idle(ch channel.Channel, cs *openChangeSet, timeout time.Duration) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if h.open != cs || cs.aborted() {
		return
	}
	if remaining := timeout - time.Since(cs.lastActivity); remaining > 0 {
		cs.timer.Reset(remaining)
		return
	}
	h.abortLocked(ch, cs, errorz.NewFieldApiError(&errorz.FieldError{
		Reason:     fmt.Sprintf("no message received for %v, the change set was discarded", timeout),
		FieldName:  "changeSetId",
		FieldValue: cs.id,
	}))
}

// abortLocked discards cs's builder, keeps err for a Complete in flight and notifies the client.
func (h *changeSetHandler) abortLocked(ch channel.Channel, cs *openChangeSet, err error) {
	cs.err = err
	cs.timer.Stop()
	if cs.builder != nil {
		cs.builder.Abort()
		cs.builder = nil
		h.openCount.Add(-1)
	}
	h.log(ch).WithField("changeSetId", cs.id).WithError(err).Debug("change set aborted")
	h.send(ch, protobufs.MarshalTyped(&mgmt_pb.ChangeSetAborted{ChangeSetId: cs.id, Error: encodeApiError(cs.id, err)}))
}

// discardLocked drops the open change set, if any, without telling the client.
func (h *changeSetHandler) discardLocked() {
	if cs := h.open; cs != nil {
		cs.timer.Stop()
		if cs.builder != nil {
			cs.builder.Abort()
			h.openCount.Add(-1)
		}
		h.open = nil
	}
}

func startReply(request *channel.Message, id string, err error) channel.Envelope {
	reply := &mgmt_pb.StartChangeSetResponse{Success: err == nil, ChangeSetId: id}
	if err != nil {
		reply.Error = encodeApiError(id, err)
	}
	return protobufs.MarshalTyped(reply).ReplyTo(request)
}

func completeReply(request *channel.Message, id string, results []changeset.Result, err error) channel.Envelope {
	reply := &mgmt_pb.CompleteChangeSetResponse{Success: err == nil}
	if err != nil {
		reply.Error = encodeApiError(id, err)
	}
	for _, result := range results {
		reply.Results = append(reply.Results, &mgmt_pb.ChangeSetResult{Id: result.Id, ReferenceId: result.ReferenceId})
	}
	return protobufs.MarshalTyped(reply).ReplyTo(request)
}

// send sends envelope on its own goroutine, bounded by changeSetSendTimeout, so no handler sends
// from the read goroutine.
func (h *changeSetHandler) send(ch channel.Channel, envelope channel.Envelope) {
	go func() {
		if err := envelope.WithTimeout(changeSetSendTimeout).Send(ch); err != nil {
			h.log(ch).WithError(err).Error("failed to send change set message")
		}
	}()
}

// sendAndClose sends envelope, if not nil, the way send does and closes the connection once it is
// on the wire.
func (h *changeSetHandler) sendAndClose(ch channel.Channel, envelope channel.Envelope) {
	go func() {
		if envelope != nil {
			if err := envelope.WithTimeout(changeSetSendTimeout).SendAndWaitForWire(ch); err != nil {
				h.log(ch).WithError(err).Error("failed to send change set message")
			}
		}
		if err := ch.Close(); err != nil {
			h.log(ch).WithError(err).Warn("failed to close the connection")
		}
	}()
}

// encodeApiError renders err as the management API's error envelope, with the change set id in
// the request id slot.
func encodeApiError(changeSetId string, err error) []byte {
	envelope := response.EdgeResponseMapper{}.MapApiError(changeSetId, models.ToApiError(err))
	data, marshalErr := json.Marshal(envelope)
	if marshalErr != nil {
		pfxlog.Logger().WithError(marshalErr).Error("failed to encode change set error")
		return []byte(fmt.Sprintf(`{"error":{"code":%q,"message":%q}}`, errorz.UnhandledCode, err.Error()))
	}
	return data
}
