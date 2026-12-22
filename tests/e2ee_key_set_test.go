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
	"io"
	"net/http"
	"testing"

	"github.com/go-jose/go-jose/v4"
)

func Test_E2EE_ControllerKeySet(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Teardown()
	ctx.StartServer()

	t.Run("the key set lists the controller's signing key for a caller that is not authenticated", func(t *testing.T) {
		ctx.NextTest(t)
		client := &http.Client{Transport: ctx.NewTransport()}
		signer := ctx.EdgeController.AppEnv.GetRootTlsJwtSigner()

		resp, err := client.Get("https://" + ctx.ApiHost + "/oidc/keys")

		ctx.Req.NoError(err)
		defer func() { _ = resp.Body.Close() }()
		ctx.Req.Equal(http.StatusOK, resp.StatusCode)
		body, err := io.ReadAll(resp.Body)
		ctx.Req.NoError(err)
		keySet := &jose.JSONWebKeySet{}
		ctx.Req.NoError(json.Unmarshal(body, keySet))
		keys := keySet.Key(signer.KeyId())
		ctx.Req.Len(keys, 1, "an SDK finds the key a Circuit JWT was signed with by its kid, once")
		ctx.Req.True(keys[0].IsPublic())
		ctx.Req.Len(keySet.Keys, 1, "a network with one controller serves one key")
	})
}
