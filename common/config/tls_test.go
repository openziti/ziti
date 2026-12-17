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
	"crypto/tls"
	"testing"

	"github.com/openziti/foundation/v2/tlz"
	"github.com/openziti/transport/v2"
	"github.com/stretchr/testify/require"
)

func resetTlzConfig() {
	tlz.SetConfig(nil)
}

func Test_LoadRootTlsConfig(t *testing.T) {
	t.Run("a config without a tls section keeps the built-in values", func(t *testing.T) {
		req := require.New(t)
		defer resetTlzConfig()
		tlz.SetConfig(&tlz.Config{MinVersion: tls.VersionTLS13})

		err := LoadRootTlsConfig(map[interface{}]interface{}{})

		req.NoError(err)
		req.Equal(&tlz.Config{}, tlz.GetConfig())
	})

	t.Run("a tls section with no value keeps the built-in values", func(t *testing.T) {
		req := require.New(t)
		defer resetTlzConfig()

		err := LoadRootTlsConfig(map[interface{}]interface{}{"tls": nil})

		req.NoError(err)
		req.Equal(&tlz.Config{}, tlz.GetConfig())
	})

	t.Run("the four keys become the process-wide settings", func(t *testing.T) {
		req := require.New(t)
		defer resetTlzConfig()
		cfgmap := map[interface{}]interface{}{
			"tls": map[interface{}]interface{}{
				"handshakeTimeout": "5s",
				"minTLSVersion":    "TLS1.3",
				"maxTLSVersion":    "TLS1.3",
				"curvePreferences": []interface{}{"X25519"},
				"cipherSuites":     []interface{}{"TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384"},
			},
		}
		expected := &tlz.Config{
			MinVersion:       tls.VersionTLS13,
			MaxVersion:       tls.VersionTLS13,
			CurvePreferences: []tls.CurveID{tls.X25519},
			CipherSuites:     []uint16{tls.TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384},
		}

		err := LoadRootTlsConfig(cfgmap)

		req.NoError(err)
		req.Equal(expected, tlz.GetConfig())
	})

	t.Run("an invalid value fails and names the section", func(t *testing.T) {
		req := require.New(t)
		defer resetTlzConfig()
		cfgmap := map[interface{}]interface{}{
			"tls": map[interface{}]interface{}{"minTLSVersion": "TLS1.1"},
		}

		err := LoadRootTlsConfig(cfgmap)

		req.ErrorContains(err, "tls:")
		req.ErrorContains(err, "TLS1.1")
	})

	t.Run("a minimum above the maximum fails", func(t *testing.T) {
		req := require.New(t)
		defer resetTlzConfig()
		cfgmap := map[interface{}]interface{}{
			"tls": map[interface{}]interface{}{"minTLSVersion": "TLS1.3", "maxTLSVersion": "TLS1.2"},
		}

		err := LoadRootTlsConfig(cfgmap)

		req.Error(err)
		req.Equal(&tlz.Config{}, tlz.GetConfig(), "a failed load must not change the process-wide settings")
	})

	t.Run("a tls section that is not a map fails", func(t *testing.T) {
		req := require.New(t)
		defer resetTlzConfig()

		err := LoadRootTlsConfig(map[interface{}]interface{}{"tls": "TLS1.3"})

		req.ErrorContains(err, "must be a map")
	})
}

func Test_LoadTlsOverride(t *testing.T) {
	t.Run("a section without a tls section has no override", func(t *testing.T) {
		req := require.New(t)
		defer resetTlzConfig()
		section := map[interface{}]interface{}{"connectTimeoutMs": 5000}

		override, err := LoadTlsOverride("ctrl.options", section, "tls:127.0.0.1:6262")

		req.NoError(err)
		req.Nil(override)
	})

	t.Run("a nil section has no override", func(t *testing.T) {
		req := require.New(t)
		defer resetTlzConfig()

		override, err := LoadTlsOverride("ctrl.options", nil)

		req.NoError(err)
		req.Nil(override)
	})

	t.Run("a tls section with no value is an override that sets nothing", func(t *testing.T) {
		req := require.New(t)
		defer resetTlzConfig()
		section := map[interface{}]interface{}{"tls": nil}

		override, err := LoadTlsOverride("ctrl.options", section)

		req.NoError(err)
		req.Equal(&tlz.Config{}, override)
	})

	t.Run("the tls section keys are returned", func(t *testing.T) {
		req := require.New(t)
		defer resetTlzConfig()
		section := map[interface{}]interface{}{
			"tls": map[interface{}]interface{}{
				"minTLSVersion":    "TLS1.3",
				"curvePreferences": []interface{}{"X25519"},
			},
		}
		expected := &tlz.Config{
			MinVersion:       tls.VersionTLS13,
			CurvePreferences: []tls.CurveID{tls.X25519},
		}

		override, err := LoadTlsOverride("ctrl.options", section, "tls:127.0.0.1:6262")

		req.NoError(err)
		req.Equal(expected, override)
	})

	t.Run("an invalid value fails and names the section", func(t *testing.T) {
		req := require.New(t)
		defer resetTlzConfig()
		section := map[interface{}]interface{}{
			"tls": map[interface{}]interface{}{"maxTLSVersion": "TLS1.0"},
		}

		_, err := LoadTlsOverride("link.listeners[0].options", section)

		req.ErrorContains(err, "link.listeners[0].options.tls")
		req.ErrorContains(err, "TLS1.0")
	})

	t.Run("a maximum below the root minimum fails", func(t *testing.T) {
		req := require.New(t)
		defer resetTlzConfig()
		tlz.SetConfig(&tlz.Config{MinVersion: tls.VersionTLS13})
		section := map[interface{}]interface{}{
			"tls": map[interface{}]interface{}{"maxTLSVersion": "TLS1.2"},
		}

		_, err := LoadTlsOverride("ctrl.options", section)

		req.ErrorContains(err, "ctrl.options.tls")
	})

	t.Run("a tls section on a dtls address fails", func(t *testing.T) {
		req := require.New(t)
		defer resetTlzConfig()
		section := map[interface{}]interface{}{
			"tls": map[interface{}]interface{}{"minTLSVersion": "TLS1.3"},
		}

		_, err := LoadTlsOverride("link.listeners[0].options", section, "tls:127.0.0.1:6000", "dtls:127.0.0.1:6001")

		req.ErrorContains(err, "link.listeners[0].options.tls")
		req.ErrorContains(err, "dtls")
	})

	t.Run("a dtls address without a tls section is accepted", func(t *testing.T) {
		req := require.New(t)
		defer resetTlzConfig()

		override, err := LoadTlsOverride("link.listeners[0].options", map[interface{}]interface{}{}, "dtls:127.0.0.1:6001")

		req.NoError(err)
		req.Nil(override)
	})
}

