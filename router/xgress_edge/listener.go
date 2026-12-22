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
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/michaelquigley/pfxlog"
	"github.com/openziti/channel/v5"
	"github.com/openziti/channel/v5/protobufs"
	"github.com/openziti/foundation/v2/concurrenz"
	"github.com/openziti/identity"
	"github.com/openziti/metrics"
	sdkinspect "github.com/openziti/sdk-golang/v2/inspect"
	"github.com/openziti/sdk-golang/v2/pb/edge_client_pb"
	"github.com/openziti/sdk-golang/v2/xgress"
	sdkedge "github.com/openziti/sdk-golang/v2/ziti/edge"
	"github.com/openziti/transport/v2"
	"github.com/openziti/ziti/v2/common"
	"github.com/openziti/ziti/v2/common/cert"
	"github.com/openziti/ziti/v2/common/ctrl_msg"
	"github.com/openziti/ziti/v2/common/ctrlchan"
	"github.com/openziti/ziti/v2/common/inspect"
	"github.com/openziti/ziti/v2/common/pb/ctrl_pb"
	"github.com/openziti/ziti/v2/common/pb/edge_ctrl_pb"
	"github.com/openziti/ziti/v2/common/servermetrics"
	"github.com/openziti/ziti/v2/controller/idgen"
	"github.com/openziti/ziti/v2/router/env"
	"github.com/openziti/ziti/v2/router/posture"
	"github.com/openziti/ziti/v2/router/state"
	"github.com/openziti/ziti/v2/router/xgress_common"
	"github.com/openziti/ziti/v2/router/xgress_router"
	cmap "github.com/orcaman/concurrent-map/v2"
	"github.com/pkg/errors"
	"github.com/sirupsen/logrus"
	"go.uber.org/atomic"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// CryptoMethodHeader is deliberately absent. The Go and C SDKs encode it differently under the same
// header id, a numeric enum byte versus a string method id, so handing a client's value to a host
// running the other SDK fails that host's method check. Unmapped, each end keeps its own default.
// Restore it once the SDKs agree on one encoding.
var peerHeaderRequestMappings = map[uint32]uint32{
	uint32(sdkedge.PublicKeyHeader):        uint32(sdkedge.PublicKeyHeader),
	uint32(sdkedge.CallerIdHeader):         uint32(sdkedge.CallerIdHeader),
	uint32(sdkedge.AppDataHeader):          uint32(sdkedge.AppDataHeader),
	uint32(sdkedge.ConnectionMarkerHeader): uint32(sdkedge.ConnectionMarkerHeader),
	uint32(sdkedge.StickinessTokenHeader):  uint32(ctrl_msg.XtStickinessToken),
}

var peerHeaderRespMappings = map[uint32]uint32{
	ctrl_msg.XtStickinessToken: uint32(sdkedge.StickinessTokenHeader),
}

type listener struct {
	id               *identity.TokenId
	factory          *Factory
	options          *Options
	bindHandler      xgress.BindHandler
	underlayListener io.Closer
	headers          map[int32][]byte

	droppedMsgMeter      metrics.Meter
	droppedPayloadsMeter metrics.Meter
	droppedAcksMeter     metrics.Meter
}

func (listener *listener) Inspect(key string, _ time.Duration) any {
	switch key {
	case inspect.RouterEdgeCircuitsKey:
		result := &inspect.EdgeListenerCircuits{
			Circuits: map[string]*inspect.EdgeXgFwdInspectDetail{},
		}

		for entry := range listener.factory.connectionTracker.states.IterBuffered() {
			v := entry.Val
			v.Lock()
			for _, ch := range v.connections {
				if conn, ok := ch.GetUserData().(*edgeClientConn); ok {
					for xgCircuitEntry := range conn.xgCircuits.IterBuffered() {
						xgCircuit := xgCircuitEntry.Val
						result.Circuits[xgCircuit.circuitId+"/"+string(xgCircuit.address)] = xgCircuit.GetCircuitInspectDetail()
					}
				}
			}
			v.Unlock()
		}
		return result

	case inspect.RouterSdkCircuitsKey:
		result := &inspect.SdkCircuits{
			Circuits: map[string]*inspect.SdkCircuitDetail{},
		}

		resultCh := make(chan *sdkCircuitResult, 10)
		expected := 0
		for entry := range listener.factory.connectionTracker.states.IterBuffered() {
			v := entry.Val
			v.Lock()
			for _, ch := range v.connections {
				if conn, ok := ch.GetUserData().(*edgeClientConn); ok {
					go listener.getSdkCircuits(conn, resultCh)
					expected++
				}
			}
			v.Unlock()
		}

		start := time.Now()
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()

		for expected > 0 && time.Since(start) < 5*time.Second {
			select {
			case next := <-resultCh:
				if next.err != nil {
					result.Errors = append(result.Errors, next.err.Error())
				}
				if next.circuits != nil {
					idBase := next.conn.apiSessionToken.IdentityId + "/" +
						next.conn.ch.GetChannel().ConnectionId()
					for _, circuit := range next.circuits.Circuits {
						detail := &inspect.SdkCircuitDetail{
							IdentityId:    next.conn.apiSessionToken.IdentityId,
							ChannelConnId: next.conn.ch.GetChannel().ConnectionId(),
							CircuitDetail: circuit,
						}
						result.Circuits[idBase+"/"+detail.CircuitId] = detail
					}
				}
				expected--
			case <-ticker.C:
			}
		}

		return result

	default:
		lc := strings.ToLower(key)
		if strings.HasPrefix(lc, "sdk-context:") {
			identityId := key[len("sdk-context:"):]
			return listener.getSdkContext(identityId)
		}
	}

	return nil
}

type sdkCircuitResult struct {
	conn     *edgeClientConn
	err      error
	circuits *xgress.CircuitsDetail
}

func (listener *listener) getSdkCircuits(conn *edgeClientConn, resultCh chan *sdkCircuitResult) {
	msg := sdkedge.NewInspectRequest(nil, "circuits")
	reply, err := msg.WithTimeout(4800 * time.Millisecond).SendForReply(conn.ch.GetControlSender())
	if err != nil {
		listener.submitErrResponse(conn, resultCh, fmt.Errorf("unable to get circuits from identity '%s' conn '%v' (%w)",
			conn.apiSessionToken.Id, conn.ch.GetChannel().ConnectionId(), err))
		return
	}

	resp := sdkinspect.SdkInspectResponse{}
	err = json.Unmarshal(reply.Body, &resp)
	if err != nil {
		listener.submitErrResponse(conn, resultCh, fmt.Errorf("unable to unmarshal circuits from identity '%s' conn '%v' (%w)",
			conn.apiSessionToken.Id, conn.ch.GetChannel().ConnectionId(), err))
		return
	}

	if v, ok := resp.Values["circuits"]; ok {
		jsonString, err := json.Marshal(v)
		if err != nil {
			listener.submitErrResponse(conn, resultCh, fmt.Errorf("failed to marshal sdk circuits from identity '%s' conn '%v' (%w)",
				conn.apiSessionToken.Id, conn.ch.GetChannel().ConnectionId(), err))
			return
		}
		circuitsDetails := &xgress.CircuitsDetail{}
		if err = json.Unmarshal(jsonString, &circuitsDetails); err != nil {
			listener.submitErrResponse(conn, resultCh, fmt.Errorf("failed to unmarshal sdk circuits from identity '%s' conn '%v' (%w)",
				conn.apiSessionToken.Id, conn.ch.GetChannel().ConnectionId(), err))
			return
		}

		listener.submitResponse(resultCh, &sdkCircuitResult{
			conn:     conn,
			circuits: circuitsDetails,
		})

	} else {
		listener.submitErrResponse(conn, resultCh, fmt.Errorf("sdk circuit details not returned from identity '%s' conn '%v' (%w)",
			conn.apiSessionToken.Id, conn.ch.GetChannel().ConnectionId(), err))
	}
}

func (listener *listener) submitErrResponse(conn *edgeClientConn, resultCh chan *sdkCircuitResult, err error) {
	listener.submitResponse(resultCh, &sdkCircuitResult{
		conn: conn,
		err:  err,
	})
}

func (listener *listener) submitResponse(resultCh chan *sdkCircuitResult, result *sdkCircuitResult) {
	select {
	case resultCh <- result:
	case <-time.After(time.Second):
	}
}

type sdkContextResult struct {
	identityId string
	connId     string
	err        error
	context    any
}

func (listener *listener) getSdkContext(identityId string) any {
	channels := listener.factory.connectionTracker.GetChannelsByIdentityId(identityId)
	if len(channels) == 0 {
		return map[string]any{
			"error": fmt.Sprintf("no connections found for identity %s", identityId),
		}
	}

	resultCh := make(chan *sdkContextResult, len(channels))
	expected := 0
	for _, ch := range channels {
		if conn, ok := ch.GetUserData().(*edgeClientConn); ok {
			expected++
			go func(conn *edgeClientConn) {
				msg := sdkedge.NewInspectRequest(nil, "context")
				reply, err := msg.WithTimeout(4800 * time.Millisecond).SendForReply(conn.ch.GetControlSender())
				if err != nil {
					select {
					case resultCh <- &sdkContextResult{
						identityId: identityId,
						connId:     conn.ch.GetChannel().ConnectionId(),
						err:        err,
					}:
					case <-time.After(time.Second):
					}
					return
				}

				resp := sdkinspect.SdkInspectResponse{}
				if err = json.Unmarshal(reply.Body, &resp); err != nil {
					select {
					case resultCh <- &sdkContextResult{
						identityId: identityId,
						connId:     conn.ch.GetChannel().ConnectionId(),
						err:        fmt.Errorf("failed to unmarshal response: %w", err),
					}:
					case <-time.After(time.Second):
					}
					return
				}

				if v, ok := resp.Values["context"]; ok {
					select {
					case resultCh <- &sdkContextResult{
						identityId: identityId,
						connId:     conn.ch.GetChannel().ConnectionId(),
						context:    v,
					}:
					case <-time.After(time.Second):
					}
				} else {
					select {
					case resultCh <- &sdkContextResult{
						identityId: identityId,
						connId:     conn.ch.GetChannel().ConnectionId(),
						err:        fmt.Errorf("context not returned in inspect response"),
					}:
					case <-time.After(time.Second):
					}
				}
			}(conn)
		}
	}

	if expected == 0 {
		return map[string]any{
			"error": fmt.Sprintf("no edge connections found for identity %s", identityId),
		}
	}

	var results []any
	var errs []string
	deadline := time.After(5 * time.Second)
	for expected > 0 {
		select {
		case next := <-resultCh:
			if next.err != nil {
				errs = append(errs, fmt.Sprintf("conn %s: %v", next.connId, next.err))
			}
			if next.context != nil {
				results = append(results, map[string]any{
					"connId":  next.connId,
					"context": next.context,
				})
			}
			expected--
		case <-deadline:
			expected = 0
		}
	}

	response := map[string]any{
		"identityId": identityId,
		"results":    results,
	}
	if len(errs) > 0 {
		response["errors"] = errs
	}
	return response
}

// newListener creates a new xgress edge listener
func newListener(id *identity.TokenId, factory *Factory, options *Options, headers map[int32][]byte) xgress_router.Listener {
	return &listener{
		id:                   id,
		factory:              factory,
		options:              options,
		headers:              headers,
		droppedMsgMeter:      factory.metricsRegistry.Meter("xgress.edge.dropped_msgs"),
		droppedPayloadsMeter: factory.metricsRegistry.Meter("xgress.edge.dropped_payloads"),
		droppedAcksMeter:     factory.metricsRegistry.Meter("xgress.edge.dropped_acks"),
	}
}

func (listener *listener) Listen(address string, bindHandler xgress.BindHandler) error {
	if address == "" {
		return errors.New("address must be specified for edge listeners")
	}
	listener.bindHandler = bindHandler
	addr, err := transport.ParseAddress(address)

	if err != nil {
		return fmt.Errorf("cannot listen on invalid address [%s] (%s)", address, err)
	}

	pfxlog.Logger().WithField("address", addr).Info("starting channel listener")

	listenerConfig := channel.ListenerConfig{
		ConnectOptions:   listener.options.channelOptions.ConnectOptions,
		TransportConfig:  listener.factory.edgeRouterConfig.Tcfg,
		Headers:          listener.headers,
		PoolConfigurator: servermetrics.GoroutinesPoolMetricsConfigF(listener.factory.metricsRegistry, "pool.listener.xgress_edge"),
	}

	accepter := NewAcceptor(listener)

	underlayListener, err := channel.NewClassicListenerWithAcceptor(listener.id, addr, listenerConfig, accepter.multiListener)
	if err != nil {
		return err
	}
	listener.underlayListener = underlayListener

	return nil
}

func (listener *listener) Binding() string {
	return common.EdgeBinding
}

// Close hard-closes accepted client connections and then the accept listener. NOTE: the
// connection tracker is factory-scoped and shared by every edge binding the factory owns, so this
// closes ALL of the factory's accepted client connections, not only those accepted by this
// listener. That matches the only current caller (router shutdown, where every listener closes);
// a future selective close needs per-listener connection tracking first.
func (listener *listener) Close() error {
	// Close accepted client connections so connected SDKs observe the disconnect immediately
	// (their channel close handler fires), rather than waiting for a heartbeat timeout. Collect the
	// channels first, then close them outside the tracker's per-identity lock to avoid re-entrancy
	// when each close drives markDisconnected.
	if tracker := listener.factory.connectionTracker; tracker != nil {
		var channels []channel.Channel
		tracker.iterateClientConns(func(conn *edgeClientConn) {
			channels = append(channels, conn.ch.GetChannel())
		})
		for _, ch := range channels {
			_ = ch.Close()
		}
	}

	return listener.underlayListener.Close()
}

// posturePushState is a connection's posture push state: whether a state change is owed to the
// SDK, the sequence of those writes, and the rate limit for SDK-requested resyncs.
type posturePushState struct {
	// send holds whether a state change is owed and whether a writer goroutine is draining it.
	// Both are decided under the same lock so a producer cannot queue work just as the writer
	// decides to exit, which would leave the state unsent with nothing to retrigger it.
	send struct {
		sync.Mutex
		// pending is set while the SDK is owed a state change. It carries no state: the writer
		// clears it and then reads the current state, so whichever producer sets it last, the
		// write that follows is at least as new as every update that set it.
		pending bool
		writing bool
	}

	// seq is the per-connection PostureStateChange counter, assigned by the writer.
	seq atomic.Uint64

	// resync rate limits SDK-requested resyncs, each of which rebuilds the identity's full
	// posture state. See processResyncPostureState. deferredSend is the pending send for a
	// request that arrived inside the rate limit, and is nil when none is pending.
	resync struct {
		sync.Mutex
		lastSentAt   time.Time
		deferredSend *time.Timer
	}
}

type edgeClientConn struct {
	msgMux          sdkedge.ConnMux[*state.ConnState]
	listener        *listener
	fingerprints    cert.Fingerprints
	ch              sdkedge.SdkChannel
	idSeq           uint32
	apiSessionToken *state.ApiSessionToken
	forwarder       env.Forwarder
	xgCircuits      cmap.ConcurrentMap[string, *xgEdgeForwarder]

	// removeApiSessionListener removes the legacy api-session-removed listener registered in completeBinding.
	// Nil for OIDC sessions (no listener is registered for them). Must be called from HandleClose to avoid
	// pinning the channel via the listener closure on the state manager's event emitter.
	removeApiSessionListener state.RemoveListener

	stateListener struct {
		sync.Mutex
		enabled      atomic.Bool
		lastRequired concurrenz.AtomicValue[time.Time]
	}

	// posture holds this connection's posture push state.
	posture posturePushState

	// postureRevalidationRequested is set by notifications that can change posture requirements
	// and consumed by NotifyBatchComplete, which runs revalidatePostureAccess.
	postureRevalidationRequested atomic.Bool

	// svcSubscription tracks the per-connection service push subscription state.
	svcSubscription struct {
		sync.Mutex
		active    bool
		lastIndex int64
		// pending accumulates service changes during a scan pass (serviceId -> op).
		// Using a map deduplicates multiple events for the same service in one pass.
		pending map[string]edge_client_pb.Op
		// pendingChecks accumulates posture-check DEFINITION changes during a scan pass
		// (checkId -> op). Definition edits produce no service events (membership is unchanged),
		// so they ride the same envelope as their own PostureCheckDef entries.
		pendingChecks map[string]edge_client_pb.Op
		// pendingPostureState is set alongside pendingChecks: a definition change can flip
		// pass/fail without any posture-data mutation (the usual PostureStateChange trigger), so
		// the envelope flush follows up with a fresh full posture state.
		pendingPostureState bool
		// snapshotPending is true while a subscribe snapshot is being built and sent. Changes
		// keep buffering into pending, but their flush is deferred (pendingIndex records the
		// completed batch's index) until the snapshot is on the wire, preserving wire order
		// without dropping changes that race the snapshot build.
		snapshotPending bool
		pendingIndex    int64
		// fullSyncPending is set when the identity's IdentityFullState notification arrives while
		// a subscribe snapshot is in flight (the snapshot may predate the identity's arrival in
		// the RDM); the subscribe path sends a fresh authoritative full sync after its snapshot.
		fullSyncPending bool
	}

	// structuralSendMu serializes committing lastIndex with sending the resulting ServiceChangeSet
	// (NotifyBatchComplete, the subscribe path's deferred flush, and the identity-arrival full
	// sync): without it, a scan pass completing between a commit and its send can put a
	// higher-index envelope on the wire first, which the SDK reads as a gap and answers with a
	// needless resubscribe. Lock order: structuralSendMu before svcSubscription, never the reverse.
	structuralSendMu sync.Mutex
}

