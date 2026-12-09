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
	"net/http"

	"github.com/go-openapi/runtime/middleware"
	"github.com/openziti/edge-api/rest_management_api_server/operations/posture_provider"
	"github.com/openziti/edge-api/rest_model"
	"github.com/openziti/foundation/v2/stringz"
	"github.com/openziti/ziti/v2/controller/db"
	"github.com/openziti/ziti/v2/controller/env"
	"github.com/openziti/ziti/v2/controller/fields"
	"github.com/openziti/ziti/v2/controller/model"
	"github.com/openziti/ziti/v2/controller/models"
	"github.com/openziti/ziti/v2/controller/permissions"
	"github.com/openziti/ziti/v2/controller/response"
	"github.com/openziti/ziti/v2/controller/storage/boltz"
)

const permissionPostureProvider = "posture-provider"

func init() {
	r := NewPostureProviderRouter()
	env.AddRouter(r)
}

type PostureProviderRouter struct {
	BasePath string
}

func NewPostureProviderRouter() *PostureProviderRouter {
	return &PostureProviderRouter{
		BasePath: "/" + EntityNamePostureProvider,
	}
}

func (r *PostureProviderRouter) Register(ae *env.AppEnv) {
	ae.ManagementApi.PostureProviderListPostureProvidersHandler = posture_provider.ListPostureProvidersHandlerFunc(func(params posture_provider.ListPostureProvidersParams, _ interface{}) middleware.Responder {
		ae.InitPermissionsContext(params.HTTPRequest, permissions.Management, permissionPostureProvider, permissions.Read)
		return ae.IsAllowed(r.List, params.HTTPRequest, "", "", permissions.DefaultManagementAccess())
	})

	ae.ManagementApi.PostureProviderDetailPostureProviderHandler = posture_provider.DetailPostureProviderHandlerFunc(func(params posture_provider.DetailPostureProviderParams, _ interface{}) middleware.Responder {
		ae.InitPermissionsContext(params.HTTPRequest, permissions.Management, permissionPostureProvider, permissions.Read)
		return ae.IsAllowed(r.Detail, params.HTTPRequest, params.ID, "", permissions.DefaultManagementAccess())
	})

	ae.ManagementApi.PostureProviderCreatePostureProviderHandler = posture_provider.CreatePostureProviderHandlerFunc(func(params posture_provider.CreatePostureProviderParams, _ interface{}) middleware.Responder {
		ae.InitPermissionsContext(params.HTTPRequest, permissions.Management, permissionPostureProvider, permissions.Create)
		return ae.IsAllowed(func(ae *env.AppEnv, rc *response.RequestContext) { r.Create(ae, rc, params) }, params.HTTPRequest, "", "", permissions.DefaultManagementAccess())
	})

	ae.ManagementApi.PostureProviderUpdatePostureProviderHandler = posture_provider.UpdatePostureProviderHandlerFunc(func(params posture_provider.UpdatePostureProviderParams, _ interface{}) middleware.Responder {
		ae.InitPermissionsContext(params.HTTPRequest, permissions.Management, permissionPostureProvider, permissions.Update)
		return ae.IsAllowed(func(ae *env.AppEnv, rc *response.RequestContext) { r.Update(ae, rc, params) }, params.HTTPRequest, params.ID, "", permissions.DefaultManagementAccess())
	})

	ae.ManagementApi.PostureProviderPatchPostureProviderHandler = posture_provider.PatchPostureProviderHandlerFunc(func(params posture_provider.PatchPostureProviderParams, _ interface{}) middleware.Responder {
		ae.InitPermissionsContext(params.HTTPRequest, permissions.Management, permissionPostureProvider, permissions.Update)
		return ae.IsAllowed(func(ae *env.AppEnv, rc *response.RequestContext) { r.Patch(ae, rc, params) }, params.HTTPRequest, params.ID, "", permissions.DefaultManagementAccess())
	})

	ae.ManagementApi.PostureProviderDeletePostureProviderHandler = posture_provider.DeletePostureProviderHandlerFunc(func(params posture_provider.DeletePostureProviderParams, _ interface{}) middleware.Responder {
		ae.InitPermissionsContext(params.HTTPRequest, permissions.Management, permissionPostureProvider, permissions.Delete)
		return ae.IsAllowed(r.Delete, params.HTTPRequest, params.ID, "", permissions.DefaultManagementAccess())
	})

	ae.ManagementApi.PostureProviderListPostureProviderIdentityMappingsHandler = posture_provider.ListPostureProviderIdentityMappingsHandlerFunc(func(params posture_provider.ListPostureProviderIdentityMappingsParams, _ interface{}) middleware.Responder {
		ae.InitPermissionsContext(params.HTTPRequest, permissions.Management, permissionPostureProvider, permissions.Read)
		return ae.IsAllowed(func(ae *env.AppEnv, rc *response.RequestContext) { r.ListMappings(ae, rc, params) }, params.HTTPRequest, params.ID, "", permissions.DefaultManagementAccess())
	})

	ae.ManagementApi.PostureProviderSetPostureProviderIdentityMappingsHandler = posture_provider.SetPostureProviderIdentityMappingsHandlerFunc(func(params posture_provider.SetPostureProviderIdentityMappingsParams, _ interface{}) middleware.Responder {
		ae.InitPermissionsContext(params.HTTPRequest, permissions.Management, permissionPostureProvider, permissions.Update)
		return ae.IsAllowed(func(ae *env.AppEnv, rc *response.RequestContext) {
			Update(rc, func(id string) error {
				mappings, err := MapPostureProviderMappingsToModel(params.IdentityMappings)
				if err != nil {
					return err
				}
				return ae.Managers.PostureProvider.SetMappings(id, mappings, rc.NewChangeContext())
			})
		}, params.HTTPRequest, params.ID, "", permissions.DefaultManagementAccess())
	})

	ae.ManagementApi.PostureProviderAddPostureProviderIdentityMappingsHandler = posture_provider.AddPostureProviderIdentityMappingsHandlerFunc(func(params posture_provider.AddPostureProviderIdentityMappingsParams, _ interface{}) middleware.Responder {
		ae.InitPermissionsContext(params.HTTPRequest, permissions.Management, permissionPostureProvider, permissions.Update)
		return ae.IsAllowed(func(ae *env.AppEnv, rc *response.RequestContext) {
			Update(rc, func(id string) error {
				mappings, err := MapPostureProviderMappingsToModel(params.IdentityMappings)
				if err != nil {
					return err
				}
				return ae.Managers.PostureProvider.AddMappings(id, mappings, rc.NewChangeContext())
			})
		}, params.HTTPRequest, params.ID, "", permissions.DefaultManagementAccess())
	})

	ae.ManagementApi.PostureProviderRemovePostureProviderIdentityMappingsHandler = posture_provider.RemovePostureProviderIdentityMappingsHandlerFunc(func(params posture_provider.RemovePostureProviderIdentityMappingsParams, _ interface{}) middleware.Responder {
		ae.InitPermissionsContext(params.HTTPRequest, permissions.Management, permissionPostureProvider, permissions.Update)
		return ae.IsAllowed(func(ae *env.AppEnv, rc *response.RequestContext) {
			Update(rc, func(id string) error {
				var identityIds []string
				if params.IdentityMappings != nil {
					identityIds = params.IdentityMappings.IdentityIds
				}
				return ae.Managers.PostureProvider.RemoveMappings(id, identityIds, rc.NewChangeContext())
			})
		}, params.HTTPRequest, params.ID, "", permissions.DefaultManagementAccess())
	})
}

