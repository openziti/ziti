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

package state

import (
	"bufio"
	"crypto"
	"crypto/x509"
	"fmt"
	"math/rand"
	"os"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/kataras/go-events"
	"github.com/michaelquigley/pfxlog"
	"github.com/openziti/channel/v5"
	"github.com/openziti/channel/v5/protobufs"
	"github.com/openziti/foundation/v2/concurrenz"
	"github.com/openziti/foundation/v2/goroutines"
	"github.com/openziti/sdk-golang/v2/pb/edge_client_pb"
	"github.com/openziti/sdk-golang/v2/ziti/edge"
	"github.com/openziti/ziti/v2/common"
	"github.com/openziti/ziti/v2/common/eid"
	"github.com/openziti/ziti/v2/common/netsettings"
	"github.com/openziti/ziti/v2/common/pb/edge_ctrl_pb"
	"github.com/openziti/ziti/v2/common/runner"
	"github.com/openziti/ziti/v2/common/servermetrics"
	"github.com/openziti/ziti/v2/controller/oidc_auth"
	"github.com/openziti/ziti/v2/router/env"
	"github.com/openziti/ziti/v2/router/posture"
	cmap "github.com/orcaman/concurrent-map/v2"
	"github.com/pkg/errors"
	"github.com/sirupsen/logrus"
	"google.golang.org/protobuf/proto"
)

const (
	EventRemovedEdgeSession = "RemovedEdgeSession"

	EventAddedApiSession   = "AddedApiSession"
	EventUpdatedApiSession = "UpdatedApiSession"
	EventRemovedApiSession = "RemovedApiSession"

	DefaultSubscriptionTimeout = 5 * time.Minute
)

type RemoveListener func()

// ConnState encapsulates the authentication and authorization context for an
// edge connection, bundling API session credentials, service-specific tokens,
// and policy enforcement metadata for streamlined access control decisions.
//
// ServiceId is the authoritative service identifier for the connection. For
// V1 dials it matches ServiceSessionToken.ServiceId; for V2 sessionless
// dials there is no token so this field is the only carrier. Set unconditionally
// by the connect handlers.
type ConnState struct {
	ApiSessionToken     *ApiSessionToken
	ServiceSessionToken *ServiceSessionToken
	ServiceId           string
	PolicyType          edge_ctrl_pb.PolicyType
}

// EdgeCircuit is the minimal view of an active circuit (dialing or serving)
// needed to re-evaluate access (e.g. on a posture change) and revoke it. It is
// satisfied by both connId mux-sink conns and SDK-hosted xgress circuits;
// IsHostSide distinguishes the dialing side from the hosting (terminator) side.
type EdgeCircuit interface {
	GetCircuitId() string
	GetServiceId() string
	IsHostSide() bool
	CloseForAccessLoss(reason string)
}

// BindTerminator is the minimal view of an active hosted terminator needed to
// re-evaluate bind access (e.g. on a posture change) and revoke it.
type BindTerminator interface {
	GetTerminatorId() string
	GetServiceId() string
	CloseForBindAccessLoss()
}

// PostureStateNotifier is an optional extension of ConnProvider, implemented by connections that
// push posture state to the SDK. SendPostureStateChange tells the connection its posture state may
// have changed. It does not block; the connection reads the current RDM and posture data when it
// writes, so calls may arrive in any order.
type PostureStateNotifier interface {
	SendPostureStateChange()
}

// ConnProvider is an interface used to abstract specific conn implementations from lower level packages
// (such as xgress_edge) to avoid circular dependencies.
type ConnProvider interface {
	GetConnIdToSinks() map[uint32]edge.MsgSink[*ConnState]
	CloseConn(connId uint32, reason string) error

	// IterateEdgeCircuits invokes f for every active circuit on this connection
	// (dialing and serving) — both connId mux-sink conns and SDK-hosted xgress
	// circuits.
	IterateEdgeCircuits(f func(EdgeCircuit))

	// IterateBindTerminators invokes f for every hosted terminator on this
	// connection.
	IterateBindTerminators(f func(BindTerminator))
}

// ApiSessionTokenProvider abstracts access to API session tokens, enabling
// decoupled token retrieval across different components while maintaining
// consistent authentication context access patterns.
type ApiSessionTokenProvider interface {
	GetApiSessionToken() *ApiSessionToken
}

// DataModelSubscription tracks to which controller and with which subscription id
// the router is currently subscribed to router data model changes.
// A subscriptionId is necessary to avoid the following sequence of events:
//
// 1. subscribe to controller 1
// 2. controller starts sending events
// 3. before receiving any events, a controller change event is triggered and we re-subscribe to controller 1
// 4. controller restarts event stream
// 5. the `resubscribe` temporarily resets the current controller to ""
// 6. in that state we received event 1 from the first stream of events from the controller and discarded it
// 7. we then were resubscribed and got event 2 from the first stream and processed it
// 8. At some point we get event 1 again from the second stream, but because it's no longer in order, we discard it
type DataModelSubscription struct {
	CtrlId         string
	SubscriptionId string
}

func (self DataModelSubscription) IsCurrentController(controllerId string) bool {
	return self.CtrlId != "" && self.CtrlId == controllerId
}

// Manager provides the central interface for router state management, encompassing
// session lifecycle, authentication token processing, posture monitoring, and
// distributed synchronization with controllers. This interface abstracts the
// complex state coordination required for zero-trust network operation.
//
// The Manager handles the evolution from legacy protobuf-based sessions to modern
// JWT-based authentication while maintaining backwards compatibility. It coordinates
// between multiple concerns: session validation, policy enforcement, network topology
// updates, and connection lifecycle management.
//
// Key responsibilities include:
// - Session token parsing and validation for both JWT and legacy formats
// - Real-time posture data processing and policy evaluation
// - Distributed state synchronization with controller clusters
// - Connection authorization and cleanup coordination
// - Certificate validation and public key management
type Manager interface {
	env.Xrctrl

	// ParseServiceSessionJwt validates and extracts service session tokens from JWT
	// strings, ensuring cryptographic integrity and claim validation while binding
	// the service session to its parent API session context.
	ParseServiceSessionJwt(jwtStr string, apiSessionToken *ApiSessionToken) (*ServiceSessionToken, error)

	// GetServiceSessionToken creates service session tokens from either JWT strings
	// or service IDs, providing a unified interface that handles both modern JWT-based
	// service access and legacy service ID lookups from the router data model.
	GetServiceSessionToken(serviceToken string, apiSessionToken *ApiSessionToken) (*ServiceSessionToken, error)

	// RemoveLegacyServiceSession handles the controlled termination of service sessions
	// that have been invalidated by controller policy changes or expiration.
	RemoveLegacyServiceSession(serviceSessionToken *ServiceSessionToken)

	// AddLegacyServiceSessionRemovedListener enables connection cleanup coordination
	// by notifying components when service sessions become invalid.
	AddLegacyServiceSessionRemovedListener(serviceSessionToken *ServiceSessionToken, callBack func(serviceSessionToken *ServiceSessionToken)) RemoveListener

	// WasLegacyServiceSessionRecentlyRemoved prevents spurious connection attempts
	// by tracking recently invalidated sessions.
	WasLegacyServiceSessionRecentlyRemoved(token string) bool

	// MarkLegacyServiceSessionRecentlyRemoved adds session invalidation timestamps
	// to enable fast-path rejection of connection attempts using recently removed sessions.
	MarkLegacyServiceSessionRecentlyRemoved(token string)

	// ParseApiSessionJwt validates and extracts API session tokens from JWT strings,
	// performing cryptographic signature verification and audience validation to
	// ensure token authenticity and proper scope for Ziti network access.
	ParseApiSessionJwt(jwtStr string) (*ApiSessionToken, error)

	// GetApiSessionToken retrieves API session tokens from either JWT strings or
	// legacy token lookups, abstracting the underlying token format from callers.
	GetApiSessionToken(apiSessionToken string) *ApiSessionToken

	// GetApiSessionTokenWithTimeout implements eventual consistency for session lookups
	// during the window between session creation notification and local cache population.
	GetApiSessionTokenWithTimeout(token string, timeout time.Duration) *ApiSessionToken

	// AddApiSessionRemovedListener provides event notification for API session
	// invalidation, enabling dependent resources to perform coordinated cleanup.
	AddApiSessionRemovedListener(apiSessionToken *ApiSessionToken, callBack func(*ApiSessionToken)) RemoveListener

	// AddLegacyApiSession registers controller-synchronized API sessions in the legacy
	// tracking store, specifically handling protobuf-based sessions.
	AddLegacyApiSession(apiSession *ApiSessionToken)

	// UpdateLegacyApiSession refreshes controller-synchronized API session state
	// for legacy sessions, maintaining backwards compatibility.
	UpdateLegacyApiSession(apiSession *ApiSessionToken)

	// RemoveLegacyApiSession removes controller-synchronized API sessions from
	// legacy tracking stores.
	RemoveLegacyApiSession(apiSession *ApiSessionToken)

	// RemoveMissingApiSessions reconciles router session state with controller state
	// by removing sessions not present in the authoritative controller list.
	RemoveMissingApiSessions(knownSessions []*ApiSessionToken, beforeSessionId string)

	// RouterDataModel returns the current router data model containing
	// network topology and policy information.
	RouterDataModel() *common.RouterDataModel

	// GetNetworkSettings returns the values in effect of the Network Settings on this router.
	GetNetworkSettings() *netsettings.Values

	// WithRouterDataModel passes the current router data model into the provide function
	WithRouterDataModel(f func(*common.RouterDataModel) error) error

	// SetRouterDataModel replaces the current router data model with a new one,
	// optionally resetting the controller subscription.
	SetRouterDataModel(model *common.RouterDataModel, resetSubscription bool)

	// SetRouterConfigSubscriber registers the subscriber that receives Config
	// events for router-target ConfigTypes. Called once during router startup,
	// after handler registration and managedconfig.Registry.Seal. The manager
	// attaches the subscriber to the current RDM (if any), bootstraps by
	// dispatching Applied for every router-target Config already loaded, and
	// re-attaches the subscriber to any subsequent RDM provided via
	// SetRouterDataModel — with a remove/apply diff against the prior RDM so
	// configs that vanish during a full-state resync are surfaced as removals.
	SetRouterConfigSubscriber(s common.RouterConfigEventSubscriber)

	// GetRouterDataModelPool returns the goroutine pool used for processing
	// router data model events and updates.
	GetRouterDataModelPool() goroutines.Pool

	// ResyncRouterDataModel will initiate a full resync of the router data model from
	// a controller. Used when there's an indication that the router data model has gotten
	// out of sync
	ResyncRouterDataModel()

	// ResubscribeRouterDataModel will resubscribe to router data model updates using
	// the current index, allowing the controller to replay from its event cache rather
	// than requiring a full resync
	ResubscribeRouterDataModel()

	// StartHeartbeat initiates periodic transmission of active legacy session tokens
	// to controllers, enabling distributed session state synchronization.
	StartHeartbeat(env env.RouterEnv, seconds int, closeNotify <-chan struct{})

	// ValidateSessions performs batch validation of active service sessions against
	// the controller state, enabling detection of sessions that have been revoked or expired.
	ValidateSessions(ch channel.Channel, chunkSize uint32, minInterval, maxInterval time.Duration)

	// DumpApiSessions provides diagnostic output of all tracked API sessions
	// for operational debugging and system health monitoring.
	DumpApiSessions(c *bufio.ReadWriter) error

	// MarkSyncInProgress sets the current synchronization tracker ID.
	MarkSyncInProgress(trackerId string)

	// MarkSyncStopped clears the synchronization tracker if it matches the provided ID.
	MarkSyncStopped(trackerId string)

	// IsSyncInProgress returns whether a synchronization operation is currently active.
	IsSyncInProgress() bool

	// VerifyClientCert validates client certificates against the router's trusted
	// certificate authorities.
	VerifyClientCert(cert *x509.Certificate) error

	// IsFirstPartyCert reports whether the leaf of peerCerts chains to a controller-trusted
	// root CA. peerCerts is a TLS peer chain with the leaf at index 0; remaining entries are
	// used as intermediates. Time validity is not checked; callers enforce expiry.
	IsFirstPartyCert(peerCerts []*x509.Certificate) bool

	// StartRouterModelSave begins periodic saving of the router data model to disk.
	StartRouterModelSave(path string, duration time.Duration)

	// LoadRouterModel initializes the router data model from a saved file,
	// falling back to an empty model if the file doesn't exist.
	LoadRouterModel(filePath string)

	// ProcessPostureResponses handles incoming posture data from SDK clients and updates
	// the router's posture cache.
	ProcessPostureResponses(ch channel.Channel, response *edge_client_pb.PostureResponses)

	// SeedMfaFromApiSession establishes the MFA-passed posture baseline an OIDC api session
	// token attests, so sessions that authenticated with TOTP pass MFA posture checks before
	// any posture-response TOTP token arrives. No-op for legacy sessions.
	SeedMfaFromApiSession(apiSession *ApiSessionToken)

	// GetPostureData returns a snapshot of the current posture instance data for the
	// given API session, or nil if no posture data has been received yet.
	GetPostureData(apiSessionId string) *posture.InstanceData

	// SweepInactivePostureData reconciles cached posture data against connectedApiSessionIds and
	// then evicts sessions that have been disconnected for at least retention, returning the
	// number evicted.
	SweepInactivePostureData(connectedApiSessionIds map[string]struct{}, retention time.Duration) int

	// NotifyApiSessionConnected reports that an api session has a connection to this router, so
	// its posture data is retained and its retention window reset.
	NotifyApiSessionConnected(apiSessionId string)

	// NotifyApiSessionDisconnected reports that an api session's last connection to this router
	// has gone away, starting the retention window for its posture data.
	NotifyApiSessionDisconnected(apiSessionId string)

	// GetEnv returns the router environment instance.
	GetEnv() env.RouterEnv

	// HandleClientApiSessionTokenUpdate propagates JWT token updates to active client
	// connections during token rotation.
	HandleClientApiSessionTokenUpdate(*ApiSessionToken) error

	// GetCurrentDataModelSubscription returns the current the router data model subscription information.
	GetCurrentDataModelSubscription() DataModelSubscription

	// SetConnectionTracker registers the connection tracking implementation with the state manager.
	SetConnectionTracker(tracker ConnectionTracker)

	// HasAccess evaluates whether an identity has access to a service based on
	// current posture data and policy configuration.
	HasAccess(identityId, apiSessionId, serviceId string, policyType edge_ctrl_pb.PolicyType) (*common.ServicePolicy, error)

	// HasDialAccess evaluates service dialing authorization for an identity.
	HasDialAccess(identityId, apiSessionId, serviceId string) (*common.ServicePolicy, error)

	// HasBindAccess evaluates service binding authorization for an identity.
	HasBindAccess(identityId, apiSessionId, serviceId string) (*common.ServicePolicy, error)

	ParseTotpToken(token string) (*common.TotpClaims, error)

	// ParseCircuitJwt verifies the signature of a Circuit JWT against the controller keys in the
	// router data model, validates its registered claims, and returns its claims.
	ParseCircuitJwt(jwtStr string) (*common.CircuitClaims, error)

	// PubKeyLookup returns the controller key in the router data model that the kid header of
	// the JWT names.
	PubKeyLookup(token *jwt.Token) (any, error)
}