// The posture push path discovers these interfaces at runtime (state.ManagerImpl type-asserts
// PostureStateNotifier); a signature drift would otherwise compile cleanly and silently disable
// posture push.
var _ state.PostureStateNotifier = (*edgeClientConn)(nil)
var _ common.IdentityEventSubscriber = (*edgeClientConn)(nil)

func (self *edgeClientConn) GetHostedServicesRegistry() *hostedServiceRegistry {
	return self.listener.factory.hostedServices
}

func (self *edgeClientConn) NotifyIdentityEvent(state *common.IdentityState, eventType common.IdentityEventType) {
	log := pfxlog.Logger().WithField("identityId", state.Identity.Id).
		WithField("channel", self.ch.GetChannel().Label()).
		WithField("connectionId", self.ch.GetChannel().ConnectionId())

	closeEvent := false
	if eventType == common.IdentityDeletedEvent {
		log.Info("identity deleted, closing connections")
		closeEvent = true
	} else if state.Identity.Disabled {
		log.Info("identity disabled, closing connections")
		closeEvent = true
	}

	if closeEvent {
		if err := self.ch.GetChannel().Close(); err != nil {
			log.WithError(err).Error("failed to close channel")
		}
	} else if eventType == common.IdentityPostureChecksUpdatedEvent {
		// The identity's posture requirements changed (a posture check added to or
		// removed from a service policy, or a check definition edited). The
		// service-membership diff does not surface this, so have NotifyBatchComplete
		// re-evaluate this connection's active circuits and terminators against current posture.
		self.postureRevalidationRequested.Store(true)
		// A pure definition change also produces no service events, so buffer the changed check
		// defs for the push envelope; the batch flush ships them and follows with a fresh posture
		// state (the re-evaluation may have flipped pass/fail without any posture-data
		// mutation to trigger the usual state push).
		self.bufferPostureCheckChanges(state.ChangedPostureChecks)
	} else if eventType == common.IdentityFullState {
		// The identity just arrived in this router's data model (the SDK subscribed before the
		// identity synced, so the subscribe snapshot was empty). No per-service change events
		// accompany this transition, so push the authoritative full state explicitly; otherwise
		// a subscribed SDK stays on the empty pre-arrival view until some future change.
		self.sendFullServiceSync()
	}
}

// revalidatePostureAccess re-evaluates dial and bind access for this
// connection's active circuits and hosted terminators against the identity's
// current posture, closing any that no longer have access. It runs on the
// identity-subscription worker, which dedups (via the data model's dirty-set
// marker) and retries (via the scan fallback), so it inherits that resilience.
// The access checks take data model identity locks, so it must not be called
// while one is held.
func (self *edgeClientConn) revalidatePostureAccess() {
	apiSession := self.apiSessionToken
	// Only OIDC sessions are enforced router-side against the RDM. Legacy
	// sessions have their posture evaluated at the controller, which invalidates
	// the session and pushes the removal to the router, so they need no
	// router-side revalidation here.
	if apiSession == nil || !apiSession.IsOidc() {
		return
	}
	stateManager := self.listener.factory.stateManager

	// Dial circuits — both connId mux-sink conns and SDK-hosted xgress circuits.
	// Collect first, then close: CloseForAccessLoss mutates the maps
	// IterateCircuits walks (mirrors handleDialAccessLost).
	var dialToClose []edgeCircuit
	self.IterateCircuits(func(c edgeCircuit) {
		// Host-side circuits are governed by bind access, handled via the
		// terminator re-evaluation below; only dial circuits are checked here.
		if c.IsHostSide() {
			return
		}
		if policy, err := stateManager.HasAccess(apiSession.IdentityId, apiSession.Id, c.GetServiceId(), edge_ctrl_pb.PolicyType_DialPolicy); err != nil || policy == nil {
			// every HasAccess error is a definitive denial (entity removed,
			// no granting policies, or failed posture checks), so log it as
			// the revocation reason rather than as a failure
			pfxlog.Logger().WithError(err).
				WithField("identityId", apiSession.IdentityId).
				WithField("serviceId", c.GetServiceId()).
				WithField("circuitId", c.GetCircuitId()).
				Info("dial access lost on posture update, closing circuit")
			dialToClose = append(dialToClose, c)
		}
	})
	for _, c := range dialToClose {
		c.CloseForAccessLoss("dial access lost on posture update")
	}

	// Hosted bind terminators on this connection (getTerminatorsForConn returns a
	// snapshot, so closing while ranging it is safe).
	for _, terminator := range self.GetHostedServicesRegistry().getTerminatorsForConn(self) {
		if policy, err := stateManager.HasAccess(apiSession.IdentityId, apiSession.Id, terminator.GetServiceId(), edge_ctrl_pb.PolicyType_BindPolicy); err != nil || policy == nil {
			pfxlog.Logger().WithError(err).
				WithField("identityId", apiSession.IdentityId).
				WithField("serviceId", terminator.GetServiceId()).
				WithField("terminatorId", terminator.GetTerminatorId()).
				Info("bind access lost on posture update, closing terminator")
			terminator.CloseForBindAccessLoss()
		}
	}
}

func (self *edgeClientConn) NotifyServiceChange(_ *common.IdentityState, previousService, service *common.IdentityService, eventType common.ServiceEventType) {
	dialLost := false
	bindLost := false

	if eventType == common.ServiceAccessLostEvent {
		dialLost = service.IsDialAllowed()
		bindLost = service.IsBindAllowed()
	} else if eventType == common.ServiceUpdatedEvent {
		dialLost = previousService.IsDialAllowed() && !service.IsDialAllowed()
		bindLost = previousService.IsBindAllowed() && !service.IsBindAllowed()
	} else if eventType == common.ServiceDialPoliciesChanged || eventType == common.ServiceBindPoliciesChanged {
		// A posture check the identity already had through another policy produces no posture
		// checks event when added to this service's policy, so this is the only notice of it. The
		// event is dispatched under the data model's identity lock, so the check waits for
		// NotifyBatchComplete.
		self.postureRevalidationRequested.Store(true)
	}

	if bindLost {
		self.handleBindAccessLost(service)
	}

	if dialLost {
		self.handleDialAccessLost(service)
	}

	// Buffer service change for the SDK push subscription.
	op, ok := serviceEventToOp(eventType)
	if !ok {
		return
	}
	self.svcSubscription.Lock()
	if self.svcSubscription.active {
		if self.svcSubscription.pending == nil {
			self.svcSubscription.pending = map[string]edge_client_pb.Op{}
		}
		// Removed trumps Added/Updated for the same service in one pass.
		if existing, seen := self.svcSubscription.pending[service.GetId()]; !seen || existing != edge_client_pb.Op_Removed {
			self.svcSubscription.pending[service.GetId()] = op
		}
	}
	self.svcSubscription.Unlock()
}

// bufferPostureCheckChanges accumulates a scan pass's posture-check definition delta for the push
// subscription, mirroring the service-change buffering in NotifyServiceChange. The changes ship as
// PostureCheckDef entries in the pass's ServiceChangeSet envelope (see NotifyBatchComplete).
func (self *edgeClientConn) bufferPostureCheckChanges(changes map[string]common.PostureCheckChangeType) {
	if len(changes) == 0 {
		return
	}
	self.svcSubscription.Lock()
	defer self.svcSubscription.Unlock()
	if !self.svcSubscription.active {
		return
	}
	if self.svcSubscription.pendingChecks == nil {
		self.svcSubscription.pendingChecks = map[string]edge_client_pb.Op{}
	}
	for checkId, changeType := range changes {
		op := edge_client_pb.Op_Updated
		switch changeType {
		case common.PostureCheckAdded:
			op = edge_client_pb.Op_Added
		case common.PostureCheckRemoved:
			op = edge_client_pb.Op_Removed
		}
		// Removed trumps Added/Updated for the same check in one pass.
		if existing, seen := self.svcSubscription.pendingChecks[checkId]; !seen || existing != edge_client_pb.Op_Removed {
			self.svcSubscription.pendingChecks[checkId] = op
		}
	}
	self.svcSubscription.pendingPostureState = true
}

// serviceEventToOp maps an identity service event type to its protobuf Op.
// Returns false for event types that don't produce a ServiceDef entry (e.g. posture-only changes).
func serviceEventToOp(e common.ServiceEventType) (edge_client_pb.Op, bool) {
	switch e {
	case common.ServiceAccessGainedEvent:
		return edge_client_pb.Op_Added, true
	case common.ServiceUpdatedEvent, common.ServiceDialPoliciesChanged, common.ServiceBindPoliciesChanged:
		return edge_client_pb.Op_Updated, true
	case common.ServiceAccessLostEvent:
		return edge_client_pb.Op_Removed, true
	}
	return 0, false
}

func (self *edgeClientConn) handleBindAccessLost(service *common.IdentityService) {
	log := pfxlog.Logger().
		WithField("serviceId", service.GetId()).
		WithField("serviceName", service.GetName())

	terminators := self.GetHostedServicesRegistry().getTerminatorsForService(service.GetId())
	for _, terminator := range terminators {
		log.WithField("terminatorId", terminator.terminatorId).
			Info("bind access to service lost, closing terminator")
		terminator.CloseForBindAccessLoss()
	}
}

func (self *edgeClientConn) handleDialAccessLost(service *common.IdentityService) {
	log := pfxlog.Logger().
		WithField("serviceId", service.GetId()).
		WithField("serviceName", service.GetName())

	var toClose []edgeCircuit
	self.IterateCircuits(func(c edgeCircuit) {
		// Only dial circuits are governed by dial access; serving circuits for the
		// same service are handled by handleBindAccessLost.
		if !c.IsHostSide() && c.GetServiceId() == service.GetId() {
			toClose = append(toClose, c)
		}
	})

	for _, c := range toClose {
		log.WithField("circuitId", c.GetCircuitId()).Info("closing circuit, dial access lost")
		c.CloseForAccessLoss("dial access lost")
	}
}

type edgeCircuit interface {
	GetCircuitId() string
	GetServiceId() string
	GetApiSessionToken() *state.ApiSessionToken
	IsHostSide() bool
	CloseForAccessLoss(reason string)
	IsPostCreateAccessCheckNeeded() bool
	SetPostCreateAccessCheckDone()
}

func (self *edgeClientConn) IterateCircuits(f func(c edgeCircuit)) {
	for _, sink := range self.msgMux.GetSinks() {
		if xgConn, ok := sink.(*edgeXgressConn); ok {
			f(xgConn)
		} else {
			pfxlog.Logger().Errorf("tried to iterate msg mux sink, but it wasn't edgeXgressConn, instead was %T", sink)
		}
	}

	self.xgCircuits.IterCb(func(_ string, v *xgEdgeForwarder) {
		f(v)
	})
}

// IterateEdgeCircuits implements state.ConnProvider, exposing every active
// circuit (dialing and serving; mux-sink conns and SDK-hosted xgress circuits)
// to the posture re-evaluation path. edgeCircuit's method set is a superset of
// state.EdgeCircuit, so each circuit satisfies it directly.
func (self *edgeClientConn) IterateEdgeCircuits(f func(state.EdgeCircuit)) {
	self.IterateCircuits(func(c edgeCircuit) {
		f(c)
	})
}

// IterateBindTerminators implements state.ConnProvider, exposing the hosted
// terminators owned by this connection to the posture re-evaluation path.
func (self *edgeClientConn) IterateBindTerminators(f func(state.BindTerminator)) {
	for _, t := range self.GetHostedServicesRegistry().getTerminatorsForConn(self) {
		f(t)
	}
}

func (self *edgeTerminator) GetServiceId() string {
	if self.serviceSessionToken == nil {
		return ""
	}
	return self.serviceSessionToken.ServiceId
}

// GetTerminatorId returns the terminator's id, implementing state.BindTerminator.
func (self *edgeTerminator) GetTerminatorId() string {
	return self.terminatorId
}

func (self *edgeTerminator) GetApiSessionToken() *state.ApiSessionToken {
	if self.edgeClientConn == nil {
		return nil
	}
	return self.edgeClientConn.apiSessionToken
}

// CloseForBindAccessLoss revokes a hosted terminator whose bind access was lost
// (policy or posture): it notifies the SDK with an access-denied error, tears the
// terminator down, and closes the active circuits served through it. An identity
// that should no longer be hosting must not keep serving, so its established
// circuits are dropped promptly rather than left to drain.
func (self *edgeTerminator) CloseForBindAccessLoss() {
	registry := self.edgeClientConn.GetHostedServicesRegistry()
	edgeErr := &EdgeError{
		Message:   "bind access lost",
		Code:      sdkedge.ErrorCodeAccessDenied,
		RetryHint: sdkedge.RetryStartOver, // switch back to start over once timing issues are resolved
	}
	reason := "bind access lost"
	registry.ensureSdkCloseSent(self, reason, edgeErr)
	self.close(registry, true, reason)

	// Tear down the active circuits served through this terminator so they drop
	// promptly rather than draining. They are found by iterating the conn's
	// circuits for serving-side ones on this service (rather than tracked per
	// terminator), which covers both mux-sink and SDK-xgress serving conns;
	// closing each faults its circuit so the dialing side drops too.
	serviceId := self.GetServiceId()
	var toClose []edgeCircuit
	self.edgeClientConn.IterateCircuits(func(c edgeCircuit) {
		if c.IsHostSide() && c.GetServiceId() == serviceId {
			toClose = append(toClose, c)
		}
	})
	for _, c := range toClose {
		c.CloseForAccessLoss(reason)
	}
}

// getIdentityId safely retrieves the identity ID from the associated API session.
// This method provides a nil-safe way to access the identity ID, which is used
// for logging, security operations, and connection tracking. Returns empty string
// if the API session is not yet established or has been cleared.
//
// Returns:
//   - string: The identity ID if API session exists, empty string otherwise
//
// Usage: Used in security contexts where identity must be determined
// for authorization checks, audit logging, and connection management.
func (self *edgeClientConn) getIdentityId() string {
	if self.apiSessionToken == nil {
		return ""
	}
	return self.apiSessionToken.IdentityId
}

// handleDataMessage wraps the ConnMux data dispatch with additional diagnostic logging.
// When data arrives for a connId with no registered sink, it logs the channel identity,
// active mux sink count, and xgress circuit count to help diagnose whether a legacy
// (non-xgress) client was incorrectly routed through the xgEdgeForwarder path.
func (self *edgeClientConn) handleDataMessage(msg *channel.Message, ch channel.Channel) {
	connId, found := msg.GetUint32Header(sdkedge.ConnIdHeader)
	if found && !self.msgMux.HasConn(connId) {
		pfxlog.Logger().
			WithField("connId", connId).
			WithField("channel", self.ch.GetChannel().Label()).
			WithField("identityId", self.getIdentityId()).
			WithField("muxSinkCount", self.msgMux.GetConnCount()).
			WithField("xgCircuitCount", self.xgCircuits.Count()).
			Warn("received edge data message for unknown conn id, data may be from a non-xgress client on an xgress circuit")
	}
	self.msgMux.HandleReceive(msg, ch)
}