func (r *PostureProviderRouter) List(ae *env.AppEnv, rc *response.RequestContext) {
	ListWithHandler[*model.PostureProvider](ae, rc, ae.Managers.PostureProvider, MapPostureProviderToRestEntity)
}

func (r *PostureProviderRouter) Detail(ae *env.AppEnv, rc *response.RequestContext) {
	DetailWithHandler[*model.PostureProvider](ae, rc, ae.Managers.PostureProvider, MapPostureProviderToRestEntity)
}

func (r *PostureProviderRouter) Create(ae *env.AppEnv, rc *response.RequestContext, params posture_provider.CreatePostureProviderParams) {
	Create(rc, rc, PostureProviderLinkFactory, func() (string, error) {
		provider, err := MapCreatePostureProviderToModel(params.PostureProvider)
		if err != nil {
			return "", err
		}
		return MapCreate(ae.Managers.PostureProvider.Create, provider, rc)
	})
}

func (r *PostureProviderRouter) Update(ae *env.AppEnv, rc *response.RequestContext, params posture_provider.UpdatePostureProviderParams) {
	Update(rc, func(id string) error {
		provider, err := MapUpdatePostureProviderToModel(id, params.PostureProvider)
		if err != nil {
			return err
		}
		return ae.Managers.PostureProvider.Update(provider, nil, rc.NewChangeContext())
	})
}

func (r *PostureProviderRouter) Patch(ae *env.AppEnv, rc *response.RequestContext, params posture_provider.PatchPostureProviderParams) {
	Patch(rc, func(id string, patchFields fields.UpdatedFields) error {
		provider, err := MapPatchPostureProviderToModel(id, params.PostureProvider)
		if err != nil {
			return err
		}
		return ae.Managers.PostureProvider.Update(provider, patchFields.FilterMaps("tags", db.FieldPostureProviderConfig), rc.NewChangeContext())
	})
}

func (r *PostureProviderRouter) Delete(ae *env.AppEnv, rc *response.RequestContext) {
	DeleteWithHandler(rc, ae.Managers.PostureProvider)
}

func (r *PostureProviderRouter) ListMappings(ae *env.AppEnv, rc *response.RequestContext, params posture_provider.ListPostureProviderIdentityMappingsParams) {
	id, err := rc.GetEntityId()
	if err != nil {
		rc.RespondWithError(err)
		return
	}

	limit := int64(models.ListLimitDefault)
	if params.Limit != nil && *params.Limit > 0 {
		limit = min(*params.Limit, models.ListLimitMax)
	}
	offset := int64(models.ListOffsetDefault)
	if params.Offset != nil && *params.Offset > 0 {
		offset = min(*params.Offset, models.ListOffsetMax)
	}

	mappings, total, err := ae.Managers.PostureProvider.ListMappings(id, offset, limit,
		stringz.OrEmpty(params.IdentityID), stringz.OrEmpty(params.ExternalID))
	if err != nil {
		if boltz.IsErrNotFoundErr(err) {
			rc.RespondWithNotFoundWithCause(err)
		} else {
			rc.RespondWithError(err)
		}
		return
	}

	rc.Respond(&rest_model.ListPostureProviderIdentityMappingsEnvelope{
		Data: MapPostureProviderMappingsToRestModel(mappings),
		Meta: &rest_model.Meta{
			Pagination: &rest_model.Pagination{
				Limit:      &limit,
				Offset:     &offset,
				TotalCount: &total,
			},
		},
	}, http.StatusOK)
}
