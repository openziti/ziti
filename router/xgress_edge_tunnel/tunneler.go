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
	"encoding/json"
	"net"
	"strings"
	"sync/atomic"
	"time"

	"github.com/michaelquigley/pfxlog"
	"github.com/openziti/edge-api/rest_model"
	"github.com/openziti/sdk-golang/v2/xgress"
	"github.com/openziti/sdk-golang/v2/ziti"
	"github.com/openziti/ziti/v2/common"
	"github.com/openziti/ziti/v2/common/pb/edge_ctrl_pb"
	routerEnv "github.com/openziti/ziti/v2/router/env"
	"github.com/openziti/ziti/v2/tunnel"
	"github.com/openziti/ziti/v2/tunnel/dns"
	"github.com/openziti/ziti/v2/tunnel/intercept"
	"github.com/openziti/ziti/v2/tunnel/intercept/host"
	"github.com/openziti/ziti/v2/tunnel/intercept/proxy"
	"github.com/openziti/ziti/v2/tunnel/intercept/tproxy"
	"github.com/pkg/errors"
)

type TunnelFabricProvider interface {
	tunnel.FabricProvider
	SetXgressOptions(*xgress.Options)
	UpdateIdentity(i *rest_model.IdentityDetail)
	// CloseDialCircuits closes every dial circuit this provider established for serviceId.
	CloseDialCircuits(serviceId string, reason string)
	// CloseAllDialCircuits closes every dial circuit this provider established.
	CloseAllDialCircuits(reason string)
	// RequestDialCircuitRevalidation marks this provider's dial circuits for re-checking by the next
	// RevalidateDialCircuitsIfRequested. It does no checking itself.
	RequestDialCircuitRevalidation()
	// RevalidateDialCircuitsIfRequested, if revalidation was requested since its last run, re-checks
	// dial access for every circuit this provider established and closes those no longer granted.
	// It reads the router data model, so it must not be called with a data model identity lock held.
	RevalidateDialCircuitsIfRequested()
}

type tunneler struct {
	env           routerEnv.RouterEnv
	dialOptions   *Options
	listenOptions *Options

	interceptor     intercept.Interceptor
	serviceListener *intercept.ServiceListener
	fabricProvider  TunnelFabricProvider
	hostedServices  *HostedServiceRegistry
	notifyReconnect chan struct{}

	createTime  time.Time
	initialized atomic.Bool
}

func newTunneler(factory *Factory) *tunneler {
	result := &tunneler{
		env:             factory.env,
		notifyReconnect: make(chan struct{}, 1),
		createTime:      time.Now(),
	}

	return result
}

func (self *tunneler) Start() error {
	defer self.initialized.Store(true)

	var err error
	var resolver dns.Resolver

	log := pfxlog.Logger()
	if strings.HasPrefix(self.listenOptions.mode, "tproxy") {
		log.WithField("mode", self.listenOptions.mode).Info("creating interceptor")
		resolver, err = dns.NewResolver(self.listenOptions.resolver, self.listenOptions.dnsUpstreams, self.listenOptions.dnsUnanswerable, self.listenOptions.dnsUpstreamMode,
			dns.LocalOverrideConfig{HostsFile: self.listenOptions.dnsHostsFile, Exclude: self.listenOptions.dnsExclude})
		if err != nil {
			pfxlog.Logger().WithError(err).Error("failed to start DNS resolver. using dummy resolver")
			resolver = dns.NewDummyResolver()
		}

		if err = intercept.SetDnsInterceptIpRange(self.listenOptions.dnsSvcIpRange); err != nil {
			pfxlog.Logger().Errorf("invalid dns service IP range %s: %v", self.listenOptions.dnsSvcIpRange, err)
			return err
		}

		tproxyConfig := tproxy.Config{
			LanIf:            self.listenOptions.lanIf,
			UDPIdleTimeout:   self.listenOptions.udpIdleTimeout,
			UDPCheckInterval: self.listenOptions.udpCheckInterval,
		}

		if strings.HasPrefix(self.listenOptions.mode, "tproxy:") {
			tproxyConfig.Diverter = strings.TrimPrefix(self.listenOptions.mode, "tproxy:")
		}

		if self.interceptor, err = tproxy.New(tproxyConfig, self.env.GetAlerter()); err != nil {
			return errors.Wrap(err, "failed to initialize tproxy interceptor")
		}
	} else if self.listenOptions.mode == "host" {
		self.listenOptions.resolver = nil
		self.interceptor = host.New()
	} else if self.listenOptions.mode == "proxy" {
		self.listenOptions.resolver = nil
		if self.interceptor, err = proxy.New(self.env.GetAlerter(), net.IPv4zero, self.listenOptions.services); err != nil {
			return errors.Wrap(err, "failed to initialize proxy interceptor")
		}
	} else {
		return errors.Errorf("unsupported tunnel mode '%v'", self.listenOptions.mode)
	}

	self.serviceListener = intercept.NewServiceListener(self.interceptor, resolver)
	self.serviceListener.HandleProviderReady(self.fabricProvider)

	return self.env.WithRouterDataModel(func(model *common.RouterDataModel) error {
		model.SubscribeToIdentityChanges(self.env.GetRouterId().Token, self, true)
		return nil
	})
}

