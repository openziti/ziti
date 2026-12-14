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
	"sort"

	"github.com/go-openapi/runtime/middleware"
	"github.com/openziti/edge-api/rest_management_api_server/operations/edge_router"
	"github.com/openziti/edge-api/rest_model"
	"github.com/openziti/ziti/v2/common/capabilities"
	"github.com/openziti/ziti/v2/controller/apierror"
	"github.com/openziti/ziti/v2/controller/changeset"
	"github.com/openziti/ziti/v2/controller/db"
	"github.com/openziti/ziti/v2/controller/env"
	"github.com/openziti/ziti/v2/controller/fields"
	"github.com/openziti/ziti/v2/controller/model"
	"github.com/openziti/ziti/v2/controller/models"
	"github.com/openziti/ziti/v2/controller/permissions"
	"github.com/openziti/ziti/v2/controller/response"
	"github.com/openziti/ziti/v2/controller/storage/ast"
	"github.com/openziti/ziti/v2/controller/storage/boltz"
)

func init() {
	r := NewEdgeRouterRouter()
	env.AddRouter(r)
}

type EdgeRouterRouter struct {
	BasePath string
}

func NewEdgeRouterRouter() *EdgeRouterRouter {
	return &EdgeRouterRouter{
		BasePath: "/" + EntityNameEdgeRouter,
	}
}