// GetConnIdToSinks returns all active connections managed by this edgeClientConn's message multiplexer.
// Each connection is identified by a unique connection ID (connId) and represented as a message sink
// that contains connection state information. This method is used by security enforcement systems
// to iterate over all connections when applying policy changes, evaluating access permissions,
// or performing connection-level operations such as forced termination.
//
// Returns:
//   - map[uint32]edge.MsgSink[*state.ConnState]: Map of connection ID to message sink containing
//     connection state. Each sink provides access to connection metadata and state information.
func (self *edgeClientConn) GetConnIdToSinks() map[uint32]sdkedge.MsgSink[*state.ConnState] {
	return self.msgMux.GetSinks()
}

func (self *edgeClientConn) GetApiSessionToken() *state.ApiSessionToken {
	return self.apiSessionToken
}

func (self *edgeClientConn) handleConnInspectResponse(msg *channel.Message) {
	result, err := sdkedge.UnmarshalInspectResult(msg)
	if err != nil {
		pfxlog.Logger().WithError(err).Error("unable to unmarshal conn inspect response from sdk client")
		return
	}

	self.GetHostedServicesRegistry().queue(&inspectResponseEvent{
		conn:     self,
		replyFor: msg.ReplyFor(),
		result:   result,
	})
}

func (self *edgeClientConn) HandleClose(ch channel.Channel) {
	log := pfxlog.ContextLogger(self.ch.GetChannel().Label())
	log.Debugf("closing")
	self.listener.factory.hostedServices.cleanupServices(ch)
	self.msgMux.Close()
	self.cleanupXgressCircuits()
	self.listener.factory.stateManager.RouterDataModel().UnsubscribeFromIdentityChanges(self.getIdentityId(), self)
	self.cancelDeferredPostureResync()
	self.discardPendingPostureState()
	if self.removeApiSessionListener != nil {
		self.removeApiSessionListener()
	}
}

func (self *edgeClientConn) cleanupXgressCircuits() {
	for entry := range self.xgCircuits.IterBuffered() {
		self.cleanupXgressCircuit(entry.Val)
	}
}

// CloseConn closes a specific connection (connId) on this channel
// Sends StateClosed message to SDK and cleans up any associated circuits
func (self *edgeClientConn) CloseConn(connId uint32, reason string) error {
	log := pfxlog.ContextLogger(self.ch.GetChannel().Label()).WithField("connId", connId)

	// Check if channel is still open
	if self.ch.GetChannel().IsClosed() {
		log.Debug("channel already closed, skipping connection close")
		return nil
	}

	// Find and cleanup any circuits associated with this connId
	var circuitsToCleanup []*xgEdgeForwarder
	for entry := range self.xgCircuits.IterBuffered() {
		edgeForwarder := entry.Val
		if edgeForwarder.connId == connId {
			circuitsToCleanup = append(circuitsToCleanup, edgeForwarder)
		}
	}

	// Clean up circuits for this connection
	for _, edgeForwarder := range circuitsToCleanup {
		log.WithField("circuitId", edgeForwarder.circuitId).Debug("cleaning up circuit for connection")
		self.cleanupXgressCircuit(edgeForwarder)
	}

	// Remove connection from message multiplexer
	// The ConnMux tracks connections and their message handlers
	self.msgMux.RemoveByConnId(connId)

	// Send StateClosed message to SDK
	closeMsg := sdkedge.NewStateClosedMsg(connId, reason)
	closeMsg.PutUint32Header(sdkedge.ConnIdHeader, connId)

	err := closeMsg.WithTimeout(5 * time.Second).SendAndWaitForWire(self.ch.GetDefaultSender())
	if err != nil {
		log.WithError(err).WithFields(sdkedge.GetLoggerFields(closeMsg)).Error("failed to send state closed message")
		return err
	}

	log.WithField("reason", reason).Debug("connection closed successfully")
	return nil
}

func (self *edgeClientConn) cleanupXgressCircuit(edgeForwarder *xgEdgeForwarder) {
	circuitId := edgeForwarder.circuitId
	log := pfxlog.Logger().WithField("circuitId", circuitId)

	// Retire only this endpoint: on a single-router circuit the other endpoint is registered here too.
	self.forwarder.UnregisterDestination(circuitId, edgeForwarder.address, edgeForwarder)
	self.xgCircuits.Remove(circuitId)

	// Notify the controller of the xgress fault. Handed to the forwarder rather than sent here:
	// this runs on the connection read loop and on the posture evaluation pool, neither of which
	// may park on a controller that has stopped reading.
	subject := ctrl_pb.FaultSubject_IngressFault
	if edgeForwarder.originator == xgress.Terminator {
		subject = ctrl_pb.FaultSubject_EgressFault
	}

	log.Debug("reporting circuit fault")
	self.forwarder.ReportCircuitEndpointFault(circuitId, edgeForwarder.ctrlId, subject)
}

func (self *edgeClientConn) ContentType() int32 {
	return sdkedge.ContentTypeData
}

func (self *edgeClientConn) checkForStateListener() {
	// Terminator flow:
	//   1. Check if we have access
	//   2. Add state listener
	//   3. Setup router side terminator structure and start establishing on controller
	//   4. After router-side terminator setup complete, check again, in case access was lost during setup. If lost, close
	//
	// Circuit flow:
	//   1. Check access before circuit setup
	//   2. Add state listener
	//   3. Setup circuit
	//   4. Scan circuit. If circuit is older than interval N, but younger than N * 2, re-check access, in case access was lost in race condition
	//
	if !self.stateListener.enabled.Load() {
		self.stateListener.Lock()
		defer self.stateListener.Unlock()

		if self.stateListener.enabled.CompareAndSwap(false, true) {
			// Registers a pending subscription when the identity has not yet synced to this
			// router's data model; the identity's arrival delivers IdentityFullState.
			self.listener.factory.stateManager.RouterDataModel().SubscribeToIdentityChanges(self.getIdentityId(), self, false)
		}
	}

	self.stateListener.lastRequired.Store(time.Now())
}

// isServiceSubscriptionActive reports whether this connection holds an active service push
// subscription.
func (self *edgeClientConn) isServiceSubscriptionActive() bool {
	self.svcSubscription.Lock()
	defer self.svcSubscription.Unlock()
	return self.svcSubscription.active
}

// IsStateListenerEligibleForRemovalCheck reports whether the idle sweep may consider removing
// this connection's RDM identity listener. An active service push subscription pins the listener:
// push snapshots and incrementals depend on it, and the SDK pauses controller polling while
// subscribed, so removing it would silently blind the SDK to service changes.
func (self *edgeClientConn) IsStateListenerEligibleForRemovalCheck() bool {
	return self.stateListener.enabled.Load() &&
		!self.isServiceSubscriptionActive() &&
		time.Since(self.stateListener.lastRequired.Load()) > 5*time.Minute
}

func (self *edgeClientConn) removeStateListenerIfEligible() {
	self.stateListener.Lock()
	defer self.stateListener.Unlock()

	if !self.IsStateListenerEligibleForRemovalCheck() {
		return
	}

	if self.msgMux.GetConnCount() == 0 && self.GetHostedServicesRegistry().terminators.Count() == 0 {
		self.listener.factory.stateManager.RouterDataModel().UnsubscribeFromIdentityChanges(self.getIdentityId(), self)
		self.stateListener.enabled.Store(false)
	}
}

func (self *edgeClientConn) processConnect(req *channel.Message, ch channel.Channel) {
	serviceSessionTokenStr := string(req.Body)

	log := pfxlog.ContextLogger(ch.Label()).
		WithFields(sdkedge.GetLoggerFields(req)).
		WithField("identityId", self.getIdentityId())

	connId, found := req.GetUint32Header(sdkedge.ConnIdHeader)
	if !found {
		pfxlog.Logger().Errorf("connId not set. unable to process connect message")
		errStr := "connId not set, required"
		self.sendStateClosedReply(errStr, req)
		return
	}

	if e2eeErr := self.checkE2EEHeaders(req.Headers, e2eeSideDialer); e2eeErr != nil {
		log.WithError(e2eeErr).Error("rejecting connect, E2EE headers not accepted")
		self.sendStateClosedDenial(e2eeErr, req)
		return
	}

	ctrlCh := self.apiSessionToken.SelectCtrlCh(self.listener.factory.ctrls)

	if ctrlCh == nil {
		errStr := "no controller available, cannot create circuit"
		log.Error(errStr)
		self.sendStateClosedReply(errStr, req)
		return
	}

	connectCtx := &connectContext{
		SdkConn: self,
		Log:     log,
		Req:     req,
		ConnId:  connId,
		CtrlId:  ctrlCh.PeerId(),
	}

	serviceSessionToken, err := self.listener.factory.stateManager.GetServiceSessionToken(serviceSessionTokenStr, self.apiSessionToken)

	if err != nil {
		log.Error(err)
		self.sendStateClosedDenial(NewServiceSessionDenialError(err), req)
		return
	}

	if serviceSessionToken == nil {
		errStr := "no such service session token"
		log.Error(errStr)
		self.sendStateClosedReply(errStr, req)
		return
	}

	connectCtx.ServiceSessionToken = serviceSessionToken

	if err = self.checkAccessIfOidc(serviceSessionToken.ServiceId, edge_ctrl_pb.PolicyType_DialPolicy); err != nil {
		log.WithError(err).Error("access denied")
		self.sendStateClosedDenial(NewAccessDeniedError(err), req)
		return
	}
	self.checkForStateListener()

	var handler connectHandler
	useXgToSdk, _ := req.GetBoolHeader(sdkedge.UseXgressToSdkHeader)
	if useXgToSdk {
		log.WithField("useXgress", true).Info("client requested sdk xgress flow-control")
		handler = &xgEdgeForwarder{
			edgeClientConn: self,
			serviceId:      serviceSessionToken.ServiceId,
			ctrlId:         ctrlCh.PeerId(),
			originator:     xgress.Initiator,
			metrics:        self.listener.factory.env.GetXgressMetrics(),
		}
	} else {
		log.WithField("useXgress", false).Info("client using legacy edge data flow")
		handler = &nonXgConnectHandler{}
	}

	if !handler.Init(connectCtx) {
		return
	}

	// fabric connect
	log.Debug("dialing fabric")
	peerData := make(map[uint32][]byte)

	for k, v := range peerHeaderRequestMappings {
		if pk, found := req.Headers[int32(k)]; found {
			peerData[v] = pk
		}
	}
	copyUnderlayAddrs(req.Headers, initiatorUnderlayAddrHeaders, peerData)
	addE2EEPeerDataFromSdk(peerData, req.Headers)

	if identityId := self.getIdentityId(); identityId != "" {
		peerData[ctrl_msg.DialerIdentityIdHeader] = []byte(identityId)
		if identity, found := self.listener.factory.stateManager.RouterDataModel().Identities.Get(identityId); found {
			peerData[ctrl_msg.DialerIdentityNameHeader] = []byte(identity.Name)
		}
	}

	terminatorIdentity, _ := req.GetStringHeader(sdkedge.TerminatorIdentityHeader)

	request := &ctrl_msg.CreateCircuitV2Request{
		ApiSessionToken:      self.apiSessionToken.Token(),
		SessionToken:         serviceSessionTokenStr,
		Fingerprints:         self.fingerprints.Prints(),
		TerminatorInstanceId: terminatorIdentity,
		PeerData:             peerData,
	}

	response, err := self.sendCreateCircuitRequest(request, ctrlCh)
	if err == nil {
		err = self.checkDialCircuitJwt(response, serviceSessionToken.ServiceId, ctrlCh.PeerId())
	}

	handler.FinishConnect(connectCtx, response, err)
}

func (self *edgeClientConn) processConnectV2(req *channel.Message, ch channel.Channel) {
	log := pfxlog.ContextLogger(ch.Label()).
		WithFields(sdkedge.GetLoggerFields(req)).
		WithField("identityId", self.getIdentityId())

	connId, found := req.GetUint32Header(sdkedge.ConnIdHeader)
	if !found {
		pfxlog.Logger().Error("connId not set. unable to process connectv2 message")
		self.sendStateClosedReply("connId not set, required", req)
		return
	}

	if e2eeErr := self.checkE2EEHeaders(req.Headers, e2eeSideDialer); e2eeErr != nil {
		log.WithError(e2eeErr).Error("rejecting connect-v2, E2EE headers not accepted")
		self.sendStateClosedDenial(e2eeErr, req)
		return
	}

	// connect-v2 is OIDC-only: it authorizes the dial against router-local RDM
	// state (policy + posture), which only exists for OIDC sessions. A
	// legacy/non-OIDC session has its posture evaluated at the controller during
	// session creation, so it must use the V1 dial path. Reject here so a
	// non-OIDC session cannot bypass posture checks by dialing via V2.
	if !self.apiSessionToken.IsOidc() {
		log.Error("connect-v2 requires an OIDC API session; legacy sessions must use the V1 dial path")
		self.sendStateClosedReply("connect-v2 requires an OIDC API session", req)
		return
	}

	serviceIdOrName, found := req.GetStringHeader(sdkedge.ServiceIdHeader)
	if !found || serviceIdOrName == "" {
		log.Error("service header not set in ConnectV2 request")
		self.sendStateClosedReply("service header not set, required", req)
		return
	}

	// Resolve service ID
	identifierType, _ := req.GetByteHeader(sdkedge.ServiceIdentifierTypeHeader)
	serviceId := serviceIdOrName
	if identifierType == byte(sdkedge.ServiceIdentifierByName) {
		rdm := self.listener.factory.stateManager.RouterDataModel()
		resolvedId, ok := rdm.ServiceIdByName(serviceIdOrName)
		if !ok {
			log.WithField("serviceName", serviceIdOrName).Error("service not found by name")
			self.sendStateClosedDenial(&EdgeError{Message: "service not found", Code: sdkedge.ErrorCodeInvalidService}, req)
			return
		}
		serviceId = resolvedId
	}

	if err := self.checkAccess(serviceId, edge_ctrl_pb.PolicyType_DialPolicy); err != nil {
		log.WithError(err).Error("access denied")
		self.sendStateClosedDenial(NewAccessDeniedError(err), req)
		return
	}

	ctrlCh := self.apiSessionToken.SelectCtrlCh(self.listener.factory.ctrls)
	if ctrlCh == nil {
		log.Error("no controller available, cannot create circuit")
		self.sendStateClosedReply("no controller available, cannot create circuit", req)
		return
	}

	self.checkForStateListener()

	connectCtx := &connectContext{
		SdkConn:   self,
		Log:       log,
		Req:       req,
		ConnId:    connId,
		CtrlId:    ctrlCh.PeerId(),
		ServiceId: serviceId,
	}

	var handler connectHandler
	if useXgToSdk, _ := req.GetBoolHeader(sdkedge.UseXgressToSdkHeader); useXgToSdk {
		log.Debug("use sdk xgress set, setting up sdk flow-control connection")
		handler = &xgEdgeForwarder{
			edgeClientConn: self,
			serviceId:      serviceId,
			ctrlId:         ctrlCh.PeerId(),
			originator:     xgress.Initiator,
			metrics:        self.listener.factory.env.GetXgressMetrics(),
		}
	} else {
		handler = &nonXgConnectHandler{}
	}

	if !handler.Init(connectCtx) {
		self.sendStateClosedReply("connect handler init failed", req)
		return
	}

	// Build peer data from request headers
	peerData := make(map[uint32][]byte)
	for k, v := range peerHeaderRequestMappings {
		if pk, found := req.Headers[int32(k)]; found {
			peerData[v] = pk
		}
	}
	copyUnderlayAddrs(req.Headers, initiatorUnderlayAddrHeaders, peerData)
	addE2EEPeerDataFromSdk(peerData, req.Headers)

	if identityId := self.getIdentityId(); identityId != "" {
		peerData[ctrl_msg.DialerIdentityIdHeader] = []byte(identityId)
		if ident, found := self.listener.factory.stateManager.RouterDataModel().Identities.Get(identityId); found {
			peerData[ctrl_msg.DialerIdentityNameHeader] = []byte(ident.Name)
		}
	}

	terminatorIdentity, _ := req.GetStringHeader(sdkedge.TerminatorIdentityHeader)

	request := &ctrl_msg.CreateCircuitV3Request{
		IdentityId:           self.getIdentityId(),
		ServiceId:            serviceId,
		Fingerprints:         self.fingerprints.Prints(),
		TerminatorInstanceId: terminatorIdentity,
		PeerData:             peerData,
		ApiSessionToken:      self.apiSessionToken.Token(),
	}

	response, err := self.sendCreateCircuitV3Msg(request.ToMessage(), ctrlCh)
	if err == nil {
		err = self.checkDialCircuitJwt(response, serviceId, ctrlCh.PeerId())
	}

	handler.FinishConnect(connectCtx, response, err)
}

