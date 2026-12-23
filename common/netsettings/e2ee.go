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

package netsettings

import (
	"errors"
	"fmt"
)

// E2EEMode names an end-to-end encryption mode.
type E2EEMode string

const (
	E2EEModeLibsodium E2EEMode = "libsodium"
	E2EEModeTLS13     E2EEMode = "tls13"
)

var e2eeModeNames = map[E2EEMode]struct{}{
	E2EEModeTLS13:     {},
	E2EEModeLibsodium: {},
}

// E2EEAllowedModes holds the end-to-end encryption modes the network allows, in order of
// precedence.
var E2EEAllowedModes = Register(Setting[[]E2EEMode]{
	Path:                     "e2ee.allowedModes",
	Type:                     TypeEnumList,
	Default:                  []E2EEMode{E2EEModeTLS13, E2EEModeLibsodium},
	Description:              "The end-to-end encryption modes the network allows, in order of precedence.",
	Validate:                 validateE2EEAllowedModes,
	PublishToRouters:         true,
	PublishToVersionEndpoint: PublishToAnonymous,
})

// E2EEAllowLegacy says whether the network accepts Legacy E2EE.
var E2EEAllowLegacy = Register(Setting[bool]{
	Path:                     "e2ee.allowLegacy",
	Type:                     TypeBool,
	Default:                  true,
	Description:              "Whether the network accepts Legacy E2EE.",
	PublishToRouters:         true,
	PublishToVersionEndpoint: PublishToAnonymous,
})

func validateE2EEAllowedModes(modes []E2EEMode) error {
	if len(modes) == 0 {
		return errors.New("at least one mode is required")
	}
	for _, mode := range modes {
		if _, found := e2eeModeNames[mode]; !found {
			return fmt.Errorf("'%s' is not an end-to-end encryption mode", mode)
		}
	}
	return nil
}
