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
	"crypto/x509"
	"net/http"
	"testing"
	"time"

	"github.com/go-openapi/strfmt"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/openziti/channel/v5/protobufs"
	restApiSession "github.com/openziti/edge-api/rest_management_api_client/api_session"
	restIdentity "github.com/openziti/edge-api/rest_management_api_client/identity"
	"github.com/openziti/edge-api/rest_model"
	"github.com/openziti/edge-api/rest_util"
	edgeApis "github.com/openziti/sdk-golang/v2/edge-apis"
	"github.com/openziti/ziti/v2/common"
	"github.com/openziti/ziti/v2/common/eid"
	"github.com/openziti/ziti/v2/common/pb/mgmt_pb"
	"github.com/openziti/ziti/v2/controller/model"
)

// Test_MgmtChannelToken covers the access token of an OIDC authorized management channel
// connection: the connection closes when the token expires, and a token update is accepted only
// for the connection's identity and API session. The controller runs the default 30s caller
// recheck, so a connection that closes within a few seconds was closed by its token's expiry or by
// a refused update.
func Test_MgmtChannelToken(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Teardown()
	ctx.StartServer()

	adminCreds := edgeApis.NewUpdbCredentials(ctx.AdminAuthenticator.Username, ctx.AdminAuthenticator.Password)
	adminCreds.CaPool = ctx.ControllerCaPool()
	adminApi := ctx.NewEdgeManagementApi(nil)
	_, err := adminApi.Authenticate(adminCreds, nil)
	ctx.Req.NoError(rest_util.WrapErr(err))

	defaultAdmin, err := ctx.EdgeController.AppEnv.Managers.Identity.ReadDefaultAdmin()
	ctx.Req.NoError(err)

	t.Run("a connection closes when its access token expires", func(t *testing.T) {
		ctx.testContextChanged(t)

		// token expiry has second granularity, so this expires 3 to 4 seconds from now
		token, err := ctx.NewAccessToken(defaultAdmin.Id, uuid.NewString(), time.Now().Add(4*time.Second))
		ctx.Req.NoError(err)
		header := http.Header{}
		header.Set("Authorization", "Bearer "+token)

		ch, err := ctx.NewWsMgmtChannelWithHeader(header, nil)
		ctx.Req.NoError(err)
		defer func() { _ = ch.Close() }()

		ctx.Req.Never(ch.IsClosed, 2*time.Second, 50*time.Millisecond, "the connection should stay open while its token is valid")
		ctx.Req.Eventually(ch.IsClosed, 4*time.Second, 50*time.Millisecond, "the connection should close when its token expires")
	})

	t.Run("a connection closes when its access token expires while an update is still being verified", func(t *testing.T) {
		ctx.testContextChanged(t)

		signerCert, signerKey := newSelfSignedCert("mgmt-channel-signer-" + uuid.NewString())
		jwks := newJwksServer([]*x509.Certificate{signerCert})
		ctx.Req.NoError(jwks.Start())
		defer func() { _ = jwks.Stop() }()
		defer jwks.Release()

		jwksEndpoint := strfmt.URI(jwks.GetJwksUrl())
		signer, err := adminApi.CreateExtJwtSigner(&rest_model.ExternalJWTSignerCreate{
			Name:         ToPtr("mgmt-channel-signer-" + uuid.NewString()),
			JwksEndpoint: &jwksEndpoint,
			Enabled:      ToPtr(true),
			Issuer:       ToPtr("iss-" + uuid.NewString()),
			Audience:     ToPtr("aud-" + uuid.NewString()),
		})
		ctx.Req.NoError(err)
		authPolicy, err := adminApi.CreateAuthPolicy(&rest_model.AuthPolicyCreate{
			Name: ToPtr("mgmt-channel-secondary-" + uuid.NewString()),
			Primary: &rest_model.AuthPolicyPrimary{
				Cert:   &rest_model.AuthPolicyPrimaryCert{Allowed: ToPtr(true), AllowExpiredCerts: ToPtr(false)},
				ExtJWT: &rest_model.AuthPolicyPrimaryExtJWT{Allowed: ToPtr(false), AllowedSigners: []string{}},
				Updb: &rest_model.AuthPolicyPrimaryUpdb{
					Allowed:                ToPtr(false),
					LockoutDurationMinutes: ToPtr(int64(0)),
					MaxAttempts:            ToPtr(int64(3)),
					MinPasswordLength:      ToPtr(int64(7)),
					RequireMixedCase:       ToPtr(false),
					RequireNumberChar:      ToPtr(false),
					RequireSpecialChar:     ToPtr(false),
				},
			},
			Secondary: &rest_model.AuthPolicySecondary{RequireExtJWTSigner: signer.ID, RequireTotp: ToPtr(false)},
		})
		ctx.Req.NoError(err)
		admin, err := adminApi.CreateIdentity(eid.New(), true)
		ctx.Req.NoError(err)
		_, err = adminApi.PatchIdentity(admin.ID, &rest_model.IdentityPatch{AuthPolicyID: authPolicy.ID})
		ctx.Req.NoError(err)

		secondary := jwt.NewWithClaims(jwt.SigningMethodES256, jwt.RegisteredClaims{
			Issuer:    *signer.Issuer,
			Subject:   admin.ID,
			Audience:  jwt.ClaimStrings{*signer.Audience},
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
			IssuedAt:  jwt.NewNumericDate(time.Now()),
			ID:        uuid.NewString(),
		})
		secondary.Header["kid"] = signerCert.Subject.CommonName
		secondaryToken, err := secondary.SignedString(signerKey)
		ctx.Req.NoError(err)

		apiSessionId := uuid.NewString()
		probeToken, err := ctx.NewAccessToken(admin.ID, apiSessionId, time.Now().Add(5*time.Minute))
		ctx.Req.NoError(err)
		probeHeader := http.Header{}
		probeHeader.Add("Authorization", "Bearer "+probeToken)
		probeHeader.Add("Authorization", "Bearer "+secondaryToken)
		ctx.Req.Eventually(func() bool {
			probe, err := ctx.NewWsMgmtChannelWithHeader(probeHeader, nil)
			if err != nil {
				return false
			}
			_ = probe.Close()
			return true
		}, 5*time.Second, 100*time.Millisecond, "the controller should load the new signer")

		// token expiry has second granularity, so this expires 3 to 4 seconds from now
		token, err := ctx.NewAccessToken(admin.ID, apiSessionId, time.Now().Add(4*time.Second))
		ctx.Req.NoError(err)
		updatedToken, err := ctx.NewAccessToken(admin.ID, apiSessionId, time.Now().Add(5*time.Minute))
		ctx.Req.NoError(err)
		header := http.Header{}
		header.Add("Authorization", "Bearer "+token)
		header.Add("Authorization", "Bearer "+secondaryToken)
		ch, err := ctx.NewWsMgmtChannelWithHeader(header, nil)
		ctx.Req.NoError(err)
		defer func() { _ = ch.Close() }()

		// a verification refetches the signer's JWKS only once JwksQueryTimeout has passed since the last fetch
		time.Sleep(model.JwksQueryTimeout)
		held := jwks.Hold()
		request := &mgmt_pb.UpdateTokenRequest{Tokens: []string{updatedToken, secondaryToken}}
		ctx.Req.NoError(protobufs.MarshalTyped(request).WithTimeout(5 * time.Second).SendAndWaitForWire(ch))
		select {
		case <-held:
		case <-time.After(2 * time.Second):
			ctx.Req.Fail("timed out waiting for the update's verification to fetch the signer's JWKS")
		}

		ctx.Req.Eventually(ch.IsClosed, 4*time.Second, 50*time.Millisecond, "the connection should close when its token expires, without waiting for the update")
	})

	t.Run("an updated token keeps the connection open past the first token's expiry", func(t *testing.T) {
		ctx.testContextChanged(t)

		apiSessionId := uuid.NewString()
		token, err := ctx.NewAccessToken(defaultAdmin.Id, apiSessionId, time.Now().Add(3*time.Second))
		ctx.Req.NoError(err)
		updatedToken, err := ctx.NewAccessToken(defaultAdmin.Id, apiSessionId, time.Now().Add(5*time.Minute))
		ctx.Req.NoError(err)
		header := http.Header{}
		header.Set("Authorization", "Bearer "+token)
		ch, err := ctx.NewWsMgmtChannelWithHeader(header, nil)
		ctx.Req.NoError(err)
		defer func() { _ = ch.Close() }()

		request := &mgmt_pb.UpdateTokenRequest{Tokens: []string{updatedToken}}
		response := &mgmt_pb.UpdateTokenResponse{}
		err = protobufs.TypedResponse(response).Unmarshall(protobufs.MarshalTyped(request).WithTimeout(5 * time.Second).SendForReply(ch))

		ctx.Req.NoError(err)
		ctx.Req.True(response.Success, "the update should be accepted: %s", response.Message)
		ctx.Req.Never(ch.IsClosed, 4*time.Second, 50*time.Millisecond, "the updated token should keep the connection open")
	})

	t.Run("a refreshed OIDC session's access token is accepted", func(t *testing.T) {
		ctx.testContextChanged(t)

		oidcApi := ctx.NewEdgeManagementApi(nil)
		apiSession, err := oidcApi.AuthenticateOidc(adminCreds)
		ctx.Req.NoError(err)
		header := http.Header{}
		header.Set("Authorization", "Bearer "+string(apiSession.GetToken()))
		ch, err := ctx.NewWsMgmtChannelWithHeader(header, nil)
		ctx.Req.NoError(err)
		defer func() { _ = ch.Close() }()
		refreshed, err := oidcApi.AuthEnabledApi.RefreshApiSession(apiSession, oidcApi.HttpClient)
		ctx.Req.NoError(err)

		request := &mgmt_pb.UpdateTokenRequest{Tokens: []string{string(refreshed.GetToken())}}
		response := &mgmt_pb.UpdateTokenResponse{}
		err = protobufs.TypedResponse(response).Unmarshall(protobufs.MarshalTyped(request).WithTimeout(5 * time.Second).SendForReply(ch))

		// a refresh keeps the API session, so a client can always send its refreshed token
		ctx.Req.NoError(err)
		ctx.Req.True(response.Success, "the refreshed token should be accepted: %s", response.Message)
		ctx.Req.Never(ch.IsClosed, 500*time.Millisecond, 50*time.Millisecond, "the connection should stay open")
	})

	t.Run("an update for another API session is refused and closes the connection", func(t *testing.T) {
		ctx.testContextChanged(t)

		token, err := ctx.NewAccessToken(defaultAdmin.Id, uuid.NewString(), time.Now().Add(5*time.Minute))
		ctx.Req.NoError(err)
		otherToken, err := ctx.NewAccessToken(defaultAdmin.Id, uuid.NewString(), time.Now().Add(5*time.Minute))
		ctx.Req.NoError(err)
		header := http.Header{}
		header.Set("Authorization", "Bearer "+token)
		ch, err := ctx.NewWsMgmtChannelWithHeader(header, nil)
		ctx.Req.NoError(err)
		defer func() { _ = ch.Close() }()

		request := &mgmt_pb.UpdateTokenRequest{Tokens: []string{otherToken}}
		response := &mgmt_pb.UpdateTokenResponse{}
		err = protobufs.TypedResponse(response).Unmarshall(protobufs.MarshalTyped(request).WithTimeout(5 * time.Second).SendForReply(ch))

		ctx.Req.NoError(err)
		ctx.Req.False(response.Success, "a token for another API session should be refused")
		ctx.Req.NotEmpty(response.Message)
		ctx.Req.Eventually(ch.IsClosed, 2*time.Second, 50*time.Millisecond, "a refused update should close the connection")
	})

	t.Run("an update for another identity is refused and closes the connection", func(t *testing.T) {
		ctx.testContextChanged(t)

		otherAdmin, err := adminApi.CreateIdentity(eid.New(), true)
		ctx.Req.NoError(err)
		apiSessionId := uuid.NewString()
		token, err := ctx.NewAccessToken(defaultAdmin.Id, apiSessionId, time.Now().Add(5*time.Minute))
		ctx.Req.NoError(err)
		otherToken, err := ctx.NewAccessToken(otherAdmin.ID, apiSessionId, time.Now().Add(5*time.Minute))
		ctx.Req.NoError(err)
		header := http.Header{}
		header.Set("Authorization", "Bearer "+token)
		ch, err := ctx.NewWsMgmtChannelWithHeader(header, nil)
		ctx.Req.NoError(err)
		defer func() { _ = ch.Close() }()

		request := &mgmt_pb.UpdateTokenRequest{Tokens: []string{otherToken}}
		response := &mgmt_pb.UpdateTokenResponse{}
		err = protobufs.TypedResponse(response).Unmarshall(protobufs.MarshalTyped(request).WithTimeout(5 * time.Second).SendForReply(ch))

		ctx.Req.NoError(err)
		ctx.Req.False(response.Success, "a token for another identity should be refused, even one that is itself admitted")
		ctx.Req.Eventually(ch.IsClosed, 2*time.Second, 50*time.Millisecond, "a refused update should close the connection")
	})

	t.Run("an expired token update is refused and closes the connection", func(t *testing.T) {
		ctx.testContextChanged(t)

		apiSessionId := uuid.NewString()
		token, err := ctx.NewAccessToken(defaultAdmin.Id, apiSessionId, time.Now().Add(5*time.Minute))
		ctx.Req.NoError(err)
		expiredToken, err := ctx.NewAccessToken(defaultAdmin.Id, apiSessionId, time.Now().Add(-time.Second))
		ctx.Req.NoError(err)
		header := http.Header{}
		header.Set("Authorization", "Bearer "+token)
		ch, err := ctx.NewWsMgmtChannelWithHeader(header, nil)
		ctx.Req.NoError(err)
		defer func() { _ = ch.Close() }()

		request := &mgmt_pb.UpdateTokenRequest{Tokens: []string{expiredToken}}
		response := &mgmt_pb.UpdateTokenResponse{}
		err = protobufs.TypedResponse(response).Unmarshall(protobufs.MarshalTyped(request).WithTimeout(5 * time.Second).SendForReply(ch))

		ctx.Req.NoError(err)
		ctx.Req.False(response.Success, "an expired token should be refused")
		ctx.Req.Eventually(ch.IsClosed, 2*time.Second, 50*time.Millisecond, "a refused update should close the connection")
	})

	t.Run("a legacy session connection refuses a token update and closes", func(t *testing.T) {
		ctx.testContextChanged(t)

		token, err := ctx.NewAccessToken(defaultAdmin.Id, uuid.NewString(), time.Now().Add(5*time.Minute))
		ctx.Req.NoError(err)
		legacyApi := ctx.NewEdgeManagementApi(nil)
		legacyApi.SetUseOidc(false)
		legacySession, err := legacyApi.Authenticate(adminCreds, nil)
		ctx.Req.NoError(rest_util.WrapErr(err))
		header := http.Header{}
		header.Set(common.ZtSessionHeader, string(legacySession.GetToken()))
		ch, err := ctx.NewWsMgmtChannelWithHeader(header, nil)
		ctx.Req.NoError(err)
		defer func() { _ = ch.Close() }()

		request := &mgmt_pb.UpdateTokenRequest{Tokens: []string{token}}
		response := &mgmt_pb.UpdateTokenResponse{}
		err = protobufs.TypedResponse(response).Unmarshall(protobufs.MarshalTyped(request).WithTimeout(5 * time.Second).SendForReply(ch))

		ctx.Req.NoError(err)
		ctx.Req.False(response.Success, "a connection authorized by a legacy session has no access token to update")
		ctx.Req.Eventually(ch.IsClosed, 2*time.Second, 50*time.Millisecond, "a refused update should close the connection")
	})

	t.Run("a disabled identity can't open a connection with a token its revocation doesn't cover", func(t *testing.T) {
		ctx.testContextChanged(t)

		admin, err := adminApi.CreateIdentity(eid.New(), true)
		ctx.Req.NoError(err)
		params := restIdentity.NewDisableIdentityParams()
		params.ID = admin.ID
		params.Disable = &rest_model.DisableParams{DurationMinutes: ToPtr(int64(0))}
		_, err = adminApi.API.Identity.DisableIdentity(params, nil)
		ctx.Req.NoError(rest_util.WrapErr(err))
		// issued after the revocation the disable created
		token, err := ctx.NewAccessTokenIssuedAt(admin.ID, uuid.NewString(), time.Now().Add(time.Minute), time.Now().Add(5*time.Minute))
		ctx.Req.NoError(err)
		header := http.Header{}
		header.Set("Authorization", "Bearer "+token)

		ch, err := ctx.NewWsMgmtChannelWithHeader(header, nil)
		if ch != nil {
			defer func() { _ = ch.Close() }()
		}

		ctx.Req.Error(err, "a disabled identity should not be admitted")
	})

	t.Run("an update with a token a disabled identity's revocation doesn't cover is refused and closes the connection", func(t *testing.T) {
		ctx.testContextChanged(t)

		admin, err := adminApi.CreateIdentity(eid.New(), true)
		ctx.Req.NoError(err)
		apiSessionId := uuid.NewString()
		token, err := ctx.NewAccessToken(admin.ID, apiSessionId, time.Now().Add(5*time.Minute))
		ctx.Req.NoError(err)
		header := http.Header{}
		header.Set("Authorization", "Bearer "+token)
		ch, err := ctx.NewWsMgmtChannelWithHeader(header, nil)
		ctx.Req.NoError(err)
		defer func() { _ = ch.Close() }()
		params := restIdentity.NewDisableIdentityParams()
		params.ID = admin.ID
		params.Disable = &rest_model.DisableParams{DurationMinutes: ToPtr(int64(0))}
		_, err = adminApi.API.Identity.DisableIdentity(params, nil)
		ctx.Req.NoError(rest_util.WrapErr(err))
		// issued after the revocation the disable created, as a refresh after the disable would be
		updatedToken, err := ctx.NewAccessTokenIssuedAt(admin.ID, apiSessionId, time.Now().Add(time.Minute), time.Now().Add(5*time.Minute))
		ctx.Req.NoError(err)

		request := &mgmt_pb.UpdateTokenRequest{Tokens: []string{updatedToken}}
		response := &mgmt_pb.UpdateTokenResponse{}
		err = protobufs.TypedResponse(response).Unmarshall(protobufs.MarshalTyped(request).WithTimeout(5 * time.Second).SendForReply(ch))

		ctx.Req.NoError(err)
		ctx.Req.False(response.Success, "a disabled identity's token should be refused")
		ctx.Req.Eventually(ch.IsClosed, 2*time.Second, 50*time.Millisecond, "a refused update should close the connection")
	})
}