// sendCreateCircuitV3Msg sends a CreateCircuitV3 message and decodes the response.
// The V3 response is converted to a V2 response since they have the same fields and
// the connectHandler interface uses CreateCircuitV2Response.
func (self *edgeClientConn) sendCreateCircuitV3Msg(msg *channel.Message, ctrlCh ctrlchan.CtrlChannel) (*ctrl_msg.CreateCircuitV2Response, error) {
	timeout := self.listener.options.Options.GetCircuitTimeout
	resp, err := msg.WithTimeout(timeout).SendForReply(ctrlCh.GetHighPrioritySender())
	if err != nil {
		return nil, err
	}
	if resp.ContentType == int32(edge_ctrl_pb.ContentType_ErrorType) {
		errMsg := string(resp.Body)
		if errMsg == "" {
			errMsg = "error state returned from controller with no message"
		}
		var circuitResp *ctrl_msg.CreateCircuitV2Response
		if circuitId, found := resp.GetStringHeader(sdkedge.CircuitIdHeader); found {
			circuitResp = &ctrl_msg.CreateCircuitV2Response{CircuitId: circuitId}
		}
		return circuitResp, newEdgeErrorFromCtrlError(resp, errMsg)
	}

	if resp.ContentType != int32(edge_ctrl_pb.ContentType_CreateCircuitV3ResponseType) {
		return nil, errors.Errorf("unexpected response type %v to request. expected %v",
			resp.ContentType, edge_ctrl_pb.ContentType_CreateCircuitV3ResponseType)
	}

	v3Resp, err := ctrl_msg.DecodeCreateCircuitV3Response(resp)
	if err != nil {
		return nil, err
	}

	return &ctrl_msg.CreateCircuitV2Response{
		CircuitId: v3Resp.CircuitId,
		Address:   v3Resp.Address,
		PeerData:  v3Resp.PeerData,
		Tags:      v3Resp.Tags,
	}, nil
}

func (self *edgeClientConn) mapResponsePeerData(m map[uint32][]byte) {
	for k, v := range peerHeaderRespMappings {
		if val, ok := m[k]; ok {
			delete(m, k)
			m[v] = val
		}
	}
}

func (self *edgeClientConn) sendCreateCircuitRequest(req *ctrl_msg.CreateCircuitV2Request, ctrlCh ctrlchan.CtrlChannel) (*ctrl_msg.CreateCircuitV2Response, error) {
	timeout := self.listener.options.Options.GetCircuitTimeout
	msg, err := req.ToMessage().WithTimeout(timeout).SendForReply(ctrlCh.GetHighPrioritySender())
	if err != nil {
		return nil, err
	}
	if msg.ContentType == int32(edge_ctrl_pb.ContentType_ErrorType) {
		errMsg := string(msg.Body)
		if errMsg == "" {
			errMsg = "error state returned from controller with no message"
		}
		var resp *ctrl_msg.CreateCircuitV2Response
		if circuitId, found := msg.GetStringHeader(sdkedge.CircuitIdHeader); found {
			resp = &ctrl_msg.CreateCircuitV2Response{CircuitId: circuitId}
		}
		return resp, newEdgeErrorFromCtrlError(msg, errMsg)
	}

	if msg.ContentType != int32(edge_ctrl_pb.ContentType_CreateCircuitV2ResponseType) {
		return nil, errors.Errorf("unexpected response type %v to request. expected %v",
			msg.ContentType, edge_ctrl_pb.ContentType_CreateCircuitV2ResponseType)
	}

	return ctrl_msg.DecodeCreateCircuitV2Response(msg)
}

func (self *edgeClientConn) processBind(req *channel.Message, ch channel.Channel) {
	log := pfxlog.ContextLogger(ch.Label()).
		WithFields(sdkedge.GetLoggerFields(req)).
		WithField("routerId", self.listener.id.Token)

	ctrlCh := self.apiSessionToken.SelectCtrlCh(self.listener.factory.ctrls)

	if ctrlCh == nil {
		errStr := "no controller available, cannot create terminator"
		log.Error(errStr)
		self.sendStateClosedReply(errStr, req)
		return
	}

	sessionTokenStr := string(req.Body)

	serviceSessionToken, err := self.listener.factory.stateManager.ParseServiceSessionJwt(sessionTokenStr, self.apiSessionToken)

	if err != nil {
		log.WithError(err).Error("unable to verify service session token")
		self.sendStateClosedReply(err.Error(), req)
		return
	}

	log = serviceSessionToken.AddLoggingFields(log)

	if serviceSessionToken.Claims.Type != common.ServiceSessionTypeBind {
		msg := fmt.Sprintf("rejecting bind, invalid session type. expected %v, got %v", common.ServiceSessionTypeBind, serviceSessionToken.Claims.Type)
		log.Error(msg)
		self.sendStateClosedReply(msg, req)
		return
	}

	if err = self.checkAccessIfOidc(serviceSessionToken.ServiceId, edge_ctrl_pb.PolicyType_BindPolicy); err != nil {
		log.Error(err.Error())
		self.sendStateClosedDenial(NewAccessDeniedError(err), req)
		return
	}

	self.checkForStateListener()
	self.processBindV2(serviceSessionToken, req, ch)
}

func (self *edgeClientConn) processBindV2(serviceSessionToken *state.ServiceSessionToken, req *channel.Message, ch channel.Channel) {
	log := pfxlog.ContextLogger(ch.Label()).
		WithFields(sdkedge.GetLoggerFields(req)).
		WithField("routerId", self.listener.id.Token)

	log = serviceSessionToken.AddLoggingFields(log)

	if serviceSessionToken.Claims.IsLegacy && self.listener.factory.stateManager.WasLegacyServiceSessionRecentlyRemoved(serviceSessionToken.Token()) {
		log.Info("invalid session, not establishing terminator")
		self.sendStateClosedReply("invalid session", req)
		return
	}

	connId, found := req.GetUint32Header(sdkedge.ConnIdHeader)
	if !found {
		pfxlog.Logger().Errorf("connId not set. unable to process bind message")
		return
	}

	if e2eeErr := self.checkE2EEHeaders(req.Headers, e2eeSideHost); e2eeErr != nil {
		log.WithError(e2eeErr).Error("rejecting bind, E2EE headers not accepted")
		self.sendStateClosedDenial(e2eeErr, req)
		return
	}

	terminatorId := idgen.MustNewUUIDString()
	log = log.WithField("bindConnId", connId).WithField("terminatorId", terminatorId)

	listenerId, _ := req.GetStringHeader(sdkedge.ListenerId)
	if listenerId != "" {
		log = log.WithField("listenerId", listenerId)
	}

	terminatorInstance, _ := req.GetStringHeader(sdkedge.TerminatorIdentityHeader)

	assignIds, _ := req.GetBoolHeader(sdkedge.RouterProvidedConnId)
	log.Debugf("client requested router provided connection ids: %v", assignIds)

	cost := uint16(0)
	if costVal, hasCost := req.GetUint16Header(sdkedge.CostHeader); hasCost {
		cost = costVal
	}

	precedence := edge_ctrl_pb.TerminatorPrecedence_Default
	if precedenceData, hasPrecedence := req.Headers[sdkedge.PrecedenceHeader]; hasPrecedence && len(precedenceData) > 0 {
		edgePrecedence := sdkedge.Precedence(precedenceData[0])
		switch edgePrecedence {
		case sdkedge.PrecedenceRequired:
			precedence = edge_ctrl_pb.TerminatorPrecedence_Required
		case sdkedge.PrecedenceFailed:
			precedence = edge_ctrl_pb.TerminatorPrecedence_Failed
		}
	}

	var terminatorInstanceSecret []byte
	if terminatorInstance != "" {
		terminatorInstanceSecret = req.Headers[sdkedge.TerminatorIdentitySecretHeader]
	}

	hostData := make(map[uint32][]byte)
	if pubKey, hasKey := req.Headers[sdkedge.PublicKeyHeader]; hasKey {
		hostData[uint32(sdkedge.PublicKeyHeader)] = pubKey
	}
	addE2EEPeerDataFromSdk(hostData, req.Headers)

	supportsInspect, _ := req.GetBoolHeader(sdkedge.SupportsInspectHeader)
	notifyEstablished, _ := req.GetBoolHeader(sdkedge.SupportsBindSuccessHeader)
	useSdkXgress, _ := req.GetBoolHeader(sdkedge.UseXgressToSdkHeader)

	terminator := &edgeTerminator{
		terminatorId:        terminatorId,
		MsgChannel:          *sdkedge.NewEdgeMsgChannel(self.ch, connId),
		edgeClientConn:      self,
		serviceSessionToken: serviceSessionToken,
		listenerId:          listenerId,
		cost:                cost,
		precedence:          precedence,
		instance:            terminatorInstance,
		instanceSecret:      terminatorInstanceSecret,
		hostData:            hostData,
		assignIds:           assignIds,
		notifyEstablished:   notifyEstablished,
		useSdkXgress:        useSdkXgress,
		supportsInspect:     supportsInspect,
		createTime:          time.Now(),
	}

	terminator.state.Store(xgress_common.TerminatorStateEstablishing)
	terminator.establishStart.Store(time.Now())

	checkResult, err := self.listener.factory.hostedServices.checkForExistingListenerId(terminator)
	if err != nil {
		log.WithError(err).Error("error, cancelling processing")
		return
	}

	terminator = checkResult.terminator
	if terminator.state.Load() == xgress_common.TerminatorStateDeleting {
		return
	}

	if checkResult.previous == nil || checkResult.previous.serviceSessionToken != serviceSessionToken {
		// need to remove session remove listener on close
		terminator.onClose = self.listener.factory.stateManager.AddLegacyServiceSessionRemovedListener(serviceSessionToken, func(_ *state.ServiceSessionToken) {
			edgeErr := &EdgeError{
				Message:   "service session removed",
				Code:      sdkedge.ErrorCodeInvalidSession,
				RetryHint: sdkedge.RetryStartOver,
			}
			reason := "session ended"
			self.listener.factory.hostedServices.ensureSdkCloseSent(terminator, reason, edgeErr)
			terminator.close(self.listener.factory.hostedServices, true, reason)
		})
	}

	msg := sdkedge.NewStateConnectedMsg(connId)
	msg.ReplyTo(req)

	if assignIds {
		msg.PutBoolHeader(sdkedge.RouterProvidedConnId, true)
	}

	// this needs to go on the data channel to ensure it gets there before data gets there or a state closed msg
	err = msg.WithTimeout(5 * time.Second).SendAndWaitForWire(self.ch.GetDefaultSender())
	if err != nil {
		pfxlog.Logger().WithFields(sdkedge.GetLoggerFields(msg)).WithError(err).Error("failed to send bind success response")
	}

	if checkResult.replaceExisting {
		log.Info("sending replacement terminator success to sdk")
		terminator.NotifyEstablished(edge_ctrl_pb.CreateTerminatorResult_Success)
		if terminator.supportsInspect {
			// Use fire-and-forget inspect instead of blocking SendForReply.
			// The registry run loop will send the inspect request via TrySend,
			// retry on interval, and close the terminator if no valid response
			// is received within the timeout.
			// Queue in a goroutine to avoid blocking the bind response, which
			// could cause the SDK to time out waiting — the very problem we're
			// trying to avoid.
			go self.listener.factory.hostedServices.queuePostCreateInspect(terminator)
		}
	} else {
		log.Info("establishing terminator")
		self.listener.factory.hostedServices.EstablishTerminator(terminator)
		if terminator.supportsInspect {
			go self.listener.factory.hostedServices.queuePostCreateInspect(terminator)
		}
		if listenerId == "" {
			// only removed dupes with a scan if we don't have an sdk provided key
			self.listener.factory.hostedServices.cleanupDuplicates(terminator)
		}
	}

	if err = self.checkAccessIfOidc(serviceSessionToken.ServiceId, edge_ctrl_pb.PolicyType_BindPolicy); err != nil {
		log.WithError(err).Error("bind access lost while terminator setup, closing")
		edgeErr := &EdgeError{
			Message:   "bind access lost",
			Code:      sdkedge.ErrorCodeAccessDenied,
			RetryHint: sdkedge.RetryStartOver, // switch back to NotRetriable once timing issues are sorted out
			Cause:     err,
		}
		reason := "bind access lost"
		self.GetHostedServicesRegistry().ensureSdkCloseSent(terminator, reason, edgeErr)
		terminator.close(self.GetHostedServicesRegistry(), true, reason)
	}
}

// checkAccess runs the RDM-based access check (policy + posture) unconditionally.
// Used by code paths that don't have an equivalent posture-aware check elsewhere
// (notably the connect-v2 path, where there's no controller-issued service session
// whose creation would have done the check).
func (self *edgeClientConn) checkAccess(serviceId string, policyType edge_ctrl_pb.PolicyType) error {
	stateManager := self.listener.factory.stateManager
	grantingPolicy, err := stateManager.HasAccess(self.apiSessionToken.IdentityId, self.apiSessionToken.Id, serviceId, policyType)

	if err != nil {
		return err
	}

	if grantingPolicy == nil {
		policyTypeDescriptor := "dial"
		if policyType == edge_ctrl_pb.PolicyType_BindPolicy {
			policyTypeDescriptor = "bind"
		}
		return errors.Errorf("no access to service, failed %s access check", policyTypeDescriptor)
	}

	return nil
}

// checkAccessIfOidc is checkAccess for paths where legacy (non-OIDC) tokens have
// their authorization performed elsewhere — historically by the controller at
// service-session creation time. For OIDC tokens there's no such intermediate
// step, so the router checks locally via RDM.
func (self *edgeClientConn) checkAccessIfOidc(serviceId string, policyType edge_ctrl_pb.PolicyType) error {
	if !self.apiSessionToken.IsOidc() {
		return nil
	}
	return self.checkAccess(serviceId, policyType)
}

func (self *edgeClientConn) processUnbind(req *channel.Message, ch channel.Channel) {
	connId, _ := req.GetUint32Header(sdkedge.ConnIdHeader)
	sessionTokenStr := string(req.Body)

	apiSessionToken := state.GetApiSessionTokenFromCh(ch)

	log := pfxlog.ContextLogger(ch.Label()).
		WithFields(sdkedge.GetLoggerFields(req)).
		WithField("routerId", self.listener.id.Token)

	serviceSessionToken, err := self.listener.factory.stateManager.ParseServiceSessionJwt(sessionTokenStr, apiSessionToken)

	if err != nil {
		log.WithError(err).Warn("unable to verify service session token")
		self.sendStateClosedReply(err.Error(), req)
		return
	}

	if serviceSessionToken.Claims.Type != common.ServiceSessionTypeBind {
		msg := fmt.Sprintf("rejecting bind, invalid session type. expected %v, got %v", common.ServiceSessionTypeBind, serviceSessionToken.Claims.Type)
		log.Error(msg)
		self.sendStateClosedReply(msg, req)
		return
	}

	log = serviceSessionToken.AddLoggingFields(log)

	atLeastOneTerminatorRemoved := self.listener.factory.hostedServices.unbindSession(connId, serviceSessionToken, self)

	if !atLeastOneTerminatorRemoved {
		log.
			WithField("connId", connId).
			Info("no terminator found to unbind for token")
	}
}

