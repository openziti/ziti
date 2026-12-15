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

package changeset

import (
	"errors"
	"testing"

	"github.com/openziti/foundation/v2/errorz"
	"github.com/stretchr/testify/require"
)

func TestLabelGrammar(t *testing.T) {
	req := require.New(t)
	for _, valid := range []string{"a", "svc", "cfg-1", "Svc_2", "x" + string(make([]byte, 0)), "a123456789012345678901234567890123456789012345678901234567890123"} {
		req.True(IsValidLabel(valid), valid)
	}
	for _, invalid := range []string{"", "1abc", "-abc", "a b", "a.b", "${a}", "a1234567890123456789012345678901234567890123456789012345678901234"} {
		req.False(IsValidLabel(invalid), invalid)
	}

	label, ok := ParseToken("${svc}")
	req.True(ok)
	req.Equal("svc", label)
	req.Equal("${svc}", Token("svc"))

	for _, notToken := range []string{"svc", "${}", "${1a}", "$svc", "{svc}", "${svc", "x${svc}", "${a b}"} {
		_, ok = ParseToken(notToken)
		req.False(ok, notToken)
	}
}

func testLabels() map[string]*label {
	return map[string]*label{
		"svc": {name: "svc", entityType: "service", id: "svcId", index: 1},
		"cfg": {name: "cfg", entityType: "config", id: "cfgId", index: 0},
	}
}

func requireFieldError(t *testing.T, err error, field string) *errorz.FieldError {
	t.Helper()
	req := require.New(t)
	req.Error(err)
	var apiErr *errorz.ApiError
	req.True(errors.As(err, &apiErr), "got %T: %v", err, err)
	req.Equal(errorz.InvalidFieldStatus, apiErr.Status)
	var fieldErr *errorz.FieldError
	req.True(errors.As(apiErr.Cause, &fieldErr), "cause is %T", apiErr.Cause)
	req.Equal(field, fieldErr.FieldName)
	return fieldErr
}

func TestResolver(t *testing.T) {
	t.Run("a single id", func(t *testing.T) {
		req := require.New(t)
		r := newResolver(testLabels())

		value := "${cfg}"
		r.Id("configTypeId", &value, "config")
		req.NoError(r.Err())
		req.Equal("cfgId", value)

		literal := "someId"
		r.Id("configTypeId", &literal, "config")
		req.NoError(r.Err())
		req.Equal("someId", literal, "a literal id passes through")

		r.Id("configTypeId", nil, "config")
		req.NoError(r.Err(), "a nil field is skipped")
	})

	t.Run("an id list and a role list", func(t *testing.T) {
		req := require.New(t)
		r := newResolver(testLabels())

		ids := []string{"${cfg}", "other"}
		r.Ids("configs", ids, "config")
		req.NoError(r.Err())
		req.Equal([]string{"cfgId", "other"}, ids)

		roles := []string{"@${svc}", "#all", "#attr", "@literalId", "${svc}", "@${not-a-token"}
		r.Roles("serviceRoles", roles, "service")
		req.NoError(r.Err())
		req.Equal([]string{"@svcId", "#all", "#attr", "@literalId", "${svc}", "@${not-a-token"}, roles, "only @ followed by a token is substituted")
	})

	t.Run("map keys", func(t *testing.T) {
		req := require.New(t)
		r := newResolver(testLabels())

		m := map[string]int{"${svc}": 1, "plain": 2}
		ResolveMapKeys(r, "serviceHostingCosts", m, "service")
		req.NoError(r.Err())
		req.Equal(map[string]int{"svcId": 1, "plain": 2}, m)
	})

	t.Run("an undeclared label fails naming the field", func(t *testing.T) {
		r := newResolver(testLabels())
		ids := []string{"${missing}"}
		r.Ids("configs", ids, "config")
		fieldErr := requireFieldError(t, r.Err(), "configs")
		require.Contains(t, fieldErr.Reason, `"missing"`)
		require.Equal(t, "${missing}", fieldErr.FieldValue)
		require.Equal(t, []string{"${missing}"}, ids, "the token is left in place")
	})

	t.Run("a label of another type fails naming both types", func(t *testing.T) {
		r := newResolver(testLabels())
		roles := []string{"@${cfg}"}
		r.Roles("serviceRoles", roles, "service")
		fieldErr := requireFieldError(t, r.Err(), "serviceRoles")
		require.Contains(t, fieldErr.Reason, "names a config, not a service")
	})

	t.Run("the first failure is kept", func(t *testing.T) {
		r := newResolver(testLabels())
		r.Ids("configs", []string{"${first}"}, "config")
		r.Ids("other", []string{"${second}"}, "config")
		fieldErr := requireFieldError(t, r.Err(), "configs")
		require.Contains(t, fieldErr.Reason, `"first"`)
	})
}
