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
	"github.com/go-openapi/runtime/middleware"
	"github.com/openziti/edge-api/rest_management_api_server/operations/posture_checks"
	"github.com/openziti/ziti/v2/controller/db"
	"github.com/openziti/ziti/v2/controller/env"
	"github.com/openziti/ziti/v2/controller/fields"
	"github.com/openziti/ziti/v2/controller/model"
	"github.com/openziti/ziti/v2/controller/models"
	"github.com/openziti/ziti/v2/controller/permissions"
	"github.com/openziti/ziti/v2/controller/response"
)

func init() {
	r := NewPostureCheckRouter()
	env.AddRouter(r)
}

type PostureCheckRouter struct {
	BasePath string
}

func NewPostureCheckRouter() *PostureCheckRouter {
	return &PostureCheckRouter{
		BasePath: "/" + EntityNamePostureCheck,
	}
}

func (r *PostureCheckRouter) Register(ae *env.AppEnv) {
	ae.ManagementApi.PostureChecksDeletePostureCheckHandler = posture_checks.DeletePostureCheckHandlerFunc(func(params posture_checks.DeletePostureCheckParams, _ interface{}) middleware.Responder {
		ae.InitPermissionsContext(params.HTTPRequest, permissions.Management, "posture-check", permissions.Delete)
		return ae.IsAllowed(r.Delete, params.HTTPRequest, params.ID, "", permissions.DefaultManagementAccess())
	})

	ae.ManagementApi.PostureChecksDetailPostureCheckHandler = posture_checks.DetailPostureCheckHandlerFunc(func(params posture_checks.DetailPostureCheckParams, _ interface{}) middleware.Responder {
		ae.InitPermissionsContext(params.HTTPRequest, permissions.Management, "posture-check", permissions.Read)
		return ae.IsAllowed(r.Detail, params.HTTPRequest, params.ID, "", permissions.DefaultManagementAccess())
	})

	ae.ManagementApi.PostureChecksListPostureChecksHandler = posture_checks.ListPostureChecksHandlerFunc(func(params posture_checks.ListPostureChecksParams, _ interface{}) middleware.Responder {
		ae.InitPermissionsContext(params.HTTPRequest, permissions.Management, "posture-check", permissions.Read)
		return ae.IsAllowed(r.List, params.HTTPRequest, "", "", permissions.DefaultManagementAccess())
	})

	ae.ManagementApi.PostureChecksUpdatePostureCheckHandler = posture_checks.UpdatePostureCheckHandlerFunc(func(params posture_checks.UpdatePostureCheckParams, _ interface{}) middleware.Responder {
		ae.InitPermissionsContext(params.HTTPRequest, permissions.Management, "posture-check", permissions.Update)
		return ae.IsAllowed(func(ae *env.AppEnv, rc *response.RequestContext) { r.Update(ae, rc, params) }, params.HTTPRequest, params.ID, "", permissions.DefaultManagementAccess())
	})

	ae.ManagementApi.PostureChecksCreatePostureCheckHandler = posture_checks.CreatePostureCheckHandlerFunc(func(params posture_checks.CreatePostureCheckParams, _ interface{}) middleware.Responder {
		ae.InitPermissionsContext(params.HTTPRequest, permissions.Management, "posture-check", permissions.Create)
		return ae.IsAllowed(func(ae *env.AppEnv, rc *response.RequestContext) { r.Create(ae, rc, params) }, params.HTTPRequest, "", "", permissions.DefaultManagementAccess())
	})

	ae.ManagementApi.PostureChecksPatchPostureCheckHandler = posture_checks.PatchPostureCheckHandlerFunc(func(params posture_checks.PatchPostureCheckParams, _ interface{}) middleware.Responder {
		ae.InitPermissionsContext(params.HTTPRequest, permissions.Management, "posture-check", permissions.Update)
		return ae.IsAllowed(func(ae *env.AppEnv, rc *response.RequestContext) { r.Patch(ae, rc, params) }, params.HTTPRequest, params.ID, "", permissions.DefaultManagementAccess())
	})
}