func (self *tunneler) WaitForInitialized() {
	if self.initialized.Load() {
		return
	}

	for !self.initialized.Load() && time.Since(self.createTime) < (2*time.Minute) {
		time.Sleep(100 * time.Millisecond)
	}
}

func (self *tunneler) Listen(string, xgress.BindHandler) error {
	return nil
}

func (self *tunneler) Binding() string {
	return common.TunnelBinding
}

func (self *tunneler) Close() error {
	if self.interceptor != nil {
		self.interceptor.Stop()
	}
	return nil
}

func (self *tunneler) NotifyIdentityEvent(state *common.IdentityState, eventType common.IdentityEventType) {
	if eventType == common.IdentityDeletedEvent || state.Identity.Disabled {
		pfxlog.Logger().Infof("identity deleted or disabled %s, eventType: %s", state.Identity.Id, eventType)
		self.fabricProvider.UpdateIdentity(self.mapRdmIdentityToRest(state.Identity))
		self.serviceListener.Reset()
		self.fabricProvider.CloseAllDialCircuits("identity deleted or disabled")
	} else if eventType == common.IdentityFullState || eventType == common.IdentityUpdatedEvent {
		pfxlog.Logger().Infof("identity updated %s, eventType: %s", state.Identity.Id, eventType)
		self.fabricProvider.UpdateIdentity(self.mapRdmIdentityToRest(state.Identity))
		self.serviceListener.Reset()
		for _, svc := range state.Services {
			self.NotifyServiceChange(state, nil, svc, common.ServiceAccessGainedEvent)
		}
	} else if eventType == common.IdentityPostureChecksUpdatedEvent {
		// Routers cannot pass posture checks, so a check added to a granting dial policy, or a check
		// definition edited, can revoke access without changing service membership.
		self.fabricProvider.RequestDialCircuitRevalidation()
	}
}

func (self *tunneler) NotifyBatchComplete(_ *common.RouterDataModel, _ uint64) {
	self.fabricProvider.RevalidateDialCircuitsIfRequested()
}

func (self *tunneler) NotifyServiceChange(state *common.IdentityState, previousService, service *common.IdentityService, eventType common.ServiceEventType) {
	pfxlog.Logger().Infof("service changed for %s. service %s was %s", state.Identity.Name, service.Service.Name, eventType)
	tunSvc := self.mapRdmServiceToRest(service)
	switch eventType {
	case common.ServiceAccessGainedEvent:
		self.serviceListener.HandleServicesChange(ziti.ServiceAdded, tunSvc)
	case common.ServiceUpdatedEvent:
		self.serviceListener.HandleServicesChange(ziti.ServiceChanged, tunSvc)
		if previousService != nil && previousService.IsDialAllowed() && !service.IsDialAllowed() {
			self.fabricProvider.CloseDialCircuits(service.GetId(), "dial access lost")
		}
	case common.ServiceDialPoliciesChanged:
		// A posture check the identity already had through another policy produces no posture
		// checks event when added to a dial policy, so this is the only notice of it. The event is
		// dispatched under the data model's identity lock, so the check waits for NotifyBatchComplete.
		self.fabricProvider.RequestDialCircuitRevalidation()
	case common.ServiceAccessLostEvent:
		self.serviceListener.HandleServicesChange(ziti.ServiceRemoved, tunSvc)
		self.fabricProvider.CloseDialCircuits(service.GetId(), "service access lost")
	}
}

