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
	"github.com/openziti/edge-api/rest_management_api_server/operations/e2ee_mode"
	"github.com/openziti/ziti/v2/controller/env"
	"github.com/openziti/ziti/v2/controller/fields"
	"github.com/openziti/ziti/v2/controller/model"
	"github.com/openziti/ziti/v2/controller/permissions"
	"github.com/openziti/ziti/v2/controller/response"
)

func init() {
	r := NewE2EEModeRouter()
	env.AddRouter(r)
}

// E2EEModeRouter handles Management API routes for E2EE modes.
type E2EEModeRouter struct {
	BasePath string
}

// NewE2EEModeRouter creates a new E2EEModeRouter.
func NewE2EEModeRouter() *E2EEModeRouter {
	return &E2EEModeRouter{
		BasePath: "/" + EntityNameE2EEModes,
	}
}

func (r *E2EEModeRouter) Register(ae *env.AppEnv) {
	ae.ManagementApi.E2eeModeListE2eeModesHandler = e2ee_mode.ListE2eeModesHandlerFunc(func(params e2ee_mode.ListE2eeModesParams, _ interface{}) middleware.Responder {
		ae.InitPermissionsContext(params.HTTPRequest, permissions.Management, "e2ee-mode", permissions.Read)
		return ae.IsAllowed(r.List, params.HTTPRequest, "", "", permissions.DefaultManagementAccess())
	})

	ae.ManagementApi.E2eeModeDetailE2eeModeHandler = e2ee_mode.DetailE2eeModeHandlerFunc(func(params e2ee_mode.DetailE2eeModeParams, _ interface{}) middleware.Responder {
		ae.InitPermissionsContext(params.HTTPRequest, permissions.Management, "e2ee-mode", permissions.Read)
		return ae.IsAllowed(r.Detail, params.HTTPRequest, params.ID, "", permissions.DefaultManagementAccess())
	})

	ae.ManagementApi.E2eeModeCreateE2eeModeHandler = e2ee_mode.CreateE2eeModeHandlerFunc(func(params e2ee_mode.CreateE2eeModeParams, _ interface{}) middleware.Responder {
		ae.InitPermissionsContext(params.HTTPRequest, permissions.Management, "e2ee-mode", permissions.Create)
		return ae.IsAllowed(func(ae *env.AppEnv, rc *response.RequestContext) { r.Create(ae, rc, params) }, params.HTTPRequest, "", "", permissions.DefaultManagementAccess())
	})

	ae.ManagementApi.E2eeModeUpdateE2eeModeHandler = e2ee_mode.UpdateE2eeModeHandlerFunc(func(params e2ee_mode.UpdateE2eeModeParams, _ interface{}) middleware.Responder {
		ae.InitPermissionsContext(params.HTTPRequest, permissions.Management, "e2ee-mode", permissions.Update)
		return ae.IsAllowed(func(ae *env.AppEnv, rc *response.RequestContext) { r.Update(ae, rc, params) }, params.HTTPRequest, params.ID, "", permissions.DefaultManagementAccess())
	})

	ae.ManagementApi.E2eeModePatchE2eeModeHandler = e2ee_mode.PatchE2eeModeHandlerFunc(func(params e2ee_mode.PatchE2eeModeParams, _ interface{}) middleware.Responder {
		ae.InitPermissionsContext(params.HTTPRequest, permissions.Management, "e2ee-mode", permissions.Update)
		return ae.IsAllowed(func(ae *env.AppEnv, rc *response.RequestContext) { r.Patch(ae, rc, params) }, params.HTTPRequest, params.ID, "", permissions.DefaultManagementAccess())
	})

	ae.ManagementApi.E2eeModeDeleteE2eeModeHandler = e2ee_mode.DeleteE2eeModeHandlerFunc(func(params e2ee_mode.DeleteE2eeModeParams, _ interface{}) middleware.Responder {
		ae.InitPermissionsContext(params.HTTPRequest, permissions.Management, "e2ee-mode", permissions.Delete)
		return ae.IsAllowed(r.Delete, params.HTTPRequest, params.ID, "", permissions.DefaultManagementAccess())
	})
}

// List handles GET /e2ee-modes.
func (r *E2EEModeRouter) List(ae *env.AppEnv, rc *response.RequestContext) {
	ListWithHandler[*model.E2EEMode](ae, rc, ae.Managers.E2EEMode, MapE2EEModeToRestEntity)
}

// Detail handles GET /e2ee-modes/{id}.
func (r *E2EEModeRouter) Detail(ae *env.AppEnv, rc *response.RequestContext) {
	DetailWithHandler[*model.E2EEMode](ae, rc, ae.Managers.E2EEMode, MapE2EEModeToRestEntity)
}

// Create handles POST /e2ee-modes.
func (r *E2EEModeRouter) Create(ae *env.AppEnv, rc *response.RequestContext, params e2ee_mode.CreateE2eeModeParams) {
	Create(rc, rc, E2EEModeLinkFactory, func() (string, error) {
		return MapCreate(ae.Managers.E2EEMode.Create, MapCreateE2EEModeToModel(params.E2eeMode), rc)
	})
}

// Update handles PUT /e2ee-modes/{id}. It replaces the description and tags.
func (r *E2EEModeRouter) Update(ae *env.AppEnv, rc *response.RequestContext, params e2ee_mode.UpdateE2eeModeParams) {
	Update(rc, func(id string) error {
		return ae.Managers.E2EEMode.Update(MapUpdateE2EEModeToModel(params.ID, params.E2eeMode), nil, rc.NewChangeContext())
	})
}

// Patch handles PATCH /e2ee-modes/{id}. It changes the description or tags the request holds.
func (r *E2EEModeRouter) Patch(ae *env.AppEnv, rc *response.RequestContext, params e2ee_mode.PatchE2eeModeParams) {
	Patch(rc, func(id string, fields fields.UpdatedFields) error {
		return ae.Managers.E2EEMode.Update(MapPatchE2EEModeToModel(params.ID, params.E2eeMode), fields.FilterMaps("tags"), rc.NewChangeContext())
	})
}

// Delete handles DELETE /e2ee-modes/{id}.
func (r *E2EEModeRouter) Delete(ae *env.AppEnv, rc *response.RequestContext) {
	DeleteWithHandler(rc, ae.Managers.E2EEMode)
}
