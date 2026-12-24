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

package xgress_edge

import (
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/openziti/channel/v5"
	"github.com/openziti/identity"
	sdkedge "github.com/openziti/sdk-golang/v2/ziti/edge"
	"github.com/openziti/ziti/v2/common"
	"github.com/openziti/ziti/v2/common/pb/edge_ctrl_pb"
	routerEnv "github.com/openziti/ziti/v2/router/env"
	"github.com/openziti/ziti/v2/router/state"
	"github.com/openziti/ziti/v2/router/xgress_common"
	cmap "github.com/orcaman/concurrent-map/v2"
	"github.com/stretchr/testify/require"
	"github.com/zitadel/oidc/v3/pkg/oidc"
	"google.golang.org/protobuf/proto"
)

type stubTokenRefreshChannel struct {
	channel.Channel
	userData any
	sender   *replyingSender
}

func (self *stubTokenRefreshChannel) Label() string                 { return "test-ch" }
func (self *stubTokenRefreshChannel) GetUserData() any              { return self.userData }
func (self *stubTokenRefreshChannel) CloseNotify() <-chan struct{}  { return nil }
func (self *stubTokenRefreshChannel) Send(s channel.Sendable) error { return self.sender.Send(s) }

type stubSdkChannel struct {
	sdkedge.SdkChannel
}

type stubTokenRefreshStateManager struct {
	state.Manager
	serviceSessionToken *state.ServiceSessionToken
}

func (self *stubTokenRefreshStateManager) ParseServiceSessionJwt(_ string, apiSessionToken *state.ApiSessionToken) (*state.ServiceSessionToken, error) {
	return &state.ServiceSessionToken{
		ServiceId:       self.serviceSessionToken.ServiceId,
		ApiSessionToken: apiSessionToken,
		JwtToken:        self.serviceSessionToken.JwtToken,
		Claims:          self.serviceSessionToken.Claims,
		Hash:            self.serviceSessionToken.Hash,
		Type:            self.serviceSessionToken.Type,
	}, nil
}

type stubTokenRefreshCtrls struct {
	routerEnv.NetworkControllers
	ctrlCh channel.Channel
}

func (self *stubTokenRefreshCtrls) GetModelUpdateCtrlChannel() channel.Channel { return self.ctrlCh }
func (self *stubTokenRefreshCtrls) AnyChannel() channel.Channel                { return self.ctrlCh }
func (self *stubTokenRefreshCtrls) DefaultRequestTimeout() time.Duration       { return time.Second }

type stubTokenProvider struct {
	token *state.ApiSessionToken
}

func (self *stubTokenProvider) GetApiSessionToken() *state.ApiSessionToken { return self.token }

