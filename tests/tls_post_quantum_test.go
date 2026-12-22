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

	"github.com/gorilla/websocket"
)

const (
	tlsConfigRouterCtrlListener = "127.0.0.1:6263"
	tlsConfigHandshakeTimeout   = 5 * time.Second
)

// tlsListenerTarget names one TLS listener of a config set and the ALPN protocols a client offers it.
// A websocket target is a wss listener: the handshake under test is the TLS inside the websocket.
type tlsListenerTarget struct {
	name      string
	address   string
	protocols []string
	websocket bool
}

// handshake completes one TLS handshake with the target and returns the negotiated connection state.
func (self tlsListenerTarget) handshake(clientConfig *tls.Config) (tls.ConnectionState, error) {
	if self.websocket {
		return tlsHandshakeInWebsocket(self.address, clientConfig)
	}
	return tlsHandshake(self.address, clientConfig)
}

// tlsHandshakeInWebsocket opens a websocket to the wss listener at address with Go's default TLS
// settings, then completes one TLS handshake inside the websocket with clientConfig and returns the
// negotiated connection state.
func tlsHandshakeInWebsocket(address string, clientConfig *tls.Config) (tls.ConnectionState, error) {
	dialer := &websocket.Dialer{
		HandshakeTimeout: tlsConfigHandshakeTimeout,
		TLSClientConfig:  &tls.Config{InsecureSkipVerify: true},
	}
	ws, _, err := dialer.Dial("wss://"+address+"/ws", nil)
	if err != nil {
		return tls.ConnectionState{}, err
	}
	defer func() { _ = ws.Close() }()

	conn := tls.Client(&websocketConn{ws: ws}, clientConfig)
	if err = conn.SetDeadline(time.Now().Add(tlsConfigHandshakeTimeout)); err != nil {
		return tls.ConnectionState{}, err
	}
	if err = conn.Handshake(); err != nil {
		return tls.ConnectionState{}, err
	}

	return conn.ConnectionState(), nil
}

var _ net.Conn = (*websocketConn)(nil)

// websocketConn carries a byte stream in the binary messages of a websocket, the way a wss listener
// reads and writes the TLS inside it.
type websocketConn struct {
	ws       *websocket.Conn
	leftover []byte
}

// Read returns bytes of the current binary message and reads the next message when it has none left.
func (self *websocketConn) Read(b []byte) (int, error) {
	if len(self.leftover) == 0 {
		_, message, err := self.ws.ReadMessage()
		if err != nil {
			return 0, err
		}
		self.leftover = message
	}

	n := copy(b, self.leftover)
	self.leftover = self.leftover[n:]
	return n, nil
}

// Write sends b as one binary message.
func (self *websocketConn) Write(b []byte) (int, error) {
	if err := self.ws.WriteMessage(websocket.BinaryMessage, b); err != nil {
		return 0, err
	}
	return len(b), nil
}

// Close closes the websocket.
func (self *websocketConn) Close() error {
	return self.ws.Close()
}

// LocalAddr returns the websocket's local address.
func (self *websocketConn) LocalAddr() net.Addr {
	return self.ws.LocalAddr()
}

// RemoteAddr returns the websocket's remote address.
func (self *websocketConn) RemoteAddr() net.Addr {
	return self.ws.RemoteAddr()
}

// SetDeadline sets the websocket's read and write deadlines.
func (self *websocketConn) SetDeadline(t time.Time) error {
	if err := self.ws.SetReadDeadline(t); err != nil {
		return err
	}
	return self.ws.SetWriteDeadline(t)
}

// SetReadDeadline sets the websocket's read deadline.
func (self *websocketConn) SetReadDeadline(t time.Time) error {
	return self.ws.SetReadDeadline(t)
}

// SetWriteDeadline sets the websocket's write deadline.
func (self *websocketConn) SetWriteDeadline(t time.Time) error {
	return self.ws.SetWriteDeadline(t)
}