// ConnectionTracker provides visibility into active channel connections,
// enabling session management operations to locate and interact with
// specific client connections based on identity context.
type ConnectionTracker interface {
	GetChannels() map[string][]channel.Channel
	GetChannelsByIdentityId(identityId string) []channel.Channel
}

// ErrServiceNotFound indicates a dial referenced a service id that is not in the router's data
// model — the service does not exist or is not in the identity's view. Wrapped by
// GetServiceSessionToken's id-lookup branch so denial classification can distinguish an unknown
// service from an invalid session token.
var ErrServiceNotFound = errors.New("service not found")

var _ Manager = (*ManagerImpl)(nil)

// NewManager creates a new state manager instance with all necessary components
// for session tracking, posture monitoring, and router data model management.
// This is the primary factory function that initializes the complete state
// management infrastructure, including goroutine pools, caches, and event handlers.
func NewManager(stateEnv env.RouterEnv) Manager {
	routerDataModelPoolConfig := goroutines.PoolConfig{
		QueueSize:   uint32(1000),
		MinWorkers:  1,
		MaxWorkers:  uint32(1),
		IdleTime:    30 * time.Second,
		CloseNotify: stateEnv.GetCloseNotify(),
		PanicHandler: func(err interface{}) {
			pfxlog.Logger().
				WithField(logrus.ErrorKey, err).
				WithField("backtrace", string(debug.Stack())).Error("panic during router data model event")
		},
		WorkerFunction: routerDataModelWorker,
	}

	servermetrics.ConfigureGoroutinesPoolMetrics(&routerDataModelPoolConfig, stateEnv.GetMetricsRegistry(), "pool.rdm.handler")

	routerDataModelPool, err := goroutines.NewPool(routerDataModelPoolConfig)
	if err != nil {
		panic(errors.Wrap(err, "error creating rdm goroutine pool"))
	}

	// Separate from the rdm pool, which is single-worker because data state events must apply in
	// order. Posture re-evaluations are per api session and independent of each other, and must
	// not queue behind an rdm sync.
	postureEvalPoolConfig := goroutines.PoolConfig{
		QueueSize:   uint32(1000),
		MinWorkers:  0,
		MaxWorkers:  uint32(8),
		IdleTime:    30 * time.Second,
		CloseNotify: stateEnv.GetCloseNotify(),
		PanicHandler: func(err interface{}) {
			pfxlog.Logger().
				WithField(logrus.ErrorKey, err).
				WithField("backtrace", string(debug.Stack())).Error("panic during posture re-evaluation")
		},
	}
	servermetrics.ConfigureGoroutinesPoolMetrics(&postureEvalPoolConfig, stateEnv.GetMetricsRegistry(), "pool.posture.eval")

	postureEvalPool, err := goroutines.NewPool(postureEvalPoolConfig)
	if err != nil {
		panic(errors.Wrap(err, "error creating posture evaluation goroutine pool"))
	}

	result := &ManagerImpl{
		EventEmmiter:             events.New(),
		legacyApiSessionsByToken: cmap.New[*ApiSessionToken](),
		recentlyRemovedSessions:  cmap.New[time.Time](),
		certCache:                cmap.New[*x509.Certificate](),
		env:                      stateEnv,
		routerDataModelPool:      routerDataModelPool,
		subscriberMetrics:        common.NewSubscriberMetrics(stateEnv.GetMetricsRegistry()),
		postureEvalPool:          postureEvalPool,
		endpointsChanged:         make(chan env.CtrlEvent, 10),
		modelChanged:             make(chan struct{}, 1),
	}
	result.postureCache = posture.NewCache(result)

	// Loads the model directly: RouterDataModel() sleeps while a replace is in progress, which would
	// stall the metrics reporter.
	stateEnv.GetMetricsRegistry().FuncGauge(common.MetricSubscriberEventQueueSize, func() int64 {
		if model := result.routerDataModel.Load(); model != nil {
			return int64(model.SubscriberEventQueueSize())
		}
		return 0
	})

	result.postureCache.AddUpdateListener(result.onPostureDataUpdate)
	cfg := stateEnv.GetConfig()
	result.LoadRouterModel(stateEnv.GetConfig().Edge.Db)

	stateEnv.GetNetworkControllers().AddChangeListener(env.CtrlEventListenerFunc(func(event env.CtrlEvent) {
		if event.Type != env.ControllerLeaderChange {
			select {
			case result.endpointsChanged <- event:
			default:
			}
		}
	}))

	go result.manageRouterDataModelSubscription()
	go result.startConnectionVerification(5 * time.Second)

	result.StartRouterModelSave(cfg.Edge.Db, cfg.Edge.DbSaveInterval)

	return result
}

// onPostureDataUpdate schedules a re-evaluation of the api session whose posture data changed, so
// that access no longer permitted by current posture is revoked and the SDK is told the new state.
// It returns without waiting for that evaluation; see evaluatePostureChange.
func (self *ManagerImpl) onPostureDataUpdate(data *posture.InstanceData) {
	identityId := data.IdentityId
	apiSessionId := data.ApiSessionId

	// Handed to a worker so the caller, the connection's read loop, is not held while circuits are
	// re-evaluated and state is pushed. If the workers are saturated, run it here instead: dropping
	// it would leave access that posture no longer permits in place, and running it inline makes
	// the connection producing the churn absorb the cost.
	work := func() { self.evaluatePostureChange(identityId, apiSessionId) }
	if err := self.postureEvalPool.QueueOrError(work); err != nil {
		pfxlog.Logger().WithError(err).
			WithField("identityId", identityId).
			Debug("posture evaluation pool unavailable, re-evaluating inline")
		work()
	}
}

