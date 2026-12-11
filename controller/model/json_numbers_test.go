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

package model

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

func decodeWithNumbers(t *testing.T, s string) map[string]interface{} {
	t.Helper()
	var m map[string]interface{}
	decoder := json.NewDecoder(bytes.NewReader([]byte(s)))
	decoder.UseNumber()
	require.NoError(t, decoder.Decode(&m))
	return m
}

func TestNarrowJsonTypesMap(t *testing.T) {
	t.Run("numbers narrow by how they're written", func(t *testing.T) {
		req := require.New(t)
		m := decodeWithNumbers(t, `{"int": 9007199254740993, "neg": -5, "float": 1.5, "exp": 1e3,
			"whole": 5.0, "big": 100000000000000000000, "nested": {"list": [1, 2.5]}}`)
		req.NoError(NarrowJsonTypesMap(m))
		req.Equal(int64(9007199254740993), m["int"])
		req.Equal(int64(-5), m["neg"])
		req.Equal(1.5, m["float"])
		req.Equal(float64(1000), m["exp"])
		req.Equal(float64(5), m["whole"])
		req.Equal(float64(1e20), m["big"], "an integer literal beyond int64 is rounded to a float")
		req.Equal([]interface{}{int64(1), 2.5}, m["nested"].(map[string]interface{})["list"])
	})

	cases := map[string]struct {
		json   string
		path   string
		reason string
	}{
		"float beyond float64": {`{"a": 1e400}`, "a", "64-bit float"},
		"nested in a list":     {`{"a": {"b": [1, {"c": -1e400}]}}`, "a.b[1].c", "64-bit float"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			req := require.New(t)
			err := NarrowJsonTypesMap(decodeWithNumbers(t, c.json))
			var numberErr *JsonNumberError
			req.True(errors.As(err, &numberErr), "%v", err)
			req.Equal(c.path, numberErr.Path)
			req.Contains(numberErr.Reason, c.reason)

			fieldErr := JsonNumberFieldError("config", err)
			req.NotNil(fieldErr)
			req.Equal("config."+c.path, fieldErr.FieldName)
		})
	}

	t.Run("other errors are not field errors", func(t *testing.T) {
		require.Nil(t, JsonNumberFieldError("config", errors.New("other")))
	})
}