func Test_LoadOptionsTlsOverride(t *testing.T) {
	t.Run("an entry without options has no override", func(t *testing.T) {
		req := require.New(t)
		defer resetTlzConfig()
		entry := map[interface{}]interface{}{"binding": "transport"}

		override, err := LoadOptionsTlsOverride("listeners[0]", entry)

		req.NoError(err)
		req.Nil(override)
	})

	t.Run("the tls section inside options is returned", func(t *testing.T) {
		req := require.New(t)
		defer resetTlzConfig()
		entry := map[interface{}]interface{}{
			"binding": "transport",
			"options": map[interface{}]interface{}{
				"tls": map[interface{}]interface{}{"minTLSVersion": "TLS1.3"},
			},
		}

		override, err := LoadOptionsTlsOverride("listeners[0]", entry)

		req.NoError(err)
		req.Equal(&tlz.Config{MinVersion: tls.VersionTLS13}, override)
	})

	t.Run("an invalid value names the options tls section", func(t *testing.T) {
		req := require.New(t)
		defer resetTlzConfig()
		entry := map[interface{}]interface{}{
			"options": map[interface{}]interface{}{
				"tls": map[interface{}]interface{}{"minTLSVersion": "TLS1.1"},
			},
		}

		_, err := LoadOptionsTlsOverride("listeners[0]", entry)

		req.ErrorContains(err, "listeners[0].options.tls")
	})
}

func Test_WithTlsOverride(t *testing.T) {
	t.Run("a nil override returns the configuration unchanged", func(t *testing.T) {
		req := require.New(t)
		tcfg := transport.Configuration{"protocol": "ziti-ctrl"}

		result := WithTlsOverride(tcfg, nil)

		req.Equal(transport.Configuration{"protocol": "ziti-ctrl"}, result)
	})

	t.Run("an override is carried in a copy", func(t *testing.T) {
		req := require.New(t)
		tcfg := transport.Configuration{"protocol": "ziti-ctrl"}
		override := &tlz.Config{MinVersion: tls.VersionTLS13}

		result := WithTlsOverride(tcfg, override)

		carried, err := result.GetTlsConfig()
		req.NoError(err)
		req.Same(override, carried)
		req.Equal("ziti-ctrl", result["protocol"])
		req.Equal(transport.Configuration{"protocol": "ziti-ctrl"}, tcfg, "the source configuration must not change")
	})

	t.Run("an override on a nil configuration returns a new configuration", func(t *testing.T) {
		req := require.New(t)
		override := &tlz.Config{MinVersion: tls.VersionTLS13}

		result := WithTlsOverride(nil, override)

		carried, err := result.GetTlsConfig()
		req.NoError(err)
		req.Same(override, carried)
	})
}

func Test_ValidateTransportSection(t *testing.T) {
	t.Run("a config without a transport section is valid", func(t *testing.T) {
		req := require.New(t)

		err := ValidateTransportSection(map[interface{}]interface{}{})

		req.NoError(err)
	})

	t.Run("a transport section without tlsConfig is valid", func(t *testing.T) {
		req := require.New(t)
		cfgmap := map[interface{}]interface{}{
			"transport": map[interface{}]interface{}{"ws": map[interface{}]interface{}{}},
		}

		err := ValidateTransportSection(cfgmap)

		req.NoError(err)
	})

	t.Run("a transport section that declares tlsConfig fails", func(t *testing.T) {
		req := require.New(t)
		cfgmap := map[interface{}]interface{}{
			"transport": map[interface{}]interface{}{"tlsConfig": map[interface{}]interface{}{}},
		}

		err := ValidateTransportSection(cfgmap)

		req.ErrorContains(err, "transport.tlsConfig")
	})
}
