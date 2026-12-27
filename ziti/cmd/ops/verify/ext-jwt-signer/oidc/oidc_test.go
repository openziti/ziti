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

package oidc

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zitadel/oidc/v3/pkg/client/rp"
	"golang.org/x/oauth2"
)

type testRelyingParty struct {
	rp.RelyingParty
}

func (testRelyingParty) OAuthConfig() *oauth2.Config {
	return &oauth2.Config{ClientID: "client", RedirectURL: "http://localhost:20314/auth/callback"}
}

func TestAddAuthorizeParams(t *testing.T) {
	t.Run("are part of the authorize url", func(t *testing.T) {
		opts := &OidcVerificationConfig{}
		require.NoError(t, opts.addAuthorizeParams(map[string]string{"access_type": "offline", "prompt": "a=b"}))

		authUrl := opts.AuthUrl(testRelyingParty{})
		require.Contains(t, authUrl, "access_type=offline")
		require.Contains(t, authUrl, "prompt=a%3Db")
	})

	for _, name := range []string{"redirect_uri", "state", "code_challenge", "request_uri"} {
		t.Run("rejects "+name, func(t *testing.T) {
			opts := &OidcVerificationConfig{}
			require.Error(t, opts.addAuthorizeParams(map[string]string{name: "other"}))
			require.Empty(t, opts.AdditionalLoginParams)
		})
	}
}