func (self *edgeClientConn) processUpdateBind(req *channel.Message, ch channel.Channel) {
	connId, _ := req.GetUint32Header(sdkedge.ConnIdHeader)
	sessionTokenStr := string(req.Body)

	apiSessionToken := state.GetApiSessionTokenFromCh(ch)

	log := pfxlog.ContextLogger(ch.Label()).
		WithFields(sdkedge.GetLoggerFields(req)).
		WithField("routerId", self.listener.id.Token)

	serviceSessionToken, err := self.listener.factory.stateManager.ParseServiceSessionJwt(sessionTokenStr, apiSessionToken)

	if err != nil {
		log.WithError(err).Warn("unable to verify service session token")
		self.sendStateClosedReply(err.Error(), req)
		return
	}

	if serviceSessionToken.Claims.Type != common.ServiceSessionTypeBind {
		msg := fmt.Sprintf("rejecting bind, invalid session type. expected %v, got %v", common.ServiceSessionTypeBind, serviceSessionToken.Claims.Type)
		log.Error(msg)
		self.sendStateClosedReply(msg, req)
		return
	}

	log = serviceSessionToken.AddLoggingFields(log)

	terminators := self.listener.factory.hostedServices.getRelatedTerminators(connId, serviceSessionToken, self)

	if len(terminators) == 0 {
		log.Error("failed to update bind, no listener found")
		return
	}
	var cost *uint16
	if costVal, hasCost := req.GetUint16Header(sdkedge.CostHeader); hasCost {
		cost = &costVal
	}

	var precedence *edge_ctrl_pb.TerminatorPrecedence
	if precedenceData, hasPrecedence := req.Headers[sdkedge.PrecedenceHeader]; hasPrecedence && len(precedenceData) > 0 {
		val := edge_ctrl_pb.TerminatorPrecedence_Default
		edgePrecedence := sdkedge.Precedence(precedenceData[0])
		if edgePrecedence == sdkedge.PrecedenceRequired {
			val = edge_ctrl_pb.TerminatorPrecedence_Required
		} else if edgePrecedence == sdkedge.PrecedenceFailed {
			val = edge_ctrl_pb.TerminatorPrecedence_Failed
		}
		precedence = &val
	}

	ctrlCh := self.apiSessionToken.SelectModelUpdateCtrlCh(self.listener.factory.ctrls)

	for _, terminator := range terminators {
		// Recorded before anything is sent, so every later create for the terminator carries the update.
		if !terminator.updateCostAndPrecedence(cost, precedence) {
			log.WithField("terminator", terminator.terminatorId).
				Debug("terminator create pending, the update will be carried by a create")
			continue
		}

		if ctrlCh == nil {
			log.WithField("terminator", terminator.terminatorId).Error("no controller available, cannot update terminator")
			self.listener.factory.hostedServices.recreateAfterFailedUpdateAsync(terminator)
			continue
		}

		request := &edge_ctrl_pb.UpdateTerminatorRequest{
			SessionToken:    serviceSessionToken.Token(),
			Fingerprints:    self.fingerprints.Prints(),
			TerminatorId:    terminator.terminatorId,
			ApiSessionToken: serviceSessionToken.ApiSessionToken.GetToken(),
		}

		if cost != nil {
			request.UpdateCost = true
			request.Cost = uint32(*cost)
		}

		if precedence != nil {
			request.UpdatePrecedence = true
			request.Precedence = *precedence
		}

		log := log.WithField("terminator", terminator.terminatorId).
			WithField("precedence", request.Precedence).
			WithField("cost", request.Cost).
			WithField("updatingPrecedence", request.UpdatePrecedence).
			WithField("updatingCost", request.UpdateCost)

		log.Debug("updating terminator")

		timeout := self.listener.factory.ctrls.DefaultRequestTimeout()
		responseMsg, err := protobufs.MarshalTyped(request).WithTimeout(timeout).SendForReply(ctrlCh)
		if err := xgress_common.CheckForFailureResult(responseMsg, err, edge_ctrl_pb.ContentType_UpdateTerminatorResponseType); err != nil {
			log.WithError(err).Error("terminator update failed, re-creating terminator")
			self.listener.factory.hostedServices.recreateAfterFailedUpdateAsync(terminator)
		} else {
			log.Debug("terminator updated successfully")
		}
	}
}

func (self *edgeClientConn) processHealthEvent(req *channel.Message, ch channel.Channel) {
	sessionTokenStr := string(req.Body)

	apiSessionToken := state.GetApiSessionTokenFromCh(ch)

	log := pfxlog.ContextLogger(ch.Label()).
		WithFields(sdkedge.GetLoggerFields(req)).
		WithField("routerId", self.listener.id.Token)

	serviceSessionToken, err := self.listener.factory.stateManager.ParseServiceSessionJwt(sessionTokenStr, apiSessionToken)

	if err != nil {
		log.WithError(err).Warn("unable to verify service session token")
		self.sendStateClosedReply(err.Error(), req)
		return
	}

	log = serviceSessionToken.AddLoggingFields(log)

	ctrlCh := self.listener.factory.ctrls.AnyChannel()
	if ctrlCh == nil {
		log.Error("no controller available, cannot forward health event")
		return
	}

	terminator, ok := self.listener.factory.hostedServices.Get(serviceSessionToken.TokenId())

	if !ok {
		log.Error("failed to update bind, no listener found")
		return
	}

	checkPassed, _ := req.GetBoolHeader(sdkedge.HealthStatusHeader)

	request := &edge_ctrl_pb.HealthEventRequest{
		SessionToken:    serviceSessionToken.Token(),
		ApiSessionToken: serviceSessionToken.ApiSessionToken.GetToken(),
		Fingerprints:    self.fingerprints.Prints(),
		TerminatorId:    terminator.terminatorId,
		CheckPassed:     checkPassed,
	}

	log = log.WithField("terminator", terminator.terminatorId).WithField("checkPassed", checkPassed)
	log.Debug("sending health event")

	if err := protobufs.MarshalTyped(request).Send(ctrlCh); err != nil {
		log.WithError(err).Error("send of health event failed")
	}
}

func (self *edgeClientConn) processTraceRoute(msg *channel.Message, ch channel.Channel) {
	log := pfxlog.ContextLogger(ch.Label()).WithFields(sdkedge.GetLoggerFields(msg))

	hops, _ := msg.GetUint32Header(sdkedge.TraceHopCountHeader)
	if hops > 0 {
		hops--
		msg.PutUint32Header(sdkedge.TraceHopCountHeader, hops)
	}

	log.WithField("hops", hops).Debug("traceroute received")
	if hops > 0 {
		self.msgMux.HandleReceive(msg, ch)
	} else {
		go self.sendTraceRouteResponse(msg, ch)
	}
}

func (self *edgeClientConn) sendTraceRouteResponse(msg *channel.Message, ch channel.Channel) {
	ts, _ := msg.GetUint64Header(sdkedge.TimestampHeader)
	connId, _ := msg.GetUint32Header(sdkedge.ConnIdHeader)
	hops, _ := msg.GetUint32Header(sdkedge.TraceHopCountHeader)
	resp := sdkedge.NewTraceRouteResponseMsg(connId, hops, ts, "xgress/edge", "")
	resp.ReplyTo(msg)
	if msgUUID := msg.Headers[sdkedge.UUIDHeader]; msgUUID != nil {
		resp.Headers[sdkedge.UUIDHeader] = msgUUID
	}

	if err := ch.Send(resp); err != nil {
		pfxlog.ContextLogger(ch.Label()).WithFields(sdkedge.GetLoggerFields(msg)).
			WithError(err).Error("failed to send hop response")
	}
}

func (self *edgeClientConn) sendConnectedReply(req *channel.Message, response *ctrl_msg.CreateCircuitV2Response) {
	connId, _ := req.GetUint32Header(sdkedge.ConnIdHeader)

	msg := sdkedge.NewStateConnectedMsg(connId)
	msg.ReplyTo(req)

	if assignIds, _ := req.GetBoolHeader(sdkedge.RouterProvidedConnId); assignIds {
		msg.PutBoolHeader(sdkedge.RouterProvidedConnId, true)
	}

	msg.PutStringHeader(sdkedge.CircuitIdHeader, response.CircuitId)

	self.mapResponsePeerData(response.PeerData)
	for k, v := range response.PeerData {
		msg.Headers[int32(k)] = v
	}

	// this needs to go on the data channel to ensure it gets there before data gets there or a state closed msg
	err := msg.WithTimeout(5 * time.Second).SendAndWaitForWire(self.ch.GetDefaultSender())
	if err != nil {
		pfxlog.Logger().WithFields(sdkedge.GetLoggerFields(msg)).WithError(err).Error("failed to send state response")
		return
	}
}

// sendStateClosedDenial replies with a state-closed carrying the structured denial (cause code
// and, for posture denials, the failing check ids), so SDKs can present the failure's cause
// instead of parsing message text.
func (self *edgeClientConn) sendStateClosedDenial(edgeErr *EdgeError, req *channel.Message, headers ...channel.Headers) {
	connId, _ := req.GetUint32Header(sdkedge.ConnIdHeader)
	msg := sdkedge.NewStateClosedMsg(connId, edgeErr.Message)
	msg.ReplyTo(req)
	edgeErr.ApplyToMsg(msg)

	for _, h := range headers {
		for k, v := range h {
			msg.Headers[k] = v
		}
	}

	if err := msg.WithTimeout(5 * time.Second).SendAndWaitForWire(self.ch.GetDefaultSender()); err != nil {
		pfxlog.Logger().WithFields(sdkedge.GetLoggerFields(msg)).WithError(err).Error("failed to send state response")
	}
}

// sendStateClosedForDialError replies to a failed dial. When the failure carries a structured
// error it is passed through so the SDK can classify the refusal rather than parsing text.
func (self *edgeClientConn) sendStateClosedForDialError(err error, req *channel.Message, headers ...channel.Headers) {
	var edgeErr *EdgeError
	if errors.As(err, &edgeErr) {
		self.sendStateClosedDenial(edgeErr, req, headers...)
		return
	}
	self.sendStateClosedReply(err.Error(), req, headers...)
}

func (self *edgeClientConn) sendStateClosedReply(message string, req *channel.Message, headers ...channel.Headers) {
	connId, _ := req.GetUint32Header(sdkedge.ConnIdHeader)
	msg := sdkedge.NewStateClosedMsg(connId, message)
	msg.ReplyTo(req)

	if errorCode, found := req.GetUint32Header(sdkedge.ErrorCodeHeader); found {
		msg.PutUint32Header(sdkedge.ErrorCodeHeader, errorCode)
	}

	for _, h := range headers {
		for k, v := range h {
			msg.Headers[k] = v
		}
	}

	err := msg.WithTimeout(5 * time.Second).SendAndWaitForWire(self.ch.GetDefaultSender())
	if err != nil {
		pfxlog.Logger().WithFields(sdkedge.GetLoggerFields(msg)).WithError(err).Error("failed to send state response")
	}
}

func (self *edgeClientConn) processPostureResponse(msg *channel.Message, ch channel.Channel) {
	if msg.ContentType == int32(edge_client_pb.ContentType_PostureResponseType) {
		postureResponses := &edge_client_pb.PostureResponses{}

		if err := proto.Unmarshal(msg.Body, postureResponses); err != nil {
			pfxlog.Logger().WithError(err).Error("failed to unmarshal posture responses")
			return
		}

		// Applied on the read loop, not a goroutine: responses for one connection must apply in the
		// order sent, and the SDK reports posture before it dials or binds, so a dial arriving
		// behind a posture response must see that response already applied. The expensive part,
		// re-evaluating access and pushing state, is handed off inside ProcessPostureResponses.
		self.listener.factory.stateManager.ProcessPostureResponses(ch, postureResponses)
	}
}

func (self *edgeClientConn) processSubscribeToServiceUpdates(msg *channel.Message, ch channel.Channel) {
	req := &edge_client_pb.SubscribeToServiceUpdates{}
	if err := proto.Unmarshal(msg.Body, req); err != nil {
		pfxlog.Logger().WithError(err).Error("failed to unmarshal SubscribeToServiceUpdates")
		return
	}

	identityId := self.getIdentityId()
	if identityId == "" {
		pfxlog.Logger().Error("SubscribeToServiceUpdates received with no identity id")
		return
	}

	self.checkForStateListener()

	// Activate buffering BEFORE the snapshot's RDM read: a change scanned while the snapshot is
	// built accumulates as pending instead of being silently dropped (a drop would leave no gap
	// for the SDK to detect). snapshotPending defers the flush of those changes until the
	// snapshot is on the wire, preserving order.
	self.svcSubscription.Lock()
	self.svcSubscription.active = true
	self.svcSubscription.snapshotPending = true
	self.svcSubscription.pending = nil
	self.svcSubscription.pendingChecks = nil
	self.svcSubscription.pendingPostureState = false
	self.svcSubscription.pendingIndex = 0
	self.svcSubscription.fullSyncPending = false
	self.svcSubscription.Unlock()

	rdm := self.listener.factory.stateManager.RouterDataModel()
	cs := buildServiceSnapshot(rdm, identityId)

	b, err := proto.Marshal(cs)
	if err != nil {
		pfxlog.Logger().WithError(err).Error("failed to marshal ServiceChangeSet snapshot")
		self.deactivateServiceSubscription()
		return
	}

	reply := channel.NewMessage(sdkedge.ContentTypeServiceChangeSet, b)
	if err := ch.Send(reply); err != nil {
		pfxlog.Logger().WithError(err).Error("failed to send ServiceChangeSet snapshot")
		self.deactivateServiceSubscription()
		return
	}

	// Commit the snapshot index and flush any scan pass that completed during the build/send.
	// A completed batch at or below the snapshot index is already reflected in the snapshot and
	// drops; one above it flushes as the first incremental. Pending changes whose scan pass has
	// not completed remain buffered for that pass's NotifyBatchComplete. structuralSendMu keeps a
	// scan pass completing during the flush from sending its (higher-index) envelope first.
	self.structuralSendMu.Lock()
	self.svcSubscription.Lock()
	if !self.svcSubscription.active {
		// Unsubscribed while the snapshot was in flight; stay deactivated.
		self.svcSubscription.Unlock()
		self.structuralSendMu.Unlock()
		return
	}
	self.svcSubscription.snapshotPending = false
	self.svcSubscription.lastIndex = cs.Index
	fullSync := self.svcSubscription.fullSyncPending
	self.svcSubscription.fullSyncPending = false
	// The unconditional sendPostureState below covers any posture state owed by a batch that
	// completed during the snapshot, so the flag is just cleared.
	self.svcSubscription.pendingPostureState = false
	var pending map[string]edge_client_pb.Op
	var pendingChecks map[string]edge_client_pb.Op
	var pendingIndex int64
	if self.svcSubscription.pendingIndex != 0 {
		// When a full sync is owed, any completed batch is superseded by it (the sync is built
		// fresh, after those changes were applied to the RDM), so the batch is discarded.
		if !fullSync && self.svcSubscription.pendingIndex > cs.Index &&
			(len(self.svcSubscription.pending) > 0 || len(self.svcSubscription.pendingChecks) > 0) {
			pending = self.svcSubscription.pending
			pendingChecks = self.svcSubscription.pendingChecks
			pendingIndex = self.svcSubscription.pendingIndex
			self.svcSubscription.lastIndex = pendingIndex
		}
		self.svcSubscription.pending = nil
		self.svcSubscription.pendingChecks = nil
		self.svcSubscription.pendingIndex = 0
	}
	self.svcSubscription.Unlock()

	if fullSync {
		// The identity arrived in the RDM while the snapshot (built before it existed) was in
		// flight; follow the snapshot with a fresh authoritative full sync.
		self.sendFullSyncLocked(rdm)
	} else if pending != nil || pendingChecks != nil {
		self.sendIncrementalServiceChangeSet(rdm, pending, pendingChecks, cs.Index, pendingIndex)
	}
	self.structuralSendMu.Unlock()

	pfxlog.Logger().
		WithField("identityId", identityId).
		WithField("index", cs.Index).
		Debug("service update push subscription activated")

	// Follow the structural snapshot with the full initial posture state, so the SDK has pass/fail
	// for every check/policy from the moment it subscribes (matches the snapshot sequence:
	// ServiceChangeSet then PostureStateChange).
	self.sendPostureState()
}

// deactivateServiceSubscription clears all push subscription state for this connection,
// returning whether a subscription was active.
func (self *edgeClientConn) deactivateServiceSubscription() bool {
	self.svcSubscription.Lock()
	wasActive := self.svcSubscription.active
	self.svcSubscription.active = false
	self.svcSubscription.snapshotPending = false
	self.svcSubscription.pending = nil
	self.svcSubscription.pendingChecks = nil
	self.svcSubscription.pendingPostureState = false
	self.svcSubscription.pendingIndex = 0
	self.svcSubscription.fullSyncPending = false
	self.svcSubscription.Unlock()
	return wasActive
}