func (self *tunneler) mapRdmServiceToRest(svc *common.IdentityService) *rest_model.ServiceDetail {
	id := svc.Service.Id
	name := svc.Service.Name
	encyrptionRequired := svc.Service.EncryptionRequired
	result := &rest_model.ServiceDetail{
		BaseEntity: rest_model.BaseEntity{
			ID: &id,
		},
		EncryptionRequired: &encyrptionRequired,
		Name:               &name,
		Config:             map[string]map[string]interface{}{},
	}

	for cfgId, cfg := range svc.Configs {
		cfgData := map[string]interface{}{}
		if err := json.Unmarshal([]byte(cfg.DataJson), &cfgData); err != nil {
			pfxlog.Logger().WithError(err).WithField("configId", cfgId).Error("failed to unmarshal config data")
		} else {
			result.Configs = append(result.Configs, cfgId)
			result.Config[cfg.TypeName] = cfgData
		}
	}

	if svc.DialAllowed {
		result.Permissions = append(result.Permissions, rest_model.DialBindDial)
	}

	if svc.BindAllowed {
		result.Permissions = append(result.Permissions, rest_model.DialBindBind)
	}

	return result
}

func (self *tunneler) mapRdmPrecedenceToRest(p edge_ctrl_pb.TerminatorPrecedence) rest_model.TerminatorPrecedence {
	result := rest_model.TerminatorPrecedenceDefault

	if p == edge_ctrl_pb.TerminatorPrecedence_Required {
		result = rest_model.TerminatorPrecedenceRequired
	} else if p == edge_ctrl_pb.TerminatorPrecedence_Failed {
		result = rest_model.TerminatorPrecedenceFailed
	}

	return result
}

func (self *tunneler) mapRdmIdentityToRest(i *common.Identity) *rest_model.IdentityDetail {
	id := i.Id
	name := i.Name
	disabled := i.Disabled
	defaultHostingCost := int64(i.DefaultHostingCost)
	defaultHostingPrecedence := self.mapRdmPrecedenceToRest(i.DefaultHostingPrecedence)

	appData := map[string]interface{}{}
	if len(i.AppDataJson) > 0 {
		if err := json.Unmarshal(i.AppDataJson, &appData); err != nil {
			pfxlog.Logger().WithError(err).WithField("identity", id).Error("failed to unmarshal app data")
		}
	}

	hostingCosts := map[string]*rest_model.TerminatorCost{}
	for k, v := range i.ServiceHostingCosts {
		cost := int64(v)
		hostingCosts[k] = (*rest_model.TerminatorCost)(&cost)
	}

	hostingPrecedences := map[string]rest_model.TerminatorPrecedence{}
	for k, v := range i.ServiceHostingPrecedences {
		hostingPrecedences[k] = self.mapRdmPrecedenceToRest(v)
	}

	result := &rest_model.IdentityDetail{
		BaseEntity: rest_model.BaseEntity{
			ID: &id,
		},
		AppData:                   &rest_model.Tags{SubTags: appData},
		DefaultHostingCost:        (*rest_model.TerminatorCost)(&defaultHostingCost),
		DefaultHostingPrecedence:  defaultHostingPrecedence,
		Disabled:                  &disabled,
		Name:                      &name,
		ServiceHostingCosts:       hostingCosts,
		ServiceHostingPrecedences: hostingPrecedences,
	}

	return result
}
