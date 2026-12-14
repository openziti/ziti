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

package routes

import (
	"encoding/json"

	"github.com/go-openapi/runtime/middleware"
	"github.com/openziti/edge-api/rest_management_api_server/operations/change_set"
	"github.com/openziti/edge-api/rest_model"
	"github.com/openziti/foundation/v2/errorz"
	"github.com/openziti/ziti/v2/controller/changeset"
	"github.com/openziti/ziti/v2/controller/command"
	"github.com/openziti/ziti/v2/controller/env"
	"github.com/openziti/ziti/v2/controller/permissions"
	"github.com/openziti/ziti/v2/controller/response"
)

const EntityNameChangeSet = "change-sets"

func init() {
	env.AddRouter(NewChangeSetRouter())
}

// ChangeSetRouter is the HTTP front end of the change set builder: one request carrying every
// change, applied as one unit.
type ChangeSetRouter struct {
	BasePath string
}

func NewChangeSetRouter() *ChangeSetRouter {
	return &ChangeSetRouter{
		BasePath: "/" + EntityNameChangeSet,
	}
}

func (r *ChangeSetRouter) Register(ae *env.AppEnv) {
	ae.ManagementApi.ChangeSetCreateChangeSetHandler = change_set.CreateChangeSetHandlerFunc(func(params change_set.CreateChangeSetParams, _ interface{}) middleware.Responder {
		return ae.IsAllowed(func(ae *env.AppEnv, rc *response.RequestContext) { r.Create(ae, rc, params) }, params.HTTPRequest, "", "", permissions.IsAuthenticated())
	})
}

// Create applies the submitted change set and responds with one result per change, in change
// order, or with the error of the failing change attributed to it.
func (r *ChangeSetRouter) Create(ae *env.AppEnv, rc *response.RequestContext, params change_set.CreateChangeSetParams) {
	if err := changeset.CheckChangeCount(ae, len(params.ChangeSet.Changes)); err != nil {
		rc.RespondWithError(err)
		return
	}

	changes, err := mapChangeSetChanges(params.ChangeSet.Changes)
	if err != nil {
		rc.RespondWithError(err)
		return
	}

	builder := changeset.NewBuilder(ae, ae.ChangeSetRegistry, rc, rc.NewChangeContext())
	if err = builder.Add(changes...); err != nil {
		rc.RespondWithError(err)
		return
	}

	results, err := builder.Complete()
	if err != nil {
		rc.RespondWithError(err)
		return
	}

	data := make([]*rest_model.ChangeSetResult, len(results))
	for i := range results {
		data[i] = mapChangeSetResult(results[i])
	}
	rc.RespondWithOk(data, &rest_model.Meta{})
}

// mapChangeSetChanges converts the request's changes to the builder's, encoding each free-form
// body back to the JSON its registered model is parsed from. A null change fails as that change.
func mapChangeSetChanges(in []*rest_model.ChangeSetChange) ([]changeset.Change, error) {
	result := make([]changeset.Change, 0, len(in))
	for idx, c := range in {
		if c == nil {
			err := errorz.NewFieldApiError(&errorz.FieldError{Reason: "change is null", FieldName: "changes", FieldValue: idx})
			return nil, command.NewChangeSetError(idx, "", err, nil)
		}

		change := changeset.Change{
			EntityType:  string(*c.EntityType),
			Action:      changeset.Action(*c.Action),
			ReferenceId: c.ReferenceID,
			Id:          c.ID,
			IfExists:    c.IfExists,
		}
		if c.Body != nil {
			body, err := json.Marshal(c.Body)
			if err != nil {
				return nil, err
			}
			change.Body = body
		}
		result = append(result, change)
	}
	return result, nil
}

// mapChangeSetResult renders one result. A delete links nowhere, since the entity is gone, but
// still carries an empty links map: a nil one renders as null.
func mapChangeSetResult(result changeset.Result) *rest_model.ChangeSetResult {
	links := rest_model.Links{}
	if result.Action != changeset.ActionDelete {
		links[EntityNameSelf] = NewBasicLinkFactory(result.EntityType.Path).SelfLinkFromId(result.Id)
	}
	return &rest_model.ChangeSetResult{
		ID:          &result.Id,
		ReferenceID: result.ReferenceId,
		Links:       links,
	}
}
