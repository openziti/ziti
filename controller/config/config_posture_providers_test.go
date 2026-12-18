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

package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func Test_loadPostureProvidersSection(t *testing.T) {
	t.Run("absent and empty sections yield no credentials", func(t *testing.T) {
		req := require.New(t)
		for _, edge := range []map[any]any{
			{},
			{"postureProviders": nil},
			{"postureProviders": map[any]any{}},
			{"postureProviders": map[any]any{"credentials": nil}},
		} {
			c := NewEdgeConfig()
			req.NoError(c.loadPostureProvidersSection(edge))
			req.Empty(c.PostureProviders.Credentials)
		}
	})

	t.Run("each credential field lands under its own ref and field", func(t *testing.T) {
		req := require.New(t)
		c := NewEdgeConfig()
		req.NoError(c.loadPostureProvidersSection(map[any]any{
			"postureProviders": map[any]any{
				"credentials": map[any]any{
					"crowdstrike-prod": map[any]any{
						"clientId":     "file:/etc/ziti/secrets/crowdstrike.client-id",
						"clientSecret": "env:CS_SECRET",
					},
					"intune-prod": map[any]any{
						"tenantId": "3f2a",
					},
				},
			},
		}))

		creds := c.PostureProviders.Credentials
		req.Len(creds, 2)
		req.Equal(SecretRefFile, creds["crowdstrike-prod"]["clientId"].Kind())
		req.Equal("file:/etc/ziti/secrets/crowdstrike.client-id", creds["crowdstrike-prod"]["clientId"].String())
		req.Equal(SecretRefEnv, creds["crowdstrike-prod"]["clientSecret"].Kind())
		req.Equal("env:CS_SECRET", creds["crowdstrike-prod"]["clientSecret"].String())
		req.Equal(SecretRefLiteral, creds["intune-prod"]["tenantId"].Kind())
	})

	t.Run("malformed sections fail the load", func(t *testing.T) {
		cases := map[string]map[any]any{
			"section not a map":     {"postureProviders": "x"},
			"credentials not a map": {"postureProviders": map[any]any{"credentials": []any{"x"}}},
			"entry not a map":       {"postureProviders": map[any]any{"credentials": map[any]any{"a": "x"}}},
			"value not a string":    {"postureProviders": map[any]any{"credentials": map[any]any{"a": map[any]any{"tenantId": 42}}}},
			"empty file ref":        {"postureProviders": map[any]any{"credentials": map[any]any{"a": map[any]any{"k": "file:"}}}},
			"empty env ref":         {"postureProviders": map[any]any{"credentials": map[any]any{"a": map[any]any{"k": "env:"}}}},
			"empty literal":         {"postureProviders": map[any]any{"credentials": map[any]any{"a": map[any]any{"k": ""}}}},
			"colon in entry name":   {"postureProviders": map[any]any{"credentials": map[any]any{"config:a": map[any]any{"k": "v"}}}},
		}
		for name, edge := range cases {
			t.Run(name, func(t *testing.T) {
				c := NewEdgeConfig()
				require.Error(t, c.loadPostureProvidersSection(edge))
			})
		}
	})
}

