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
	"strings"
)

// E2EEMode names an end-to-end encryption mode.
type E2EEMode string

const (
	E2EEModeLibsodium E2EEMode = "libsodium"
	E2EEModeTLS13     E2EEMode = "tls13"

	// E2EEModeLegacy is the mode the controller picks when an endpoint runs Legacy E2EE. It is a
	// reserved name: no mode entity can take it and it is never an allowed mode.
	E2EEModeLegacy E2EEMode = "legacy"

	// E2EEModeNameMaxLength is the most characters a mode name can hold.
	E2EEModeNameMaxLength = 64
)

// ValidateE2EEModeName returns an error unless name holds 1 to 64 characters from a-z, 0-9, and
// '-' and is not the reserved name legacy.
func ValidateE2EEModeName(name string) error {
	if name == "" {
		return errors.New("a mode name is required")
	}
	if len(name) > E2EEModeNameMaxLength {
		return fmt.Errorf("a mode name holds at most %d characters, got %d", E2EEModeNameMaxLength, len(name))
	}
	for _, c := range name {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return fmt.Errorf("a mode name holds only a-z, 0-9, and '-', got '%c'", c)
		}
	}
	if E2EEMode(name) == E2EEModeLegacy {
		return fmt.Errorf("'%s' is a reserved mode name", E2EEModeLegacy)
	}
	return nil
}

// ParseE2EESupportedModes returns the mode names in an E2EE Supported Modes header: names
// separated by commas with no spaces. It returns an error for an empty header and for any name
// ValidateE2EEModeName rejects, the reserved name legacy included.
func ParseE2EESupportedModes(header []byte) ([]E2EEMode, error) {
	if len(header) == 0 {
		return nil, errors.New("no mode names")
	}
	names := strings.Split(string(header), ",")
	modes := make([]E2EEMode, 0, len(names))
	for _, name := range names {
		if err := ValidateE2EEModeName(name); err != nil {
			return nil, err
		}
		modes = append(modes, E2EEMode(name))
	}
	return modes, nil
}

// E2EEAllowedModes holds the end-to-end encryption modes the network allows, in order of
// precedence. Its Validate checks the form of each name. The controller checks that each name
// belongs to a mode it holds.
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
		if err := ValidateE2EEModeName(string(mode)); err != nil {
			return err
		}
	}
	return nil
}
