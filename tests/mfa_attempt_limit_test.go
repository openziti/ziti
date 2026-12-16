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
	"net/http"
	"testing"

	"github.com/openziti/edge-api/rest_model"
	"github.com/openziti/ziti/v2/controller/apierror"
	"github.com/openziti/ziti/v2/controller/model"
)

// Test_Mfa_Attempt_Limit_Responses checks that a client learns its attempts are being refused. Once an
// MFA record has used up its attempts, each path that checks a code answers 429
// MFA_TOO_MANY_ATTEMPTS, while the wrong codes before it still answer as a wrong code.
func Test_Mfa_Attempt_Limit_Responses(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Teardown()
	ctx.StartServer()

	adminHelper := ctx.NewEdgeManagementApi(nil)
	_, err := adminHelper.Authenticate(ctx.NewAdminCredentials(), nil)
	ctx.Req.NoError(err)

	t.Run("the OIDC TOTP login answers 429 once the limit is reached", func(t *testing.T) {
		ctx.NextTest(t)

		creds, _, totp, err := adminHelper.CreateUpdbIdentityWithTotp()
		ctx.Req.NoError(err)

		result, err := ctx.NewEdgeClientApi(nil).OidcAuthorize(creds)
		ctx.Req.NoError(err)

		resp, err := result.Client.R().SetHeader("content-type", "application/json").
			SetBody(map[string]string{"id": result.AuthRequestId, "username": creds.Username, "password": creds.Password}).
			Post("https://" + ctx.ApiHost + "/oidc/login/username")
		ctx.Req.NoError(err)
		ctx.Req.Equal(http.StatusOK, resp.StatusCode(), resp.String())

		totpUrl := "https://" + ctx.ApiHost + "/oidc/login/totp"
		for i := 0; i < model.TotpMaxFailedAttempts; i++ {
			resp, err = result.Client.R().SetHeader("content-type", "application/json").
				SetBody(map[string]string{"id": result.AuthRequestId, "code": totp.WrongCode()}).
				Post(totpUrl)
			ctx.Req.NoError(err)
			ctx.Req.Equal(http.StatusBadRequest, resp.StatusCode(), "wrong code %d: %s", i+1, resp.String())
			wrongCodeErr := &rest_model.APIError{}
			ctx.Req.NoError(wrongCodeErr.UnmarshalBinary(resp.Body()))
			ctx.Req.Equal("INVALID TOTP CODE", wrongCodeErr.Code)
		}

		resp, err = result.Client.R().SetHeader("content-type", "application/json").
			SetBody(map[string]string{"id": result.AuthRequestId, "code": totp.WrongCode()}).
			Post(totpUrl)

		ctx.Req.NoError(err)
		ctx.Req.Equal(http.StatusTooManyRequests, resp.StatusCode(), resp.String())
		apiErr := &rest_model.APIError{}
		ctx.Req.NoError(apiErr.UnmarshalBinary(resp.Body()))
		ctx.Req.Equal(apierror.MfaTooManyAttemptsCode, apiErr.Code)
	})

	t.Run("removing your own MFA answers 429 once the limit is reached", func(t *testing.T) {
		ctx.NextTest(t)

		_, client, totp, err := adminHelper.CreateUpdbIdentityWithTotp()
		ctx.Req.NoError(err)

		// raw requests: the API spec declares neither the 400 nor the 429 this route answers, so the
		// generated client can't decode either
		accessHeader, accessValue := client.GetCurrentApiSession().GetAccessHeader()
		mfaUrl := ctx.ClientApiUrl().String() + "/current-identity/mfa"
		var body struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}

		for i := 0; i < model.TotpMaxFailedAttempts; i++ {
			resp, err := ctx.newAnonymousClientApiRequest().
				SetHeader(accessHeader, accessValue).
				SetHeader("mfa-validation-code", totp.WrongCode()).
				Delete(mfaUrl)
			ctx.Req.NoError(err)
			ctx.Req.Equal(http.StatusBadRequest, resp.StatusCode(), "wrong code %d: %s", i+1, resp.String())
			ctx.Req.NoError(json.Unmarshal(resp.Body(), &body))
			ctx.Req.Equal(apierror.MfaInvalidTokenCode, body.Error.Code)
		}

		resp, err := ctx.newAnonymousClientApiRequest().
			SetHeader(accessHeader, accessValue).
			SetHeader("mfa-validation-code", totp.WrongCode()).
			Delete(mfaUrl)

		ctx.Req.NoError(err)
		ctx.Req.Equal(http.StatusTooManyRequests, resp.StatusCode(), resp.String())
		ctx.Req.NoError(json.Unmarshal(resp.Body(), &body))
		ctx.Req.Equal(apierror.MfaTooManyAttemptsCode, body.Error.Code)
	})
}