// Test_MgmtChannelCallerRecheck covers the periodic recheck of a management channel connection's
// caller: the connection stays open while the caller is authorized and closes once a revocation,
// an identity change or a removed session means they no longer are. The controller rechecks every
// second.
func Test_MgmtChannelCallerRecheck(t *testing.T) {
	ctx := NewTestContextWithConfigSet(t, MgmtCallerCheck)
	defer ctx.Teardown()
	ctx.StartServer()

	adminCreds := edgeApis.NewUpdbCredentials(ctx.AdminAuthenticator.Username, ctx.AdminAuthenticator.Password)
	adminCreds.CaPool = ctx.ControllerCaPool()
	adminApi := ctx.NewEdgeManagementApi(nil)
	_, err := adminApi.Authenticate(adminCreds, nil)
	ctx.Req.NoError(rest_util.WrapErr(err))

	defaultAdmin, err := ctx.EdgeController.AppEnv.Managers.Identity.ReadDefaultAdmin()
	ctx.Req.NoError(err)

	t.Run("an authorized OIDC connection stays open", func(t *testing.T) {
		ctx.testContextChanged(t)

		token, err := ctx.NewAccessToken(defaultAdmin.Id, uuid.NewString(), time.Now().Add(5*time.Minute))
		ctx.Req.NoError(err)
		header := http.Header{}
		header.Set("Authorization", "Bearer "+token)

		ch, err := ctx.NewWsMgmtChannelWithHeader(header, nil)
		ctx.Req.NoError(err)
		defer func() { _ = ch.Close() }()

		ctx.Req.Never(ch.IsClosed, 3*time.Second, 50*time.Millisecond, "rechecks of an authorized caller should keep the connection open")
	})

	t.Run("an authorized legacy session connection stays open", func(t *testing.T) {
		ctx.testContextChanged(t)

		legacyApi := ctx.NewEdgeManagementApi(nil)
		legacyApi.SetUseOidc(false)
		legacySession, err := legacyApi.Authenticate(adminCreds, nil)
		ctx.Req.NoError(rest_util.WrapErr(err))
		header := http.Header{}
		header.Set(common.ZtSessionHeader, string(legacySession.GetToken()))

		ch, err := ctx.NewWsMgmtChannelWithHeader(header, nil)
		ctx.Req.NoError(err)
		defer func() { _ = ch.Close() }()

		ctx.Req.Never(ch.IsClosed, 3*time.Second, 50*time.Millisecond, "rechecks of an authorized caller should keep the connection open")
	})

	t.Run("revoking the API session closes the connection", func(t *testing.T) {
		ctx.testContextChanged(t)

		apiSessionId := uuid.NewString()
		token, err := ctx.NewAccessToken(defaultAdmin.Id, apiSessionId, time.Now().Add(5*time.Minute))
		ctx.Req.NoError(err)
		header := http.Header{}
		header.Set("Authorization", "Bearer "+token)
		ch, err := ctx.NewWsMgmtChannelWithHeader(header, nil)
		ctx.Req.NoError(err)
		defer func() { _ = ch.Close() }()

		_, err = adminApi.CreateRevocation(apiSessionId, rest_model.RevocationTypeEnumAPISESSION)

		ctx.Req.NoError(err)
		ctx.Req.Eventually(ch.IsClosed, 3*time.Second, 50*time.Millisecond, "a recheck should close the connection of a revoked API session")
	})

	t.Run("disabling the identity closes the connection", func(t *testing.T) {
		ctx.testContextChanged(t)

		admin, err := adminApi.CreateIdentity(eid.New(), true)
		ctx.Req.NoError(err)
		token, err := ctx.NewAccessToken(admin.ID, uuid.NewString(), time.Now().Add(5*time.Minute))
		ctx.Req.NoError(err)
		header := http.Header{}
		header.Set("Authorization", "Bearer "+token)
		ch, err := ctx.NewWsMgmtChannelWithHeader(header, nil)
		ctx.Req.NoError(err)
		defer func() { _ = ch.Close() }()

		params := restIdentity.NewDisableIdentityParams()
		params.ID = admin.ID
		params.Disable = &rest_model.DisableParams{DurationMinutes: ToPtr(int64(0))}
		_, err = adminApi.API.Identity.DisableIdentity(params, nil)

		ctx.Req.NoError(rest_util.WrapErr(err))
		ctx.Req.Eventually(ch.IsClosed, 3*time.Second, 50*time.Millisecond, "a recheck should close the connection of a disabled identity")
	})

	t.Run("disabling the identity closes a connection whose token its revocation doesn't cover", func(t *testing.T) {
		ctx.testContextChanged(t)

		admin, err := adminApi.CreateIdentity(eid.New(), true)
		ctx.Req.NoError(err)
		// issued after the revocation the disable below creates
		token, err := ctx.NewAccessTokenIssuedAt(admin.ID, uuid.NewString(), time.Now().Add(time.Minute), time.Now().Add(5*time.Minute))
		ctx.Req.NoError(err)
		header := http.Header{}
		header.Set("Authorization", "Bearer "+token)
		ch, err := ctx.NewWsMgmtChannelWithHeader(header, nil)
		ctx.Req.NoError(err)
		defer func() { _ = ch.Close() }()

		params := restIdentity.NewDisableIdentityParams()
		params.ID = admin.ID
		params.Disable = &rest_model.DisableParams{DurationMinutes: ToPtr(int64(0))}
		_, err = adminApi.API.Identity.DisableIdentity(params, nil)

		ctx.Req.NoError(rest_util.WrapErr(err))
		ctx.Req.Eventually(ch.IsClosed, 3*time.Second, 50*time.Millisecond, "a recheck should close the connection of a disabled identity")
	})

	t.Run("deleting the identity closes the connection", func(t *testing.T) {
		ctx.testContextChanged(t)

		admin, err := adminApi.CreateIdentity(eid.New(), true)
		ctx.Req.NoError(err)
		token, err := ctx.NewAccessToken(admin.ID, uuid.NewString(), time.Now().Add(5*time.Minute))
		ctx.Req.NoError(err)
		header := http.Header{}
		header.Set("Authorization", "Bearer "+token)
		ch, err := ctx.NewWsMgmtChannelWithHeader(header, nil)
		ctx.Req.NoError(err)
		defer func() { _ = ch.Close() }()

		params := restIdentity.NewDeleteIdentityParams()
		params.ID = admin.ID
		_, err = adminApi.API.Identity.DeleteIdentity(params, nil)

		ctx.Req.NoError(rest_util.WrapErr(err))
		ctx.Req.Eventually(ch.IsClosed, 3*time.Second, 50*time.Millisecond, "a recheck should close the connection of a deleted identity")
	})

	t.Run("removing the identity's admin flag closes the connection", func(t *testing.T) {
		ctx.testContextChanged(t)

		admin, err := adminApi.CreateIdentity(eid.New(), true)
		ctx.Req.NoError(err)
		token, err := ctx.NewAccessToken(admin.ID, uuid.NewString(), time.Now().Add(5*time.Minute))
		ctx.Req.NoError(err)
		header := http.Header{}
		header.Set("Authorization", "Bearer "+token)
		ch, err := ctx.NewWsMgmtChannelWithHeader(header, nil)
		ctx.Req.NoError(err)
		defer func() { _ = ch.Close() }()

		_, err = adminApi.PatchIdentity(admin.ID, &rest_model.IdentityPatch{IsAdmin: ToPtr(false)})

		ctx.Req.NoError(err)
		ctx.Req.Eventually(ch.IsClosed, 3*time.Second, 50*time.Millisecond, "a recheck should close the connection of a caller no longer admitted")
	})

	t.Run("deleting a legacy session closes the connection", func(t *testing.T) {
		ctx.testContextChanged(t)

		legacyApi := ctx.NewEdgeManagementApi(nil)
		legacyApi.SetUseOidc(false)
		legacySession, err := legacyApi.Authenticate(adminCreds, nil)
		ctx.Req.NoError(rest_util.WrapErr(err))
		header := http.Header{}
		header.Set(common.ZtSessionHeader, string(legacySession.GetToken()))
		ch, err := ctx.NewWsMgmtChannelWithHeader(header, nil)
		ctx.Req.NoError(err)
		defer func() { _ = ch.Close() }()

		params := restApiSession.NewDeleteAPISessionsParams()
		params.ID = legacySession.GetId()
		_, err = adminApi.API.APISession.DeleteAPISessions(params, nil)

		ctx.Req.NoError(rest_util.WrapErr(err))
		ctx.Req.Eventually(ch.IsClosed, 3*time.Second, 50*time.Millisecond, "a recheck should close the connection of a deleted legacy session")
	})
}
