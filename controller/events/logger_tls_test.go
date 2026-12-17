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

package events

import (
	"crypto/tls"
	"testing"

	"github.com/openziti/foundation/v2/tlz"
	"github.com/stretchr/testify/require"
)

func Test_parseAMQPConfig_Tls(t *testing.T) {
	t.Run("no tls section stores nil", func(t *testing.T) {
		req := require.New(t)
		handler := map[interface{}]interface{}{"url": "amqps://localhost:5671", "queue": "events"}

		cfg, err := parseAMQPConfig(handler)

		req.NoError(err)
		req.Nil(cfg.tls)
	})

	t.Run("a tls section is stored", func(t *testing.T) {
		req := require.New(t)
		handler := map[interface{}]interface{}{
			"url":   "amqps://localhost:5671",
			"queue": "events",
			"tls":   map[interface{}]interface{}{"minTLSVersion": "TLS1.3"},
		}

		cfg, err := parseAMQPConfig(handler)

		req.NoError(err)
		req.Equal(&tlz.Config{MinVersion: tls.VersionTLS13}, cfg.tls)
	})

	t.Run("a tls section with an amqp url fails", func(t *testing.T) {
		req := require.New(t)
		handler := map[interface{}]interface{}{
			"url":   "amqp://localhost:5672",
			"queue": "events",
			"tls":   map[interface{}]interface{}{"minTLSVersion": "TLS1.3"},
		}

		_, err := parseAMQPConfig(handler)

		req.ErrorContains(err, "a tls section requires an amqps url")
	})

	t.Run("an invalid tls value fails", func(t *testing.T) {
		req := require.New(t)
		handler := map[interface{}]interface{}{
			"url":   "amqps://localhost:5671",
			"queue": "events",
			"tls":   map[interface{}]interface{}{"minTLSVersion": "TLS1.1"},
		}

		_, err := parseAMQPConfig(handler)

		req.ErrorContains(err, "handler.tls: ")
	})
}

func Test_newAmqpTlsConfig(t *testing.T) {
	t.Run("the process-wide values apply without an override", func(t *testing.T) {
		req := require.New(t)
		defer tlz.SetConfig(nil)
		tlz.SetConfig(&tlz.Config{MinVersion: tls.VersionTLS13})

		tlsConfig, err := newAmqpTlsConfig("amqps://localhost:5671", nil)

		req.NoError(err)
		req.Equal(uint16(tls.VersionTLS13), tlsConfig.MinVersion)
	})

	t.Run("the override wins over the process-wide values", func(t *testing.T) {
		req := require.New(t)
		defer tlz.SetConfig(nil)
		tlz.SetConfig(&tlz.Config{MaxVersion: tls.VersionTLS13})
		override := &tlz.Config{MaxVersion: tls.VersionTLS12}

		tlsConfig, err := newAmqpTlsConfig("amqps://localhost:5671", override)

		req.NoError(err)
		req.Equal(uint16(tls.VersionTLS12), tlsConfig.MaxVersion)
	})

	t.Run("the url server name is kept", func(t *testing.T) {
		req := require.New(t)
		defer tlz.SetConfig(nil)

		tlsConfig, err := newAmqpTlsConfig("amqps://localhost:5671?server_name_indication=broker.example", nil)

		req.NoError(err)
		req.Equal("broker.example", tlsConfig.ServerName)
	})

	t.Run("a missing CA file named in the url fails", func(t *testing.T) {
		req := require.New(t)
		defer tlz.SetConfig(nil)

		_, err := newAmqpTlsConfig("amqps://localhost:5671?cacertfile=does-not-exist.pem", nil)

		req.ErrorContains(err, "read CA certificate")
	})
}

func Test_parseServiceBusConfig_Tls(t *testing.T) {
	t.Run("a tls section is stored", func(t *testing.T) {
		req := require.New(t)
		handler := map[interface{}]interface{}{
			"connectionString": "Endpoint=sb://example.servicebus.windows.net/",
			"queue":            "events",
			"tls":              map[interface{}]interface{}{"maxTLSVersion": "TLS1.2"},
		}

		cfg, err := parseServiceBusConfig(handler)

		req.NoError(err)
		req.Equal(&tlz.Config{MaxVersion: tls.VersionTLS12}, cfg.tls)
	})

	t.Run("an invalid tls value fails", func(t *testing.T) {
		req := require.New(t)
		handler := map[interface{}]interface{}{
			"connectionString": "Endpoint=sb://example.servicebus.windows.net/",
			"queue":            "events",
			"tls":              "TLS1.3",
		}

		_, err := parseServiceBusConfig(handler)

		req.ErrorContains(err, "handler.tls: ")
	})
}
