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
	"github.com/openziti/edge-api/rest_management_api_server/operations/service_policy"
	"github.com/openziti/edge-api/rest_model"
	"github.com/openziti/ziti/v2/controller/changeset"
	"github.com/openziti/ziti/v2/controller/env"
	"github.com/openziti/ziti/v2/controller/fields"
	"github.com/openziti/ziti/v2/controller/model"
	"github.com/openziti/ziti/v2/controller/permissions"
	"github.com/openziti/ziti/v2/controller/response"
)

func init() {
	r := NewServicePolicyRouter()
	env.AddRouter(r)
}

type ServicePolicyRouter struct {
	BasePath string
}

func NewServicePolicyRouter() *ServicePolicyRouter {
	return &ServicePolicyRouter{
		BasePath: "/" + EntityNameServicePolicy,
	}
}

func (r *ServicePolicyRouter) Register(ae *env.AppEnv) {
	r.registerChangeSet(ae)
	//CRUD
	ae.ManagementApi.ServicePolicyDeleteServicePolicyHandler = service_policy.DeleteServicePolicyHandlerFunc(func(params service_policy.DeleteServicePolicyParams, _ interface{}) middleware.Responder {
		ae.InitPermissionsContext(params.HTTPRequest, permissions.Management, "service-policy", permissions.Delete)
		return ae.IsAllowed(r.Delete, params.HTTPRequest, params.ID, "", permissions.DefaultManagementAccess())
	})

	ae.ManagementApi.ServicePolicyDetailServicePolicyHandler = service_policy.DetailServicePolicyHandlerFunc(func(params service_policy.DetailServicePolicyParams, _ interface{}) middleware.Responder {
		ae.InitPermissionsContext(params.HTTPRequest, permissions.Management, "service-policy", permissions.Read)
		return ae.IsAllowed(r.Detail, params.HTTPRequest, params.ID, "", permissions.DefaultManagementAccess())
	})

	ae.ManagementApi.ServicePolicyListServicePoliciesHandler = service_policy.ListServicePoliciesHandlerFunc(func(params service_policy.ListServicePoliciesParams, _ interface{}) middleware.Responder {
		ae.InitPermissionsContext(params.HTTPRequest, permissions.Management, "service-policy", permissions.Read)
		return ae.IsAllowed(r.List, params.HTTPRequest, "", "", permissions.DefaultManagementAccess())
	})

	ae.ManagementApi.ServicePolicyUpdateServicePolicyHandler = service_policy.UpdateServicePolicyHandlerFunc(func(params service_policy.UpdateServicePolicyParams, _ interface{}) middleware.Responder {
		ae.InitPermissionsContext(params.HTTPRequest, permissions.Management, "service-policy", permissions.Update)
		return ae.IsAllowed(func(ae *env.AppEnv, rc *response.RequestContext) { r.Update(ae, rc, params) }, params.HTTPRequest, params.ID, "", permissions.DefaultManagementAccess())
	})

	ae.ManagementApi.ServicePolicyCreateServicePolicyHandler = service_policy.CreateServicePolicyHandlerFunc(func(params service_policy.CreateServicePolicyParams, _ interface{}) middleware.Responder {
		ae.InitPermissionsContext(params.HTTPRequest, permissions.Management, "service-policy", permissions.Create)
		return ae.IsAllowed(func(ae *env.AppEnv, rc *response.RequestContext) { r.Create(ae, rc, params) }, params.HTTPRequest, "", "", permissions.DefaultManagementAccess())
	})

	ae.ManagementApi.ServicePolicyPatchServicePolicyHandler = service_policy.PatchServicePolicyHandlerFunc(func(params service_policy.PatchServicePolicyParams, _ interface{}) middleware.Responder {
		ae.InitPermissionsContext(params.HTTPRequest, permissions.Management, "service-policy", permissions.Update)
		return ae.IsAllowed(func(ae *env.AppEnv, rc *response.RequestContext) { r.Patch(ae, rc, params) }, params.HTTPRequest, params.ID, "", permissions.DefaultManagementAccess())
	})

	//Additional Lists
	ae.ManagementApi.ServicePolicyListServicePolicyServicesHandler = service_policy.ListServicePolicyServicesHandlerFunc(func(params service_policy.ListServicePolicyServicesParams, _ interface{}) middleware.Responder {
		ae.InitPermissionsContext(params.HTTPRequest, permissions.Management, "service", permissions.Read)
		return ae.IsAllowed(r.ListServices, params.HTTPRequest, params.ID, "", permissions.DefaultManagementAccess())
	})

	ae.ManagementApi.ServicePolicyListServicePolicyIdentitiesHandler = service_policy.ListServicePolicyIdentitiesHandlerFunc(func(params service_policy.ListServicePolicyIdentitiesParams, _ interface{}) middleware.Responder {
		ae.InitPermissionsContext(params.HTTPRequest, permissions.Management, "identity", permissions.Read)
		return ae.IsAllowed(r.ListIdentities, params.HTTPRequest, params.ID, "", permissions.DefaultManagementAccess())
	})

	ae.ManagementApi.ServicePolicyListServicePolicyPostureChecksHandler = service_policy.ListServicePolicyPostureChecksHandlerFunc(func(params service_policy.ListServicePolicyPostureChecksParams, _ interface{}) middleware.Responder {
		ae.InitPermissionsContext(params.HTTPRequest, permissions.Management, "posture-check", permissions.Read)
		return ae.IsAllowed(r.ListPostureChecks, params.HTTPRequest, params.ID, "", permissions.DefaultManagementAccess())
	})
}

