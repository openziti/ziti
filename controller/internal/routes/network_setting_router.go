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
	"github.com/openziti/edge-api/rest_management_api_server/operations/network_setting"
	"github.com/openziti/foundation/v2/errorz"
	"github.com/openziti/ziti/v2/common/netsettings"
	"github.com/openziti/ziti/v2/controller/env"
	"github.com/openziti/ziti/v2/controller/model"
	"github.com/openziti/ziti/v2/controller/permissions"
	"github.com/openziti/ziti/v2/controller/response"
)

func init() {
	r := NewNetworkSettingRouter()
	env.AddRouter(r)
}

// NetworkSettingRouter handles Management API routes for Network Settings.
type NetworkSettingRouter struct {
	BasePath string
}

// NewNetworkSettingRouter creates a new NetworkSettingRouter.
func NewNetworkSettingRouter() *NetworkSettingRouter {
	return &NetworkSettingRouter{
		BasePath: "/" + EntityNameNetworkSettings,
	}
}

func (r *NetworkSettingRouter) Register(ae *env.AppEnv) {
	ae.ManagementApi.NetworkSettingListNetworkSettingsHandler = network_setting.ListNetworkSettingsHandlerFunc(func(params network_setting.ListNetworkSettingsParams, _ interface{}) middleware.Responder {
		ae.InitPermissionsContext(params.HTTPRequest, permissions.Management, "network-setting", permissions.Read)
		return ae.IsAllowed(r.List, params.HTTPRequest, "", "", permissions.DefaultManagementAccess())
	})

	ae.ManagementApi.NetworkSettingDetailNetworkSettingHandler = network_setting.DetailNetworkSettingHandlerFunc(func(params network_setting.DetailNetworkSettingParams, _ interface{}) middleware.Responder {
		ae.InitPermissionsContext(params.HTTPRequest, permissions.Management, "network-setting", permissions.Read)
		return ae.IsAllowed(r.Detail, params.HTTPRequest, params.Path, "", permissions.DefaultManagementAccess())
	})

	ae.ManagementApi.NetworkSettingUpdateNetworkSettingHandler = network_setting.UpdateNetworkSettingHandlerFunc(func(params network_setting.UpdateNetworkSettingParams, _ interface{}) middleware.Responder {
		ae.InitPermissionsContext(params.HTTPRequest, permissions.Management, "network-setting", permissions.Update)
		return ae.IsAllowed(func(ae *env.AppEnv, rc *response.RequestContext) { r.Update(ae, rc, params) }, params.HTTPRequest, params.Path, "", permissions.DefaultManagementAccess())
	})

	ae.ManagementApi.NetworkSettingPatchNetworkSettingsHandler = network_setting.PatchNetworkSettingsHandlerFunc(func(params network_setting.PatchNetworkSettingsParams, _ interface{}) middleware.Responder {
		ae.InitPermissionsContext(params.HTTPRequest, permissions.Management, "network-setting", permissions.Update)
		return ae.IsAllowed(func(ae *env.AppEnv, rc *response.RequestContext) { r.PatchAll(ae, rc, params) }, params.HTTPRequest, "", "", permissions.DefaultManagementAccess())
	})

	ae.ManagementApi.NetworkSettingDeleteNetworkSettingHandler = network_setting.DeleteNetworkSettingHandlerFunc(func(params network_setting.DeleteNetworkSettingParams, _ interface{}) middleware.Responder {
		ae.InitPermissionsContext(params.HTTPRequest, permissions.Management, "network-setting", permissions.Delete)
		return ae.IsAllowed(r.Delete, params.HTTPRequest, params.Path, "", permissions.DefaultManagementAccess())
	})
}

// List handles GET /network-settings. It returns every registered path with the value in effect,
// plus any stored value whose path is not registered.
func (r *NetworkSettingRouter) List(ae *env.AppEnv, rc *response.RequestContext) {
	ListWithHandler[*model.NetworkSettingDetail](ae, rc, ae.Managers.NetworkSetting.Details(), MapNetworkSettingDetailToRestEntity)
}

// Detail handles GET /network-settings/{path}. A path that is not registered is not found.
func (r *NetworkSettingRouter) Detail(ae *env.AppEnv, rc *response.RequestContext) {
	Detail(rc, func(rc *response.RequestContext, path string) (interface{}, error) {
		detail, err := ae.Managers.NetworkSetting.Detail(path)
		if err != nil {
			return nil, err
		}
		return MapNetworkSettingDetailToRestModel(detail), nil
	})
}

// Update handles PUT /network-settings/{path}. It converts the submitted JSON value to the type
// the registry holds for the path and stores it.
func (r *NetworkSettingRouter) Update(ae *env.AppEnv, rc *response.RequestContext, params network_setting.UpdateNetworkSettingParams) {
	Update(rc, func(path string) error {
		if netsettings.Lookup(path) == nil {
			return errorz.NewNotFound()
		}
		value, err := networkSettingValueFromRest(path, params.NetworkSetting.Value)
		if err != nil {
			return err
		}
		return ae.Managers.NetworkSetting.Set(path, value, TagsOrDefault(params.NetworkSetting.Tags), rc.NewChangeContext())
	})
}

// PatchAll handles PATCH /network-settings. It converts each submitted JSON value to the type the
// registry holds for its path and stores all of them in one command.
func (r *NetworkSettingRouter) PatchAll(ae *env.AppEnv, rc *response.RequestContext, params network_setting.PatchNetworkSettingsParams) {
	values := map[string]netsettings.Value{}
	for path, raw := range params.NetworkSettings {
		value, err := networkSettingValueFromRest(path, raw)
		if err != nil {
			rc.RespondWithError(err)
			return
		}
		values[path] = value
	}

	if err := ae.Managers.NetworkSetting.SetBatch(values, rc.NewChangeContext()); err != nil {
		rc.RespondWithError(err)
		return
	}
	rc.RespondWithEmptyOk()
}

// Delete handles DELETE /network-settings/{path}. It removes the stored value, which returns the
// path to its default.
func (r *NetworkSettingRouter) Delete(ae *env.AppEnv, rc *response.RequestContext) {
	DeleteWithHandler(rc, ae.Managers.NetworkSetting)
}