// processUnsubscribeFromServiceUpdates handles the SDK's push opt-out: incremental push
// deactivates, pending changes are discarded, and the RDM identity listener is un-pinned so the
// idle sweep may reclaim it once nothing else needs it. The SDK broadcasts unsubscribe to every
// connection, so receiving one on a never-subscribed connection is normal.
func (self *edgeClientConn) processUnsubscribeFromServiceUpdates(_ *channel.Message, _ channel.Channel) {
	if self.deactivateServiceSubscription() {
		pfxlog.Logger().
			WithField("identityId", self.getIdentityId()).
			Debug("service update push subscription deactivated")
	}
}

// sendFullServiceSync pushes an authoritative full-reset ServiceChangeSet (plus the full posture
// state) to a subscribed SDK, superseding whatever was sent before. Called when the identity's
// IdentityFullState notification fires — the subscribe-before-identity-synced recovery. When a
// subscribe snapshot is in flight, the sync is deferred to the subscribe path via fullSyncPending
// (sending here would race the snapshot send, which happens outside structuralSendMu, and a
// lower-index full reset arriving after this one would regress the SDK's view).
func (self *edgeClientConn) sendFullServiceSync() {
	self.structuralSendMu.Lock()

	self.svcSubscription.Lock()
	if !self.svcSubscription.active {
		self.svcSubscription.Unlock()
		self.structuralSendMu.Unlock()
		return
	}
	if self.svcSubscription.snapshotPending {
		self.svcSubscription.fullSyncPending = true
		self.svcSubscription.Unlock()
		self.structuralSendMu.Unlock()
		return
	}
	self.svcSubscription.Unlock()

	rdm := self.listener.factory.stateManager.RouterDataModel()
	sent := self.sendFullSyncLocked(rdm)
	self.structuralSendMu.Unlock()

	if sent {
		// Match the subscribe sequence: structure first, then the full posture state, so the SDK
		// can attach pass/fail to the checks and policies it just learned about.
		self.sendPostureState()
	}
}

// sendFullSyncLocked builds and sends a full-reset ServiceChangeSet for the identity's current
// RDM state, advancing lastIndex. Returns whether an envelope was sent: a sync at or below the
// last emitted index is dropped (already covered — e.g. a duplicate IdentityFullState
// notification). Buffered pending changes are left alone; a scan pass completing later is dropped
// or chained by NotifyBatchComplete's index guard as usual. Caller must hold structuralSendMu.
func (self *edgeClientConn) sendFullSyncLocked(rdm *common.RouterDataModel) bool {
	cs := buildServiceSnapshot(rdm, self.getIdentityId())

	self.svcSubscription.Lock()
	if !self.svcSubscription.active || cs.Index <= self.svcSubscription.lastIndex {
		self.svcSubscription.Unlock()
		return false
	}
	self.svcSubscription.lastIndex = cs.Index
	self.svcSubscription.Unlock()

	b, err := proto.Marshal(cs)
	if err != nil {
		pfxlog.Logger().WithError(err).Error("failed to marshal full sync ServiceChangeSet")
		return false
	}

	msg := channel.NewMessage(sdkedge.ContentTypeServiceChangeSet, b)
	if err := self.ch.GetChannel().Send(msg); err != nil {
		pfxlog.Logger().WithError(err).Error("failed to send full sync ServiceChangeSet")
		return false
	}

	pfxlog.Logger().
		WithField("identityId", self.getIdentityId()).
		WithField("index", cs.Index).
		Debug("sent full service sync to subscribed SDK")
	return true
}

// minPostureResyncInterval is the shortest gap between honouring posture resync requests on one
// connection. A conforming SDK asks at most once per detected gap and waits for the answer, so
// this only bounds a client that asks faster than that.
const minPostureResyncInterval = time.Second

func (self *edgeClientConn) processResyncPostureState(_ *channel.Message, _ channel.Channel) {
	if !self.isServiceSubscriptionActive() {
		return
	}

	if !self.claimPostureResync() {
		return
	}

	self.sendPostureState()
}

// claimPostureResync reports whether a resync should be sent now. Requests arriving inside the
// rate limit are not answered immediately and not discarded either: one is deferred to the end of
// the current interval, because an SDK that asked will not ask again until it is answered, and
// dropping the request would leave it on stale posture state until some unrelated change happened
// to push new state. Repeated requests inside one interval collapse into that single deferred send.
func (self *edgeClientConn) claimPostureResync() bool {
	self.posture.resync.Lock()
	defer self.posture.resync.Unlock()

	now := time.Now()
	if elapsed := now.Sub(self.posture.resync.lastSentAt); elapsed >= minPostureResyncInterval {
		self.posture.resync.lastSentAt = now
		return true
	} else if self.posture.resync.deferredSend == nil {
		self.posture.resync.deferredSend = time.AfterFunc(minPostureResyncInterval-elapsed, self.sendDeferredPostureResync)
	}

	return false
}

// discardPendingPostureState drops any queued posture state change. The writer's send unblocks
// when the channel closes; this keeps it from writing state nobody can receive on its way out.
func (self *edgeClientConn) discardPendingPostureState() {
	self.posture.send.Lock()
	defer self.posture.send.Unlock()
	self.posture.send.pending = false
}

// cancelDeferredPostureResync stops a pending deferred resync, so a closing connection is not
// kept alive by its timer.
func (self *edgeClientConn) cancelDeferredPostureResync() {
	self.posture.resync.Lock()
	defer self.posture.resync.Unlock()

	if self.posture.resync.deferredSend != nil {
		self.posture.resync.deferredSend.Stop()
		self.posture.resync.deferredSend = nil
	}
}

func (self *edgeClientConn) sendDeferredPostureResync() {
	self.posture.resync.Lock()
	self.posture.resync.deferredSend = nil
	self.posture.resync.lastSentAt = time.Now()
	self.posture.resync.Unlock()

	if self.ch.GetChannel().IsClosed() || !self.isServiceSubscriptionActive() {
		return
	}

	self.sendPostureState()
}

// sendPostureState pushes a full PostureStateChange to the SDK. Used for the initial state on
// subscribe and for SDK-requested resyncs. No-op if the connection has no api session.
func (self *edgeClientConn) sendPostureState() {
	if self.apiSessionToken == nil {
		return
	}

	self.emitPostureStateChange()
}

// emitPostureStateChange queues a write of the connection's posture state to the SDK and returns
// without waiting for it. All PostureStateChange emission funnels through here. The state written
// is read by the writer when it builds the message, not by the caller.
//
// It does not write to the channel itself because callers include the connection read loop and
// the shared posture evaluation pool: a peer that stops reading would otherwise park the caller
// on a full send queue, stalling that connection's reads or, worse, posture enforcement for every
// other identity. Calls made while a write is in flight collapse into one further write.
func (self *edgeClientConn) emitPostureStateChange() {
	self.posture.send.Lock()
	self.posture.send.pending = true
	startWriter := !self.posture.send.writing
	if startWriter {
		self.posture.send.writing = true
	}
	self.posture.send.Unlock()

	if startWriter {
		go self.writePostureStateChanges()
	}
}

// writePostureStateChanges writes posture state to the SDK until none is owed, then exits. It is
// started on demand by emitPostureStateChange and is the only writer of PostureStateChange
// messages on this connection, which is what keeps the sequence the SDK sees contiguous.
func (self *edgeClientConn) writePostureStateChanges() {
	for {
		self.posture.send.Lock()
		if !self.posture.send.pending {
			// Released under the same lock a producer queues on, so a state change queued from
			// here on starts a new writer rather than being dropped.
			self.posture.send.writing = false
			self.posture.send.Unlock()
			return
		}
		self.posture.send.pending = false
		self.posture.send.Unlock()

		self.writePostureStateChange()
	}
}

// writePostureStateChange assigns the next posture seq and writes the connection's current posture
// state, evaluated against the current RDM, to the SDK. Only writePostureStateChanges may call it:
// seq is assigned here rather than at queue time, so concurrent writers would produce out-of-order
// seqs, which the SDK reads as gaps.
func (self *edgeClientConn) writePostureStateChange() {
	stateManager := self.listener.factory.stateManager
	rdm := stateManager.RouterDataModel()
	var data *posture.InstanceData
	if apiSession := self.apiSessionToken; apiSession != nil {
		data = stateManager.GetPostureData(apiSession.Id)
	}

	seq := self.posture.seq.Inc()
	ps := buildPostureStateChange(seq, rdm, self.getIdentityId(), data)

	b, err := proto.Marshal(ps)
	if err != nil {
		pfxlog.Logger().WithError(err).Error("failed to marshal PostureStateChange")
		return
	}

	msg := channel.NewMessage(sdkedge.ContentTypePostureStateChange, b)

	// An unbounded send is deliberate: this goroutine exists to drain the queue into the channel,
	// so blocking here is the backpressure, and nothing else is behind it. A peer that stops
	// reading parks this writer only; the send unblocks when the channel closes.
	if err := self.ch.GetChannel().Send(msg); err != nil {
		pfxlog.Logger().WithError(err).Error("failed to send PostureStateChange")
	}
}

// buildConfigData resolves the config bodies an identity should use for a service and converts them
// to wire form. Returns nil when the service has no configs in scope for the identity.
func buildConfigData(rdm *common.RouterDataModel, identity *common.Identity, serviceId string) []*edge_client_pb.ConfigData {
	resolved := rdm.GetIdentityServiceConfigs(identity, serviceId)
	if len(resolved) == 0 {
		return nil
	}

	result := make([]*edge_client_pb.ConfigData, 0, len(resolved))
	for _, cfg := range resolved {
		result = append(result, &edge_client_pb.ConfigData{
			TypeId:   cfg.TypeId,
			TypeName: cfg.TypeName,
			DataJson: cfg.DataJson,
		})
	}
	return result
}

// buildServiceSnapshot builds a full-state ServiceChangeSet (previousIndex=-1) for the
// given identity from the current RDM. Every service the identity can access is included
// along with the PolicyDef and PostureCheckDef entries they reference.
func buildServiceSnapshot(rdm *common.RouterDataModel, identityId string) *edge_client_pb.ServiceChangeSet {
	cs := &edge_client_pb.ServiceChangeSet{
		Index:         int64(rdm.CurrentIndex()),
		PreviousIndex: -1,
	}

	identity, ok := rdm.Identities.Get(identityId)
	if !ok {
		return cs
	}

	// accumulate policyIds per service, plus collect services/policies/checks
	servicePolicyIds := map[string][]string{}
	services := map[string]*common.Service{}
	policies := map[string]*common.ServicePolicy{}
	checks := map[string]*common.PostureCheck{}

	identity.IterateServicePolicies(func(policyId string) {
		policy, ok := rdm.ServicePolicies.Get(policyId)
		if !ok {
			return
		}
		policies[policyId] = policy

		policy.Services.IterCb(func(serviceId string, _ struct{}) {
			if svc, ok := rdm.Services.Get(serviceId); ok {
				services[serviceId] = svc
				servicePolicyIds[serviceId] = append(servicePolicyIds[serviceId], policyId)
			}
		})

		policy.PostureChecks.IterCb(func(checkId string, _ struct{}) {
			if _, present := checks[checkId]; !present {
				if check, ok := rdm.PostureChecks.Get(checkId); ok {
					checks[checkId] = check
				}
			}
		})
	})

	for serviceId, svc := range services {
		cs.Services = append(cs.Services, &edge_client_pb.ServiceDef{
			Op:                 edge_client_pb.Op_Added,
			Id:                 serviceId,
			Name:               svc.Name,
			EncryptionRequired: svc.EncryptionRequired,
			Configs:            svc.Configs,
			PolicyIds:          servicePolicyIds[serviceId],
			ConfigData:         buildConfigData(rdm, identity, serviceId),
		})
	}

	for policyId, policy := range policies {
		policyType := edge_client_pb.PolicyType_Dial
		if policy.IsBind() {
			policyType = edge_client_pb.PolicyType_Bind
		}

		var postureCheckIds []string
		policy.PostureChecks.IterCb(func(id string, _ struct{}) {
			postureCheckIds = append(postureCheckIds, id)
		})

		cs.Policies = append(cs.Policies, &edge_client_pb.PolicyDef{
			Op:              edge_client_pb.Op_Added,
			Id:              policyId,
			Type:            policyType,
			PostureCheckIds: postureCheckIds,
		})
	}

	for checkId, check := range checks {
		cs.PostureChecks = append(cs.PostureChecks, buildPostureCheckDef(checkId, check))
	}

	return cs
}

func (self *edgeClientConn) NotifyBatchComplete(rdm *common.RouterDataModel, index uint64) {
	if self.postureRevalidationRequested.CompareAndSwap(true, false) {
		self.revalidatePostureAccess()
	}
	// Serialized with the subscribe path's deferred flush so index commits and their sends hit
	// the wire in order (see structuralSendMu).
	if self.flushServiceChangeBatch(rdm, index) {
		// The pass carried posture-check definition changes; the re-evaluation they triggered can
		// flip pass/fail without any posture-data mutation, so follow the envelope with a fresh
		// full posture state. Sent outside structuralSendMu (matches the subscribe sequence:
		// structure first, then state).
		self.sendPostureState()
	}
}

// flushServiceChangeBatch commits and sends a completed scan pass's envelope (service changes and
// posture-check definition changes), returning whether a follow-up posture state is owed.
func (self *edgeClientConn) flushServiceChangeBatch(rdm *common.RouterDataModel, index uint64) bool {
	self.structuralSendMu.Lock()
	defer self.structuralSendMu.Unlock()

	self.svcSubscription.Lock()
	if !self.svcSubscription.active || (len(self.svcSubscription.pending) == 0 && len(self.svcSubscription.pendingChecks) == 0) {
		self.svcSubscription.Unlock()
		return false
	}
	// A subscribe snapshot is being built/sent: hold the accumulated changes; the subscribe path
	// flushes or drops them once the snapshot is on the wire, preserving wire order.
	if self.svcSubscription.snapshotPending {
		self.svcSubscription.pendingIndex = int64(index)
		self.svcSubscription.Unlock()
		return false
	}
	// A batch at or below the last emitted index is already covered by what was sent (the
	// subscribe snapshot or a full sync, both of which carry full defs and are followed by a full
	// posture state); drop it rather than emitting an envelope whose index regresses.
	if int64(index) <= self.svcSubscription.lastIndex {
		lastIndex := self.svcSubscription.lastIndex
		self.svcSubscription.pending = nil
		self.svcSubscription.pendingChecks = nil
		self.svcSubscription.pendingPostureState = false
		self.svcSubscription.Unlock()
		pfxlog.Logger().
			WithField("identityId", self.getIdentityId()).
			Debugf("dropping service change batch at index %d: at or below last emitted index %d", index, lastIndex)
		return false
	}
	pending := self.svcSubscription.pending
	pendingChecks := self.svcSubscription.pendingChecks
	sendState := self.svcSubscription.pendingPostureState
	self.svcSubscription.pending = nil
	self.svcSubscription.pendingChecks = nil
	self.svcSubscription.pendingPostureState = false
	prevIndex := self.svcSubscription.lastIndex
	self.svcSubscription.lastIndex = int64(index)
	self.svcSubscription.Unlock()

	self.sendIncrementalServiceChangeSet(rdm, pending, pendingChecks, prevIndex, int64(index))
	return sendState
}

// sendIncrementalServiceChangeSet builds and sends one incremental ServiceChangeSet envelope for
// the given pending service and posture-check changes. Shared by the scan-pass flush
// (NotifyBatchComplete) and the subscribe path's deferred flush.
func (self *edgeClientConn) sendIncrementalServiceChangeSet(rdm *common.RouterDataModel, pending map[string]edge_client_pb.Op, pendingChecks map[string]edge_client_pb.Op, prevIndex, index int64) {
	cs := buildIncrementalServiceChangeSet(rdm, self.getIdentityId(), pending, pendingChecks, prevIndex, index)

	b, err := proto.Marshal(cs)
	if err != nil {
		pfxlog.Logger().WithError(err).Error("failed to marshal incremental ServiceChangeSet")
		return
	}

	msg := channel.NewMessage(sdkedge.ContentTypeServiceChangeSet, b)
	if err := self.ch.GetChannel().Send(msg); err != nil {
		pfxlog.Logger().WithError(err).Error("failed to send incremental ServiceChangeSet")
	}
}