// Test_TlsConfig_PostQuantumOnly verifies that every controller and router listener accepts only
// TLS 1.3 with the X25519MLKEM768 key exchange, once when only the root tls sections say so and once
// when only each listener's own tls section says so.
func Test_TlsConfig_PostQuantumOnly(t *testing.T) {
	clientCert, err := tls.LoadX509KeyPair(tlsConfigClientCert, tlsConfigClientKey)
	if err != nil {
		t.Fatalf("unable to load the client certificate: %v", err)
	}

	listeners := []tlsListenerTarget{
		{name: "controller ctrl listener", address: tlsConfigCtrlListener, protocols: []string{"ziti-ctrl"}},
		{name: "controller web server", address: tlsConfigPrimaryWebListener},
		{name: "router ctrl listener", address: tlsConfigRouterCtrlListener, protocols: []string{"ziti-ctrl"}},
		{name: "router link listener", address: tlsConfigLinkListener, protocols: []string{"ziti-link"}},
		{name: "router edge listener", address: tlsConfigEdgeListener, protocols: []string{"ziti-edge"}},
		{name: "router transport listener", address: "127.0.0.1:6311"},
		{name: "router proxy listener", address: "127.0.0.1:6312"},
		{name: "router wss edge listener", address: "127.0.0.1:6313"},
		{name: "router wss link listener", address: "127.0.0.1:6314"},
		{name: "router wss edge listener inside the websocket", address: "127.0.0.1:6313", websocket: true},
		{name: "router wss link listener inside the websocket", address: "127.0.0.1:6314", websocket: true},
		{name: "router web server", address: "127.0.0.1:6315"},
	}

	for _, configSet := range []ConfigSet{TlsPostQuantumRoot, TlsPostQuantumSections} {
		t.Run(configSet.Name, func(t *testing.T) {
			ctx := NewTestContextWithConfigSet(t, configSet)
			defer ctx.Teardown()
			ctx.StartServer()
			ctx.RequireAdminManagementApiLogin()
			ctx.CreateEnrollAndStartEdgeRouter()
			ctx.requireRouterConnected("the router's dial to the controller offers X25519MLKEM768 at TLS 1.3")

			for _, listener := range listeners {
				t.Run(listener.name, func(t *testing.T) {
					ctx.testContextChanged(t)

					t.Run("a default client connects at TLS 1.3 with X25519MLKEM768", func(t *testing.T) {
						ctx.testContextChanged(t)
						clientConfig := &tls.Config{
							InsecureSkipVerify: true,
							Certificates:       []tls.Certificate{clientCert},
							NextProtos:         listener.protocols,
						}

						state, err := listener.handshake(clientConfig)

						ctx.Req.NoError(err)
						ctx.Req.Equal(uint16(tls.VersionTLS13), state.Version, "the listener accepts TLS 1.3 only")
						ctx.Req.Equal(tls.X25519MLKEM768, state.CurveID, "curvePreferences lists X25519MLKEM768 only")
					})

					t.Run("a client that offers only classical key exchange is refused", func(t *testing.T) {
						ctx.testContextChanged(t)
						clientConfig := &tls.Config{
							InsecureSkipVerify: true,
							Certificates:       []tls.Certificate{clientCert},
							NextProtos:         listener.protocols,
							CurvePreferences:   []tls.CurveID{tls.X25519, tls.CurveP256, tls.CurveP384, tls.CurveP521},
						}

						_, err := listener.handshake(clientConfig)

						ctx.Req.Error(err, "the listener accepts X25519MLKEM768 only")
					})

					t.Run("a client that offers another post quantum key exchange is refused", func(t *testing.T) {
						ctx.testContextChanged(t)
						clientConfig := &tls.Config{
							InsecureSkipVerify: true,
							Certificates:       []tls.Certificate{clientCert},
							NextProtos:         listener.protocols,
							CurvePreferences:   []tls.CurveID{tls.SecP256r1MLKEM768},
						}

						_, err := listener.handshake(clientConfig)

						ctx.Req.Error(err, "the listener accepts X25519MLKEM768 only")
					})

					t.Run("a TLS 1.2 only client is refused", func(t *testing.T) {
						ctx.testContextChanged(t)
						clientConfig := &tls.Config{
							InsecureSkipVerify: true,
							Certificates:       []tls.Certificate{clientCert},
							NextProtos:         listener.protocols,
							MaxVersion:         tls.VersionTLS12,
						}

						_, err := listener.handshake(clientConfig)

						ctx.Req.Error(err, "the listener accepts TLS 1.3 only")
					})
				})
			}
		})
	}
}