// evaluatePostureChange re-evaluates an api session's circuits and hosted terminators against the
// identity's current posture, closing what no longer has access, and has the api session's
// connections push their posture state to the SDK.
//
// It reads posture data and the RDM itself, after collecting a connection's circuits and
// terminators, rather than taking them from the update that scheduled it. Everything collected was
// admitted against data no newer than what is then read, so an evaluation that runs late, behind
// newer updates or behind dials and binds admitted under them, is redundant rather than wrong.
//
// A consequence is that states between updates are not separately acted on: if an endpoint reports
// non-compliance and then compliance again before this runs, nothing is revoked. Enforcement is
// against current posture only. Anything that must observe every reported state, an audit trail or
// posture events, belongs on the ingest path in posture.Instance.Apply, which sees every update in
// the order it arrived.
func (self *ManagerImpl) evaluatePostureChange(identityId, apiSessionId string) {
	if self.postureCache.GetInstance(apiSessionId) == nil {
		// the api session's posture data is gone (the session was evicted), so it has no
		// connections left to re-evaluate
		return
	}

	channels := self.connectionTracker.GetChannelsByIdentityId(identityId)

	for _, ch := range channels {
		// Posture data is per-api-session. An identity may have several concurrent
		// api-sessions (e.g. multiple devices), and GetChannelsByIdentityId returns
		// all of them — but only the session whose posture changed should be
		// re-evaluated, since a posture failure on one device must not revoke
		// another's circuits. Every circuit and terminator on a channel shares the
		// channel's api-session, so make this check once per channel.
		apiSessionToken := GetApiSessionTokenFromCh(ch)
		if apiSessionToken == nil || apiSessionToken.Id != apiSessionId {
			continue
		}

		edgeConn, _ := GetConnProviderAndSinksFromCh(ch)
		if edgeConn == nil {
			continue
		}

		// Serving-side circuits are governed by bind access, handled via the
		// terminator re-evaluation below; only dial circuits are checked here.
		var dialCircuits []EdgeCircuit
		edgeConn.IterateEdgeCircuits(func(c EdgeCircuit) {
			if !c.IsHostSide() {
				dialCircuits = append(dialCircuits, c)
			}
		})

		var terminators []BindTerminator
		edgeConn.IterateBindTerminators(func(t BindTerminator) {
			terminators = append(terminators, t)
		})

		// must follow the collection above; see the godoc
		data := self.GetPostureData(apiSessionId)
		if data == nil {
			return
		}
		rdm := self.routerDataModel.Load()

		// Re-evaluate dial access (policy + posture) for every active dial
		// circuit, both connId mux-sink conns and SDK-hosted xgress circuits.
		for _, c := range dialCircuits {
			policy, err := posture.HasAccess(rdm, identityId, c.GetServiceId(), data, edge_ctrl_pb.PolicyType_DialPolicy)
			if err != nil || policy == nil {
				// every HasAccess error is a definitive denial (entity removed,
				// no granting policies, or failed posture checks), so log it as
				// the revocation reason rather than as a failure
				pfxlog.Logger().WithError(err).
					WithField("identityId", identityId).
					WithField("serviceId", c.GetServiceId()).
					WithField("circuitId", c.GetCircuitId()).
					Info("dial access lost on posture update, closing circuit")
				c.CloseForAccessLoss("dial access lost on posture update")
			}
		}

		// Re-evaluate bind access (policy + posture) for every hosted terminator
		// on this connection. A posture change that fails a BindPolicy's posture
		// requirements must revoke the host's terminators, same as a policy
		// change does via handleBindAccessLost.
		for _, t := range terminators {
			policy, err := posture.HasAccess(rdm, identityId, t.GetServiceId(), data, edge_ctrl_pb.PolicyType_BindPolicy)
			if err != nil || policy == nil {
				pfxlog.Logger().WithError(err).
					WithField("identityId", identityId).
					WithField("serviceId", t.GetServiceId()).
					WithField("terminatorId", t.GetTerminatorId()).
					Info("bind access lost on posture update, closing terminator")
				t.CloseForBindAccessLoss()
			}
		}

		if notifier, ok := edgeConn.(PostureStateNotifier); ok {
			notifier.SendPostureStateChange()
		}
	}
}

// HasAccess evaluates whether an identity has access to a service based on
// current posture data and policy configuration, providing comprehensive
// authorization decisions that incorporate real-time device compliance.
func (self *ManagerImpl) HasAccess(identityId, apiSessionId, serviceId string, policyType edge_ctrl_pb.PolicyType) (*common.ServicePolicy, error) {
	var data *posture.InstanceData
	rdm := self.routerDataModel.Load()

	instance := self.postureCache.GetInstance(apiSessionId)

	if instance != nil {
		snapshot := instance.Snapshot()
		data = &snapshot
	}

	return posture.HasAccess(rdm, identityId, serviceId, data, policyType)
}

func routerDataModelWorker(_ uint32, f func()) {
	f()
}

// SeedMfaFromApiSession establishes the MFA-passed posture baseline attested by an OIDC api
// session token (see posture.Cache.SeedMfaFromApiSession). Legacy sessions are unaffected: their
// MFA enforcement remains controller-side.
func (self *ManagerImpl) SeedMfaFromApiSession(apiSession *ApiSessionToken) {
	if apiSession == nil || !apiSession.IsOidc() || apiSession.Claims == nil {
		return
	}
	self.postureCache.SeedMfaFromApiSession(apiSession.IdentityId, apiSession.Claims.ApiSessionId, apiSession.Claims)
}

// NotifyApiSessionConnected retains the posture data of a newly connected api session, cancelling
// any eviction an in-flight sweep has already judged against it.
func (self *ManagerImpl) NotifyApiSessionConnected(apiSessionId string) {
	self.postureCache.MarkConnected(apiSessionId)
}

// NotifyApiSessionDisconnected starts the retention window for a disconnected api session's
// posture data, so it is evicted a fixed time after the disconnect rather than after a sweep
// happens to notice.
func (self *ManagerImpl) NotifyApiSessionDisconnected(apiSessionId string) {
	self.postureCache.MarkDisconnected(apiSessionId)
}

// SweepInactivePostureData bounds the posture cache, which would otherwise grow for the life of
// the process as clients re-authenticate into new api sessions. Connect and disconnect
// notifications are what normally record a session's state; the reconcile pass against
// connectedApiSessionIds only corrects sessions those notifications missed, so a missed
// notification delays an eviction rather than losing or preventing one.
func (self *ManagerImpl) SweepInactivePostureData(connectedApiSessionIds map[string]struct{}, retention time.Duration) int {
	self.postureCache.ReconcileDisconnected(func(apiSessionId string) bool {
		_, connected := connectedApiSessionIds[apiSessionId]
		return connected
	})

	return self.postureCache.EvictInactive(retention)
}

// GetPostureData returns a copy of the current posture instance data for the
// given API session, or nil if no data has arrived yet. The copy is taken under the
// instance lock so it cannot race concurrent posture writers.
func (self *ManagerImpl) GetPostureData(apiSessionId string) *posture.InstanceData {
	instance := self.postureCache.GetInstance(apiSessionId)
	if instance == nil {
		return nil
	}
	data := instance.Snapshot()
	return &data
}

// HasBindAccess evaluates service binding authorization, determining if an
// identity can host connections for a specific service based on policy and posture.
func (self *ManagerImpl) HasBindAccess(identityId, apiSessionId, serviceId string) (*common.ServicePolicy, error) {
	return self.HasAccess(identityId, apiSessionId, serviceId, edge_ctrl_pb.PolicyType_BindPolicy)
}

// HasDialAccess evaluates service dialing authorization, determining if an
// identity can initiate connections to a specific service based on policy and posture.
func (self *ManagerImpl) HasDialAccess(identityId, apiSessionId, serviceId string) (*common.ServicePolicy, error) {
	return self.HasAccess(identityId, apiSessionId, serviceId, edge_ctrl_pb.PolicyType_DialPolicy)
}

type ManagerImpl struct {
	env env.RouterEnv

	// legacyApiSessionsByToken is a store of legacy API Session delivered to the
	// router from the controller. These tokens are backed by UUIDs and not
	// JWTs.
	legacyApiSessionsByToken cmap.ConcurrentMap[string, *ApiSessionToken]

	// recentlyRemovedSessions tracks sessions that have just been removed and
	// allows the event system to immediately trigger registering callbacks.
	// stored as `id` => `time`. Where `id` and legacy `token` values are the
	// same as the `token` value is no longer used as a secret.
	recentlyRemovedSessions cmap.ConcurrentMap[string, time.Time]

	Hostname       string
	ControllerAddr string
	ClusterId      string
	NodeId         string
	events.EventEmmiter
	heartbeatRunner      runner.Runner
	heartbeatOperation   *heartbeatOperation
	currentSync          string
	syncLock             sync.Mutex
	rdmLock              sync.RWMutex
	rmdReplaceInProgress atomic.Bool
	networkSettingLock   sync.Mutex
	networkSettings      netsettings.Values

	certCache           cmap.ConcurrentMap[string, *x509.Certificate]
	ctrlRootCache       controllerRootCache
	routerDataModel     atomic.Pointer[common.RouterDataModel]
	routerDataModelPool goroutines.Pool
	subscriberMetrics   *common.SubscriberMetrics
	postureEvalPool     goroutines.Pool

	resyncRouterDataModel atomic.Bool
	endpointsChanged      chan env.CtrlEvent
	modelChanged          chan struct{}
	dataModelSubscription concurrenz.AtomicValue[DataModelSubscription]
	dataModelSubTimeout   time.Time

	// routerConfigSubscriber is the bridge between RDM Config events and the
	// managedconfig.Registry. Stored on the manager (not just the RDM) so it
	// survives full-state resyncs that swap the RDM out from under us. Read/
	// written under rdmLock so attach is serialized with SetRouterDataModel.
	routerConfigSubscriber common.RouterConfigEventSubscriber

	postureCache *posture.Cache

	connectionTracker ConnectionTracker
}

