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
	"github.com/go-openapi/errors"
	"github.com/go-openapi/runtime/middleware"
	"github.com/openziti/edge-api/rest_management_api_server/operations/config"
	"github.com/openziti/edge-api/rest_model"
	"github.com/openziti/foundation/v2/errorz"
	"github.com/openziti/ziti/v2/controller/changeset"
	"github.com/openziti/ziti/v2/controller/env"
	"github.com/openziti/ziti/v2/controller/fields"
	"github.com/openziti/ziti/v2/controller/model"
	"github.com/openziti/ziti/v2/controller/permissions"
	"github.com/openziti/ziti/v2/controller/response"
)

func init() {
	r := NewConfigRouter()
	env.AddRouter(r)
}

type ConfigRouter struct {
	BasePath string
}

func NewConfigRouter() *ConfigRouter {
	return &ConfigRouter{
		BasePath: "/" + EntityNameConfig,
	}
}

func (r *ConfigRouter) Register(ae *env.AppEnv) {
	r.registerChangeSet(ae)
	ae.ManagementApi.ConfigDeleteConfigHandler = config.DeleteConfigHandlerFunc(func(params config.DeleteConfigParams, _ interface{}) middleware.Responder {
		ae.InitPermissionsContext(params.HTTPRequest, permissions.Management, "config", permissions.Delete)
		return ae.IsAllowed(r.Delete, params.HTTPRequest, params.ID, "", permissions.DefaultManagementAccess())
	})

	ae.ManagementApi.ConfigDetailConfigHandler = config.DetailConfigHandlerFunc(func(params config.DetailConfigParams, _ interface{}) middleware.Responder {
		ae.InitPermissionsContext(params.HTTPRequest, permissions.Management, "config", permissions.Read)
		return ae.IsAllowed(r.Detail, params.HTTPRequest, params.ID, "", permissions.DefaultManagementAccess())
	})

	ae.ManagementApi.ConfigListConfigsHandler = config.ListConfigsHandlerFunc(func(params config.ListConfigsParams, _ interface{}) middleware.Responder {
		ae.InitPermissionsContext(params.HTTPRequest, permissions.Management, "config", permissions.Read)
		return ae.IsAllowed(r.List, params.HTTPRequest, "", "", permissions.DefaultManagementAccess())
	})

	ae.ManagementApi.ConfigUpdateConfigHandler = config.UpdateConfigHandlerFunc(func(params config.UpdateConfigParams, _ interface{}) middleware.Responder {
		ae.InitPermissionsContext(params.HTTPRequest, permissions.Management, "config", permissions.Update)
		return ae.IsAllowed(func(ae *env.AppEnv, rc *response.RequestContext) { r.Update(ae, rc, params) }, params.HTTPRequest, params.ID, "", permissions.DefaultManagementAccess())
	})

	ae.ManagementApi.ConfigCreateConfigHandler = config.CreateConfigHandlerFunc(func(params config.CreateConfigParams, _ interface{}) middleware.Responder {
		ae.InitPermissionsContext(params.HTTPRequest, permissions.Management, "config", permissions.Create)
		return ae.IsAllowed(func(ae *env.AppEnv, rc *response.RequestContext) { r.Create(ae, rc, params) }, params.HTTPRequest, "", "", permissions.DefaultManagementAccess())
	})

	ae.ManagementApi.ConfigPatchConfigHandler = config.PatchConfigHandlerFunc(func(params config.PatchConfigParams, _ interface{}) middleware.Responder {
		ae.InitPermissionsContext(params.HTTPRequest, permissions.Management, "config", permissions.Update)
		return ae.IsAllowed(func(ae *env.AppEnv, rc *response.RequestContext) { r.Patch(ae, rc, params) }, params.HTTPRequest, params.ID, "", permissions.DefaultManagementAccess())
	})

	//Additional Lists
	ae.ManagementApi.ConfigListConfigServicesHandler = config.ListConfigServicesHandlerFunc(func(params config.ListConfigServicesParams, _ interface{}) middleware.Responder {
		ae.InitPermissionsContext(params.HTTPRequest, permissions.Management, "service", permissions.Read)
		return ae.IsAllowed(r.ListServices, params.HTTPRequest, params.ID, "", permissions.DefaultManagementAccess())
	})
}