func (r *EdgeRouterRouter) Register(ae *env.AppEnv) {
	r.registerChangeSet(ae)
	//CRUD
	ae.ManagementApi.EdgeRouterDeleteEdgeRouterHandler = edge_router.DeleteEdgeRouterHandlerFunc(func(params edge_router.DeleteEdgeRouterParams, _ interface{}) middleware.Responder {
		ae.InitPermissionsContext(params.HTTPRequest, permissions.Management, "router", permissions.Delete)
		return ae.IsAllowed(r.Delete, params.HTTPRequest, params.ID, "", permissions.DefaultManagementAccess())
	})

	ae.ManagementApi.EdgeRouterDetailEdgeRouterHandler = edge_router.DetailEdgeRouterHandlerFunc(func(params edge_router.DetailEdgeRouterParams, _ interface{}) middleware.Responder {
		ae.InitPermissionsContext(params.HTTPRequest, permissions.Management, "router", permissions.Read)
		return ae.IsAllowed(r.Detail, params.HTTPRequest, params.ID, "", permissions.DefaultManagementAccess())
	})

	ae.ManagementApi.EdgeRouterListEdgeRoutersHandler = edge_router.ListEdgeRoutersHandlerFunc(func(params edge_router.ListEdgeRoutersParams, _ interface{}) middleware.Responder {
		ae.InitPermissionsContext(params.HTTPRequest, permissions.Management, "router", permissions.Read)
		return ae.IsAllowed(r.List, params.HTTPRequest, "", "", permissions.DefaultManagementAccess())
	})

	ae.ManagementApi.EdgeRouterUpdateEdgeRouterHandler = edge_router.UpdateEdgeRouterHandlerFunc(func(params edge_router.UpdateEdgeRouterParams, _ interface{}) middleware.Responder {
		ae.InitPermissionsContext(params.HTTPRequest, permissions.Management, "router", permissions.Update)
		return ae.IsAllowed(func(ae *env.AppEnv, rc *response.RequestContext) { r.Update(ae, rc, params) }, params.HTTPRequest, params.ID, "", permissions.DefaultManagementAccess())
	})

	ae.ManagementApi.EdgeRouterCreateEdgeRouterHandler = edge_router.CreateEdgeRouterHandlerFunc(func(params edge_router.CreateEdgeRouterParams, _ interface{}) middleware.Responder {
		ae.InitPermissionsContext(params.HTTPRequest, permissions.Management, "router", permissions.Create)
		return ae.IsAllowed(func(ae *env.AppEnv, rc *response.RequestContext) { r.Create(ae, rc, params) }, params.HTTPRequest, "", "", permissions.DefaultManagementAccess())
	})

	ae.ManagementApi.EdgeRouterPatchEdgeRouterHandler = edge_router.PatchEdgeRouterHandlerFunc(func(params edge_router.PatchEdgeRouterParams, _ interface{}) middleware.Responder {
		ae.InitPermissionsContext(params.HTTPRequest, permissions.Management, "router", permissions.Update)
		return ae.IsAllowed(func(ae *env.AppEnv, rc *response.RequestContext) { r.Patch(ae, rc, params) }, params.HTTPRequest, params.ID, "", permissions.DefaultManagementAccess())
	})

	//special actions
	ae.ManagementApi.EdgeRouterReEnrollEdgeRouterHandler = edge_router.ReEnrollEdgeRouterHandlerFunc(func(params edge_router.ReEnrollEdgeRouterParams, _ interface{}) middleware.Responder {
		ae.InitPermissionsContext(params.HTTPRequest, permissions.Management, "router", permissions.Update)
		return ae.IsAllowed(r.ReEnroll, params.HTTPRequest, params.ID, "", permissions.DefaultManagementAccess())
	})

	// additional lists
	ae.ManagementApi.EdgeRouterListEdgeRouterEdgeRouterPoliciesHandler = edge_router.ListEdgeRouterEdgeRouterPoliciesHandlerFunc(func(params edge_router.ListEdgeRouterEdgeRouterPoliciesParams, _ interface{}) middleware.Responder {
		ae.InitPermissionsContext(params.HTTPRequest, permissions.Management, "edge-router-policy", permissions.Read)
		return ae.IsAllowed(r.listEdgeRouterPolicies, params.HTTPRequest, params.ID, "", permissions.DefaultManagementAccess())
	})

	ae.ManagementApi.EdgeRouterListEdgeRouterServiceEdgeRouterPoliciesHandler = edge_router.ListEdgeRouterServiceEdgeRouterPoliciesHandlerFunc(func(params edge_router.ListEdgeRouterServiceEdgeRouterPoliciesParams, _ interface{}) middleware.Responder {
		ae.InitPermissionsContext(params.HTTPRequest, permissions.Management, "service-edge-router-policy", permissions.Read)
		return ae.IsAllowed(r.listServiceEdgeRouterPolicies, params.HTTPRequest, params.ID, "", permissions.DefaultManagementAccess())
	})

	ae.ManagementApi.EdgeRouterListEdgeRouterIdentitiesHandler = edge_router.ListEdgeRouterIdentitiesHandlerFunc(func(params edge_router.ListEdgeRouterIdentitiesParams, _ interface{}) middleware.Responder {
		ae.InitPermissionsContext(params.HTTPRequest, permissions.Management, "identity", permissions.Read)
		return ae.IsAllowed(r.listIdentities, params.HTTPRequest, params.ID, "", permissions.DefaultManagementAccess())
	})

	ae.ManagementApi.EdgeRouterListEdgeRouterServicesHandler = edge_router.ListEdgeRouterServicesHandlerFunc(func(params edge_router.ListEdgeRouterServicesParams, _ interface{}) middleware.Responder {
		ae.InitPermissionsContext(params.HTTPRequest, permissions.Management, "service", permissions.Read)
		return ae.IsAllowed(r.listServices, params.HTTPRequest, params.ID, "", permissions.DefaultManagementAccess())
	})
}

func (r *EdgeRouterRouter) List(ae *env.AppEnv, rc *response.RequestContext) {
	roleFilters := rc.Request.URL.Query()["roleFilter"]
	roleSemantic := rc.Request.URL.Query().Get("roleSemantic")

	if len(roleFilters) > 0 {
		ListWithQueryF[*model.EdgeRouter](ae, rc, ae.Managers.EdgeRouter, MapEdgeRouterToRestEntity, func(query ast.Query) (*models.EntityListResult[*model.EdgeRouter], error) {
			cursorProvider, err := ae.GetStores().EdgeRouter.GetRoleAttributesCursorProvider(roleFilters, roleSemantic)
			if err != nil {
				return nil, err
			}
			return ae.Managers.EdgeRouter.BasePreparedListIndexed(cursorProvider, query)
		})
	} else {
		ListWithHandler[*model.EdgeRouter](ae, rc, ae.Managers.EdgeRouter, MapEdgeRouterToRestEntity)
	}
}

