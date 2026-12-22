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

package config

import (
	"errors"
	"fmt"
	"strings"

	"github.com/michaelquigley/pfxlog"
	"github.com/openziti/foundation/v2/tlz"
	"github.com/openziti/transport/v2"
)

// TlsSectionKey is the configuration key of a tls section, at the root and inside any other section.
const TlsSectionKey = "tls"

// optionsSectionKey is the configuration key of the options map inside a listener or dialer entry.
const optionsSectionKey = "options"

// transportSectionKey is the configuration key of the root transport section.
const transportSectionKey = "transport"

// dtlsAddressPrefix starts every address that uses the dtls transport.
const dtlsAddressPrefix = "dtls:"

// LoadRootTlsConfig reads the TLS settings of the root tls section in cfgmap, validates them, and stores
// them as the process-wide tlz settings. A config with no tls section stores the built-in values.
func LoadRootTlsConfig(cfgmap map[interface{}]interface{}) error {
	rootConfig := &tlz.Config{}

	if section, found := cfgmap[TlsSectionKey]; found {
		var err error
		if rootConfig, err = tlz.ParseConfigSection(section); err != nil {
			return fmt.Errorf("%s: %w", TlsSectionKey, err)
		}
	}

	if err := rootConfig.Validate(); err != nil {
		return fmt.Errorf("%s: %w", TlsSectionKey, err)
	}

	LogTlsWarnings(TlsSectionKey, rootConfig)
	tlz.SetConfig(rootConfig)

	return nil
}

// LoadTlsOverride reads the tls section inside section, the configuration map named sectionName. It returns
// nil when section has no tls section. The settings are validated over the process-wide tlz settings, so
// LoadRootTlsConfig runs first. A tls section fails when any of addresses is a dtls address.
func LoadTlsOverride(sectionName string, section map[interface{}]interface{}, addresses ...string) (*tlz.Config, error) {
	value, found := section[TlsSectionKey]
	if !found {
		return nil, nil
	}

	name := sectionName + "." + TlsSectionKey

	for _, address := range addresses {
		if strings.HasPrefix(address, dtlsAddressPrefix) {
			return nil, fmt.Errorf("%s: a tls section does not apply to the dtls address %s", name, address)
		}
	}

	override, err := tlz.ParseConfigSection(value)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}

	if err = override.Merge(tlz.GetConfig()).Validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}

	return override, nil
}

// LoadOptionsTlsOverride reads the tls section inside the options map of entry, a configuration entry named
// sectionName. It returns nil when entry has no options map or the map has no tls section. See
// LoadTlsOverride for the validation.
func LoadOptionsTlsOverride(sectionName string, entry map[interface{}]interface{}, addresses ...string) (*tlz.Config, error) {
	options, _ := entry[optionsSectionKey].(map[interface{}]interface{})
	return LoadTlsOverride(sectionName+"."+optionsSectionKey, options, addresses...)
}

// LogTlsWarnings logs a warning for each cipher suite in cfg that uses CBC with SHA-1, naming the section
// that set it.
func LogTlsWarnings(sectionName string, cfg *tlz.Config) {
	for _, cipherSuite := range cfg.CbcSha1CipherSuites() {
		pfxlog.Logger().Warnf("%s cipherSuites value [%s] uses CBC with SHA-1", sectionName, cipherSuite)
	}
}

// WithTlsOverride returns tcfg when override is nil. Otherwise it returns a copy of tcfg that carries
// override under transport.KeyTlsConfig, for one listener or dialer.
func WithTlsOverride(tcfg transport.Configuration, override *tlz.Config) transport.Configuration {
	if override == nil {
		return tcfg
	}

	result := transport.Configuration{}
	for key, value := range tcfg {
		result[key] = value
	}
	result[transport.KeyTlsConfig] = override

	return result
}

// ValidateTransportSection fails when the root transport section in cfgmap declares the tlsConfig key,
// which is reserved for the TLS settings a tls section supplies.
func ValidateTransportSection(cfgmap map[interface{}]interface{}) error {
	section, ok := cfgmap[transportSectionKey].(map[interface{}]interface{})
	if !ok {
		return nil
	}

	if _, found := section[transport.KeyTlsConfig]; found {
		return errors.New(transportSectionKey + "." + transport.KeyTlsConfig + " is reserved, use a tls section")
	}

	return nil
}
