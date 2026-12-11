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

package db

import (
	"errors"
	"fmt"
	"strings"

	"github.com/go-openapi/jsonpointer"
)

// ValidateJsonPointer checks that pointer is an RFC 6901 JSON Pointer: empty, or starting with '/',
// with every '~' followed by '0' or '1'. Use it rather than jsonpointer.New alone, which doesn't
// check escapes.
func ValidateJsonPointer(pointer string) error {
	if _, err := jsonpointer.New(pointer); err != nil {
		return err
	}
	for i := 0; i < len(pointer); i++ {
		if pointer[i] == '~' && (i+1 == len(pointer) || (pointer[i+1] != '0' && pointer[i+1] != '1')) {
			return fmt.Errorf("invalid escape at offset %d: '~' must be followed by '0' or '1'", i)
		}
	}
	return nil
}

// ValidateFieldPointer checks that pointer is a JSON Pointer, per ValidateJsonPointer, that names a
// field within a document: not the root pointer "", and with no empty segment. An empty segment, as in
// "/", "/a//b" or "/a/", names a member whose key is the empty string, which is legal JSON but almost
// always a mistake for the root or a missing name.
func ValidateFieldPointer(pointer string) error {
	if pointer == "" {
		return errors.New(`must name a field; the root pointer "" is not allowed`)
	}
	if err := ValidateJsonPointer(pointer); err != nil {
		return err
	}
	for i, segment := range strings.Split(pointer[1:], "/") {
		if segment == "" {
			return fmt.Errorf(`segment %d is empty; "/" alone or "//" names a member with an empty key, not the document root`, i+1)
		}
	}
	return nil
}