func newRefreshedOidcTokenFixture(t *testing.T, reply *channel.Message) (*edgeClientConn, *stubTokenRefreshChannel, *replyingSender) {
	t.Helper()
	req := require.New(t)

	initialToken, err := state.NewApiSessionTokenFromJwt(
		&jwt.Token{Raw: "expired-initial-jwt"},
		&common.AccessClaims{
			AccessTokenClaims: oidc.AccessTokenClaims{
				TokenClaims: oidc.TokenClaims{
					Subject: "identity-1",
					JWTID:   "jti-1",
				},
			},
			CustomClaims: common.CustomClaims{
				ApiSessionId: "api-session-1",
			},
		},
	)
	req.NoError(err)

	refreshedToken, err := state.NewApiSessionTokenFromJwt(
		&jwt.Token{Raw: "fresh-refreshed-jwt"},
		&common.AccessClaims{
			AccessTokenClaims: oidc.AccessTokenClaims{
				TokenClaims: oidc.TokenClaims{
					Subject: "identity-1",
					JWTID:   "jti-2",
				},
			},
			CustomClaims: common.CustomClaims{
				ApiSessionId: "api-session-1",
			},
		},
	)
	req.NoError(err)

	// Simulate an OIDC token refresh on the existing connection token.
	initialToken.UpdateToken(refreshedToken)

	serviceSessionToken, err := state.NewServiceSessionToken(
		&jwt.Token{
			Raw: "service-session-jwt",
			Claims: &common.ServiceAccessClaims{
				RegisteredClaims: jwt.RegisteredClaims{Subject: "svc-1", ID: "svc-session-1"},
				ApiSessionId:     "api-session-1",
				Type:             common.ServiceSessionTypeBind,
			},
		},
		&common.ServiceAccessClaims{
			RegisteredClaims: jwt.RegisteredClaims{Subject: "svc-1", ID: "svc-session-1"},
			ApiSessionId:     "api-session-1",
			Type:             common.ServiceSessionTypeBind,
		},
		initialToken,
	)
	req.NoError(err)

	ctrlSender := &replyingSender{reply: reply}
	ctrlCh := &stubTokenRefreshChannel{sender: ctrlSender}

	hostedServices := &hostedServiceRegistry{
		terminators: cmap.New[*edgeTerminator](),
	}

	conn := &edgeClientConn{
		apiSessionToken: initialToken,
		listener: &listener{
			id: &identity.TokenId{Token: "router-1"},
			factory: &Factory{
				stateManager:   &stubTokenRefreshStateManager{serviceSessionToken: serviceSessionToken},
				ctrls:          &stubTokenRefreshCtrls{ctrlCh: ctrlCh},
				hostedServices: hostedServices,
			},
		},
	}

	term := &edgeTerminator{
		MsgChannel:          *sdkedge.NewEdgeMsgChannel(&stubSdkChannel{}, 42),
		edgeClientConn:      conn,
		terminatorId:        "term-1",
		serviceSessionToken: serviceSessionToken,
	}
	term.state.Store(xgress_common.TerminatorStateEstablished)
	hostedServices.terminators.Set(serviceSessionToken.TokenId(), term)

	clientCh := &stubTokenRefreshChannel{
		userData: &stubTokenProvider{token: initialToken},
	}

	return conn, clientCh, ctrlSender
}

func TestProcessUpdateBindUsesRefreshedOidcToken(t *testing.T) {
	req := require.New(t)

	reply := channel.NewMessage(int32(edge_ctrl_pb.ContentType_UpdateTerminatorResponseType), nil)
	conn, clientCh, ctrlSender := newRefreshedOidcTokenFixture(t, reply)

	updateMsg := channel.NewMessage(sdkedge.ContentTypeUpdateBind, []byte("service-session-jwt"))
	updateMsg.PutUint32Header(sdkedge.ConnIdHeader, 42)
	updateMsg.PutUint16Header(sdkedge.CostHeader, 50)
	updateMsg.Headers[sdkedge.PrecedenceHeader] = []byte{byte(sdkedge.PrecedenceFailed)}

	conn.processUpdateBind(updateMsg, clientCh)

	req.Len(ctrlSender.sent, 1)
	updateReq := &edge_ctrl_pb.UpdateTerminatorRequest{}
	req.NoError(proto.Unmarshal(ctrlSender.sent[0].Body, updateReq))
	req.Equal("fresh-refreshed-jwt", updateReq.ApiSessionToken)
	req.Equal("term-1", updateReq.TerminatorId)
	req.True(updateReq.UpdateCost)
	req.Equal(uint32(50), updateReq.Cost)
	req.True(updateReq.UpdatePrecedence)
	req.Equal(edge_ctrl_pb.TerminatorPrecedence_Failed, updateReq.Precedence)
}

func TestProcessHealthEventUsesRefreshedOidcToken(t *testing.T) {
	req := require.New(t)

	conn, clientCh, ctrlSender := newRefreshedOidcTokenFixture(t, nil)

	healthMsg := channel.NewMessage(sdkedge.ContentTypeHealthEvent, []byte("service-session-jwt"))
	healthMsg.PutBoolHeader(sdkedge.HealthStatusHeader, false)

	conn.processHealthEvent(healthMsg, clientCh)

	req.Len(ctrlSender.sent, 1)
	healthReq := &edge_ctrl_pb.HealthEventRequest{}
	req.NoError(proto.Unmarshal(ctrlSender.sent[0].Body, healthReq))
	req.Equal("fresh-refreshed-jwt", healthReq.ApiSessionToken)
	req.Equal("term-1", healthReq.TerminatorId)
	req.False(healthReq.CheckPassed)
}
