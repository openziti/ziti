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
	"encoding/json"

	"github.com/openziti/edge-api/rest_model"
)

// ChangeFromRestModel converts one change as the API models it to the builder's form, encoding
// the free-form body back to the JSON its registered model is parsed from. c must have passed the
// generated validation, so its action and entity type are set.
func ChangeFromRestModel(c *rest_model.ChangeSetChange) (Change, error) {
	change := Change{
		EntityType:  string(*c.EntityType),
		Action:      Action(*c.Action),
		ReferenceId: c.ReferenceID,
		Id:          c.ID,
		IfExists:    c.IfExists,
	}
	if c.Body != nil {
		body, err := json.Marshal(c.Body)
		if err != nil {
			return Change{}, err
		}
		change.Body = body
	}
	return change, nil
}