// routerId returns the local router's token, or "" if the env doesn't yet know one.
func (self *ManagerImpl) routerId() string {
	if id := self.env.GetRouterId(); id != nil {
		return id.Token
	}
	return ""
}

func (self *ManagerImpl) ParseTotpToken(jwtStr string) (*common.TotpClaims, error) {
	totpClaims := &common.TotpClaims{}
	token, err := jwt.ParseWithClaims(jwtStr, totpClaims, self.PubKeyLookup)

	if err != nil {
		return nil, err
	}

	if !totpClaims.HasAudience(common.ClaimAudienceOpenZiti) && !totpClaims.HasAudience(common.ClaimLegacyNative) {
		return nil, fmt.Errorf("provided a totp token with invalid audience '%s' of type [%T], expected: %s or %s", totpClaims.Audience, totpClaims.Audience, common.ClaimAudienceOpenZiti, common.ClaimLegacyNative)
	}

	if totpClaims.Type != common.TokenTypeTotp {
		return nil, fmt.Errorf("provided a totp token with invalid type '%s' expected '%s'", totpClaims.Type, common.TokenTypeTotp)
	}

	if !token.Valid {
		return nil, fmt.Errorf("provided totp token that is not valid")
	}

	return totpClaims, nil
}

// ParseCircuitJwt verifies the signature of a Circuit JWT against the controller keys in the
// router data model, validates its registered claims, and returns its claims.
func (self *ManagerImpl) ParseCircuitJwt(jwtStr string) (*common.CircuitClaims, error) {
	circuitClaims := &common.CircuitClaims{}
	token, err := jwt.ParseWithClaims(jwtStr, circuitClaims, self.PubKeyLookup)

	if err != nil {
		return nil, err
	}

	if !token.Valid {
		return nil, errors.New("provided a circuit JWT that is not valid")
	}

	return circuitClaims, nil
}

// SetConnectionTracker registers the connection tracking implementation with the state manager.
// The connection tracker provides the state manager with visibility into active network
// connections, enabling policy enforcement and posture checking operations. This dependency
// injection pattern allows the xgress_edge package to provide connection tracking capabilities
// while avoiding circular dependencies.
//
// Parameters:
//   - tracker: The ConnectionTracker implementation to use for connection queries
func (self *ManagerImpl) SetConnectionTracker(tracker ConnectionTracker) {
	self.connectionTracker = tracker
}

// GetCurrentDataModelSubscription return the current router data model subscription information
func (self *ManagerImpl) GetCurrentDataModelSubscription() DataModelSubscription {
	return self.dataModelSubscription.Load()
}

// manageRouterDataModelSubscription handles automatic subscription management
// for router data model updates, including controller failover and timeout handling.
func (self *ManagerImpl) manageRouterDataModelSubscription() {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-self.env.GetCloseNotify():
			return
		case endpointChangedEvent := <-self.endpointsChanged:
			// if the controller we're subscribed to has changed, resubscribe
			if self.GetCurrentDataModelSubscription().IsCurrentController(endpointChangedEvent.Controller.Channel().Id()) {
				pfxlog.Logger().WithField("ctrlId", endpointChangedEvent.Controller.Channel().Id()).WithField("change", endpointChangedEvent.Type).
					Info("currently subscribed controller has changed, resubscribing")
				self.dataModelSubscription.Store(DataModelSubscription{})
			}
		case <-ticker.C:
		case <-self.modelChanged:
		}

		allEndpointChangesProcessed := false
		for !allEndpointChangesProcessed {
			select {
			case endpointChangedEvent := <-self.endpointsChanged:
				// if the controller we're subscribed to has changed, resubscribe
				if self.GetCurrentDataModelSubscription().IsCurrentController(endpointChangedEvent.Controller.Channel().Id()) {
					pfxlog.Logger().WithField("ctrlId", endpointChangedEvent.Controller.Channel().Id()).WithField("change", endpointChangedEvent.Type).
						Info("currently subscribed controller has changed, resubscribing")
					self.dataModelSubscription.Store(DataModelSubscription{})
				}
			default:
				allEndpointChangesProcessed = true
			}
		}

		self.checkRouterDataModelSubscription()
	}
}

// checkRouterDataModelSubscription verifies subscription health and switches
// controllers when necessary.
func (self *ManagerImpl) checkRouterDataModelSubscription() {
	if !self.env.IsRouterDataModelRequired() {
		return
	}

	currentSubscription := self.GetCurrentDataModelSubscription()
	ctrl := self.env.GetNetworkControllers().GetNetworkController(currentSubscription.CtrlId)
	if currentSubscription.CtrlId == "" || ctrl == nil || time.Now().After(self.dataModelSubTimeout) {
		if bestCtrl := self.env.GetNetworkControllers().AnyChannel(); bestCtrl != nil {
			logger := pfxlog.Logger().
				WithField("ctrlId", bestCtrl.Id()).
				WithField("subscriptionId", currentSubscription.SubscriptionId).
				WithField("prevCtrlId", self.dataModelSubscription.Load().CtrlId)
			if ctrl == nil {
				logger.Info("no current data model subscription active, subscribing")
			} else {
				logger.Info("current data model subscription expired, resubscribing")
			}
			self.subscribeToDataModelUpdates(bestCtrl)
		}
	} else if !ctrl.IsConnected() || ctrl.TimeSinceLastContact() > 30*time.Second {
		bestCtrl := self.env.GetNetworkControllers().AnyChannel()
		if bestCtrl != nil && bestCtrl.Id() != ctrl.Channel().Id() {
			pfxlog.Logger().
				WithField("ctrlId", bestCtrl.Id()).
				WithField("subscriptionId", currentSubscription.SubscriptionId).
				WithField("prevCtrlId", currentSubscription.CtrlId).
				Info("current data model subscription source unreliable, changing subscription")
			self.subscribeToDataModelUpdates(bestCtrl)
		}
	}
}

// subscribeToDataModelUpdates sends subscription requests to controllers
// for router data model changes.
func (self *ManagerImpl) subscribeToDataModelUpdates(ch channel.Channel) {
	currentSubscription := self.GetCurrentDataModelSubscription()
	renew := !self.resyncRouterDataModel.Load() && currentSubscription.CtrlId == ch.Id() && currentSubscription.CtrlId != ""

	// if we store after success, we may miss an update because the ids don't match yet
	if !renew {
		currentSubscription = DataModelSubscription{
			CtrlId:         ch.Id(),
			SubscriptionId: eid.New(),
		}
		self.dataModelSubscription.Store(currentSubscription)
	}

	var currentIndex uint64
	if !self.resyncRouterDataModel.Load() {
		if rdm := self.routerDataModel.Load(); rdm != nil {
			currentIndex = rdm.CurrentIndex()
		}
	}

	timelineId := ""
	if rdm := self.routerDataModel.Load(); rdm != nil {
		timelineId = rdm.GetTimelineId()
	}

	subTimeout := time.Now().Add(DefaultSubscriptionTimeout)
	req := &edge_ctrl_pb.SubscribeToDataModelRequest{
		CurrentIndex:                currentIndex,
		SubscriptionDurationSeconds: uint32(DefaultSubscriptionTimeout.Seconds()),
		Renew:                       renew,
		TimelineId:                  timelineId,
		SubscriptionId:              currentSubscription.SubscriptionId,
	}

	logger := pfxlog.Logger().
		WithField("ctrlId", ch.Id()).
		WithField("currentIndex", req.CurrentIndex).
		WithField("renew", req.Renew).
		WithField("subscriptionId", currentSubscription.SubscriptionId)

	if err := protobufs.MarshalTyped(req).WithTimeout(self.env.GetNetworkControllers().DefaultRequestTimeout()).SendAndWaitForWire(ch); err != nil {
		self.dataModelSubscription.Store(DataModelSubscription{})
		logger.WithError(err).Error("error to subscribing to router data model changes")
	} else {
		logger.Info("subscribed to new controller for router data model changes")
		self.dataModelSubTimeout = subTimeout
		self.resyncRouterDataModel.Store(false)
	}
}

// GetRouterDataModelPool returns the goroutine pool used for processing
// router data model events and updates.
func (self *ManagerImpl) GetRouterDataModelPool() goroutines.Pool {
	return self.routerDataModelPool
}

// ProcessPostureResponses handles incoming posture data from SDK clients and updates
// the router's posture cache. Posture responses contain information about the client's
// device state such as operating system details, domain membership, MAC addresses,
// running processes, and MFA status. This data is used to evaluate whether the client
// meets policy requirements for network access.
//
// The function extracts identity and session information from the channel's API session
// and stores the posture data in the cache, which triggers automatic evaluation against
// configured posture checks and policy enforcement.
//
// Parameters:
//   - ch: The channel the posture response was received on
//   - response: The posture response containing device state information
func (self *ManagerImpl) ProcessPostureResponses(ch channel.Channel, responses *edge_client_pb.PostureResponses) {
	apiSessionToken := GetApiSessionTokenFromCh(ch)

	if apiSessionToken == nil {
		return
	}

	self.postureCache.AddResponses(apiSessionToken.IdentityId, apiSessionToken.Id, responses)
}

