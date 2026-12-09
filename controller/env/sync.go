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

package env

import (
	"crypto"
	"sync"

	"github.com/openziti/channel/v5"
	"github.com/openziti/foundation/v2/versions"
	"github.com/openziti/ziti/v2/common"
	"github.com/openziti/ziti/v2/common/pb/edge_ctrl_pb"
	"github.com/openziti/ziti/v2/controller/db"
	"github.com/openziti/ziti/v2/controller/model"
	"github.com/openziti/ziti/v2/controller/storage/boltz"
)

// RouterSyncStrategyType aliased type for router strategies
type RouterSyncStrategyType string

// RouterSyncStatus aliased type for router sync status
type RouterSyncStatus string

const (
	RouterSyncNew        RouterSyncStatus = "SYNC_NEW"         //connection accepted but no strategy actions have been taken
	RouterSyncQueued     RouterSyncStatus = "SYNC_QUEUED"      //connection handed to strategy, but not processed
	RouterSyncHello      RouterSyncStatus = "SYNC_HELLO"       //connection is beginning hello cycle
	RouterSyncHelloWait  RouterSyncStatus = "SYNC_HELLO_WAIT"  //hello received from router, but there are too many synchronizing routers
	RouterSyncResyncWait RouterSyncStatus = "SYNC_RESYNC_WAIT" //router requested a resync, in queue
	RouterSynInProgress  RouterSyncStatus = "SYNC_IN_PROGRESS" //hello finished, starting to send state
	RouterSyncDone       RouterSyncStatus = "SYNC_DONE"        //initial state sent

	//Error states
	RouterSyncUnknown      RouterSyncStatus = "SYNC_UNKNOWN"       //the router is currently unknown
	RouterSyncDisconnected RouterSyncStatus = "SYNC_DISCONNECTED"  //strategy was disconnected before finishing
	RouterSyncHelloTimeout RouterSyncStatus = "SYNC_HELLO_TIMEOUT" //sync failed due to a hello timeout.
	RouterSyncError        RouterSyncStatus = "SYNC_ERROR"         //sync failed due to an unexpected error

	// msg headers
	//
	// These ids alias the edge namespace's HealthStatus (1013), ErrorCode (1014), and Timestamp
	// (1015) (see edge_client_pb.HeaderId). Both namespaces share the router-to-controller
	// channel and are kept apart only by message ContentType: these ride ApiSessionAdded/Updated
	// messages, the edge ids ride error/health/conn messages. Keep it that way. Do not put an
	// edge-namespace header on a sync message or a sync header on an edge/error message, or the
	// two meanings will silently clobber each other. The ranges cannot be moved without breaking
	// backwards compatibility.
	SyncStrategyTypeHeader  = 1013
	SyncStrategyStateHeader = 1014
	SyncStrategyLastIndex   = 1015
)

// RouterSyncStrategy handles the life cycle of an Edge Router connecting to the controller, synchronizing
// any upfront state and then maintaining state after that.
type RouterSyncStrategy interface {
	Type() RouterSyncStrategyType
	GetEdgeRouterState(id string) RouterStateValues
	Stop()
	GetPublicKeys() map[string]crypto.PublicKey
	RouterConnectionHandler
	RouterSynchronizerEventHandler
	Validate() []error
	GetRouterDataModel() *common.RouterDataModelSender
	ContextIndex(ctx boltz.MutateContext) *uint64
	NextIndex(ctx boltz.MutateContext) (uint64, error)
}

// RouterConnectionHandler is responsible for handling router connect/disconnect for synchronizing state.
// This is intended for API Session but additional state is possible. Implementations may bind additional
// handlers to the channel.
type RouterConnectionHandler interface {
	RouterConnected(router *model.Router)
	RouterDisconnected(router *model.Router)
	GetReceiveHandlers() []channel.ContentTypeReceiver
}

