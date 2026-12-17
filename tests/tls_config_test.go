//go:build apitests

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

package tests

import (
	"crypto/tls"
	"net"
	"testing"
	"time"
)

const (
	tlsConfigCtrlListener         = "127.0.0.1:6262"
	tlsConfigPrimaryWebListener   = "127.0.0.1:1281"
	tlsConfigSecondaryWebListener = "127.0.0.1:1282"
	tlsConfigEdgeListener         = "127.0.0.1:3022"
	tlsConfigLinkListener         = "127.0.0.1:6004"

	tlsConfigClientCert = "testdata/pki/ctrl1/certs/client.chain.pem"
	tlsConfigClientKey  = "testdata/pki/ctrl1/keys/client.key"
)

// Test_TlsConfig verifies that a listener with its own tls section takes that section's values, and
// that a listener without one takes the root tls section's values. The TlsConfig config set has a
// root tls section that accepts TLS 1.3 only and section overrides that accept TLS 1.2 only.
func Test_TlsConfig(t *testing.T) {
	ctx := NewTestContextWithConfigSet(t, TlsConfig)
	defer ctx.Teardown()
	ctx.StartServer()
	ctx.RequireAdminManagementApiLogin()

	clientCert, err := tls.LoadX509KeyPair(tlsConfigClientCert, tlsConfigClientKey)
	ctx.Req.NoError(err)

	t.Run("controller ctrl listener takes ctrl.options.tls", func(t *testing.T) {
		ctx.testContextChanged(t)

		t.Run("a TLS 1.2 client connects at TLS 1.2", func(t *testing.T) {
			ctx.testContextChanged(t)
			clientConfig := &tls.Config{
				InsecureSkipVerify: true,
				Certificates:       []tls.Certificate{clientCert},
				NextProtos:         []string{"ziti-ctrl"},
			}

			state, err := tlsHandshake(tlsConfigCtrlListener, clientConfig)

			ctx.Req.NoError(err)
			ctx.Req.Equal(uint16(tls.VersionTLS12), state.Version, "ctrl.options.tls caps the ctrl listener at TLS 1.2")
		})

		t.Run("a TLS 1.3 only client is refused", func(t *testing.T) {
			ctx.testContextChanged(t)
			clientConfig := &tls.Config{
				InsecureSkipVerify: true,
				Certificates:       []tls.Certificate{clientCert},
				NextProtos:         []string{"ziti-ctrl"},
				MinVersion:         tls.VersionTLS13,
			}

			_, err := tlsHandshake(tlsConfigCtrlListener, clientConfig)

			ctx.Req.Error(err, "the ctrl listener accepts TLS 1.2 only, so the root TLS 1.3 minimum does not apply to it")
		})
	})

	t.Run("web server without a tls section takes the root tls section", func(t *testing.T) {
		ctx.testContextChanged(t)

		t.Run("a default client connects at TLS 1.3", func(t *testing.T) {
			ctx.testContextChanged(t)
			clientConfig := &tls.Config{InsecureSkipVerify: true}

			state, err := tlsHandshake(tlsConfigPrimaryWebListener, clientConfig)

			ctx.Req.NoError(err)
			ctx.Req.Equal(uint16(tls.VersionTLS13), state.Version)
		})

		t.Run("a TLS 1.2 only client is refused", func(t *testing.T) {
			ctx.testContextChanged(t)
			clientConfig := &tls.Config{InsecureSkipVerify: true, MaxVersion: tls.VersionTLS12}

			_, err := tlsHandshake(tlsConfigPrimaryWebListener, clientConfig)

			ctx.Req.Error(err, "the root tls section sets a TLS 1.3 minimum")
		})
	})

	t.Run("web server takes its options.tls", func(t *testing.T) {
		ctx.testContextChanged(t)

		t.Run("a default client connects at TLS 1.2", func(t *testing.T) {
			ctx.testContextChanged(t)
			clientConfig := &tls.Config{InsecureSkipVerify: true}

			state, err := tlsHandshake(tlsConfigSecondaryWebListener, clientConfig)

			ctx.Req.NoError(err)
			ctx.Req.Equal(uint16(tls.VersionTLS12), state.Version, "options.tls caps the second web server at TLS 1.2")
		})

		t.Run("a TLS 1.3 only client is refused", func(t *testing.T) {
			ctx.testContextChanged(t)
			clientConfig := &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS13}

			_, err := tlsHandshake(tlsConfigSecondaryWebListener, clientConfig)

			ctx.Req.Error(err, "the second web server accepts TLS 1.2 only")
		})
	})

	t.Run("edge router with tls sections", func(t *testing.T) {
		ctx.testContextChanged(t)
		ctx.CreateEnrollAndStartEdgeRouter()

		t.Run("the router dials the TLS 1.2 only ctrl listener with its ctrl.options.tls", func(t *testing.T) {
			ctx.testContextChanged(t)

			ctx.requireRouterConnected("the router's ctrl.options.tls allows TLS 1.2, which the ctrl listener requires")
		})

		t.Run("edge listener takes its options.tls", func(t *testing.T) {
			ctx.testContextChanged(t)

			t.Run("a default client connects at TLS 1.2 with the configured curve", func(t *testing.T) {
				ctx.testContextChanged(t)
				clientConfig := &tls.Config{
					InsecureSkipVerify: true,
					Certificates:       []tls.Certificate{clientCert},
					NextProtos:         []string{"ziti-edge"},
				}

				state, err := tlsHandshake(tlsConfigEdgeListener, clientConfig)

				ctx.Req.NoError(err)
				ctx.Req.Equal(uint16(tls.VersionTLS12), state.Version, "options.tls caps the edge listener at TLS 1.2")
				ctx.Req.Equal(tls.CurveP384, state.CurveID, "curvePreferences lists CurveP384 only")
			})

			t.Run("a client that offers another curve is refused", func(t *testing.T) {
				ctx.testContextChanged(t)
				clientConfig := &tls.Config{
					InsecureSkipVerify: true,
					Certificates:       []tls.Certificate{clientCert},
					NextProtos:         []string{"ziti-edge"},
					CurvePreferences:   []tls.CurveID{tls.X25519},
				}

				_, err := tlsHandshake(tlsConfigEdgeListener, clientConfig)

				ctx.Req.Error(err, "the edge listener accepts CurveP384 only")
			})

			t.Run("a TLS 1.3 only client is refused", func(t *testing.T) {
				ctx.testContextChanged(t)
				clientConfig := &tls.Config{
					InsecureSkipVerify: true,
					Certificates:       []tls.Certificate{clientCert},
					NextProtos:         []string{"ziti-edge"},
					MinVersion:         tls.VersionTLS13,
				}

				_, err := tlsHandshake(tlsConfigEdgeListener, clientConfig)

				ctx.Req.Error(err, "the edge listener accepts TLS 1.2 only")
			})
		})

		t.Run("link listener without a tls section takes the root tls section", func(t *testing.T) {
			ctx.testContextChanged(t)

			t.Run("a default client connects at TLS 1.3", func(t *testing.T) {
				ctx.testContextChanged(t)
				clientConfig := &tls.Config{
					InsecureSkipVerify: true,
					Certificates:       []tls.Certificate{clientCert},
					NextProtos:         []string{"ziti-link"},
				}

				state, err := tlsHandshake(tlsConfigLinkListener, clientConfig)

				ctx.Req.NoError(err)
				ctx.Req.Equal(uint16(tls.VersionTLS13), state.Version)
			})

			t.Run("a TLS 1.2 only client is refused", func(t *testing.T) {
				ctx.testContextChanged(t)
				clientConfig := &tls.Config{
					InsecureSkipVerify: true,
					Certificates:       []tls.Certificate{clientCert},
					NextProtos:         []string{"ziti-link"},
					MaxVersion:         tls.VersionTLS12,
				}

				_, err := tlsHandshake(tlsConfigLinkListener, clientConfig)

				ctx.Req.Error(err, "the root tls section sets a TLS 1.3 minimum")
			})
		})
	})
}

// tlsHandshake completes one TLS handshake with address and returns the negotiated connection state.
func tlsHandshake(address string, clientConfig *tls.Config) (tls.ConnectionState, error) {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	conn, err := tls.DialWithDialer(dialer, "tcp", address, clientConfig)
	if err != nil {
		return tls.ConnectionState{}, err
	}
	defer func() { _ = conn.Close() }()

	return conn.ConnectionState(), nil
}