// HandleClientApiSessionTokenUpdate propagates JWT token updates to active client
// connections, ensuring all channels associated with an identity receive the
// refreshed authentication credentials during token rotation.
func (self *ManagerImpl) HandleClientApiSessionTokenUpdate(newApiSession *ApiSessionToken) error {
	if newApiSession == nil {
		return errors.New("nil api session")
	}

	if newApiSession.Claims == nil {
		return errors.New("nil api session claims")
	}

	if newApiSession.Claims.Type != common.TokenTypeAccess {
		return fmt.Errorf("bearer token is of invalid type: expected %s, got: %s", common.TokenTypeAccess, newApiSession.Claims.Type)
	}

	// A refreshed token can be the first to attest TOTP (MFA completed mid-session via an auth
	// query); seed the posture baseline. Seeding never moves an existing MFA-passed time, so a
	// routine refresh cannot extend an MFA window.
	self.SeedMfaFromApiSession(newApiSession)

	channels := self.connectionTracker.GetChannelsByIdentityId(newApiSession.IdentityId)

	for _, ch := range channels {
		anyData := ch.GetUserData()

		if anyData != nil {
			data, ok := anyData.(ApiSessionTokenProvider)

			if !ok || data == nil {
				continue
			}
			apiSession := data.GetApiSessionToken()

			if apiSession == nil {
				pfxlog.Logger().WithField("chId", ch.Id()).WithField("identityId", newApiSession.IdentityId).Error("api session not found in channel user data")
				continue
			}

			if !apiSession.IsOidc() {
				// token updates are for OIDC only, not legacy
				continue
			}

			if apiSession.Claims == nil {
				pfxlog.Logger().WithField("chId", ch.Id()).WithField("identityId", newApiSession.IdentityId).Error("api session claims not found in channel user data for OIDC api session type")
				continue
			}

			sameApiSessionId := apiSession.Claims.ApiSessionId == newApiSession.Claims.ApiSessionId
			sameSubject := apiSession.Claims.Subject == newApiSession.Claims.Subject

			if sameApiSessionId && sameSubject {
				apiSession.UpdateToken(newApiSession)
			}
		}
	}

	return nil
}

// GetEnv returns the router environment instance.
func (self *ManagerImpl) GetEnv() env.RouterEnv {
	return self.env
}

// StartRouterModelSave begins periodic saving of the router data model
// to disk at the specified interval.
func (self *ManagerImpl) StartRouterModelSave(filePath string, duration time.Duration) {
	go func() {
		for {
			select {
			case <-self.env.GetCloseNotify():
				return
			case <-time.After(duration):
				self.RouterDataModel().Save(filePath)
			}
		}
	}()
}

// LoadRouterModel initializes the router data model from a saved file,
// falling back to an empty model if the file doesn't exist.
func (self *ManagerImpl) LoadRouterModel(filePath string) {
	model, err := common.NewReceiverRouterDataModelFromFile(self.routerId(), filePath, self.env.GetCloseNotify())

	if err != nil {
		if !os.IsNotExist(err) {
			pfxlog.Logger().WithError(err).Errorf("could not load router model from file [%s]", filePath)
		} else {
			pfxlog.Logger().Infof("router data model file does not exist [%s]", filePath)
		}
		model = common.NewReceiverRouterDataModel(self.routerId(), self.env.GetCloseNotify())
	} else {
		index := model.CurrentIndex()
		pfxlog.Logger().WithField("path", filePath).WithField("index", index).Info("loaded router model from file")
	}

	self.SetRouterDataModel(model, false)
}

// contains is a generic utility function for slice membership testing.
func contains[T comparable](values []T, element T) bool {
	for _, val := range values {
		if val == element {
			return true
		}
	}

	return false
}

// getX509FromData parses and caches X.509 certificates by key ID.
func (self *ManagerImpl) getX509FromData(kid string, data []byte) (*x509.Certificate, error) {
	if cert, found := self.certCache.Get(kid); found {
		return cert, nil
	}

	cert, err := x509.ParseCertificate(data)

	if err != nil {
		return nil, err
	}

	self.certCache.Set(kid, cert)

	return cert, nil
}

// VerifyClientCert validates client certificates against the router's trusted
// certificate authorities, ensuring only properly signed certificates can
// establish authenticated connections.
func (self *ManagerImpl) VerifyClientCert(cert *x509.Certificate) error {
	rdm := self.routerDataModel.Load()

	rootPool, publishedIntermediates, _ := buildClientCertRoots(rdm, self.getX509FromData)

	intermediatePool := x509.NewCertPool()
	for _, intermediate := range publishedIntermediates {
		intermediatePool.AddCert(intermediate)
	}

	opts := x509.VerifyOptions{
		Roots:         rootPool,
		Intermediates: intermediatePool,
		KeyUsages:     []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		CurrentTime:   cert.NotBefore,
	}

	if _, err := cert.Verify(opts); err != nil {
		return fmt.Errorf("could not verify client certificate %w", err)
	}

	return nil
}

// ParseServiceSessionJwt validates and extracts service session tokens from JWT
// strings, ensuring cryptographic integrity and claim validation while binding
// the service session to its parent API session context.
func (self *ManagerImpl) ParseServiceSessionJwt(jwtStr string, apiSessionToken *ApiSessionToken) (*ServiceSessionToken, error) {
	serviceAccessClaims := &common.ServiceAccessClaims{}
	jwtToken, err := jwt.ParseWithClaims(jwtStr, serviceAccessClaims, self.PubKeyLookup)

	if err != nil {
		return nil, err
	}

	if serviceAccessClaims.TokenType == common.TokenTypeServiceAccess {
		return NewServiceSessionToken(jwtToken, serviceAccessClaims, apiSessionToken)
	}

	if !jwtToken.Valid {
		return nil, fmt.Errorf("provided service session token that is not valid")
	}

	return nil, fmt.Errorf("invalid service session token type: %s", serviceAccessClaims.Type)
}

// GetServiceSessionToken creates service session tokens from either JWT strings
// or service IDs, providing a unified interface that handles both modern JWT-based
// service access and legacy service ID lookups from the router data model.
func (self *ManagerImpl) GetServiceSessionToken(token string, apiSessionToken *ApiSessionToken) (*ServiceSessionToken, error) {
	if strings.HasPrefix(token, oidc_auth.JwtTokenPrefix) {
		serviceSessionToken, err := self.ParseServiceSessionJwt(token, apiSessionToken)

		if err != nil {
			return nil, fmt.Errorf("failed to create service token from JWT: %w", err)
		}
		return serviceSessionToken, nil
	}

	// if we don't have a service session JWT, it might be by service id instead, hydrate from context
	rdm := self.routerDataModel.Load()
	service, ok := rdm.Services.Get(token)

	if !ok {
		return nil, fmt.Errorf("%w: unable to get service token either by JWT parsing or id lookup", ErrServiceNotFound)
	}

	return &ServiceSessionToken{
		ServiceId:       service.GetId(),
		ApiSessionToken: apiSessionToken,
		JwtToken:        nil,
		Claims:          nil,
	}, nil
}

// ParseApiSessionJwt validates and extracts API session tokens from JWT strings,
// performing cryptographic signature verification and audience validation to
// ensure token authenticity and proper scope for Ziti network access.
func (self *ManagerImpl) ParseApiSessionJwt(jwtStr string) (*ApiSessionToken, error) {
	accessClaims := &common.AccessClaims{}
	jwtToken, err := jwt.ParseWithClaims(jwtStr, accessClaims, self.PubKeyLookup)

	if err != nil {
		return nil, err
	}

	if !accessClaims.HasAudience(common.ClaimAudienceOpenZiti) && !accessClaims.HasAudience(common.ClaimLegacyNative) {
		return nil, fmt.Errorf("provided an api session token with invalid audience '%s' of type [%T], expected: %s or %s", accessClaims.Audience, accessClaims.Audience, common.ClaimAudienceOpenZiti, common.ClaimLegacyNative)
	}

	if accessClaims.Type != common.TokenTypeAccess {
		return nil, fmt.Errorf("provided an api session token with invalid type '%s'", accessClaims.Type)
	}

	if !jwtToken.Valid {
		return nil, fmt.Errorf("provided an api session token that is not valid")
	}

	return NewApiSessionTokenFromJwt(jwtToken, accessClaims)
}

// PubKeyLookup retrieves public keys for JWT signature verification
// from the router data model.
func (self *ManagerImpl) PubKeyLookup(token *jwt.Token) (any, error) {
	kidVal, ok := token.Header["kid"]

	if !ok {
		return nil, errors.New("could not lookup JWT signer, kid header missing")
	}

	kid, ok := kidVal.(string)

	if !ok {
		return nil, fmt.Errorf("kid header value is not a string, got type %T", kidVal)
	}

	kid = strings.TrimSpace(kid)

	rdm := self.routerDataModel.Load()
	publicKeys := rdm.PublicKeys.IterBuffered()
	for keysTuple := range publicKeys {
		if contains(keysTuple.Val.Usages, edge_ctrl_pb.DataState_PublicKey_JWTValidation) {

			if kid == keysTuple.Val.Kid {
				return self.parsePublicKey(keysTuple.Val)
			}
		}
	}

	return nil, errors.New("public key not found")
}

// RouterDataModel returns the current router data model containing
// network topology and policy information.
func (self *ManagerImpl) RouterDataModel() *common.RouterDataModel {
	// If a router data model `replace` is in progress, we need to wait for it to be fully
	// initialized before we return it. Otherwise, there's the possibility of race conditions.
	// This should happen rarely, so a sleep is the simplest solution
	for self.rmdReplaceInProgress.Load() {
		time.Sleep(100 * time.Millisecond)
	}
	return self.routerDataModel.Load()
}

// SetRouterDataModel replaces the current router data model with a new one,
// optionally resetting the controller subscription.
func (self *ManagerImpl) SetRouterDataModel(model *common.RouterDataModel, resetSubscription bool) {
	self.rdmLock.Lock()
	defer self.rdmLock.Unlock()

	self.rmdReplaceInProgress.Store(true)
	defer self.rmdReplaceInProgress.Store(false)

	index := model.CurrentIndex()
	logger := pfxlog.Logger().WithField("index", index)

	publicKeys := model.PublicKeys.Items()
	logger.Debugf("number of public keys in rdm: %d", len(publicKeys))

	if resetSubscription {
		self.dataModelSubscription.Store(DataModelSubscription{})
	}
	logger.Info("replacing router data model")
	existing := self.routerDataModel.Load()
	var existingIndex uint64
	if existing != nil {
		existing.Stop()
		model.InheritLocalData(existing)
		existingIndex = existing.CurrentIndex()
		logger = logger.WithField("existingIndex", existingIndex)
	}

	// Attach the subscriber to the new model before the swap so any
	// HandleConfigEvent on the new RDM dispatches correctly the moment it
	// becomes reachable.
	if self.routerConfigSubscriber != nil {
		model.SetRouterConfigSubscriber(self.routerConfigSubscriber)
	}
	model.SetSubscriberMetrics(self.subscriberMetrics)
	model.SetNetworkSettingSink(self.storeNetworkSetting)

	self.routerDataModel.Store(model)
	self.storeNetworkSettingValues(model)

	// Clear the replace-in-progress flag before syncing subscribers. The model is
	// fully stored at this point, so RouterDataModel() can safely return it.
	// SyncAllSubscribers triggers subscriber notifications (e.g., service hosting)
	// that call RouterDataModel(). If the flag is still set, those calls spin-wait
	// for it to clear, which can't happen until this function returns, causing a
	// deadlock.
	self.rmdReplaceInProgress.Store(false)

	if index < existingIndex {
		self.env.GetIndexWatchers().NotifyOfIndexReset()
	}

	model.SyncAllSubscribers()

	// Diff router-target configs between old and new now that the new model
	// is the authoritative one. Subscribers that query RouterDataModel()
	// during dispatch see the post-swap state — matching the contract of
	// HandleConfigEvent, which also fires after rdm.Configs is updated.
	if self.routerConfigSubscriber != nil {
		dispatchRouterConfigDiff(existing, model, self.routerConfigSubscriber)
	}

	if resetSubscription {
		// notify subscription manager code to resubscribe with the updated model and index
		select {
		case self.modelChanged <- struct{}{}:
		default:
		}
	}

	logger.Infof("router data model replacement complete, old: %p, new: %p", existing, model)
}