// RouterSynchronizerEventHandler is responsible for keeping Edge Routers up to date on API Sessions
type RouterSynchronizerEventHandler interface {
	ApiSessionAdded(apiSession *db.ApiSession)
	ApiSessionUpdated(apiSession *db.ApiSession, apiSessionCert *db.ApiSessionCertificate)
	ApiSessionDeleted(apiSession *db.ApiSession)
	SessionDeleted(session *db.Session)
	HandleServicePolicyChange(ctx boltz.MutateContext, policyChange *edge_ctrl_pb.DataState_ServicePolicyChange)
	HandlePostureProviderChange(ctx boltz.MutateContext, change *edge_ctrl_pb.DataState_PostureProviderChange)
}

// RouterState provides a thread save mechanism to access and set router status information that may be influx
// due to reouter connection/disconnection.
type RouterState interface {
	SetIsOnline(isOnline bool)
	IsOnline() bool

	SetHostname(hostname string)
	Hostname() string

	SetProtocols(protocols map[string]string)
	Protocols() map[string]string

	SetSyncStatus(status RouterSyncStatus)
	SyncStatus() RouterSyncStatus

	SetVersionInfo(versionInfo versions.VersionInfo)
	GetVersionInfo() versions.VersionInfo

	Values() RouterStateValues
}

var _ RouterState = &LockingRouterState{}

type RouterStateValues struct {
	IsOnline    bool
	Hostname    string
	Protocols   map[string]string
	SyncStatus  RouterSyncStatus
	VersionInfo versions.VersionInfo
}

func NewRouterStatusValues() RouterStateValues {
	return RouterStateValues{
		IsOnline:   false,
		Hostname:   "",
		Protocols:  map[string]string{},
		SyncStatus: RouterSyncUnknown,
		VersionInfo: versions.VersionInfo{
			Version:   "",
			Revision:  "",
			BuildDate: "",
			OS:        "",
			Arch:      "",
		},
	}
}

type LockingRouterState struct {
	internal RouterStateValues
	lock     sync.Mutex
}

func NewLockingRouterStatus() *LockingRouterState {
	return &LockingRouterState{
		internal: NewRouterStatusValues(),
		lock:     sync.Mutex{},
	}
}

func (r *LockingRouterState) Values() RouterStateValues {
	r.lock.Lock()
	defer r.lock.Unlock()

	ret := r.internal

	ret.Protocols = map[string]string{}

	for k, v := range r.internal.Protocols {
		ret.Protocols[k] = v
	}

	return ret
}

func (r *LockingRouterState) SetIsOnline(isOnline bool) {
	r.lock.Lock()
	defer r.lock.Unlock()

	r.internal.IsOnline = isOnline
}

func (r *LockingRouterState) IsOnline() bool {
	r.lock.Lock()
	defer r.lock.Unlock()

	return r.internal.IsOnline
}

func (r *LockingRouterState) SetHostname(hostname string) {
	r.lock.Lock()
	defer r.lock.Unlock()

	r.internal.Hostname = hostname
}

func (r *LockingRouterState) Hostname() string {
	r.lock.Lock()
	defer r.lock.Unlock()

	return r.internal.Hostname
}

func (r *LockingRouterState) SetProtocols(protocols map[string]string) {
	r.lock.Lock()
	defer r.lock.Unlock()

	newProtocols := map[string]string{}

	for k, v := range protocols {
		newProtocols[k] = v
	}

	r.internal.Protocols = newProtocols
}

func (r *LockingRouterState) Protocols() map[string]string {
	r.lock.Lock()
	defer r.lock.Unlock()

	//to return empty, not nil
	m := map[string]string{}

	for k, v := range r.internal.Protocols {
		m[k] = v
	}

	return m
}

func (r *LockingRouterState) SetSyncStatus(syncStatus RouterSyncStatus) {
	r.lock.Lock()
	defer r.lock.Unlock()

	r.internal.SyncStatus = syncStatus
}

func (r *LockingRouterState) SyncStatus() RouterSyncStatus {
	r.lock.Lock()
	defer r.lock.Unlock()

	return r.internal.SyncStatus
}

func (r *LockingRouterState) SetVersionInfo(versionInfo versions.VersionInfo) {
	r.lock.Lock()
	defer r.lock.Unlock()

	r.internal.VersionInfo = versionInfo
}

func (r *LockingRouterState) GetVersionInfo() versions.VersionInfo {
	r.lock.Lock()
	defer r.lock.Unlock()

	return r.internal.VersionInfo
}