func TestSecretRef_Resolve(t *testing.T) {
	req := require.New(t)
	dir := t.TempDir()

	path := filepath.Join(dir, "secret")
	req.NoError(os.WriteFile(path, []byte("s3cret\r\n"), 0600))
	ref, err := ParseSecretRef("file:" + path)
	req.NoError(err)
	value, err := ref.Resolve()
	req.NoError(err)
	req.Equal("s3cret", value)

	emptyPath := filepath.Join(dir, "empty")
	req.NoError(os.WriteFile(emptyPath, []byte("\n"), 0600))
	ref, _ = ParseSecretRef("file:" + emptyPath)
	_, err = ref.Resolve()
	req.ErrorContains(err, "is empty")

	ref, _ = ParseSecretRef("file:" + filepath.Join(dir, "missing"))
	_, err = ref.Resolve()
	req.Error(err)

	t.Setenv("ZITI_TEST_SECRET_REF", "from-env")
	ref, _ = ParseSecretRef("env:ZITI_TEST_SECRET_REF")
	value, err = ref.Resolve()
	req.NoError(err)
	req.Equal("from-env", value)

	ref, _ = ParseSecretRef("env:ZITI_TEST_SECRET_REF_UNSET")
	_, err = ref.Resolve()
	req.ErrorContains(err, "is not set")

	ref, _ = ParseSecretRef("literal-value")
	value, err = ref.Resolve()
	req.NoError(err)
	req.Equal("literal-value", value)
	req.Equal("<literal>", ref.String())

	credential := PostureProviderCredential{"clientSecret": ref}
	for _, rendered := range []string{fmt.Sprintf("%v", credential), fmt.Sprintf("%+v", credential), fmt.Sprintf("%#v", credential)} {
		req.NotContains(rendered, "literal-value")
	}
	jsonBytes, err := json.Marshal(credential)
	req.NoError(err)
	req.NotContains(string(jsonBytes), "literal-value")
}

func TestConfig_ToJsonRedactsPostureProviderCredentials(t *testing.T) {
	req := require.New(t)

	c := &Config{Src: map[any]any{
		"edge": map[any]any{
			"postureProviders": map[any]any{
				"credentials": map[any]any{
					"crowdstrike-prod": map[any]any{
						"clientId":     "file:/etc/ziti/secrets/crowdstrike.client-id",
						"clientSecret": "sentinel-literal-secret",
						"retries":      3,
					},
				},
			},
		},
	}}

	rendered, err := c.ToJson()
	req.NoError(err)
	req.NotContains(rendered, "sentinel-literal-secret")

	var parsed struct {
		Edge struct {
			PostureProviders struct {
				Credentials map[string]map[string]string
			}
		}
	}
	req.NoError(json.Unmarshal([]byte(rendered), &parsed))
	fields := parsed.Edge.PostureProviders.Credentials["crowdstrike-prod"]
	req.Equal("file:/etc/ziti/secrets/crowdstrike.client-id", fields["clientId"])
	req.Equal("<literal>", fields["clientSecret"])
	req.Equal("<redacted>", fields["retries"])
	req.Equal("sentinel-literal-secret",
		c.Src["edge"].(map[any]any)["postureProviders"].(map[any]any)["credentials"].(map[any]any)["crowdstrike-prod"].(map[any]any)["clientSecret"],
		"rendering must not modify the source config")
}

func TestPostureProviders_CheckCredentials(t *testing.T) {
	req := require.New(t)
	dir := t.TempDir()

	goodPath := filepath.Join(dir, "good")
	req.NoError(os.WriteFile(goodPath, []byte("sentinel-file-secret"), 0600))
	t.Setenv("ZITI_TEST_CHECK_SECRET", "sentinel-env-secret")

	good, _ := ParseSecretRef("file:" + goodPath)
	goodEnv, _ := ParseSecretRef("env:ZITI_TEST_CHECK_SECRET")
	missing, _ := ParseSecretRef("file:" + filepath.Join(dir, "missing"))
	literal, _ := ParseSecretRef("sentinel-literal-secret")

	pp := &PostureProviders{
		Credentials: map[string]PostureProviderCredential{
			"ok":     {"clientId": good, "clientSecret": goodEnv},
			"broken": {"clientSecret": missing, "tenantId": literal},
		},
	}

	problems := pp.CheckCredentials()
	req.Len(problems, 2)
	req.Equal("broken", problems[0].CredentialRef)
	req.Equal("clientSecret", problems[0].Field)
	req.Error(problems[0].Err)
	req.Equal("broken", problems[1].CredentialRef)
	req.Equal("tenantId", problems[1].Field)
	req.NoError(problems[1].Err)

	for _, problem := range problems {
		rendered := problem.Ref.String()
		if problem.Err != nil {
			rendered += " " + problem.Err.Error()
		}
		req.False(strings.Contains(rendered, "sentinel-"), "problem report must not include a secret value: %s", rendered)
	}
}
