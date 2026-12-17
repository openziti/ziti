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

package health

import (
	"context"
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/openziti/foundation/v2/tlz"
	"github.com/stretchr/testify/require"
)

// newTls12OnlyServer returns a started https server that accepts TLS 1.2 only and serves a certificate
// no client trusts.
func newTls12OnlyServer() *httptest.Server {
	server := httptest.NewUnstartedServer(http.NotFoundHandler())
	server.TLS = &tls.Config{MinVersion: tls.VersionTLS12, MaxVersion: tls.VersionTLS12}
	server.StartTLS()
	return server
}

func Test_HttpCheckDefinition_CreateCheckWithTlsConfig(t *testing.T) {
	t.Run("an override minimum above the server maximum fails the handshake on the version", func(t *testing.T) {
		req := require.New(t)
		defer tlz.SetConfig(nil)
		server := newTls12OnlyServer()
		defer server.Close()
		definition := &HttpCheckDefinition{Url: server.URL}
		definition.Timeout = 5 * time.Second
		override := &tlz.Config{MinVersion: tls.VersionTLS13}

		check, err := definition.CreateCheckWithTlsConfig("check", override)
		req.NoError(err)
		_, err = check.Execute(context.Background())

		req.ErrorContains(err, "protocol version")
	})

	t.Run("the process-wide minimum applies without an override", func(t *testing.T) {
		req := require.New(t)
		defer tlz.SetConfig(nil)
		tlz.SetConfig(&tlz.Config{MinVersion: tls.VersionTLS13})
		server := newTls12OnlyServer()
		defer server.Close()
		definition := &HttpCheckDefinition{Url: server.URL}
		definition.Timeout = 5 * time.Second

		check, err := definition.CreateCheck("check")
		req.NoError(err)
		_, err = check.Execute(context.Background())

		req.ErrorContains(err, "protocol version")
	})

	t.Run("the built-in range reaches certificate verification", func(t *testing.T) {
		req := require.New(t)
		defer tlz.SetConfig(nil)
		server := newTls12OnlyServer()
		defer server.Close()
		definition := &HttpCheckDefinition{Url: server.URL}
		definition.Timeout = 5 * time.Second

		check, err := definition.CreateCheck("check")
		req.NoError(err)
		_, err = check.Execute(context.Background())

		req.ErrorContains(err, "certificate")
	})
}
