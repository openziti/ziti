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

package xgress_proxy

import (
	"fmt"

	"github.com/openziti/identity"
	"github.com/openziti/sdk-golang/v2/xgress"
	"github.com/openziti/transport/v2"
	"github.com/openziti/ziti/v2/common/config"
	"github.com/openziti/ziti/v2/router/env"
	"github.com/openziti/ziti/v2/router/xgress_router"
	"github.com/pkg/errors"
)

const BindingName = "proxy"

func NewFactory(id *identity.TokenId, ctrl env.NetworkControllers, tcfg transport.Configuration) xgress_router.Factory {
	return &factory{id: id, ctrl: ctrl, tcfg: tcfg}
}

func (factory *factory) CreateListener(optionsData xgress.OptionsData) (xgress_router.Listener, error) {
	options, err := xgress.LoadOptions(optionsData)
	if err != nil {
		return nil, errors.Wrap(err, "error loading options")
	}
	service := ""
	if value, found := optionsData["service"]; found {
		service = value.(string)
	} else {
		return nil, fmt.Errorf("missing 'service' configuration option")
	}
	tlsOverride, err := config.LoadOptionsTlsOverride("listeners[]", optionsData)
	if err != nil {
		return nil, err
	}
	return newListener(factory.id, factory.ctrl, options, config.WithTlsOverride(factory.tcfg, tlsOverride), service), nil
}

func (factory *factory) CreateDialer(optionsData xgress.OptionsData) (xgress_router.Dialer, error) {
	return nil, fmt.Errorf("not implemented")
}

type factory struct {
	id   *identity.TokenId
	ctrl env.NetworkControllers
	tcfg transport.Configuration
}