func (r *EdgeRouterRouter) Detail(ae *env.AppEnv, rc *response.RequestContext) {
	DetailWithHandler[*model.EdgeRouter](ae, rc, ae.Managers.EdgeRouter, MapEdgeRouterToRestEntity)
}

func (r *EdgeRouterRouter) Create(ae *env.AppEnv, rc *response.RequestContext, params edge_router.CreateEdgeRouterParams) {
	Create(rc, rc, EdgeRouterLinkFactory, func() (string, error) {
		return MapCreate(ae.Managers.EdgeRouter.Create, MapCreateEdgeRouterToModel(params.EdgeRouter), rc)
	})
}

func (r *EdgeRouterRouter) Delete(ae *env.AppEnv, rc *response.RequestContext) {
	DeleteWithHandler(rc, ae.Managers.EdgeRouter)
}

func (r *EdgeRouterRouter) Update(ae *env.AppEnv, rc *response.RequestContext, params edge_router.UpdateEdgeRouterParams) {
	Update(rc, func(id string) error {
		return ae.Managers.EdgeRouter.Update(MapUpdateEdgeRouterToModel(params.ID, params.EdgeRouter), false, nil, rc.NewChangeContext())
	})
}

func (r *EdgeRouterRouter) Patch(ae *env.AppEnv, rc *response.RequestContext, params edge_router.PatchEdgeRouterParams) {
	Patch(rc, func(id string, fields fields.UpdatedFields) error {
		fieldChecker := fields.FilterMaps(boltz.FieldTags, db.FieldEdgeRouterAppData, db.FieldRouterCtrlChanListeners)
		return ae.Managers.EdgeRouter.Update(MapPatchEdgeRouterToModel(params.ID, params.EdgeRouter), false, fieldChecker, rc.NewChangeContext())
	})
}

func (r *EdgeRouterRouter) listServiceEdgeRouterPolicies(ae *env.AppEnv, rc *response.RequestContext) {
	ListAssociationWithHandler[*model.EdgeRouter, *model.ServiceEdgeRouterPolicy](ae, rc, ae.Managers.EdgeRouter, ae.Managers.ServiceEdgeRouterPolicy, MapServiceEdgeRouterPolicyToRestEntity)
}

func (r *EdgeRouterRouter) listEdgeRouterPolicies(ae *env.AppEnv, rc *response.RequestContext) {
	ListAssociationWithHandler[*model.EdgeRouter, *model.EdgeRouterPolicy](ae, rc, ae.Managers.EdgeRouter, ae.Managers.EdgeRouterPolicy, MapEdgeRouterPolicyToRestEntity)
}

func (r *EdgeRouterRouter) listIdentities(ae *env.AppEnv, rc *response.RequestContext) {
	filterTemplate := `not isEmpty(from edgeRouterPolicies where anyOf(routers) = "%v")`
	ListAssociationsWithFilter[*model.Identity](ae, rc, filterTemplate, ae.Managers.Identity, MapIdentityToRestEntity)
}

func (r *EdgeRouterRouter) listServices(ae *env.AppEnv, rc *response.RequestContext) {
	filterTemplate := `not isEmpty(from serviceEdgeRouterPolicies where anyOf(routers) = "%v")`
	ListAssociationsWithFilter[*model.ServiceDetail](ae, rc, filterTemplate, ae.Managers.EdgeService.GetDetailLister(), GetServiceMapper(ae))
}

func (r *EdgeRouterRouter) ReEnroll(ae *env.AppEnv, rc *response.RequestContext) {
	id, _ := rc.GetEntityId()

	var router *model.EdgeRouter
	var err error

	if router, err = ae.GetManagers().EdgeRouter.Read(id); err != nil {
		rc.RespondWithError(err)
		return
	}

	if router == nil {
		rc.RespondWithNotFound()
		return
	}

	if err := ae.GetManagers().EdgeRouter.ReEnroll(router, rc.NewChangeContext()); err != nil {
		rc.RespondWithApiError(apierror.NewEdgeRouterFailedReEnrollment(err))
		return
	}

	rc.RespondWithEmptyOk()
}