func (r *ConfigRouter) List(ae *env.AppEnv, rc *response.RequestContext) {
	ListWithHandler[*model.Config](ae, rc, ae.Managers.Config, MapConfigToRestEntity)
}

func (r *ConfigRouter) Detail(ae *env.AppEnv, rc *response.RequestContext) {
	DetailWithHandler[*model.Config](ae, rc, ae.Managers.Config, MapConfigToRestEntity)
}

func (r *ConfigRouter) Create(ae *env.AppEnv, rc *response.RequestContext, params config.CreateConfigParams) {
	if params.Config.Data == nil {
		ae.ManagementApi.ServeErrorFor("")(rc.ResponseWriter, rc.Request, errors.Required("data", "body", nil))
		return
	}

	Create(rc, rc, ConfigLinkFactory, func() (string, error) {
		entity, err := MapCreateConfigToModel(params.Config)
		if err != nil {
			return "", err
		}
		return MapCreate(ae.Managers.Config.Create, entity, rc)
	})
}

func (r *ConfigRouter) Delete(ae *env.AppEnv, rc *response.RequestContext) {
	DeleteWithHandler(rc, ae.Managers.Config)
}

func (r *ConfigRouter) Update(ae *env.AppEnv, rc *response.RequestContext, params config.UpdateConfigParams) {
	if params.Config.Data == nil {
		ae.ManagementApi.ServeErrorFor("")(rc.ResponseWriter, rc.Request, errors.Required("data", "body", nil))
		return
	}

	Update(rc, func(id string) error {
		model, err := MapUpdateConfigToModel(params.ID, params.Config)

		if err != nil {
			return err
		}

		return ae.Managers.Config.Update(model, nil, rc.NewChangeContext())
	})
}

func (r *ConfigRouter) Patch(ae *env.AppEnv, rc *response.RequestContext, params config.PatchConfigParams) {
	Patch(rc, func(id string, fields fields.UpdatedFields) error {
		model, err := MapPatchConfigToModel(params.ID, params.Config)

		if err != nil {
			return err
		}
		return ae.Managers.Config.Update(model, fields.FilterMaps("tags", "data"), rc.NewChangeContext())
	})
}

func (r *ConfigRouter) ListServices(ae *env.AppEnv, rc *response.RequestContext) {
	ListAssociationWithHandler[*model.Config, *model.ServiceDetail](ae, rc, ae.Managers.Config, ae.Managers.EdgeService.GetDetailLister(), GetServiceMapper(ae))
}

func (r *ConfigRouter) registerChangeSet(ae *env.AppEnv) {
	entityType := changeset.EntityType{Name: "config", Permission: "config", Path: EntityNameConfig}

	ae.ChangeSetRegistry.RegisterCreate(entityType, func(m *rest_model.ConfigCreate, res *changeset.Resolver) {
		res.Id("configTypeId", m.ConfigTypeID, "config-type")
	}, func(actor changeset.Actor, m *rest_model.ConfigCreate) (string, error) {
		if m.Data == nil {
			return "", errorz.NewCouldNotValidate(errors.Required("data", "body", nil))
		}
		entity, err := MapCreateConfigToModel(m)
		if err != nil {
			return "", err
		}
		if err = ae.Managers.Config.Create(entity, actor.ChangeContext()); err != nil {
			return "", err
		}
		return entity.Id, nil
	})

	ae.ChangeSetRegistry.RegisterUpdate(entityType, nil, func(actor changeset.Actor, id string, m *rest_model.ConfigUpdate) error {
		if m.Data == nil {
			return errorz.NewCouldNotValidate(errors.Required("data", "body", nil))
		}
		entity, err := MapUpdateConfigToModel(id, m)
		if err != nil {
			return err
		}
		return ae.Managers.Config.Update(entity, nil, actor.ChangeContext())
	})

	ae.ChangeSetRegistry.RegisterPatch(entityType, nil, func(actor changeset.Actor, id string, m *rest_model.ConfigPatch, updated fields.UpdatedFields) error {
		entity, err := MapPatchConfigToModel(id, m)
		if err != nil {
			return err
		}
		return ae.Managers.Config.Update(entity, updated.FilterMaps("tags", "data"), actor.ChangeContext())
	})

	ae.ChangeSetRegistry.RegisterDelete(entityType, ae.Managers.Config)
}
