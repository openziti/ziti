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

package xgress_edge_transport

import (
	"github.com/openziti/sdk-golang/v2/xgress"
	"github.com/openziti/ziti/v2/common"
	"github.com/openziti/ziti/v2/router/env"
	"github.com/openziti/ziti/v2/router/state"
	"github.com/openziti/ziti/v2/router/xgress_router"
	"github.com/pkg/errors"
)

const BindingName = common.EdgeTransportBinding

type factory struct {
	env          env.RouterEnv
	stateManager state.Manager
}

// NewFactory returns a new Transport Xgress factory. Its dialers check the Circuit JWT of a
// circuit with the controller keys of stateManager.
func NewFactory(env env.RouterEnv, stateManager state.Manager) xgress_router.Factory {
	return &factory{
		env:          env,
		stateManager: stateManager,
	}
}

func (factory *factory) CreateListener(optionsData xgress.OptionsData) (xgress_router.Listener, error) {
	return nil, errors.New("listening not supported")
}

func (factory *factory) CreateDialer(optionsData xgress.OptionsData) (xgress_router.Dialer, error) {
	options, err := xgress.LoadOptions(optionsData)
	if err != nil {
		return nil, errors.Wrap(err, "error loading options")
	}
	return newDialer(factory.env, factory.stateManager, options)
}
