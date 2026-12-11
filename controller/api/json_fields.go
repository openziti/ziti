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
	"encoding/json"

	"github.com/openziti/ziti/v2/controller/apierror"
	"github.com/openziti/ziti/v2/controller/fields"
)

func GetFields(body []byte) (fields.UpdatedFields, error) {
	jsonMap := map[string]interface{}{}
	err := json.Unmarshal(body, &jsonMap)

	if err != nil {
		return nil, apierror.GetJsonParseError(err, body)
	}

	resultMap := fields.UpdatedFieldsMap{}
	GetJsonFields("", jsonMap, resultMap)
	return resultMap, nil
}

// GetJsonFields adds to result the dotted path of each non-null leaf in m, prefixed with prefix. An
// object with no non-null leaves, such as {} or {"a": null}, is recorded by its own path, so a map
// field replaced with only nulls still counts as set. A null value outside an object records nothing.
func GetJsonFields(prefix string, m map[string]interface{}, result fields.UpdatedFieldsMap) {
	for k, v := range m {
		name := prefix + k
		if subMap, ok := v.(map[string]interface{}); ok {
			recorded := len(result)
			GetJsonFields(name+".", subMap, result)
			if len(result) == recorded {
				result[name] = struct{}{}
			}
		} else if v != nil {
			result[name] = struct{}{}
		}
	}
}