func buildIncrementalServiceChangeSet(rdm *common.RouterDataModel, identityId string, pending map[string]edge_client_pb.Op, pendingChecks map[string]edge_client_pb.Op, prevIndex, index int64) *edge_client_pb.ServiceChangeSet {
	cs := &edge_client_pb.ServiceChangeSet{
		Index:         index,
		PreviousIndex: prevIndex,
	}

	identity, hasIdentity := rdm.Identities.Get(identityId)
	policies := map[string]*common.ServicePolicy{}
	checks := map[string]*common.PostureCheck{}

	for serviceId, op := range pending {
		if op == edge_client_pb.Op_Removed {
			cs.Services = append(cs.Services, &edge_client_pb.ServiceDef{
				Op: edge_client_pb.Op_Removed,
				Id: serviceId,
			})
			continue
		}

		svc, ok := rdm.Services.Get(serviceId)
		if !ok {
			continue
		}

		var policyIds []string
		if hasIdentity {
			identity.IterateServicePolicies(func(policyId string) {
				policy, ok := rdm.ServicePolicies.Get(policyId)
				if !ok || !policy.Services.Has(serviceId) {
					return
				}
				policyIds = append(policyIds, policyId)
				policies[policyId] = policy
				policy.PostureChecks.IterCb(func(checkId string, _ struct{}) {
					if _, present := checks[checkId]; !present {
						if check, ok := rdm.PostureChecks.Get(checkId); ok {
							checks[checkId] = check
						}
					}
				})
			})
		}

		var configData []*edge_client_pb.ConfigData
		if hasIdentity {
			configData = buildConfigData(rdm, identity, serviceId)
		}

		cs.Services = append(cs.Services, &edge_client_pb.ServiceDef{
			Op:                 op,
			Id:                 serviceId,
			Name:               svc.Name,
			EncryptionRequired: svc.EncryptionRequired,
			Configs:            svc.Configs,
			PolicyIds:          policyIds,
			ConfigData:         configData,
		})
	}

	for policyId, policy := range policies {
		policyType := edge_client_pb.PolicyType_Dial
		if policy.IsBind() {
			policyType = edge_client_pb.PolicyType_Bind
		}
		var postureCheckIds []string
		policy.PostureChecks.IterCb(func(id string, _ struct{}) {
			postureCheckIds = append(postureCheckIds, id)
		})
		cs.Policies = append(cs.Policies, &edge_client_pb.PolicyDef{
			Op:              edge_client_pb.Op_Added,
			Id:              policyId,
			Type:            policyType,
			PostureCheckIds: postureCheckIds,
		})
	}

	for checkId, check := range checks {
		def := buildPostureCheckDef(checkId, check)
		// A check both referenced by a changed service's closure and directly changed this pass
		// carries its delta op instead of the closure's default Added.
		if op, changed := pendingChecks[checkId]; changed && op != edge_client_pb.Op_Removed {
			def.Op = op
		}
		cs.PostureChecks = append(cs.PostureChecks, def)
	}

	// Posture-check DEFINITION changes ship as just the changed defs — membership did not change,
	// so no service or policy entries accompany them; the SDK maps them to affected services via
	// its cached references. Checks already emitted via a changed service's closure above are not
	// repeated.
	for checkId, op := range pendingChecks {
		if _, emitted := checks[checkId]; emitted {
			continue
		}
		if check, ok := rdm.PostureChecks.Get(checkId); ok && op != edge_client_pb.Op_Removed {
			def := buildPostureCheckDef(checkId, check)
			def.Op = op
			cs.PostureChecks = append(cs.PostureChecks, def)
		} else {
			// Removed — or changed then deleted within the pass, where the removal is what the
			// SDK needs. Removed entries are id-only.
			cs.PostureChecks = append(cs.PostureChecks, &edge_client_pb.PostureCheckDef{
				Op: edge_client_pb.Op_Removed,
				Id: checkId,
			})
		}
	}

	return cs
}

// SendPostureStateChange implements state.PostureStateNotifier. It is a no-op until the SDK has
// subscribed to service updates.
func (self *edgeClientConn) SendPostureStateChange() {
	if !self.isServiceSubscriptionActive() {
		return
	}

	self.emitPostureStateChange()
}

// buildPostureStateChange evaluates identityId's posture checks in rdm against data, stamped with
// rdm's index. Nil data fails every check.
func buildPostureStateChange(seq uint64, rdm *common.RouterDataModel, identityId string, data *posture.InstanceData) *edge_client_pb.PostureStateChange {
	ps := &edge_client_pb.PostureStateChange{
		Seq:             seq,
		StructuralIndex: rdm.CurrentIndex(),
		GeneratedAt:     timestamppb.Now(),
	}

	identity, ok := rdm.Identities.Get(identityId)
	if !ok {
		return ps
	}

	// checkResults maps checkId → isPassing; deduplicates checks appearing in multiple policies.
	checkResults := map[string]bool{}

	identity.IterateServicePolicies(func(policyId string) {
		policy, ok := rdm.ServicePolicies.Get(policyId)
		if !ok {
			return
		}

		policyPassing := true
		policy.PostureChecks.IterCb(func(checkId string, _ struct{}) {
			check, ok := rdm.PostureChecks.Get(checkId)
			if !ok {
				policyPassing = false
				return
			}
			passing := data != nil && posture.EvaluatePostureCheck(check.DataStatePostureCheck, data) == nil
			checkResults[checkId] = passing
			if !passing {
				policyPassing = false
			}
		})

		ps.PolicyStates = append(ps.PolicyStates, &edge_client_pb.PostureStateChange_PolicyState{
			PolicyId:  policyId,
			IsPassing: policyPassing,
		})
	})

	now := time.Now()
	for checkId, passing := range checkResults {
		check, ok := rdm.PostureChecks.Get(checkId)
		if !ok {
			continue
		}

		cs := &edge_client_pb.PostureStateChange_CheckState{
			CheckId:   checkId,
			IsPassing: passing,
		}

		// The pushed expiry is the earliest applicable MFA deadline — the MFA timeout and any
		// pending wake/unlock re-prompt grace period — matching what evaluation enforces.
		if mfa := check.GetMfa(); mfa != nil {
			if expiresAt := posture.MfaExpiresAt(mfa, data); expiresAt != nil {
				cs.TimeoutAt = timestamppb.New(*expiresAt)
				remaining := int32(expiresAt.Sub(now).Seconds())
				if remaining < 0 {
					remaining = 0
				}
				cs.TimeoutRemainingSeconds = remaining
			}
		}

		ps.CheckStates = append(ps.CheckStates, cs)
	}

	return ps
}

func buildPostureCheckDef(id string, check *common.PostureCheck) *edge_client_pb.PostureCheckDef {
	def := &edge_client_pb.PostureCheckDef{
		Op:   edge_client_pb.Op_Added,
		Id:   id,
		Type: check.GetTypeId(),
	}

	if mfa := check.GetMfa(); mfa != nil {
		def.PromptOnWake = mfa.GetPromptOnWake()
		def.PromptOnUnlock = mfa.GetPromptOnUnlock()
		def.PromptGracePeriodSeconds = int32(posture.PromptGracePeriod.Seconds())
		def.TimeoutSeconds = mfa.GetTimeoutSeconds()
	}

	if pm := check.GetProcessMulti(); pm != nil {
		def.Semantic = pm.GetSemantic()
		for _, p := range pm.GetProcesses() {
			def.Processes = append(def.Processes, &edge_client_pb.PostureCheckDef_Process{
				OsType: p.GetOsType(),
				Path:   p.GetPath(),
			})
		}
	}

	// Normalize a single PROCESS check into a one-element PROCESS_MULTI so the SDK only ever handles
	// one process-check shape. AllOf is trivially correct for a single process. The PROCESS type is
	// never sent on the wire.
	if p := check.GetProcess(); p != nil {
		def.Type = "PROCESS_MULTI"
		def.Semantic = "AllOf"
		def.Processes = append(def.Processes, &edge_client_pb.PostureCheckDef_Process{
			OsType: p.GetOsType(),
			Path:   p.GetPath(),
		})
	}

	return def
}

func (self *edgeClientConn) processTokenUpdate(req *channel.Message, ch channel.Channel) {
	currentApiSession := state.GetApiSessionTokenFromCh(ch)

	if currentApiSession == nil || currentApiSession.JwtToken == nil || currentApiSession.Claims.ApiSessionId == "" {
		retErr := NewInvalidApiSessionType("current connection isn't authenticated via JWT beater tokens, unable to switch to them")
		reply := sdkedge.NewUpdateTokenFailedMsg(retErr)

		retErr.ApplyToMsg(reply)

		if err := reply.ReplyTo(req).WithTimeout(5 * time.Second).SendAndWaitForWire(ch); err != nil {
			logrus.WithError(err).WithField("reqSeq", reply.Sequence()).Error("failed to send error: " + err.Error())
		}
		_ = ch.Close()
		return
	}

	newTokenStr := string(req.Body)

	if !xgress_common.IsBearerToken(newTokenStr) {
		retErr := NewInvalidApiSessionTokenError("invalid token, could not be parsed")
		reply := sdkedge.NewUpdateTokenFailedMsg(retErr)

		retErr.ApplyToMsg(reply)

		if err := reply.ReplyTo(req).WithTimeout(5 * time.Second).SendAndWaitForWire(ch); err != nil {
			logrus.WithError(err).WithField("reqSeq", reply.Sequence()).Error("failed to send error: " + err.Error())
		}
		_ = ch.Close()
		return
	}

	newApiSessionToken, err := self.listener.factory.stateManager.ParseApiSessionJwt(newTokenStr)

	if err != nil {
		retErr := NewInvalidApiSessionTokenError("invalid token, invalid signature")
		reply := sdkedge.NewUpdateTokenFailedMsg(retErr)

		retErr.ApplyToMsg(reply)

		if err := reply.ReplyTo(req).WithTimeout(5 * time.Second).SendAndWaitForWire(ch); err != nil {
			logrus.WithError(err).WithField("reqSeq", reply.Sequence()).Error("failed to send error: " + err.Error())
		}
		_ = ch.Close()
		return
	}

	if newApiSessionToken.Claims.ApiSessionId != currentApiSession.Claims.ApiSessionId {
		retErr := NewInvalidApiSessionTokenError("invalid token, API session id does not match")
		reply := sdkedge.NewUpdateTokenFailedMsg(retErr)

		retErr.ApplyToMsg(reply)

		if err := reply.ReplyTo(req).WithTimeout(5 * time.Second).SendAndWaitForWire(ch); err != nil {
			logrus.WithError(err).WithField("reqSeq", reply.Sequence()).Error("failed to send error: " + err.Error())
		}
		_ = ch.Close()
		return
	}

	if err := self.listener.factory.stateManager.HandleClientApiSessionTokenUpdate(newApiSessionToken); err != nil {
		retErr := NewInvalidApiSessionTokenError(err.Error())
		reply := sdkedge.NewUpdateTokenFailedMsg(errors.Wrap(err, ""))

		retErr.ApplyToMsg(reply)

		if err := reply.ReplyTo(req).WithTimeout(5 * time.Second).SendAndWaitForWire(ch); err != nil {
			logrus.WithError(err).WithField("reqSeq", reply.Sequence()).Error("failed to send error: " + err.Error())
		}

		_ = ch.Close()
		return
	}

	reply := sdkedge.NewUpdateTokenSuccessMsg()
	reply.ReplyTo(req)

	if err := ch.Send(reply); err != nil {
		logrus.WithError(err).WithField("reqSeq", reply.Sequence()).Error("error responding to token update request with success")
	}
}

func (self *edgeClientConn) handleXgClose(msg *channel.Message, _ channel.Channel) {
	circuitId := string(msg.Body)
	log := pfxlog.Logger().WithField("circuitId", circuitId)
	if edgeForwarder, ok := self.xgCircuits.Get(circuitId); ok {
		log.Debug("received close request from sdk, closing sdk-xg circuit")
		go self.cleanupXgressCircuit(edgeForwarder)
	} else {
		log.Debug("received close request from sdk, but no edge forwarder found")
	}
}

func (self *edgeClientConn) handleXgPayload(msg *channel.Message, _ channel.Channel) {
	payload, err := xgress.UnmarshallPayload(msg)
	if err != nil {
		pfxlog.Logger().WithError(err).Error("failed to unmarshal xgress payload")
		return
	}

	edgeFwd, _ := self.xgCircuits.Get(payload.CircuitId)
	if edgeFwd == nil {
		if !payload.IsCircuitEndFlagSet() && !payload.IsFlagEOFSet() {
			pfxlog.Logger().WithFields(payload.GetLoggerFields()).Debug("no xgress edge forwarder for circuit")
		}
		// a circuit is registered here before its SDK learns the circuit id, on both the dial and the
		// hosting side, so the circuit is gone. An end of circuit means the SDK is already closing.
		if !payload.IsCircuitEndFlagSet() && !payload.IsFlagWriteFailedSet() {
			self.sendWriteFailed(msg, payload)
		}
		return
	}

	if err = self.forwarder.ForwardPayload(edgeFwd.address, payload, 0); err != nil {
		if !payload.IsCircuitEndFlagSet() && !payload.IsFlagEOFSet() {
			pfxlog.Logger().WithFields(payload.GetLoggerFields()).WithError(err).Debug("failed to forward payload")
		}

		if !channel.IsTimeout(err) {
			self.forwarder.ReportForwardingFault(payload.CircuitId, "") // ctrlId will be filled in by forwarder, if possible
		}
	} else {
		if !payload.IsRetransmitFlagSet() {
			edgeFwd.metrics.Rx(edgeFwd, edgeFwd.originator, payload)
		}
	}
}

// sendWriteFailed answers an SDK payload, sent on msg for a circuit this router doesn't have, with a
// write-failed payload, which makes the SDK's xgress close its send buffer and stop sending on the
// circuit. It doesn't block, and drops the reply when the send queue is full; the SDK's next
// retransmit brings another.
func (self *edgeClientConn) sendWriteFailed(msg *channel.Message, payload *xgress.Payload) {
	connId, _ := msg.GetUint32Header(sdkedge.ConnIdHeader)
	reply := &xgress.Payload{
		CircuitId: payload.CircuitId,
		Flags:     xgress.SetOriginatorFlag(uint32(xgress.PayloadFlagWriteFailed), payload.GetOriginator().Invert()),
	}
	replyMsg := reply.Marshall()
	replyMsg.PutUint32Header(sdkedge.ConnIdHeader, connId)

	sent, err := self.ch.GetDefaultSender().TrySend(replyMsg)
	if err != nil {
		pfxlog.Logger().WithFields(payload.GetLoggerFields()).WithError(err).Debug("failed to send write failed for unknown circuit")
	} else if !sent {
		self.listener.droppedMsgMeter.Mark(1)
	}
}

// handleXgControl handles an xgress control message sent by an SDK-side xgress
// conn. For trace route requests, the SDK-side channel sequence is stashed into
// ControlUserVal so the eventual response can be correlated back via
// ReplyForHeader at this (initiator) router's xgEdgeForwarder.SendControl.
// For trace route responses, the upstream ControlUserVal must be preserved
// unchanged — it holds the initiator's request sequence and is what lets the
// response reach the initiator SDK's SendForReply waiter. Lookup is
// circuit-id-keyed via xgCircuits.
func (self *edgeClientConn) handleXgControl(msg *channel.Message, _ channel.Channel) {
	ctrl, err := xgress.UnmarshallControl(msg)
	if err != nil {
		pfxlog.Logger().WithError(err).Error("failed to unmarshal xgress control from sdk")
		return
	}
	if ctrl.Headers == nil {
		ctrl.Headers = channel.Headers{}
	}
	if ctrl.Type == xgress.ControlTypeTraceRoute {
		ctrl.Headers.PutUint32Header(xgress.ControlUserVal, uint32(msg.Sequence()))
	}

	edgeFwd, _ := self.xgCircuits.Get(ctrl.CircuitId)
	if edgeFwd == nil {
		pfxlog.Logger().WithField("circuitId", ctrl.CircuitId).Error("no edge forwarder found for xgress control")
		return
	}

	if err = self.forwarder.ForwardControl(edgeFwd.address, ctrl); err != nil {
		pfxlog.Logger().WithField("circuitId", ctrl.CircuitId).WithError(err).Error("failed to forward xgress control")
	}
}

