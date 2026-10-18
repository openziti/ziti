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
	"time"

	"github.com/openziti/channel/v5"
	"github.com/openziti/foundation/v2/goroutines"
	"github.com/openziti/foundation/v2/rate"
	"github.com/openziti/foundation/v2/versions"
	"github.com/openziti/identity"
	"github.com/openziti/sdk-golang/v2/xgress"
	"github.com/openziti/ziti/v2/common"
	"github.com/openziti/ziti/v2/common/capabilities"
	"github.com/openziti/ziti/v2/common/pb/ctrl_pb"
	"github.com/openziti/ziti/v2/common/servermetrics"
	"github.com/openziti/ziti/v2/router/managedconfig"
	"github.com/openziti/ziti/v2/router/xgress_router"
	"github.com/openziti/ziti/v2/router/xlink"
)

type RouterEnv interface {
	GetNetworkControllers() NetworkControllers
	GetRouterId() *identity.TokenId
	GetRouterCapabilities() *capabilities.RouterCapabilityMask
	GetDialerCfg() map[string]xgress.OptionsData
	GetXlinkDialers() []xlink.Dialer
	GetXlinkListeners() []xlink.Listener
	GetXrctrls() []Xrctrl
	GetTraceHandler() *channel.TraceHandler
	GetXlinkRegistry() xlink.Registry
	GetCloseNotify() <-chan struct{}
	GetMetricsRegistry() servermetrics.UsageRegistry
	RenderJsonConfig() (string, error)
	GetHeartbeatOptions() HeartbeatOptions
	GetRateLimiterPool() goroutines.Pool
	// GetRxPool returns the pool for work lifted off a control channel's receive goroutine. Distinct from
	// the rate limiter pool, whose workers park waiting for controller send capacity: sharing that pool
	// would make receiving depend on the very back-pressure that lifting work off the receive goroutine is
	// meant to survive.
	GetRxPool() goroutines.Pool
	GetCtrlRateLimiter() rate.AdaptiveRateLimitTracker
	GetVersionInfo() versions.VersionProvider
	GetRouterDataModel() *common.RouterDataModel
	WithRouterDataModel(f func(*common.RouterDataModel) error) error
	GetRouterConfigRegistry() *managedconfig.Registry
	GetConnectEventsConfig() *ConnectEventsConfig
	IsRouterDataModelRequired() bool
	MarkRouterDataModelRequired()
	GetIndexWatchers() IndexWatchers
	DefaultRequestTimeout() time.Duration
	GetXgressBindHandler() xgress.BindHandler
	GetConfig() *Config
	GetForwarder() Forwarder
	GetXgressMetrics() XgressMetrics
	NotifyCertsUpdated()
	GetAlerter() Alerter
	GetXgressRegistry() *Registry

	// UpdateCtrlEndpointDetails replaces the controller set and saves it. authoritative is as for
	// NetworkControllers.UpdateControllerDetails.
	UpdateCtrlEndpointDetails(controllers []*ctrl_pb.CtrlDetail, authoritative bool)
	UpdateLeader(leaderId string)
	GetXgressListeners() []xgress_router.Listener
	GetInspectHandler() channel.ContentTypeReceiver
}

type Alerter interface {
	ReportError(message string, details []string, relatedEntities map[string]string)
}

type ConnectEventsConfig struct {
	Enabled          bool
	BatchInterval    time.Duration
	MaxQueuedEvents  int64
	FullSyncInterval time.Duration
}

type Forwarder interface {
	ForwardPayload(srcAddr xgress.Address, payload *xgress.Payload, timeout time.Duration) error
	ForwardAcknowledgement(srcAddr xgress.Address, acknowledgement *xgress.Acknowledgement) error
	ForwardControl(srcAddr xgress.Address, control *xgress.Control) error
	ReportForwardingFault(circuitId string, ctrlId string)

	// ReportCircuitEndpointFault reports that a circuit's ingress or egress endpoint on this
	// router has gone away, so the controller can remove the circuit. It does not block and does
	// not wait for the controller.
	ReportCircuitEndpointFault(circuitId string, ctrlId string, subject ctrl_pb.FaultSubject)
	RegisterDestination(circuitId string, address xgress.Address, destination Destination)
	UnregisterDestination(circuitId string, address xgress.Address, destination Destination)
	EndCircuit(circuitId string)
}

type Destination interface {
	SendPayload(payload *xgress.Payload, timeout time.Duration, payloadType xgress.PayloadType) error
	SendAcknowledgement(acknowledgement *xgress.Acknowledgement) error
	SendControl(control *xgress.Control) error
	InspectCircuit(detail *xgress.CircuitInspectDetail)
	GetDestinationType() string
}

type XgressMetrics interface {
	Rx(source servermetrics.UsageSource, originator xgress.Originator, payload *xgress.Payload)
	Tx(source servermetrics.UsageSource, originator xgress.Originator, payload *xgress.Payload)
}
