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

package api

import (
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gorilla/websocket"
	"github.com/michaelquigley/pfxlog"
	"github.com/openziti/channel/v5"
	"github.com/openziti/channel/v5/protobufs"
	"github.com/openziti/channel/v5/websockets"
	"github.com/openziti/identity"
	edge_apis "github.com/openziti/sdk-golang/v2/edge-apis"
	"github.com/openziti/sdk-golang/v2/ziti"
	"github.com/openziti/ziti/v2/common/pb/mgmt_pb"
	"github.com/openziti/ziti/v2/ziti/util"
)

func NewWsMgmtChannel(bindHandler channel.BindHandler) (channel.Channel, error) {
	log := pfxlog.Logger()
	restClientIdentity, err := util.LoadSelectedIdentity()
	if err != nil {
		return nil, err
	}

	baseUrl, err := restClientIdentity.GetBaseUrlForApi(util.FabricAPI)
	if err != nil {
		return nil, err
	}

	parsedUrl, err := url.Parse(baseUrl)
	at := ""
	if err != nil {
		return nil, err
	}
	if parsedUrl.User != nil {
		at = parsedUrl.User.Username()
		parsedUrl.User = nil //remove it so it won't affect the ws url library
	}

	wsUrl := strings.ReplaceAll(parsedUrl.String(), "http", "ws") + "/ws-api"
	tlsConfig, err := restClientIdentity.NewTlsClientConfig()
	if err != nil {
		return nil, err
	}

	zc, err := restClientIdentity.NewZitiContext()
	if err != nil {
		return nil, err
	}

	zitifiedDialer := util.NewZitiDialContext(zc, ziti.DialOptions{Identity: at})
	dialer := &websocket.Dialer{
		Proxy:            http.ProxyFromEnvironment,
		TLSClientConfig:  tlsConfig,
		HandshakeTimeout: 5 * time.Second,
		NetDialContext:   zitifiedDialer,
	}

	conn, resp, err := dialer.Dial(wsUrl, restClientIdentity.NewWsHeader())
	if err != nil {
		if resp != nil {
			if body, rerr := io.ReadAll(resp.Body); rerr == nil {
				log.WithError(err).Errorf("response body [%v]", string(body))
			}
		} else {
			log.WithError(err).Error("no response from websocket dial")
		}
		return nil, err
	}

	id := &identity.TokenId{Token: "mgmt"}
	underlayFactory := websockets.NewUnderlayFactory(id, conn, nil)

	refresher := newWsTokenRefresher(restClientIdentity)
	if refresher != nil {
		bindHandler = channel.BindHandlers(bindHandler, refresher)
	}

	ch, err := channel.NewSingleChannel("mgmt", underlayFactory, bindHandler, nil)
	if err != nil {
		return nil, err
	}
	if refresher != nil {
		go refresher.run(ch)
	}
	return ch, nil
}

// wsTokenUpdateTimeout bounds waiting for the controller to answer a token update. A controller
// that predates token updates never answers.
const wsTokenUpdateTimeout = 10 * time.Second

// wsTokenRefresher keeps an OIDC authenticated management channel's access token current. The
// controller closes the channel when its token expires, so at a jittered point shortly before
// three quarters of the token's remaining lifetime has passed, the refresher refreshes the session
// and sends the controller the new access token. It stops when the channel closes, or when a refresh or an update fails. After a
// failed refresh the controller closes the channel when the current token expires; a refused update
// closes it at once; and a controller that doesn't answer predates token updates and doesn't close
// at expiry.
type wsTokenRefresher struct {
	identity *util.RestClientEdgeIdentity
	session  edge_apis.ApiSession
	closed   chan struct{}
}

// newWsTokenRefresher returns a refresher for restClientIdentity's session, or nil if the session
// isn't OIDC.
func newWsTokenRefresher(restClientIdentity util.RestClientIdentity) *wsTokenRefresher {
	edgeIdentity, ok := restClientIdentity.(*util.RestClientEdgeIdentity)
	if !ok || edgeIdentity.ApiSession == nil || edgeIdentity.ApiSession.ApiSession == nil {
		return nil
	}
	if edgeIdentity.ApiSession.ApiSession.GetType() != edge_apis.ApiSessionTypeOidc {
		return nil
	}
	return &wsTokenRefresher{
		identity: edgeIdentity,
		session:  edgeIdentity.ApiSession.ApiSession,
		closed:   make(chan struct{}),
	}
}

func (self *wsTokenRefresher) BindChannel(binding channel.Binding) error {
	binding.AddCloseHandler(self)
	return nil
}

func (self *wsTokenRefresher) HandleClose(channel.Channel) {
	close(self.closed)
}

func (self *wsTokenRefresher) run(ch channel.Channel) {
	log := pfxlog.Logger()
	for {
		expiresAt, ok := util.OidcAccessTokenExpiry(self.session)
		if !ok {
			log.Warn("unable to read the access token's expiry, the management channel will close when the token expires")
			return
		}

		timer := time.NewTimer(self.refreshDelay(expiresAt))
		select {
		case <-self.closed:
			timer.Stop()
			return
		case <-timer.C:
		}

		refreshed, err := self.identity.RefreshOidcSession(self.session)
		if err != nil {
			log.WithError(err).Warn("unable to refresh the access token, the management channel will close when the current token expires")
			return
		}

		request := &mgmt_pb.UpdateTokenRequest{Tokens: []string{string(refreshed.GetToken())}}
		response := &mgmt_pb.UpdateTokenResponse{}
		err = protobufs.TypedResponse(response).Unmarshall(protobufs.MarshalTyped(request).WithTimeout(wsTokenUpdateTimeout).SendForReply(ch))
		if err != nil {
			log.WithError(err).Debug("the controller didn't answer the token update, it may not support them")
			return
		}
		if !response.Success {
			log.Warnf("the controller refused the refreshed access token: %s", response.Message)
			return
		}
		self.session = refreshed
	}
}

// refreshDelay returns how long to wait before refreshing a token that expires at expiresAt:
// three quarters of its remaining lifetime, less up to a tenth of that.
func (self *wsTokenRefresher) refreshDelay(expiresAt time.Time) time.Duration {
	remaining := time.Until(expiresAt)
	delay := remaining - remaining/4
	if delay <= 0 {
		return 0
	}
	return delay - rand.N(delay/10+1)
}