// storeNetworkSetting stores a Network Setting event into the router's values when from is the
// current router data model. An event applied to a retired model, or to a replacement that is
// still being filled, stores nothing.
func (self *ManagerImpl) storeNetworkSetting(from *common.RouterDataModel, setting *edge_ctrl_pb.DataState_NetworkSetting) {
	self.networkSettingLock.Lock()
	defer self.networkSettingLock.Unlock()

	if from != self.routerDataModel.Load() {
		return
	}
	self.storeNetworkSettingValue(setting)
}

// storeNetworkSettingValues stores every registered Network Setting path from model into the
// router's Network Setting values: the value in model's map, or the registered default for a
// path the map does not hold. SetRouterDataModel calls it after the swap and before it clears
// rmdReplaceInProgress, so a Network Setting subscriber must not call RouterDataModel from its
// listener.
func (self *ManagerImpl) storeNetworkSettingValues(model *common.RouterDataModel) {
	self.networkSettingLock.Lock()
	defer self.networkSettingLock.Unlock()

	now := time.Now()
	for _, entry := range netsettings.All() {
		if setting, ok := model.NetworkSettings.Get(entry.Path); ok {
			self.storeNetworkSettingValue(setting)
		} else {
			self.networkSettings.StoreDefault(entry, now)
		}
	}
}

// GetNetworkSettings returns the values in effect of the Network Settings on this router.
func (self *ManagerImpl) GetNetworkSettings() *netsettings.Values {
	return &self.networkSettings
}

func (self *ManagerImpl) storeNetworkSettingValue(setting *edge_ctrl_pb.DataState_NetworkSetting) {
	entry := netsettings.Lookup(setting.Path)
	if entry == nil {
		return
	}

	value, ok := edge_ctrl_pb.DecodeNetworkSettingValue(setting.Value)
	if !ok {
		pfxlog.Logger().WithField("path", setting.Path).Error("network setting from controller has no value")
		return
	}

	source := edge_ctrl_pb.DecodeNetworkSettingSource(setting.Source)
	if err := self.networkSettings.Store(entry, value, source, setting.ChangedAt.AsTime()); err != nil {
		pfxlog.Logger().WithError(err).WithField("path", setting.Path).Error("could not apply network setting from controller")
	}
}

// SetRouterConfigSubscriber registers the subscriber and bootstraps it
// against the current RDM. Called once at router startup, after the registry
// has been Sealed and all subsystem handlers have been registered.
func (self *ManagerImpl) SetRouterConfigSubscriber(s common.RouterConfigEventSubscriber) {
	self.rdmLock.Lock()
	defer self.rdmLock.Unlock()

	self.routerConfigSubscriber = s
	current := self.routerDataModel.Load()
	if current != nil {
		current.SetRouterConfigSubscriber(s)
	}
	if s == nil {
		return
	}
	// Bootstrap: dispatch Applied for every router-target config currently in
	// the RDM. Treats "before the subscriber was set" as an empty prior state,
	// so the diff is just "everything in current."
	dispatchRouterConfigDiff(nil, current, s)
}

// dispatchRouterConfigDiff walks router-target Configs in oldRdm and newRdm,
// dispatching OnRouterConfigRemoved for types present in old but not new and
// OnRouterConfigApplied for types whose data has actually changed (new or
// different from old). Either RDM may be nil.
//
// Unchanged entries are skipped: the registry would no-op them anyway, but
// each dispatched Apply still spawns a reconcile goroutine and takes locks,
// so skipping is meaningfully cheaper for the common case of a full-state
// resync where most configs are stable.
//
// The fast path through HandleConfigEvent dispatches via the subscriber
// already attached to the RDM. This function is used at the transition
// points (subscriber attach, RDM swap) where events that *would have*
// fired through HandleConfigEvent are replayed against the latest state.
func dispatchRouterConfigDiff(oldRdm, newRdm *common.RouterDataModel, sub common.RouterConfigEventSubscriber) {
	if sub == nil {
		return
	}
	oldTypes := collectRouterConfigTypes(oldRdm)
	newTypes := collectRouterConfigTypes(newRdm)

	for typeName := range oldTypes {
		if _, stillPresent := newTypes[typeName]; !stillPresent {
			sub.OnRouterConfigRemoved(typeName)
		}
	}
	for typeName, newData := range newTypes {
		if oldData, ok := oldTypes[typeName]; ok && oldData == newData {
			continue
		}
		sub.OnRouterConfigApplied(typeName, newData)
	}
}

// collectRouterConfigTypes scans rdm.Configs for entries whose ConfigType has
// Target == "router" and returns a map of ConfigType.Name -> DataJson. Empty
// map when rdm is nil. If multiple Configs share a ConfigType (which the
// design doesn't currently allow, but is cheap to be safe about), the last
// one wins; an alert here would surface a controller bug.
func collectRouterConfigTypes(rdm *common.RouterDataModel) map[string]string {
	out := map[string]string{}
	if rdm == nil {
		return out
	}
	rdm.Configs.IterCb(func(_ string, cfg *common.Config) {
		if cfg == nil {
			return
		}
		ct, ok := rdm.ConfigTypes.Get(cfg.TypeId)
		if !ok || ct == nil || ct.Target != common.ConfigTypeTargetRouter {
			return
		}
		out[ct.Name] = cfg.DataJson
	})
	return out
}

func (self *ManagerImpl) ResyncRouterDataModel() {
	self.resyncRouterDataModel.Store(true)
	self.dataModelSubscription.Store(DataModelSubscription{})

	// notify subscription manager code to resubscribe with the updated model and index
	select {
	case self.modelChanged <- struct{}{}:
	default:
	}
}

func (self *ManagerImpl) ResubscribeRouterDataModel() {
	self.dataModelSubscription.Store(DataModelSubscription{})

	// notify subscription manager code to resubscribe with the current index
	select {
	case self.modelChanged <- struct{}{}:
	default:
	}
}

func (self *ManagerImpl) WithRouterDataModel(f func(rdm *common.RouterDataModel) error) error {
	self.rdmLock.RLock()
	defer self.rdmLock.RUnlock()
	return f(self.routerDataModel.Load())
}

// MarkSyncInProgress sets the current synchronization tracker ID.
func (self *ManagerImpl) MarkSyncInProgress(trackerId string) {
	self.syncLock.Lock()
	defer self.syncLock.Unlock()
	self.currentSync = trackerId
}

// MarkSyncStopped clears the synchronization tracker if it matches
// the provided ID.
func (self *ManagerImpl) MarkSyncStopped(trackerId string) {
	self.syncLock.Lock()
	defer self.syncLock.Unlock()
	if self.currentSync == trackerId {
		self.currentSync = ""
	}
}

// IsSyncInProgress returns whether a synchronization operation
// is currently active.
func (self *ManagerImpl) IsSyncInProgress() bool {
	self.syncLock.Lock()
	defer self.syncLock.Unlock()
	return self.currentSync != ""
}

// AddLegacyApiSession registers controller-synchronized API sessions in the legacy
// tracking store, specifically handling protobuf-based sessions that require
// controller state synchronization rather than self-contained JWT tokens.
func (self *ManagerImpl) AddLegacyApiSession(apiSessionToken *ApiSessionToken) {
	logger := pfxlog.Logger().Entry
	logger = apiSessionToken.AddLoggingFields(logger)

	if apiSessionToken.Type == ApiSessionTokenLegacyProtobuf {
		logger.Debug("adding legacy api session")
		//for legacy api sessions, the token is a UUID
		self.legacyApiSessionsByToken.Set(apiSessionToken.Token(), apiSessionToken)
		self.Emit(EventAddedApiSession, apiSessionToken)
	} else {
		logger.Debug("attempted to add a non-legacy api session to legacy tracking")
	}
}

// UpdateLegacyApiSession refreshes controller-synchronized API session state
// for legacy sessions, maintaining backwards compatibility with pre-JWT
// authentication systems that rely on centralized session management.
func (self *ManagerImpl) UpdateLegacyApiSession(apiSessionToken *ApiSessionToken) {
	logger := pfxlog.Logger().Entry
	logger = apiSessionToken.AddLoggingFields(logger)

	if apiSessionToken.Type == ApiSessionTokenLegacyProtobuf {
		logger.Debug("update legacy api session")

		self.legacyApiSessionsByToken.Set(apiSessionToken.Token(), apiSessionToken)
		self.Emit(EventUpdatedApiSession, apiSessionToken)
	} else {
		logger.Debug("attempted to update a non-legacy api session to legacy tracking")
	}
}

// RemoveLegacyApiSession removes controller-synchronized API sessions from
// legacy tracking stores, handling cleanup for sessions that originated from
// pre-JWT authentication systems requiring centralized state management.
func (self *ManagerImpl) RemoveLegacyApiSession(apiSessionToken *ApiSessionToken) {
	logger := pfxlog.Logger().Entry
	logger = apiSessionToken.AddLoggingFields(logger)

	if ns, ok := self.legacyApiSessionsByToken.Get(apiSessionToken.Token()); ok {
		logger.Debug("removing legacy api session")
		self.legacyApiSessionsByToken.Remove(apiSessionToken.Token())
		eventName := apiSessionToken.RemovedEventName()
		self.Emit(eventName)
		self.RemoveAllListeners(eventName)
		self.Emit(EventRemovedApiSession, ns)
	} else {
		logger.Debug("could not remove legacy api session, not found")
	}
}