func (r *ServicePolicyRouter) List(ae *env.AppEnv, rc *response.RequestContext) {
	ListWithHandler[*model.ServicePolicy](ae, rc, ae.Managers.ServicePolicy, MapServicePolicyToRestEntity)
}

func (r *ServicePolicyRouter) Detail(ae *env.AppEnv, rc *response.RequestContext) {
	DetailWithHandler[*model.ServicePolicy](ae, rc, ae.Managers.ServicePolicy, MapServicePolicyToRestEntity)
}

func (r *ServicePolicyRouter) Create(ae *env.AppEnv, rc *response.RequestContext, params service_policy.CreateServicePolicyParams) {
	Create(rc, rc, ServicePolicyLinkFactory, func() (string, error) {
		return MapCreate(ae.Managers.ServicePolicy.Create, MapCreateServicePolicyToModel(params.Policy), rc)
	})
}

func (r *ServicePolicyRouter) Delete(ae *env.AppEnv, rc *response.RequestContext) {
	DeleteWithHandler(rc, ae.Managers.ServicePolicy)
}

func (r *ServicePolicyRouter) Update(ae *env.AppEnv, rc *response.RequestContext, params service_policy.UpdateServicePolicyParams) {
	Update(rc, func(id string) error {
		return ae.Managers.ServicePolicy.Update(MapUpdateServicePolicyToModel(params.ID, params.Policy), nil, rc.NewChangeContext())
	})
}

func (r *ServicePolicyRouter) Patch(ae *env.AppEnv, rc *response.RequestContext, params service_policy.PatchServicePolicyParams) {
	Patch(rc, func(id string, fields fields.UpdatedFields) error {
		return ae.Managers.ServicePolicy.Update(MapPatchServicePolicyToModel(params.ID, params.Policy), fields.FilterMaps("tags"), rc.NewChangeContext())
	})
}

func (r *ServicePolicyRouter) ListServices(ae *env.AppEnv, rc *response.RequestContext) {
	ListAssociationWithHandler[*model.ServicePolicy, *model.ServiceDetail](ae, rc, ae.Managers.ServicePolicy, ae.Managers.EdgeService.GetDetailLister(), GetServiceMapper(ae))
}

func (r *ServicePolicyRouter) ListIdentities(ae *env.AppEnv, rc *response.RequestContext) {
	ListAssociationWithHandler[*model.ServicePolicy, *model.Identity](ae, rc, ae.Managers.ServicePolicy, ae.Managers.Identity, MapIdentityToRestEntity)
}

func (r *ServicePolicyRouter) ListPostureChecks(ae *env.AppEnv, rc *response.RequestContext) {
	ListAssociationWithHandler[*model.ServicePolicy, *model.PostureCheck](ae, rc, ae.Managers.ServicePolicy, ae.Managers.PostureCheck, MapPostureCheckToRestEntity)
}

func (r *ServicePolicyRouter) registerChangeSet(ae *env.AppEnv) {
	entityType := changeset.EntityType{Name: "service-policy", Permission: "service-policy", Path: EntityNameServicePolicy}

	ae.ChangeSetRegistry.RegisterCreate(entityType, func(m *rest_model.ServicePolicyCreate, res *changeset.Resolver) {
		res.Roles("identityRoles", m.IdentityRoles, "identity")
		res.Roles("serviceRoles", m.ServiceRoles, "service")
		res.Roles("postureCheckRoles", m.PostureCheckRoles, "posture-check")
	}, func(actor changeset.Actor, m *rest_model.ServicePolicyCreate) (string, error) {
		entity := MapCreateServicePolicyToModel(m)
		if err := ae.Managers.ServicePolicy.Create(entity, actor.ChangeContext()); err != nil {
			return "", err
		}
		return entity.Id, nil
	})

	ae.ChangeSetRegistry.RegisterUpdate(entityType, func(m *rest_model.ServicePolicyUpdate, res *changeset.Resolver) {
		res.Roles("identityRoles", m.IdentityRoles, "identity")
		res.Roles("serviceRoles", m.ServiceRoles, "service")
		res.Roles("postureCheckRoles", m.PostureCheckRoles, "posture-check")
	}, func(actor changeset.Actor, id string, m *rest_model.ServicePolicyUpdate) error {
		return ae.Managers.ServicePolicy.Update(MapUpdateServicePolicyToModel(id, m), nil, actor.ChangeContext())
	})

	ae.ChangeSetRegistry.RegisterPatch(entityType, func(m *rest_model.ServicePolicyPatch, res *changeset.Resolver) {
		res.Roles("identityRoles", m.IdentityRoles, "identity")
		res.Roles("serviceRoles", m.ServiceRoles, "service")
		res.Roles("postureCheckRoles", m.PostureCheckRoles, "posture-check")
	}, func(actor changeset.Actor, id string, m *rest_model.ServicePolicyPatch, updated fields.UpdatedFields) error {
		return ae.Managers.ServicePolicy.Update(MapPatchServicePolicyToModel(id, m), updated.FilterMaps("tags"), actor.ChangeContext())
	})

	ae.ChangeSetRegistry.RegisterDelete(entityType, ae.Managers.ServicePolicy)
}
