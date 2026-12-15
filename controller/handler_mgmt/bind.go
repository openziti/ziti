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
	"sync/atomic"
	"time"

	"github.com/openziti/channel/v5"
	"github.com/openziti/foundation/v2/concurrenz"
	"github.com/openziti/metrics"
	"github.com/openziti/ziti/v2/common/trace"
	"github.com/openziti/ziti/v2/controller/env"
	"github.com/openziti/ziti/v2/controller/network"
	"github.com/openziti/ziti/v2/controller/xmgmt"
)

// OpenChangeSetsGauge is the gauge of change sets open over management channels: started and not
// yet completed, aborted or discarded.
const OpenChangeSetsGauge = "change_sets.open"

// OpenChangeSets counts the change sets open over a controller's management channels and
// publishes the count as the OpenChangeSetsGauge gauge. Every BindHandler of a controller shares
// one.
type OpenChangeSets struct {
	count atomic.Int64
}

// NewOpenChangeSets returns a counter published as the OpenChangeSetsGauge gauge in registry. Call
// it once per registry: a registry keeps the first gauge registered under a name.
func NewOpenChangeSets(registry metrics.Registry) *OpenChangeSets {
	result := &OpenChangeSets{}
	registry.FuncGauge(OpenChangeSetsGauge, result.count.Load)
	return result
}

// BindHandler binds the management channel handlers every connection shares. ForConnection adds a
// connection's own handlers.
type BindHandler struct {
	env                 *env.AppEnv
	network             *network.Network
	xmgmts              *concurrenz.CopyOnWriteSlice[xmgmt.Xmgmt]
	callerCheckInterval time.Duration
	openChangeSets      *OpenChangeSets
}

// NewBindHandler returns a BindHandler whose connections recheck their caller every
// callerCheckInterval and whose change sets are counted on openChangeSets.
func NewBindHandler(env *env.AppEnv, network *network.Network, xmgmts *concurrenz.CopyOnWriteSlice[xmgmt.Xmgmt], callerCheckInterval time.Duration, openChangeSets *OpenChangeSets) *BindHandler {
	return &BindHandler{
		env:                 env,
		network:             network,
		xmgmts:              xmgmts,
		callerCheckInterval: callerCheckInterval,
		openChangeSets:      openChangeSets,
	}
}

// ForConnection returns the bind handler for one connection: the shared handlers, plus those that
// keep the connection authorized as source's caller, closing it when the caller no longer is, and
// the change set handlers, which resolve their caller from source.
func (bindHandler *BindHandler) ForConnection(source *CallerSource) channel.BindHandler {
	return channel.BindHandlers(bindHandler,
		newCallerCheck(source, bindHandler.callerCheckInterval),
		newChangeSetBindHandler(bindHandler, source))
}

func (bindHandler *BindHandler) BindChannel(binding channel.Binding) error {
	inspectRequestHandler := newInspectHandler(bindHandler.network)
	channel.AddReceiveHandlers(binding, &channel.AsyncFunctionReceiveAdapter{
		Type:    inspectRequestHandler.ContentType(),
		Handler: inspectRequestHandler.HandleReceive,
	})

	validateCircuitsRequestHandler := newValidateCircuitsHandler(bindHandler.env)
	channel.AddReceiveHandlers(binding, &channel.AsyncFunctionReceiveAdapter{
		Type:    validateCircuitsRequestHandler.ContentType(),
		Handler: validateCircuitsRequestHandler.HandleReceive,
	})

	validateTerminatorsRequestHandler := newValidateTerminatorsHandler(bindHandler.network)
	channel.AddReceiveHandlers(binding, &channel.AsyncFunctionReceiveAdapter{
		Type:    validateTerminatorsRequestHandler.ContentType(),
		Handler: validateTerminatorsRequestHandler.HandleReceive,
	})

	validateLinksRequestHandler := newValidateRouterLinksHandler(bindHandler.network)
	channel.AddReceiveHandlers(binding, &channel.AsyncFunctionReceiveAdapter{
		Type:    validateLinksRequestHandler.ContentType(),
		Handler: validateLinksRequestHandler.HandleReceive,
	})

	validateStaleLinksRequestHandler := newValidateStaleLinksHandler(bindHandler.network)
	channel.AddReceiveHandlers(binding, &channel.AsyncFunctionReceiveAdapter{
		Type:    validateStaleLinksRequestHandler.ContentType(),
		Handler: validateStaleLinksRequestHandler.HandleReceive,
	})

	validateSdkTerminatorsRequestHandler := newValidateRouterSdkTerminatorsHandler(bindHandler.network)
	channel.AddReceiveHandlers(binding, &channel.AsyncFunctionReceiveAdapter{
		Type:    validateSdkTerminatorsRequestHandler.ContentType(),
		Handler: validateSdkTerminatorsRequestHandler.HandleReceive,
	})

	validateIdentityConnectionStatusesRequestHandler := newValidateIdentityConnectionStatusesHandler(bindHandler.env)
	channel.AddReceiveHandlers(binding, &channel.AsyncFunctionReceiveAdapter{
		Type:    validateIdentityConnectionStatusesRequestHandler.ContentType(),
		Handler: validateIdentityConnectionStatusesRequestHandler.HandleReceive,
	})

	validateRouterDataModelRequestHandler := newValidateRouterDataModelHandler(bindHandler.env)
	channel.AddReceiveHandlers(binding, &channel.AsyncFunctionReceiveAdapter{
		Type:    validateRouterDataModelRequestHandler.ContentType(),
		Handler: validateRouterDataModelRequestHandler.HandleReceive,
	})

	validateErtTerminatorsRequestHandler := newValidateRouterErtTerminatorsHandler(bindHandler.network)
	channel.AddReceiveHandlers(binding, &channel.AsyncFunctionReceiveAdapter{
		Type:    validateErtTerminatorsRequestHandler.ContentType(),
		Handler: validateErtTerminatorsRequestHandler.HandleReceive,
	})

	validateControllerDialersRequestHandler := newValidateControllerDialersHandler(bindHandler.network)
	channel.AddReceiveHandlers(binding, &channel.AsyncFunctionReceiveAdapter{
		Type:    validateControllerDialersRequestHandler.ContentType(),
		Handler: validateControllerDialersRequestHandler.HandleReceive,
	})

	tracesHandler := newStreamTracesHandler(bindHandler.network)
	channel.AddReceiveHandlers(binding, tracesHandler)
	binding.AddCloseHandler(tracesHandler)

	eventsHandler := newStreamEventsHandler(bindHandler.network)
	channel.AddReceiveHandlers(binding, eventsHandler)
	binding.AddCloseHandler(eventsHandler)

	channel.AddReceiveHandlers(binding, newTogglePipeTracesHandler(bindHandler.network))

	binding.AddPeekHandler(trace.NewChannelPeekHandler(bindHandler.network.GetAppId(), binding.GetChannel(), bindHandler.network.GetTraceController()))

	xmgmtDone := make(chan struct{})
	for _, x := range bindHandler.xmgmts.Value() {
		if err := x.BindChannel(binding); err != nil {
			return err
		}
		if err := x.Run(binding.GetChannel(), xmgmtDone); err != nil {
			return err
		}
	}
	if len(bindHandler.xmgmts.Value()) > 0 {
		binding.AddCloseHandler(newXmgmtCloseHandler(xmgmtDone))
	}

	return nil
}