// RemoveMissingApiSessions removes API Sessions not present in the knownApiSessions argument. If the beforeSessionId
// value is not an empty string, it will be used as a monotonic comparison between it and API session ids. API session ids
// later than the sync will be ignored.
// RemoveMissingApiSessions reconciles router session state with controller state
// by removing sessions not present in the authoritative controller list. The
// beforeSessionId parameter enables monotonic comparison to avoid removing sessions
// created after the synchronization snapshot, preventing race conditions during
// high-frequency session creation scenarios.
func (self *ManagerImpl) RemoveMissingApiSessions(knownApiSessions []*ApiSessionToken, beforeSessionId string) {
	validTokens := map[string]bool{}
	for _, apiSession := range knownApiSessions {
		validTokens[apiSession.Token()] = true
	}

	var tokensToRemove []*ApiSessionToken
	self.legacyApiSessionsByToken.IterCb(func(token string, apiSessionToken *ApiSessionToken) {
		if _, ok := validTokens[token]; !ok && (beforeSessionId == "" || apiSessionToken.Id <= beforeSessionId) {
			tokensToRemove = append(tokensToRemove, apiSessionToken)
		}
	})

	for _, token := range tokensToRemove {
		self.RemoveLegacyApiSession(token)
	}
}

// RemoveLegacyServiceSession handles the controlled termination of service sessions
// that have been invalidated by controller policy changes or expiration. This function
// not only removes the session from tracking but also proactively closes all network
// connections using the session, ensuring clients receive immediate notification rather
// than encountering authorization failures on subsequent requests.
func (self *ManagerImpl) RemoveLegacyServiceSession(serviceSessionToken *ServiceSessionToken) {
	logger := pfxlog.Logger().Entry
	logger = serviceSessionToken.AddLoggingFields(logger)

	logger.Debug("removing network session")

	eventName := serviceSessionToken.RemovedEventName()
	self.Emit(eventName)
	self.RemoveAllListeners(eventName)

	activeChannels := self.connectionTracker.GetChannelsByIdentityId(serviceSessionToken.Claims.IdentityId)

	for _, activeChannel := range activeChannels {
		edgeConn, connIdToSink := GetConnProviderAndSinksFromCh(activeChannel)

		for connId, sink := range connIdToSink {
			// V2 (sessionless) dials register a sink whose ConnState has no
			// ServiceSessionToken; such a conn can't belong to a legacy service
			// session, so skip it rather than dereferencing a nil token.
			sinkToken := sink.GetData().ServiceSessionToken
			if sinkToken == nil {
				continue
			}
			if serviceSessionToken.TokenId() == sinkToken.TokenId() {
				err := edgeConn.CloseConn(connId, fmt.Sprintf("closing connId %d, legacy service session was removed by controller sync", connId))

				if err != nil {
					logger.WithError(err).WithField("connId", connId).Warnf("failed to close conn")
				}
			}
		}
	}

	self.recentlyRemovedSessions.Set(serviceSessionToken.TokenId(), time.Now())
}

// GetApiSessionTokenWithTimeout implements eventual consistency for session lookups
// during the window between session creation notification and local cache population.
// This addresses race conditions where clients attempt to use newly created sessions
// before synchronization completes, using exponential backoff to balance responsiveness
// with the system load during high session creation rates.
func (self *ManagerImpl) GetApiSessionTokenWithTimeout(token string, timeout time.Duration) *ApiSessionToken {
	deadline := time.Now().Add(timeout)
	session := self.GetApiSessionToken(token)

	if session == nil {
		//convert this to return a channel instead of sleeping
		waitTime := time.Millisecond
		for time.Now().Before(deadline) {
			session = self.GetApiSessionToken(token)
			if session != nil {
				return session
			}
			time.Sleep(waitTime)
			if waitTime < time.Second {
				waitTime = waitTime * 2
			}
		}
	}
	return session
}

// GetApiSessionToken retrieves API session tokens from either JWT strings or
// legacy token lookups, abstracting the underlying token format from callers.
func (self *ManagerImpl) GetApiSessionToken(token string) *ApiSessionToken {
	if strings.HasPrefix(token, oidc_auth.JwtTokenPrefix) {
		apiSessionToken, err := self.ParseApiSessionJwt(token)

		if err != nil {
			pfxlog.Logger().WithError(err).Error("failed to create api session from JWT")
			return nil
		}
		return apiSessionToken
	}

	if apiSession, ok := self.legacyApiSessionsByToken.Get(token); ok {
		return apiSession
	}
	return nil
}

// WasLegacyServiceSessionRecentlyRemoved prevents spurious connection attempts
// by tracking recently invalidated sessions. This addresses the distributed systems
// challenge where session removal notifications may arrive out-of-order or be delayed,
// allowing the router to provide immediate feedback rather than expensive controller
// round-trips for sessions known to be invalid.
func (self *ManagerImpl) WasLegacyServiceSessionRecentlyRemoved(token string) bool {
	return self.recentlyRemovedSessions.Has(token)
}

// MarkLegacyServiceSessionRecentlyRemoved adds session invalidation timestamps
// to enable fast-path rejection of connection attempts using recently removed
// sessions. This optimization reduces the controller query load and improves client
// error response times during session cleanup scenarios.
func (self *ManagerImpl) MarkLegacyServiceSessionRecentlyRemoved(token string) {
	self.recentlyRemovedSessions.Set(token, time.Now())
}

// AddLegacyServiceSessionRemovedListener enables connection cleanup coordination
// by notifying components when service sessions become invalid. This event-driven
// architecture prevents connections from persisting with stale authorization,
// immediately triggering cleanup callbacks when controller synchronization
// indicates session removal.
func (self *ManagerImpl) AddLegacyServiceSessionRemovedListener(serviceSessionToken *ServiceSessionToken, callBack func(serviceSessionToken *ServiceSessionToken)) RemoveListener {
	// only legacy service sessions will emit these events as newer controllers use JWTs or raw service ids and
	// do not rely on service session syncs from the controller
	if !serviceSessionToken.Claims.IsLegacy {
		return func() {}
	}

	// service session has already been removed, immediately trigger callback
	if self.recentlyRemovedSessions.Has(serviceSessionToken.TokenId()) {
		go callBack(serviceSessionToken)
		return func() {}
	}

	eventName := serviceSessionToken.RemovedEventName()

	listener := func(args ...interface{}) {
		go callBack(serviceSessionToken)
	}
	self.AddListener(eventName, listener)

	once := &sync.Once{}
	return func() {
		once.Do(func() {
			go self.RemoveListener(eventName, listener) // likely to be called from Emit, which will cause a deadlock
		})
	}
}

// AddApiSessionRemovedListener provides event notification for API session
// invalidation, enabling dependent resources to perform coordinated cleanup.
// This decouples session lifecycle management from connection handling logic.
func (self *ManagerImpl) AddApiSessionRemovedListener(apiSessionToken *ApiSessionToken, callBack func(apiSessionToken *ApiSessionToken)) RemoveListener {
	eventName := apiSessionToken.RemovedEventName()
	listener := func(args ...interface{}) {
		callBack(apiSessionToken)
	}
	self.AddListener(eventName, listener)

	return func() {
		go self.RemoveListener(eventName, listener) // likely to be called from Emit, which will cause a deadlock
	}
}

// StartHeartbeat initiates periodic transmission of active legacy session tokens
// to controllers, enabling distributed session state synchronization. This mechanism
// allows controllers to detect router failures and perform session cleanup, while
// also serving as a distributed liveness check for the router infrastructure.
func (self *ManagerImpl) StartHeartbeat(env env.RouterEnv, intervalSeconds int, closeNotify <-chan struct{}) {
	self.heartbeatOperation = newHeartbeatOperation(env, time.Duration(intervalSeconds)*time.Second, self)

	var err error
	self.heartbeatRunner, err = runner.NewRunner(1*time.Second, 24*time.Hour, func(e error, operation runner.Operation) {
		pfxlog.Logger().WithError(err).Error("error during heartbeat runner")
	})

	if err != nil {
		pfxlog.Logger().WithError(err).Panic("could not create heartbeat runner")
	}

	if err := self.heartbeatRunner.AddOperation(self.heartbeatOperation); err != nil {
		pfxlog.Logger().WithError(err).Panic("could not add heartbeat operation to runner")
	}

	if err := self.heartbeatRunner.Start(closeNotify); err != nil {
		pfxlog.Logger().WithError(err).Panic("could not start heartbeat runner")
	}

	pfxlog.Logger().Info("heartbeat starting")
}

// ActiveServiceSessionTokens gathers all service session tokens from active
// connections, enabling session validation and cleanup operations across
// the router's connection pool.
func (self *ManagerImpl) ActiveServiceSessionTokens() []*ServiceSessionToken {
	identityToChannels := self.connectionTracker.GetChannels()

	activeTokens := map[string]*ServiceSessionToken{}

	for _, channels := range identityToChannels {
		for _, ch := range channels {
			if !ch.IsClosed() {
				_, sinks := GetConnProviderAndSinksFromCh(ch)

				for _, sink := range sinks {
					connState := sink.GetData()

					if connState != nil && connState.ServiceSessionToken != nil {
						activeTokens[connState.ServiceSessionToken.TokenId()] = connState.ServiceSessionToken
					}
				}
			}
		}
	}

	result := make([]*ServiceSessionToken, 0, len(activeTokens))
	for _, serviceSessionToken := range activeTokens {
		result = append(result, serviceSessionToken)
	}

	return result
}

// ActiveApiSessionTokens collects all API session tokens currently in use
// across active client connections, providing visibility into live sessions
// for heartbeat and synchronization operations.
func (self *ManagerImpl) ActiveApiSessionTokens() []*ApiSessionToken {
	identityToChannels := self.connectionTracker.GetChannels()

	activeTokens := map[string]*ApiSessionToken{}

	for _, channels := range identityToChannels {
		for _, ch := range channels {
			if !ch.IsClosed() {
				apiSessionTokenProvider := GetApiSessionTokenProviderFromCh(ch)

				if apiSessionTokenProvider != nil {
					apiSessionToken := apiSessionTokenProvider.GetApiSessionToken()

					if apiSessionToken != nil {
						activeTokens[apiSessionToken.Id] = apiSessionToken
					}
				}
			}
		}
	}

	result := make([]*ApiSessionToken, 0, len(activeTokens))
	for _, apiSessionToken := range activeTokens {
		result = append(result, apiSessionToken)
	}

	return result
}

