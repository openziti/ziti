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

package link

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func Test_ConfigFromLocalYaml_Tls(t *testing.T) {
	t.Run("a listener's tls section reaches the map handed to the factory", func(t *testing.T) {
		req := require.New(t)
		yaml := LocalYamlConfig{
			Listeners: []map[interface{}]interface{}{
				{"bind": "tls:0.0.0.0:6262", "options": map[interface{}]interface{}{
					"tls": map[interface{}]interface{}{
						"minTLSVersion":    "TLS1.3",
						"maxTLSVersion":    "TLS1.3",
						"curvePreferences": []interface{}{"X25519MLKEM768"},
						"cipherSuites":     []interface{}{"TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384"},
					},
				}},
			},
		}

		js, err := ConfigFromLocalYaml(yaml)
		req.NoError(err)
		cfg, err := ParseConfig(js)
		req.NoError(err)
		out := listenerConfigToMap(&cfg.Listeners[0])

		expected := map[interface{}]interface{}{
			"minTLSVersion":    "TLS1.3",
			"maxTLSVersion":    "TLS1.3",
			"curvePreferences": []interface{}{"X25519MLKEM768"},
			"cipherSuites":     []interface{}{"TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384"},
		}
		options := out["options"].(map[interface{}]interface{})
		req.Equal(expected, options["tls"], "the tls section must survive the round trip through router.link.v1 JSON")
	})

	t.Run("a dialer's tls section reaches the map handed to the factory", func(t *testing.T) {
		req := require.New(t)
		yaml := LocalYamlConfig{
			Dialers: []map[interface{}]interface{}{
				{"binding": "transport", "options": map[interface{}]interface{}{
					"tls": map[interface{}]interface{}{"minTLSVersion": "TLS1.3"},
				}},
			},
		}

		js, err := ConfigFromLocalYaml(yaml)
		req.NoError(err)
		cfg, err := ParseConfig(js)
		req.NoError(err)
		out := dialerConfigToMap(&cfg.Dialers[0])

		options := out["options"].(map[interface{}]interface{})
		req.Equal(map[interface{}]interface{}{"minTLSVersion": "TLS1.3"}, options["tls"])
	})

	t.Run("a tls section with no value stays a defined section", func(t *testing.T) {
		req := require.New(t)
		yaml := LocalYamlConfig{
			Listeners: []map[interface{}]interface{}{
				{"bind": "tls:0.0.0.0:6262", "options": map[interface{}]interface{}{"tls": nil}},
			},
		}

		js, err := ConfigFromLocalYaml(yaml)
		req.NoError(err)
		cfg, err := ParseConfig(js)
		req.NoError(err)
		out := listenerConfigToMap(&cfg.Listeners[0])

		options := out["options"].(map[interface{}]interface{})
		req.Equal(map[interface{}]interface{}{}, options["tls"])
	})

	t.Run("options without a tls section emit none", func(t *testing.T) {
		req := require.New(t)
		yaml := LocalYamlConfig{
			Listeners: []map[interface{}]interface{}{
				{"bind": "tls:0.0.0.0:6262", "options": map[interface{}]interface{}{"outQueueSize": 8}},
			},
		}

		js, err := ConfigFromLocalYaml(yaml)
		req.NoError(err)
		cfg, err := ParseConfig(js)
		req.NoError(err)
		out := listenerConfigToMap(&cfg.Listeners[0])

		options := out["options"].(map[interface{}]interface{})
		req.NotContains(options, "tls")
	})

	t.Run("a tls section that is not a map fails", func(t *testing.T) {
		req := require.New(t)
		yaml := LocalYamlConfig{
			Listeners: []map[interface{}]interface{}{
				{"bind": "tls:0.0.0.0:6262", "options": map[interface{}]interface{}{"tls": "TLS1.3"}},
			},
		}

		_, err := ConfigFromLocalYaml(yaml)

		req.ErrorContains(err, "tls")
	})
}