// routerCapabilityBitNames maps capability bit positions (see common/capabilities) to their
// edge-api enum value. Bits set in the mask but absent here are omitted from the rendered string
// list; the raw mask is exposed alongside it for diagnosing capabilities this controller does not
// yet know.
var routerCapabilityBitNames = map[capabilities.RouterCapability]rest_model.RouterCapabilities{
	capabilities.RouterMultiChannel:         rest_model.RouterCapabilitiesMULTICHANNEL,
	capabilities.RouterConnectV2:            rest_model.RouterCapabilitiesCONNECTV2,
	capabilities.RouterServiceSubscriptions: rest_model.RouterCapabilitiesSERVICESUBSCRIPTIONS,
	capabilities.RouterPostureChecks:        rest_model.RouterCapabilitiesPOSTURECHECKS,
	capabilities.RouterBindSuccess:          rest_model.RouterCapabilitiesBINDSUCCESS,
}

// renderRouterCapabilities expands a router capabilities bitmask into the edge-api string list.
// Only bits with a known edge-api enum value are rendered; unmapped set bits (a capability newer
// than this controller, or a control-plane-only capability) are omitted rather than surfaced as an
// opaque string. Returns nil for an empty mask.
func renderRouterCapabilities(mask int64) []string {
	var result []string
	for i := 0; i < 63; i++ {
		if mask&(1<<uint(i)) == 0 {
			continue
		}
		if name, ok := routerCapabilityBitNames[capabilities.RouterCapability(i)]; ok {
			result = append(result, string(name))
		}
	}
	return result
}

// enumeratedRouterCapabilities returns every router capability this controller can render, ordered
// by bit position. It is the source for the enumerated-router-capabilities endpoint and is derived
// from the same map used to render an edge router's capabilities, so the two cannot drift.
func enumeratedRouterCapabilities() []rest_model.RouterCapabilities {
	bits := make([]capabilities.RouterCapability, 0, len(routerCapabilityBitNames))
	for bit := range routerCapabilityBitNames {
		bits = append(bits, bit)
	}
	sort.Slice(bits, func(i, j int) bool { return bits[i] < bits[j] })

	result := make([]rest_model.RouterCapabilities, 0, len(bits))
	for _, bit := range bits {
		result = append(result, routerCapabilityBitNames[bit])
	}
	return result
}

// registerChangeSet registers edge routers for change sets under the name edge-router, checked
// against the router permission the routes use.
func (r *EdgeRouterRouter) registerChangeSet(ae *env.AppEnv) {
	entityType := changeset.EntityType{Name: "edge-router", Permission: "router", Path: EntityNameEdgeRouter}

	ae.ChangeSetRegistry.RegisterCreate(entityType, func(m *rest_model.EdgeRouterCreate, res *changeset.Resolver) {
		res.Ids("configs", m.Configs, "config")
	}, func(actor changeset.Actor, m *rest_model.EdgeRouterCreate) (string, error) {
		entity := MapCreateEdgeRouterToModel(m)
		if err := ae.Managers.EdgeRouter.Create(entity, actor.ChangeContext()); err != nil {
			return "", err
		}
		return entity.Id, nil
	})

	ae.ChangeSetRegistry.RegisterUpdate(entityType, func(m *rest_model.EdgeRouterUpdate, res *changeset.Resolver) {
		res.Ids("configs", m.Configs, "config")
	}, func(actor changeset.Actor, id string, m *rest_model.EdgeRouterUpdate) error {
		return ae.Managers.EdgeRouter.Update(MapUpdateEdgeRouterToModel(id, m), false, nil, actor.ChangeContext())
	})

	ae.ChangeSetRegistry.RegisterPatch(entityType, func(m *rest_model.EdgeRouterPatch, res *changeset.Resolver) {
		res.Ids("configs", m.Configs, "config")
	}, func(actor changeset.Actor, id string, m *rest_model.EdgeRouterPatch, updated fields.UpdatedFields) error {
		fieldChecker := updated.FilterMaps(boltz.FieldTags, db.FieldEdgeRouterAppData, db.FieldRouterCtrlChanListeners)
		return ae.Managers.EdgeRouter.Update(MapPatchEdgeRouterToModel(id, m), false, fieldChecker, actor.ChangeContext())
	})

	ae.ChangeSetRegistry.RegisterDelete(entityType, ae.Managers.EdgeRouter)
}