// flushRecentlyRemoved cleans up expired entries from the recently
// removed sessions tracking cache.
func (self *ManagerImpl) flushRecentlyRemoved() {
	now := time.Now()
	var toRemove []string
	self.recentlyRemovedSessions.IterCb(func(key string, t time.Time) {
		if now.Sub(t) >= 5*time.Minute {
			toRemove = append(toRemove, key)
		}
	})

	for _, key := range toRemove {
		self.recentlyRemovedSessions.Remove(key)
	}
}

// DumpApiSessions provides diagnostic output of all tracked API sessions
// for operational debugging and system health monitoring. The implementation
// includes timeout protection to prevent blocking during high session volumes.
func (self *ManagerImpl) DumpApiSessions(c *bufio.ReadWriter) error {
	ch := make(chan string, 15)

	go func() {
		defer close(ch)
		i := 0
		deadline := time.After(time.Second)
		timedOut := false

		for _, session := range self.legacyApiSessionsByToken.Items() {
			i++
			val := fmt.Sprintf("%v: id: %v, token: %v\n", i, session.Id, session.Token())
			select {
			case ch <- val:
			case <-deadline:
				timedOut = true
			}
			if timedOut {
				break
			}
			if i%10000 == 0 {
				// allow a second to dump each 10k entries
				deadline = time.After(time.Second)
			}

		}

		if timedOut {
			select {
			case ch <- "timed out":
			case <-time.After(time.Second):
			}
		}
	}()

	for val := range ch {
		if _, err := c.WriteString(val); err != nil {
			return err
		}
	}
	return c.Flush()
}

// ValidateSessions performs batch validation of active service sessions against
// the controller state, enabling detection of sessions that have been revoked or expired.
// The chunked approach with randomized intervals prevents thundering herd effects
// while maintaining reasonable validation latency for large session volumes.
func (self *ManagerImpl) ValidateSessions(ch channel.Channel, chunkSize uint32, minInterval, maxInterval time.Duration) {

	sessionTokens := self.ActiveServiceSessionTokens()

	legacySessionTokens := make([]*ServiceSessionToken, 0, len(sessionTokens))
	for _, sessionToken := range sessionTokens {
		if ok, _ := sessionToken.IsLegacyApiSession(); ok {
			legacySessionTokens = append(legacySessionTokens, sessionToken)
		}
	}

	for len(legacySessionTokens) > 0 {
		var chunk []*ServiceSessionToken

		if len(legacySessionTokens) > int(chunkSize) {
			chunk = legacySessionTokens[:chunkSize]
			legacySessionTokens = legacySessionTokens[chunkSize:]
		} else {
			chunk = legacySessionTokens
			legacySessionTokens = nil
		}
		tokens := make([]string, 0, len(chunk))
		for _, sessionToken := range chunk {
			tokens = append(tokens, sessionToken.TokenId())
		}

		request := &edge_ctrl_pb.ValidateSessionsRequest{
			SessionTokens: tokens,
		}

		logrus.Debugf("validating edge sessions: %v", chunk)

		body, err := proto.Marshal(request)
		if err != nil {
			logrus.WithError(err).Error("failed to marshal validate sessions request")
			return
		}

		msg := channel.NewMessage(request.GetContentType(), body)
		if err := ch.Send(msg); err != nil {
			logrus.WithError(err).Error("failed to send validate sessions request")
			return
		}

		if len(legacySessionTokens) > 0 {
			interval := minInterval
			if minInterval < maxInterval {
				/* #nosec */
				delta := rand.Int63n(int64(maxInterval - minInterval))
				interval += minInterval + time.Duration(delta)
			}
			time.Sleep(interval)
		}
	}

}

// parsePublicKey converts protobuf public key data into Go crypto types
// based on the specified format.
func (self *ManagerImpl) parsePublicKey(publicKey *edge_ctrl_pb.DataState_PublicKey) (crypto.PublicKey, error) {
	switch publicKey.Format {
	case edge_ctrl_pb.DataState_PublicKey_X509CertDer:
		certs, err := x509.ParseCertificates(publicKey.Data)
		if err != nil {
			return nil, err
		}

		if len(certs) == 0 {
			return nil, errors.New("could not parse certificates, der was empty")
		}

		return certs[0].PublicKey, nil
	case edge_ctrl_pb.DataState_PublicKey_PKIXPublicKey:
		return x509.ParsePKIXPublicKey(publicKey.Data)
	}

	return nil, fmt.Errorf("unsupported public key format: %s", publicKey.Format.String())
}

// LoadConfig satisfies the configuration interface but performs no operations
// as the state manager's configuration is handled during initialization.
func (self *ManagerImpl) LoadConfig(_ map[interface{}]interface{}) error {
	return nil
}

// BindChannel registers message handlers for controller communication protocols,
// establishing the router's ability to receive session updates, data model changes,
// and other control plane messages essential for distributed operation.
func (self *ManagerImpl) BindChannel(binding channel.Binding) error {
	channel.AddReceiveHandlers(binding, NewHelloHandler(self, self.env.GetConfig().Edge.EdgeListeners))
	channel.AddReceiveHandlers(binding, NewExtendEnrollmentCertsHandler(self.env))

	channel.AddReceiveHandlers(binding, NewSessionRemovedHandler(self))
	channel.AddReceiveHandlers(binding, NewApiSessionAddedHandler(self, binding))
	channel.AddReceiveHandlers(binding, NewApiSessionRemovedHandler(self))
	channel.AddReceiveHandlers(binding, NewApiSessionUpdatedHandler(self))
	channel.AddReceiveHandlers(binding, NewDataStateHandler(self))
	channel.AddReceiveHandlers(binding, NewDataStateEventHandler(self))
	channel.AddReceiveHandlers(binding, NewValidateDataStateRequestHandler(self, self.env))
	return nil
}

// Enabled indicates this component is always active in router operation.
func (self *ManagerImpl) Enabled() bool {
	return true
}

// Run satisfies the component interface but performs no ongoing operations
// as state management is event-driven rather than polling-based.
func (self *ManagerImpl) Run(env.RouterEnv) error {
	return nil
}

// NotifyOfReconnect handles controller reconnection events but currently
// performs no specific actions as session resynchronization is handled
// through other mechanisms.
func (self *ManagerImpl) NotifyOfReconnect(_ channel.Channel) {
}

// GetTraceDecoders returns message decoders for debugging and monitoring
// purposes, currently returning nil as no specialized tracing is implemented.
func (self *ManagerImpl) GetTraceDecoders() []channel.TraceMessageDecoder {
	return nil
}

// startConnectionVerification periodically verifies active connections for validity, running until the manager is closed.
func (sm *ManagerImpl) startConnectionVerification(resolution time.Duration) {

	//todo: we can be much smarter about this if we have scale concerns. We can bucket and create workers.
	//      We could also store lowest next expiration as connections are being made and only tick then.
	//      We could also use per connection context deadlines (internal timers).
	//      This should be good <100k connections.
	for {
		select {
		case <-time.After(resolution):
			sm.CheckConnections()
		case <-sm.env.GetCloseNotify():
			return
		}
	}
}

// CheckConnections iterates over tracked channels and closes connections with expired or invalid API session tokens.
// This only inspections connections backed by JWTs. It will end connections that have no inspectable API Session.
func (sm *ManagerImpl) CheckConnections() {
	connections := sm.connectionTracker.GetChannels()
	rdm := sm.routerDataModel.Load()

	now := time.Now()
	for _, channels := range connections {
		for _, ch := range channels {
			if !ch.IsClosed() {
				apiSessionTokenProvider := GetApiSessionTokenProviderFromCh(ch)

				if apiSessionTokenProvider == nil {
					_ = ch.Close()
					continue
				}

				apiSession := apiSessionTokenProvider.GetApiSessionToken()

				if apiSession == nil {
					_ = ch.Close()
					continue
				}

				// Revoked api-session (e.g. OIDC end-session): close the channel.
				if rdm != nil && rdm.IsApiSessionRevoked(apiSession.Id) {
					_ = ch.Close()
					continue
				}

				if apiSession.Type == ApiSessionTokenJwt {
					if apiSession.Claims == nil {
						_ = ch.Close()
						continue
					}

					exp := apiSession.Claims.Expiration

					if exp.AsTime().Before(now) {
						_ = ch.Close()
						continue
					}

					// Revoked identity (e.g. disabled/deleted identity, or an
					// identity-scoped revocation): close sessions issued before
					// the revocation's cutoff.
					if rdm != nil && rdm.IsIdentityRevoked(apiSession.IdentityId, apiSession.Claims.IssuedAt.AsTime()) {
						_ = ch.Close()
						continue
					}
				}
			}
		}
	}
}

// GetConnProviderAndSinksFromCh extracts connection provider and sinks
// from channel user data for connection management operations.
func GetConnProviderAndSinksFromCh(ch channel.Channel) (ConnProvider, map[uint32]edge.MsgSink[*ConnState]) {
	userData := ch.GetUserData()

	if userData != nil {
		edgeConn := userData.(ConnProvider)
		connIdToSink := edgeConn.GetConnIdToSinks()
		return edgeConn, connIdToSink
	}
	return nil, nil
}

// GetApiSessionTokenProviderFromCh extracts the API session token provider
// from channel user data.
func GetApiSessionTokenProviderFromCh(ch channel.Channel) ApiSessionTokenProvider {
	userData := ch.GetUserData()
	if userData != nil {
		edgeConn := userData.(ApiSessionTokenProvider)
		return edgeConn
	}

	return nil
}

// GetApiSessionTokenFromCh retrieves the API session token associated
// with a channel.
func GetApiSessionTokenFromCh(ch channel.Channel) *ApiSessionToken {
	tokenProvider := GetApiSessionTokenProviderFromCh(ch)

	if tokenProvider == nil {
		return nil
	}

	return tokenProvider.GetApiSessionToken()
}