func (self *edgeClientConn) handleXgAcknowledgement(req *channel.Message, _ channel.Channel) {
	ack, err := xgress.UnmarshallAcknowledgement(req)
	if err != nil {
		// pfxlog.Logger().WithError(err).Error("failed to unmarshal xgress acknowledgement")

		// send a close, since we can't forward anything
		connId, _ := req.GetUint32Header(sdkedge.ConnIdHeader)
		msg := sdkedge.NewStateClosedMsg(connId, "xgress closed")
		msg.PutUint32Header(sdkedge.ConnIdHeader, connId)
		_, _ = self.ch.GetControlSender().TrySend(msg)

		return
	}

	edgeFwd, _ := self.xgCircuits.Get(ack.CircuitId)
	if edgeFwd == nil {
		pfxlog.Logger().WithField("circuitId", ack.CircuitId).Debug("no edge forwarder found for edge circuit")
		return
	}

	if err = self.forwarder.ForwardAcknowledgement(edgeFwd.address, ack); err != nil {
		pfxlog.Logger().WithFields(ack.GetLoggerFields()).WithError(err).Error("failed to forward acknowledgement")
	}
}

type connectHandler interface {
	Init(ctx *connectContext) bool
	FinishConnect(ctx *connectContext, response *ctrl_msg.CreateCircuitV2Response, err error)
}

type connectContext struct {
	SdkConn             *edgeClientConn
	Log                 *logrus.Entry
	Req                 *channel.Message
	ConnId              uint32
	CtrlId              string
	PolicyType          edge_ctrl_pb.PolicyType
	ServiceSessionToken *state.ServiceSessionToken
	ServiceId           string // used by ConnectV2 when no ServiceSessionToken is available
}

type nonXgConnectHandler struct {
	conn *edgeXgressConn
}

func (self *nonXgConnectHandler) Init(ctx *connectContext) bool {
	self.conn = &edgeXgressConn{
		mux:        ctx.SdkConn.msgMux,
		MsgChannel: *sdkedge.NewEdgeMsgChannel(ctx.SdkConn.ch, ctx.ConnId),
		seq:        NewMsgQueue(4),
	}

	// V1 carries the service id on the token; V2 carries it directly on ctx.
	// Either way, ConnState.ServiceId is the single source of truth downstream.
	serviceId := ctx.ServiceId
	if ctx.ServiceSessionToken != nil {
		serviceId = ctx.ServiceSessionToken.ServiceId
	}

	self.conn.SetData(&state.ConnState{
		ServiceSessionToken: ctx.ServiceSessionToken,
		ApiSessionToken:     ctx.SdkConn.apiSessionToken,
		ServiceId:           serviceId,
		PolicyType:          edge_ctrl_pb.PolicyType_DialPolicy,
	})

	// need to remove session remove listener on close
	// V2 (sessionless) dials have no ServiceSessionToken, so skip the legacy listener
	if ctx.ServiceSessionToken != nil {
		stateManager := ctx.SdkConn.listener.factory.stateManager
		self.conn.onClose = stateManager.AddLegacyServiceSessionRemovedListener(ctx.ServiceSessionToken, func(_ *state.ServiceSessionToken) {
			self.conn.close(true, "session closed")
		})
	}

	// We can't fix conn id, since it's provided by the client
	if err := ctx.SdkConn.msgMux.Add(self.conn); err != nil {
		ctx.Log.WithError(err).Error("error adding to msg mux")
		ctx.SdkConn.sendStateClosedReply(err.Error(), ctx.Req)
		return false
	}

	return true
}

func (self *nonXgConnectHandler) FinishConnect(ctx *connectContext, response *ctrl_msg.CreateCircuitV2Response, err error) {
	if err != nil {
		ctx.Log.WithError(err).Warn("failed to dial fabric")
		var headers channel.Headers
		if response != nil && response.CircuitId != "" {
			headers = channel.Headers{}
			headers.PutStringHeader(sdkedge.CircuitIdHeader, response.CircuitId)
		}
		ctx.SdkConn.sendStateClosedForDialError(err, ctx.Req, headers)
		self.conn.close(false, "failed to dial fabric")
		return
	}

	ctx.SdkConn.mapResponsePeerData(response.PeerData)

	xgOptions := &ctx.SdkConn.listener.options.Options
	x := xgress.NewXgress(response.CircuitId, ctx.CtrlId, xgress.Address(response.Address), self.conn, xgress.Initiator, xgOptions, response.Tags)
	ctx.SdkConn.listener.bindHandler.HandleXgressBind(x)
	self.conn.x.Store(x)

	// send the state_connected before starting the xgress. That way we can't get a state_closed before we get state_connected
	ctx.Log.WithField("circuitId", response.CircuitId).
		WithField("connId", self.conn.Id()).
		Info("sending connected response with legacy edge data flow")
	ctx.SdkConn.sendConnectedReply(ctx.Req, response)

	x.Start()
}

type xgEdgeForwarder struct {
	*edgeClientConn
	circuitId       string
	serviceId       string
	originator      xgress.Originator
	ctrlId          string
	address         xgress.Address
	lastRx          atomic.Int64
	connId          uint32
	metrics         env.XgressMetrics
	tags            map[string]string
	accessCheckDone atomic.Bool
}

func (self *xgEdgeForwarder) GetDestinationType() string {
	return "xg-edge-fwd"
}

func (self *xgEdgeForwarder) GetIntervalId() string {
	return self.circuitId
}

func (self *xgEdgeForwarder) GetTags() map[string]string {
	return self.tags
}

func (self *xgEdgeForwarder) GetCircuitId() string {
	return self.circuitId
}

func (self *xgEdgeForwarder) GetServiceId() string {
	return self.serviceId
}

func (self *xgEdgeForwarder) GetApiSessionId() string {
	return self.edgeClientConn.GetApiSessionToken().Id
}

func (self *xgEdgeForwarder) CloseForAccessLoss(string) {
	self.cleanupXgressCircuit(self)
}

// IsHostSide reports whether this forwarder is the hosting (terminator) side of
// a circuit, as opposed to the dialing (initiator) side.
func (self *xgEdgeForwarder) IsHostSide() bool {
	return self.originator == xgress.Terminator
}

func (self *xgEdgeForwarder) IsPostCreateAccessCheckNeeded() bool {
	// Only OIDC sessions need post-create access checks on the router.
	// Legacy sessions have their access verified by the controller.
	isOidc := self.apiSessionToken != nil && self.apiSessionToken.IsOidc()
	return self.originator == xgress.Initiator && !self.accessCheckDone.Load() && isOidc
}

func (self *xgEdgeForwarder) SetPostCreateAccessCheckDone() {
	self.accessCheckDone.Store(true)
}

func (self *xgEdgeForwarder) SendPayload(payload *xgress.Payload, timeout time.Duration, _ xgress.PayloadType) error {
	msg := payload.Marshall()
	msg.PutUint32Header(sdkedge.ConnIdHeader, self.connId)

	// Track liveness for the forwarder's unroute scheduler regardless of which
	// send path we take. The fast-path (timeout == 0, used for normal
	// forwarding via Forwarder.ForwardPayload) previously returned without
	// updating lastRx, making active circuits look idle to the unroute timer.
	self.lastRx.Store(time.Now().UnixMilli())

	if timeout == 0 {
		sent, err := self.ch.GetDefaultSender().TrySend(msg)
		if err == nil && !sent {
			self.listener.droppedMsgMeter.Mark(1)
			self.listener.droppedPayloadsMeter.Mark(1)

			pfxlog.Logger().WithField("circuitId", payload.CircuitId).Debug("payload to xgress sdk dropped")
			if !payload.IsRetransmitFlagSet() {
				self.metrics.Tx(self, self.originator, payload)
			}
		}
		return err
	}

	if err := msg.WithTimeout(timeout).Send(self.ch.GetDefaultSender()); err != nil {
		self.listener.droppedMsgMeter.Mark(1)
		self.listener.droppedPayloadsMeter.Mark(1)
		return err
	}

	if !payload.IsRetransmitFlagSet() {
		self.metrics.Tx(self, self.originator, payload)
	}

	return nil
}

func (self *xgEdgeForwarder) SendAcknowledgement(ack *xgress.Acknowledgement) error {
	msg := ack.Marshall()
	msg.PutUint32Header(sdkedge.ConnIdHeader, self.connId)
	sent, err := self.ch.GetDefaultSender().TrySend(msg)
	if err == nil && !sent {
		self.listener.droppedMsgMeter.Mark(1)
		self.listener.droppedAcksMeter.Mark(1)
	}

	self.lastRx.Store(time.Now().UnixMilli())

	return err
}

func (self *xgEdgeForwarder) SendControl(ctrl *xgress.Control) error {
	msg := ctrl.Marshall()
	msg.PutUint32Header(sdkedge.ConnIdHeader, self.connId)
	// For trace route responses, the SDK is waiting via SendForReply on the
	// original request's channel sequence. The request's sequence was stashed
	// into ControlUserVal by handleXgControl; promote it back to ReplyForHeader
	// here so the channel layer matches the reply to the waiter.
	if ctrl.Type == xgress.ControlTypeTraceRouteResponse {
		if userVal, ok := ctrl.Headers.GetUint32Header(xgress.ControlUserVal); ok {
			msg.PutUint32Header(channel.ReplyForHeader, userVal)
		}
	}
	sent, err := self.ch.GetDefaultSender().TrySend(msg)
	if err == nil && !sent {
		self.listener.droppedMsgMeter.Mark(1)
	}
	return err
}

func (self *xgEdgeForwarder) Init(ctx *connectContext) bool {
	self.connId = ctx.ConnId
	return true
}

func (self *xgEdgeForwarder) RegisterRouting() {
	pfxlog.Logger().WithField("circuitId", self.circuitId).Debug("routing registered")
	self.forwarder.RegisterDestination(self.circuitId, self.address, self)
	self.xgCircuits.Set(self.circuitId, self)
}

func (self *xgEdgeForwarder) UnregisterRouting() {
	pfxlog.Logger().WithField("circuitId", self.circuitId).Debug("routing unregistered")
	self.forwarder.EndCircuit(self.circuitId)
}

func (self *xgEdgeForwarder) FinishConnect(ctx *connectContext, response *ctrl_msg.CreateCircuitV2Response, err error) {
	if err != nil {
		ctx.Log.WithError(err).Warn("failed to dial fabric")
		var headers channel.Headers
		if response != nil && response.CircuitId != "" {
			headers = channel.Headers{}
			headers.PutStringHeader(sdkedge.CircuitIdHeader, response.CircuitId)
		}
		ctx.SdkConn.sendStateClosedForDialError(err, ctx.Req, headers)
		return
	}

	self.circuitId = response.CircuitId
	self.address = xgress.Address(response.Address)
	self.tags = response.Tags
	self.RegisterRouting()

	connId, _ := ctx.Req.GetUint32Header(sdkedge.ConnIdHeader)

	msg := sdkedge.NewStateConnectedMsg(connId)
	msg.ReplyTo(ctx.Req)

	if assignIds, _ := ctx.Req.GetBoolHeader(sdkedge.RouterProvidedConnId); assignIds {
		msg.PutBoolHeader(sdkedge.RouterProvidedConnId, true)
	}

	msg.PutStringHeader(sdkedge.CircuitIdHeader, self.circuitId)
	msg.PutBoolHeader(sdkedge.UseXgressToSdkHeader, true)
	msg.PutStringHeader(sdkedge.XgressCtrlIdHeader, ctx.CtrlId)
	msg.PutStringHeader(sdkedge.XgressAddressHeader, response.Address)

	ctx.Log.WithField("circuitId", self.circuitId).
		WithField("useXgress", true).
		Info("sending connected response with xgress flow-control")

	self.mapResponsePeerData(response.PeerData)
	for k, v := range response.PeerData {
		msg.Headers[int32(k)] = v
	}

	// Must go on the default (data) sender, not the control sender. With
	// multi-underlay channels the two are independently ordered; if
	// state_connected went via the control sender, an early terminator-side
	// payload arriving on the data sender could reach the SDK first, before
	// it has registered its mux sink, and be dropped. Sending it on the data
	// sender keeps it ordered ahead of the payloads that follow on the same
	// sender.
	if err = msg.WithTimeout(5 * time.Second).SendAndWaitForWire(self.ch.GetDefaultSender()); err != nil {
		pfxlog.Logger().WithFields(sdkedge.GetLoggerFields(msg)).WithError(err).Error("failed to send state response")
	}
}

// Unrouted signals that a circuit is unrouted, either due to a message from the controller or a policy change
func (self *xgEdgeForwarder) Unrouted() {
	pfxlog.Logger().WithField("circuitId", self.circuitId).Debug("unroute: start")
	defer pfxlog.Logger().WithField("circuitId", self.circuitId).Debug("unroute: complete")
	self.xgCircuits.Remove(self.circuitId)

	// Send state_closed at standard priority on the default (data) sender so it
	// stays ordered behind any payloads already queued for the SDK rather than
	// leapfrogging them. The destination is unregistered before Unrouted runs,
	// so no further payloads will be forwarded; FIFO ordering then guarantees the
	// SDK drains all in-band data before it sees the close. (Unrouted is the
	// ungraceful teardown path, so we don't synthesize an in-band end-of-circuit.)
	msg := sdkedge.NewStateClosedMsg(self.connId, "xgress unrouted")
	err := msg.WithTimeout(5 * time.Second).SendAndWaitForWire(self.ch.GetDefaultSender())
	if err != nil {
		pfxlog.Logger().WithField("circuitId", self.circuitId).
			WithFields(sdkedge.GetLoggerFields(msg)).WithError(err).Error("failed to send state closed")
	}
}

func (self *xgEdgeForwarder) GetTimeOfLastRxFromLink() int64 {
	return self.lastRx.Load()
}

func (self *xgEdgeForwarder) InspectCircuit(detail *xgress.CircuitInspectDetail) {
	detail.AddRelatedEntity("edge", fmt.Sprintf("%v", self.connId), self.GetCircuitInspectDetail())

	var requestedValue string
	if detail.IncludeGoroutines() {
		requestedValue = "circuitandstacks:" + self.circuitId
	} else {
		requestedValue = "circuit:" + detail.CircuitId
	}
	msg := sdkedge.NewInspectRequest(&self.connId, requestedValue)
	reply, err := msg.WithTimeout(2 * time.Second).SendForReply(self.ch.GetControlSender())
	if err != nil {
		detail.AddError(fmt.Errorf("failed to get sdk xgress response, originator: %s, (%w)", self.originator.String(), err))
		return
	}

	resp := &sdkinspect.SdkInspectResponse{}
	if err = json.Unmarshal(reply.Body, &resp); err != nil {
		detail.AddError(fmt.Errorf("failed to unmarshall sdk xgress response, originator: %s, (%w)", self.originator.String(), err))
		return
	}

	if v, ok := resp.Values[requestedValue]; ok {
		jsonString, err := json.Marshal(v)
		if err != nil {
			detail.AddError(fmt.Errorf("failed to marshall sdk xgress detail, originator: %s, (%w)", self.originator.String(), err))
			return
		}
		sdkXgDetail := &xgress.InspectDetail{}
		if err = json.Unmarshal(jsonString, &sdkXgDetail); err != nil {
			detail.AddError(fmt.Errorf("failed to unmarshall sdk xgress detail, originator: %s, (%w)", self.originator.String(), err))
			return
		}
		detail.AddXgressDetail(sdkXgDetail)
	} else {
		detail.AddError(fmt.Errorf("sdk xgress state not returned, originator: %s", self.originator.String()))
	}
}

func (self *xgEdgeForwarder) GetCircuitInspectDetail() *inspect.EdgeXgFwdInspectDetail {
	return &inspect.EdgeXgFwdInspectDetail{
		ChannelConnId:       self.ch.GetChannel().ConnectionId(),
		IdentityId:          self.apiSessionToken.IdentityId,
		CircuitId:           self.circuitId,
		EdgeConnId:          self.connId,
		CtrlId:              self.ctrlId,
		Originator:          self.originator.String(),
		Address:             string(self.address),
		TimeSinceLastLinkRx: (time.Duration(time.Now().UnixMilli()-self.lastRx.Load()) * time.Millisecond).String(),
		Tags:                self.tags,
	}
}
