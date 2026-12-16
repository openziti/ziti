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

package jsonpointer

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestValidate(t *testing.T) {
	for _, valid := range []string{"", "/", "/device/platform", "/a~0b", "/a~1b", "/~0~1", "/networkInterfaces/0/inet"} {
		require.NoError(t, Validate(valid), valid)
	}
	for _, invalid := range []string{"device", "/a~2b", "/a~", "/~", "/a~b"} {
		require.Error(t, Validate(invalid), invalid)
	}
}

func TestValidateField(t *testing.T) {
	atLimit := "/" + strings.Repeat("a", MaxFieldPointerBytes-1)
	for _, valid := range []string{"/device", "/device/platform", "/a~0b", "/~0~1", "/networkInterfaces/0/inet", atLimit} {
		require.NoError(t, ValidateField(valid), valid)
	}

	cases := map[string]string{
		"":            "root pointer",
		"/":           "segment 1 is empty",
		"//":          "segment 1 is empty",
		"/a//b":       "segment 2 is empty",
		"/a/":         "segment 2 is empty",
		"device":      `did you mean "/device"?`,
		"device/os":   `did you mean "/device/os"?`,
		"/device/~2":  "invalid escape",
		atLimit + "a": "is 257 bytes; at most 256 are allowed",
	}
	for pointer, msg := range cases {
		err := ValidateField(pointer)
		require.Error(t, err, pointer)
		require.Contains(t, err.Error(), msg, pointer)
	}
}
