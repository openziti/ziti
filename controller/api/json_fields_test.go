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
	"testing"

	"github.com/openziti/ziti/v2/controller/fields"
	"github.com/stretchr/testify/require"
)

func TestGetFields(t *testing.T) {
	cases := []struct {
		name string
		body string
		want []string
	}{
		{"scalar", `{"name": "a"}`, []string{"name"}},
		{"null scalar", `{"name": null}`, nil},
		{"empty object", `{"config": {}}`, []string{"config"}},
		{"object of nulls", `{"config": {"a": null, "b": null}}`, []string{"config"}},
		{"nested object of nulls", `{"config": {"a": {"b": null}}}`, []string{"config.a"}},
		{"mixed object", `{"config": {"a": null, "b": 1}}`, []string{"config.b"}},
		{"nested leaves", `{"primary": {"cert": {"allowed": true}, "updb": {"allowed": null}}}`,
			[]string{"primary.cert.allowed", "primary.updb"}},
		{"null object", `{"config": null}`, nil},
		{"list", `{"keepPaths": []}`, []string{"keepPaths"}},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := GetFields([]byte(c.body))
			require.NoError(t, err)

			want := fields.UpdatedFieldsMap{}
			for _, field := range c.want {
				want[field] = struct{}{}
			}
			require.Equal(t, want, got)
		})
	}

	t.Run("a map field replaced with only nulls is set after FilterMaps", func(t *testing.T) {
		for _, body := range []string{`{"config": {"a": null}}`, `{"config": {"a": {"b": null}}}`} {
			got, err := GetFields([]byte(body))
			require.NoError(t, err)
			require.True(t, got.FilterMaps("config").IsUpdated("config"), body)
		}
	})
}