func (r *PostureCheckRouter) List(ae *env.AppEnv, rc *response.RequestContext) {
	List(rc, func(rc *response.RequestContext, queryOptions *PublicQueryOptions) (*QueryResult, error) {
		query, err := queryOptions.getFullQuery(ae.Managers.PostureCheck.GetStore())
		if err != nil {
			return nil, err
		}

		roleFilters := rc.Request.URL.Query()["roleFilter"]
		roleSemantic := rc.Request.URL.Query().Get("roleSemantic")

		var apiEntities []interface{}
		var qmd *models.QueryMetaData
		if len(roleFilters) > 0 {
			cursorProvider, err := ae.GetStores().PostureCheck.GetRoleAttributesCursorProvider(roleFilters, roleSemantic)
			if err != nil {
				return nil, err
			}

			result, err := ae.Managers.PostureCheck.BasePreparedListIndexed(cursorProvider, query)

			if err != nil {
				return nil, err
			}

			apiEntities, err = modelToApi(ae, rc, MapPostureCheckToRestEntity, result.GetEntities())
			if err != nil {
				return nil, err
			}
			qmd = &result.QueryMetaData
		} else {
			result, err := ae.Managers.PostureCheck.QueryPostureChecks(query)
			if err != nil {
				return nil, err
			}
			apiEntities, err = MapPostureChecksToRestEntity(ae, rc, result.PostureChecks)
			if err != nil {
				return nil, err
			}
			qmd = &result.QueryMetaData
		}
		return NewQueryResult(apiEntities, qmd), nil
	})
}

func (r *PostureCheckRouter) Detail(ae *env.AppEnv, rc *response.RequestContext) {
	DetailWithHandler[*model.PostureCheck](ae, rc, ae.Managers.PostureCheck, MapPostureCheckToRestEntity)
}

func (r *PostureCheckRouter) Create(ae *env.AppEnv, rc *response.RequestContext, params posture_checks.CreatePostureCheckParams) {
	Create(rc, rc, PostureCheckLinkFactory, func() (string, error) {
		id, err := MapCreate(ae.Managers.PostureCheck.Create, MapCreatePostureCheckToModel(params.PostureCheck), rc)
		if err == nil {
			r.addWarnings(ae, rc, id)
		}
		return id, err
	})
}

func (r *PostureCheckRouter) Delete(ae *env.AppEnv, rc *response.RequestContext) {
	DeleteWithHandler(rc, ae.Managers.PostureCheck)
}

func (r *PostureCheckRouter) Update(ae *env.AppEnv, rc *response.RequestContext, params posture_checks.UpdatePostureCheckParams) {
	Update(rc, func(id string) error {
		err := ae.Managers.PostureCheck.Update(MapUpdatePostureCheckToModel(params.ID, params.PostureCheck), nil, rc.NewChangeContext())
		if err == nil {
			r.addWarnings(ae, rc, id)
		}
		return err
	})
}

func (r *PostureCheckRouter) Patch(ae *env.AppEnv, rc *response.RequestContext, params posture_checks.PatchPostureCheckParams) {
	Patch(rc, func(id string, fields fields.UpdatedFields) error {
		check := MapPatchPostureCheckToModel(params.ID, params.PostureCheck)

		if fields.IsUpdated("operatingSystems") {
			fields.AddField(db.FieldPostureCheckOsType)
			fields.AddField(db.FieldPostureCheckOsVersions)
		}

		if fields.IsUpdated("process.hashes") {
			fields.AddField(db.FieldPostureCheckProcessHashes)
		}
		if fields.IsUpdated("process.path") {
			fields.AddField(db.FieldPostureCheckProcessPath)
		}

		if fields.IsUpdated("process.osType") {
			fields.AddField(db.FieldPostureCheckProcessOs)
		}

		if fields.IsUpdated("process.signerFingerprint") {
			fields.AddField(db.FieldPostureCheckProcessFingerprint)
		}

		if fields.IsUpdated("processes") {
			fields.AddField(db.FieldPostureCheckProcessMultiPath)
			fields.AddField(db.FieldPostureCheckProcessMultiOsType)
			fields.AddField(db.FieldPostureCheckProcessMultiSignerFingerprints)
			fields.AddField(db.FieldPostureCheckProcessMultiHashes)
		}

		err := ae.Managers.PostureCheck.Update(check, fields.FilterMaps("tags", "rule"), rc.NewChangeContext())
		if err == nil {
			r.addWarnings(ae, rc, id)
		}
		return err
	})
}

// addWarnings adds the warnings a write that left the posture check as it now is carries.
func (r *PostureCheckRouter) addWarnings(ae *env.AppEnv, rc *response.RequestContext, id string) {
	for _, warning := range ae.Managers.PostureCheck.ExternalCheckWarnings(id) {
		rc.AddWarning(warning)
	}
}
