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
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/dgryski/dgoogauth"
	"github.com/google/uuid"
	"github.com/openziti/edge-api/rest_model"
	"github.com/openziti/ziti/controller/apierror"
	"github.com/openziti/ziti/controller/model"
	"github.com/openziti/ziti/controller/oidc_auth"
	"gopkg.in/resty.v1"
)

// Test_Mfa_Attempt_Limit_Responses checks that a client learns its attempts are being refused. Once an
// MFA record has used up its attempts, each path that checks a code answers 429
// MFA_TOO_MANY_ATTEMPTS, while the wrong codes before it still answer as a wrong code.
func Test_Mfa_Attempt_Limit_Responses(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Teardown()
	ctx.StartServer()
	ctx.RequireAdminManagementApiLogin()

	rpServer, err := newOidcTestRp(ctx.ApiHost)
	ctx.Req.NoError(err)
	rpServer.Start()
	defer rpServer.Stop()

	// newIdentityWithTotp creates a non-admin identity with a password authenticator under the default
	// auth policy, and enrolls and verifies TOTP from a client API session. It returns the identity's
	// credentials, the session that enrolled, and the TOTP secret.
	newIdentityWithTotp := func() (*updbAuthenticator, *session, string) {
		_, creds := ctx.AdminManagementSession.requireCreateIdentityWithUpdbEnrollment(uuid.NewString(), uuid.NewString(), false)

		mfaSession, err := creds.AuthenticateClientApi(ctx)
		ctx.Req.NoError(err)

		resp, err := mfaSession.newAuthenticatedRequest().Post("/current-identity/mfa")
		ctx.Req.NoError(err)
		ctx.Req.Equal(http.StatusCreated, resp.StatusCode(), resp.String())

		resp, err = mfaSession.newAuthenticatedRequest().Get("/current-identity/mfa")
		ctx.Req.NoError(err)
		ctx.Req.Equal(http.StatusOK, resp.StatusCode(), resp.String())

		var mfa struct {
			Data struct {
				ProvisioningUrl string `json:"provisioningUrl"`
			} `json:"data"`
		}
		ctx.Req.NoError(json.Unmarshal(resp.Body(), &mfa))
		secret, err := parseSecretFromProvisioningUrl(mfa.Data.ProvisioningUrl)
		ctx.Req.NoError(err)

		resp, err = mfaSession.newAuthenticatedRequest().
			SetBody(map[string]string{"code": computeMFACode(secret)}).
			Post("/current-identity/mfa/verify")
		ctx.Req.NoError(err)
		ctx.Req.Equal(http.StatusOK, resp.StatusCode(), resp.String())

		return creds, mfaSession, secret
	}

	t.Run("the OIDC TOTP login answers 429 once the limit is reached", func(t *testing.T) {
		ctx.NextTest(t)

		creds, _, secret := newIdentityWithTotp()

		client := resty.NewWithClient(ctx.NewHttpClient(ctx.NewTransport()))
		client.SetRedirectPolicy(resty.DomainCheckRedirectPolicy("127.0.0.1", "localhost"))
		resp, err := client.R().Get(rpServer.LoginUri)
		ctx.Req.NoError(err)
		ctx.Req.Equal(http.StatusOK, resp.StatusCode())

		authRequestId := resp.Header().Get(oidc_auth.AuthRequestIdHeader)
		ctx.Req.NotEmpty(authRequestId)

		resp, err = client.R().SetHeader("content-type", "application/json").
			SetBody(map[string]string{"id": authRequestId, "username": creds.Username, "password": creds.Password}).
			Post("https://" + ctx.ApiHost + "/oidc/login/username")
		ctx.Req.NoError(err)
		ctx.Req.Equal(http.StatusOK, resp.StatusCode(), resp.String())

		totpUrl := "https://" + ctx.ApiHost + "/oidc/login/totp"
		for i := 0; i < model.TotpMaxFailedAttempts; i++ {
			resp, err = client.R().SetHeader("content-type", "application/json").
				SetBody(map[string]string{"id": authRequestId, "code": wrongTotpCode(secret)}).
				Post(totpUrl)
			ctx.Req.NoError(err)
			ctx.Req.Equal(http.StatusBadRequest, resp.StatusCode(), "wrong code %d: %s", i+1, resp.String())
			wrongCodeErr := &rest_model.APIError{}
			ctx.Req.NoError(wrongCodeErr.UnmarshalBinary(resp.Body()))
			ctx.Req.Equal("INVALID TOTP CODE", wrongCodeErr.Code)
		}

		resp, err = client.R().SetHeader("content-type", "application/json").
			SetBody(map[string]string{"id": authRequestId, "code": wrongTotpCode(secret)}).
			Post(totpUrl)

		ctx.Req.NoError(err)
		ctx.Req.Equal(http.StatusTooManyRequests, resp.StatusCode(), resp.String())
		apiErr := &rest_model.APIError{}
		ctx.Req.NoError(apiErr.UnmarshalBinary(resp.Body()))
		ctx.Req.Equal(apierror.MfaTooManyAttemptsCode, apiErr.Code)
	})

	t.Run("removing your own MFA answers 429 once the limit is reached", func(t *testing.T) {
		ctx.NextTest(t)

		_, mfaSession, secret := newIdentityWithTotp()

		var body struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}

		for i := 0; i < model.TotpMaxFailedAttempts; i++ {
			resp, err := mfaSession.newAuthenticatedRequest().
				SetHeader("mfa-validation-code", wrongTotpCode(secret)).
				Delete("/current-identity/mfa")
			ctx.Req.NoError(err)
			ctx.Req.Equal(http.StatusBadRequest, resp.StatusCode(), "wrong code %d: %s", i+1, resp.String())
			ctx.Req.NoError(json.Unmarshal(resp.Body(), &body))
			ctx.Req.Equal(apierror.MfaInvalidTokenCode, body.Error.Code)
		}

		resp, err := mfaSession.newAuthenticatedRequest().
			SetHeader("mfa-validation-code", wrongTotpCode(secret)).
			Delete("/current-identity/mfa")

		ctx.Req.NoError(err)
		ctx.Req.Equal(http.StatusTooManyRequests, resp.StatusCode(), resp.String())
		ctx.Req.NoError(json.Unmarshal(resp.Body(), &body))
		ctx.Req.Equal(apierror.MfaTooManyAttemptsCode, body.Error.Code)
	})
}

// wrongTotpCode returns a well-formed six-digit code the controller rejects right now for secret: one
// the secret doesn't produce for any time step the controller accepts, with one step of margin either
// side.
func wrongTotpCode(secret string) string {
	step := time.Now().UTC().Unix() / 30
	reach := int64(model.WindowSizeTOTP/2) + 1

	accepted := map[int]struct{}{}
	for s := step - reach; s <= step+reach; s++ {
		accepted[dgoogauth.ComputeCode(secret, s)] = struct{}{}
	}

	for code := 0; ; code++ {
		if _, found := accepted[code]; !found {
			return fmt.Sprintf("%06d", code)
		}
	}
}
