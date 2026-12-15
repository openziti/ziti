//go:build apitests

package tests

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/openziti/edge-api/rest_model"
	"github.com/openziti/foundation/v2/errorz"
	"github.com/openziti/ziti/v2/common/eid"
	"github.com/openziti/ziti/v2/controller/apierror"
	"github.com/openziti/ziti/v2/controller/change"
	"github.com/openziti/ziti/v2/controller/changeset"
	"github.com/openziti/ziti/v2/controller/db"
	"github.com/openziti/ziti/v2/controller/env"
	"github.com/openziti/ziti/v2/controller/model"
	"github.com/openziti/ziti/v2/controller/permissions"
	"github.com/openziti/ziti/v2/controller/storage/boltz"
	"go.etcd.io/bbolt"
)

func (ctx *TestContext) appEnv() *env.AppEnv {
	return ctx.EdgeController.AppEnv
}

// newChangeSetBuilder starts a change set for an actor holding perms, attributed to authorId.
func (ctx *TestContext) newChangeSetBuilder(authorId string, perms ...string) *changeset.Builder {
	changeCtx := change.New().
		SetChangeAuthorType(change.AuthorTypeIdentity).
		SetChangeAuthorId(authorId).
		SetSourceType("test")
	return changeset.NewBuilder(ctx.appEnv(), ctx.appEnv().ChangeSetRegistry, changeSetPrincipal(perms...), changeCtx)
}

// changeSetPrincipal is an authenticated caller holding perms.
func changeSetPrincipal(perms ...string) changeset.PermissionSet {
	return changeset.NewPermissionSet(append([]string{permissions.AuthenticatedPermission}, perms...)...)
}

// newAdminChangeSetBuilder starts a change set as the default admin.
func (ctx *TestContext) newAdminChangeSetBuilder() *changeset.Builder {
	admin, err := ctx.appEnv().Managers.Identity.ReadDefaultAdmin()
	ctx.Req.NoError(err)
	return ctx.newChangeSetBuilder(admin.Id, permissions.AdminPermission)
}

// requireNewNonAdminIdentity creates a non-admin identity holding perms and returns its id.
func (ctx *TestContext) requireNewNonAdminIdentity(perms ...string) string {
	identityCreate := &rest_model.IdentityCreate{
		AuthPolicyID: ToPtr("default"),
		Enrollment:   &rest_model.IdentityCreateEnrollment{Ott: true},
		IsAdmin:      ToPtr(false),
		Name:         ToPtr(eid.New()),
		Permissions:  (*rest_model.Permissions)(&perms),
		Type:         ToPtr(rest_model.IdentityTypeUser),
	}
	created := &rest_model.CreateEnvelope{}
	resp, err := ctx.AdminManagementSession.newAuthenticatedRequest().SetResult(created).SetBody(identityCreate).Post("/identities")
	ctx.Req.NoError(err)
	ctx.Req.Equal(http.StatusCreated, resp.StatusCode(), string(resp.Body()))
	return created.Data.ID
}

func body(t *testing.T, v map[string]any) json.RawMessage {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func requireChangeSetError(t *testing.T, err error, index int, label string) *errorz.ApiError {
	t.Helper()
	if err == nil {
		t.Fatalf("expected a change set error for change %d", index)
	}
	var changeErr *apierror.ChangeSetError
	if !errors.As(err, &changeErr) {
		t.Fatalf("got %T: %v", err, err)
	}
	if changeErr.Index != index || changeErr.Label != label {
		t.Fatalf("expected change %d (%q), got change %d (%q): %v", index, label, changeErr.Index, changeErr.Label, err)
	}
	var apiErr *errorz.ApiError
	if !errors.As(changeErr.Cause, &apiErr) {
		t.Fatalf("cause is %T: %v", changeErr.Cause, changeErr.Cause)
	}
	return apiErr
}

func (ctx *TestContext) requireNoEdgeService(id string) {
	_, err := ctx.appEnv().Managers.EdgeService.Read(id)
	ctx.Req.True(boltz.IsErrNotFoundErr(err), "service %v should not exist, got %v", id, err)
}

// zrokShare returns the changes zrok makes for a public share: a config, the service using it,
// bind and dial policies and a service edge router policy, all referencing each other by label.
func zrokShare(t *testing.T, configTypeId string) []changeset.Change {
	t.Helper()
	token := eid.New()
	return []changeset.Change{
		{EntityType: "config", Action: changeset.ActionCreate, ReferenceId: "cfg", Body: body(t, map[string]any{
			"name": token, "configTypeId": configTypeId, "data": map[string]any{"auth_scheme": "none"},
		})},
		{EntityType: "service", Action: changeset.ActionCreate, ReferenceId: "svc", Body: body(t, map[string]any{
			"name": token, "configs": []string{"${cfg}"}, "encryptionRequired": true,
		})},
		{EntityType: "service-policy", Action: changeset.ActionCreate, ReferenceId: "bind", Body: body(t, map[string]any{
			"name": token + "-bind", "type": "Bind", "semantic": "AllOf", "identityRoles": []string{"#hosts"}, "serviceRoles": []string{"@${svc}"},
		})},
		{EntityType: "service-policy", Action: changeset.ActionCreate, ReferenceId: "dial", Body: body(t, map[string]any{
			"name": token + "-dial", "type": "Dial", "semantic": "AllOf", "identityRoles": []string{"#clients"}, "serviceRoles": []string{"@${svc}"},
		})},
		{EntityType: "service-edge-router-policy", Action: changeset.ActionCreate, ReferenceId: "serp", Body: body(t, map[string]any{
			"name": token + "-serp", "semantic": "AllOf", "serviceRoles": []string{"@${svc}"}, "edgeRouterRoles": []string{"#all"},
		})},
	}
}

func Test_ChangeSetBuilder(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Teardown()
	ctx.StartServer()
	ctx.RequireAdminManagementApiLogin()

	ae := ctx.appEnv()
	configType := ctx.AdminManagementSession.requireCreateNewConfigType()

	t.Run("the zrok share applies with its references resolved", func(t *testing.T) {
		ctx.testContextChanged(t)
		b := ctx.newAdminChangeSetBuilder()
		ctx.Req.NoError(b.Add(zrokShare(t, configType.Id)...))
		results, err := b.Complete(changeSetPrincipal(permissions.AdminPermission))
		ctx.Req.NoError(err)
		ctx.Req.Len(results, 5)

		cfg, err := ae.Managers.Config.Read(results[0].Id)
		ctx.Req.NoError(err)
		ctx.Req.Equal(configType.Id, cfg.TypeId)

		svc, err := ae.Managers.EdgeService.Read(results[1].Id)
		ctx.Req.NoError(err)
		ctx.Req.Equal([]string{cfg.Id}, svc.Configs)

		for _, idx := range []int{2, 3} {
			policy, err := ae.Managers.ServicePolicy.Read(results[idx].Id)
			ctx.Req.NoError(err)
			ctx.Req.Equal([]string{"@" + svc.Id}, policy.ServiceRoles)
		}
		serp, err := ae.Managers.ServiceEdgeRouterPolicy.Read(results[4].Id)
		ctx.Req.NoError(err)
		ctx.Req.Equal([]string{"@" + svc.Id}, serp.ServiceRoles)
		ctx.Req.Equal([]string{"#all"}, serp.EdgeRouterRoles)
	})

	t.Run("a reference of the wrong type fails before dispatch and writes nothing", func(t *testing.T) {
		ctx.testContextChanged(t)
		changes := zrokShare(t, configType.Id)
		changes[4].Body = body(t, map[string]any{"name": eid.New(), "semantic": "AllOf", "serviceRoles": []string{"@${cfg}"}, "edgeRouterRoles": []string{"#all"}})

		b := ctx.newAdminChangeSetBuilder()
		err := b.Add(changes...)
		apiErr := requireChangeSetError(t, err, 4, "serp")
		ctx.Req.Equal(errorz.InvalidFieldStatus, apiErr.Status)
		var fieldErr *errorz.FieldError
		ctx.Req.True(errors.As(apiErr.Cause, &fieldErr))
		ctx.Req.Equal("serviceRoles", fieldErr.FieldName)

		var svcName string
		ctx.Req.NoError(json.Unmarshal(changes[1].Body, &struct{ Name *string }{&svcName}))
		_, err = ae.Managers.EdgeService.ReadByName(svcName)
		ctx.Req.True(boltz.IsErrNotFoundErr(err), "nothing written, got %v", err)
	})

	// A duplicate of an entity the change set itself creates passes every pre-dispatch check,
	// since nothing is written yet, and fails on name uniqueness inside Apply.
	t.Run("a failure inside apply leaves nothing of the earlier changes", func(t *testing.T) {
		ctx.testContextChanged(t)
		changes := zrokShare(t, configType.Id)
		var svcName string
		ctx.Req.NoError(json.Unmarshal(changes[1].Body, &struct{ Name *string }{&svcName}))
		changes = append(changes, changeset.Change{EntityType: "service", Action: changeset.ActionCreate, ReferenceId: "dup", Body: body(t, map[string]any{"name": svcName, "encryptionRequired": true})})

		b := ctx.newAdminChangeSetBuilder()
		ctx.Req.NoError(b.Add(changes...))
		_, err := b.Complete(changeSetPrincipal(permissions.AdminPermission))
		apiErr := requireChangeSetError(t, err, 5, "dup")
		ctx.Req.Equal(errorz.InvalidFieldStatus, apiErr.Status)
		_, err = ae.Managers.EdgeService.ReadByName(svcName)
		ctx.Req.True(boltz.IsErrNotFoundErr(err), "the service from change 1 was rolled back, got %v", err)

		var cfgName string
		ctx.Req.NoError(json.Unmarshal(changes[0].Body, &struct{ Name *string }{&cfgName}))
		configs, err := ae.Managers.Config.BaseList(fmt.Sprintf(`name = "%s"`, cfgName))
		ctx.Req.NoError(err)
		ctx.Req.Empty(configs.Entities, "the config from change 0 was rolled back")
	})

	t.Run("a create followed by a patch of the same entity", func(t *testing.T) {
		ctx.testContextChanged(t)
		name := eid.New()
		b := ctx.newAdminChangeSetBuilder()
		ctx.Req.NoError(b.Add(
			changeset.Change{EntityType: "service", Action: changeset.ActionCreate, ReferenceId: "svc", Body: body(t, map[string]any{"name": name, "encryptionRequired": true})},
			changeset.Change{EntityType: "service", Action: changeset.ActionPatch, Id: "${svc}", Body: body(t, map[string]any{"roleAttributes": []string{"patched"}})},
		))
		results, err := b.Complete(changeSetPrincipal(permissions.AdminPermission))
		ctx.Req.NoError(err)
		svc, err := ae.Managers.EdgeService.Read(results[0].Id)
		ctx.Req.NoError(err)
		ctx.Req.Equal(name, svc.Name)
		ctx.Req.Equal([]string{"patched"}, svc.RoleAttributes)
	})

	t.Run("identity and edge router enrollments are readable through detail", func(t *testing.T) {
		ctx.testContextChanged(t)
		routerConfigType := ctx.newConfigType()
		routerConfigType.Target = ToPtr(db.ConfigTypeTargetRouter)
		routerConfigType.Id = ctx.AdminManagementSession.requireCreateEntity(routerConfigType)

		b := ctx.newAdminChangeSetBuilder()
		ctx.Req.NoError(b.Add(
			changeset.Change{EntityType: "config", Action: changeset.ActionCreate, ReferenceId: "cfg", Body: body(t, map[string]any{
				"name": eid.New(), "configTypeId": routerConfigType.Id, "data": map[string]any{"k": "v"},
			})},
			changeset.Change{EntityType: "identity", Action: changeset.ActionCreate, ReferenceId: "id", Body: body(t, map[string]any{
				"name": eid.New(), "type": "Device", "isAdmin": false, "enrollment": map[string]any{"ott": true},
			})},
			changeset.Change{EntityType: "edge-router", Action: changeset.ActionCreate, ReferenceId: "er", Body: body(t, map[string]any{
				"name": eid.New(), "configs": []string{"${cfg}"},
			})},
		))
		results, err := b.Complete(changeSetPrincipal(permissions.AdminPermission))
		ctx.Req.NoError(err)

		identityDetail := ctx.AdminManagementSession.requireQuery("identities/" + results[1].Id)
		ctx.Req.NotEmpty(ctx.RequireGetNonNilPathValue(identityDetail, "data", "enrollment", "ott", "jwt").Data())

		routerDetail := ctx.AdminManagementSession.requireQuery("edge-routers/" + results[2].Id)
		ctx.Req.NotEmpty(ctx.RequireGetNonNilPathValue(routerDetail, "data", "enrollmentJwt").Data())

		router, err := ae.Managers.EdgeRouter.Read(results[2].Id)
		ctx.Req.NoError(err)
		ctx.Req.Equal([]string{results[0].Id}, router.Configs, "the config created earlier in the change set is referenced")
	})

	t.Run("ifExists skips an absent target and deletes a present one", func(t *testing.T) {
		ctx.testContextChanged(t)
		present := ctx.AdminManagementSession.requireNewService(nil, nil)
		fabricOnly := &model.Service{Name: eid.New()}
		ctx.Req.NoError(ae.Managers.Service.Create(fabricOnly, change.New()))
		transitRouter := &model.TransitRouter{Name: eid.New()}
		ctx.Req.NoError(ae.Managers.TransitRouter.Create(transitRouter, change.New()))

		b := ctx.newAdminChangeSetBuilder()
		ctx.Req.NoError(b.Add(
			changeset.Change{EntityType: "service", Action: changeset.ActionDelete, Id: eid.New(), IfExists: true},
			changeset.Change{EntityType: "service", Action: changeset.ActionDelete, Id: present.Id, IfExists: true},
			changeset.Change{EntityType: "service", Action: changeset.ActionDelete, Id: fabricOnly.Id, IfExists: true},
			changeset.Change{EntityType: "edge-router", Action: changeset.ActionDelete, Id: transitRouter.Id, IfExists: true},
		))
		_, err := b.Complete(changeSetPrincipal(permissions.AdminPermission))
		ctx.Req.NoError(err)

		ctx.requireNoEdgeService(present.Id)
		_, err = ae.Managers.Service.Read(fabricOnly.Id)
		ctx.Req.NoError(err, "a fabric-only service is absent to the edge delete and survives")
		_, err = ae.Managers.TransitRouter.Read(transitRouter.Id)
		ctx.Req.NoError(err, "a transit router is absent to the edge router delete and survives")

		b = ctx.newAdminChangeSetBuilder()
		ctx.Req.NoError(b.Add(changeset.Change{EntityType: "edge-router", Action: changeset.ActionDelete, Id: transitRouter.Id}))
		_, err = b.Complete(changeSetPrincipal(permissions.AdminPermission))
		apiErr := requireChangeSetError(t, err, 0, "")
		ctx.Req.Equal(errorz.NotFoundStatus, apiErr.Status)
		_, err = ae.Managers.TransitRouter.Read(transitRouter.Id)
		ctx.Req.NoError(err)
	})

	t.Run("a change set is rejected when the caller lacks a permission for one change", func(t *testing.T) {
		ctx.testContextChanged(t)
		nonAdminId := ctx.requireNewNonAdminIdentity("service.create")
		cfg := ctx.AdminManagementSession.requireCreateNewConfigType()

		b := ctx.newChangeSetBuilder(nonAdminId, "service.create")
		name := eid.New()
		err := b.Add(
			changeset.Change{EntityType: "service", Action: changeset.ActionCreate, Body: body(t, map[string]any{"name": name, "encryptionRequired": true})},
			changeset.Change{EntityType: "config", Action: changeset.ActionDelete, Id: cfg.Id},
		)
		apiErr := requireChangeSetError(t, err, 1, "")
		ctx.Req.Equal(errorz.UnauthorizedStatus, apiErr.Status)
		_, err = ae.Managers.EdgeService.ReadByName(name)
		ctx.Req.True(boltz.IsErrNotFoundErr(err))
	})

	t.Run("an edge-router change is checked against the router permission", func(t *testing.T) {
		ctx.testContextChanged(t)
		nonAdminId := ctx.requireNewNonAdminIdentity("router.create")

		b := ctx.newChangeSetBuilder(nonAdminId, "router.create")
		ctx.Req.NoError(b.Add(changeset.Change{EntityType: "edge-router", Action: changeset.ActionCreate, Body: body(t, map[string]any{"name": eid.New()})}))
		_, err := b.Complete(changeSetPrincipal("router.create"))
		ctx.Req.NoError(err)

		b = ctx.newChangeSetBuilder(nonAdminId, "service")
		err = b.Add(changeset.Change{EntityType: "edge-router", Action: changeset.ActionCreate, Body: body(t, map[string]any{"name": eid.New()})})
		apiErr := requireChangeSetError(t, err, 0, "")
		ctx.Req.Equal(errorz.UnauthorizedStatus, apiErr.Status)
	})

	t.Run("a non-admin may not update an identity, patch or delete an admin, or create one", func(t *testing.T) {
		ctx.testContextChanged(t)
		nonAdminId := ctx.requireNewNonAdminIdentity("identity")
		admin := ctx.AdminManagementSession.requireNewIdentity(true)
		nonAdmin := ctx.AdminManagementSession.requireNewIdentity(false)

		b := ctx.newChangeSetBuilder(nonAdminId, "identity")
		err := b.Add(changeset.Change{EntityType: "identity", Action: changeset.ActionUpdate, Id: nonAdmin.Id, Body: body(t, map[string]any{"name": eid.New(), "type": "User", "isAdmin": false})})
		apiErr := requireChangeSetError(t, err, 0, "")
		ctx.Req.Equal(errorz.UnauthorizedStatus, apiErr.Status, "update is refused as PUT is")

		b = ctx.newChangeSetBuilder(nonAdminId, "identity")
		err = b.Add(changeset.Change{EntityType: "identity", Action: changeset.ActionCreate, Body: body(t, map[string]any{"name": eid.New(), "type": "User", "isAdmin": true, "enrollment": map[string]any{"ott": true}})})
		apiErr = requireChangeSetError(t, err, 0, "")
		ctx.Req.Equal(errorz.UnauthorizedStatus, apiErr.Status, "a non-admin may not create an admin")

		b = ctx.newChangeSetBuilder(nonAdminId, "identity")
		ctx.Req.NoError(b.Add(
			changeset.Change{EntityType: "identity", Action: changeset.ActionPatch, Id: nonAdmin.Id, Body: body(t, map[string]any{"name": eid.New()})},
			changeset.Change{EntityType: "identity", Action: changeset.ActionPatch, Id: admin.Id, Body: body(t, map[string]any{"name": eid.New()})},
		))
		_, err = b.Complete(changeSetPrincipal("identity"))
		apiErr = requireChangeSetError(t, err, 1, "")
		ctx.Req.Equal(errorz.UnauthorizedStatus, apiErr.Status, "patching an admin is refused at apply")
		unchanged, err := ae.Managers.Identity.Read(nonAdmin.Id)
		ctx.Req.NoError(err)
		ctx.Req.Equal(nonAdmin.name, unchanged.Name, "the earlier patch rolled back")

		b = ctx.newChangeSetBuilder(nonAdminId, "identity")
		ctx.Req.NoError(b.Add(changeset.Change{EntityType: "identity", Action: changeset.ActionDelete, Id: admin.Id, IfExists: true}))
		_, err = b.Complete(changeSetPrincipal("identity"))
		apiErr = requireChangeSetError(t, err, 0, "")
		ctx.Req.Equal(errorz.UnauthorizedStatus, apiErr.Status, "an ifExists delete of an admin is refused at apply")
		_, err = ae.Managers.Identity.Read(admin.Id)
		ctx.Req.NoError(err)
	})
}

// referenceField is a request field that sets a linked store symbol: the field's name, the
// change set type it references, how the field carries one id, and the change that creates an
// entity of that type, nil when the type cannot be created in a change set.
type referenceField struct {
	name   string
	target string
	value  func(ref string) any
	create func(label string) changeset.Change
}

// Test_ChangeSetReferenceFieldsResolve puts a reference token into the request field for every
// linked symbol on a registered type's store and checks that the token resolved. Where the
// referenced type can be created in the same change set, the created entity must link to the
// entity the token named. Where it cannot, the change must fail on that field with the resolver's
// type mismatch; a field no helper covers would pass the token through to the manager instead.
// A linked symbol no request field sets is listed as exempt with the reason, so a new link on a
// store fails the test until it is wired or exempted.
func Test_ChangeSetReferenceFieldsResolve(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Teardown()
	ctx.StartServer()
	ctx.RequireAdminManagementApiLogin()
	ae := ctx.appEnv()

	serviceConfigType := ctx.AdminManagementSession.requireCreateNewConfigType()
	routerConfigType := ctx.newConfigType()
	routerConfigType.Target = ToPtr(db.ConfigTypeTargetRouter)
	routerConfigType.Id = ctx.AdminManagementSession.requireCreateEntity(routerConfigType)

	// minimal valid create bodies; the field under test is set on top
	bodies := map[string]func() map[string]any{
		"config": func() map[string]any {
			return map[string]any{"name": eid.New(), "configTypeId": serviceConfigType.Id, "data": map[string]any{"k": "v"}}
		},
		"service":                    func() map[string]any { return map[string]any{"name": eid.New(), "encryptionRequired": true} },
		"service-policy":             func() map[string]any { return map[string]any{"name": eid.New(), "type": "Bind", "semantic": "AllOf"} },
		"edge-router-policy":         func() map[string]any { return map[string]any{"name": eid.New(), "semantic": "AllOf"} },
		"service-edge-router-policy": func() map[string]any { return map[string]any{"name": eid.New(), "semantic": "AllOf"} },
		"identity":                   func() map[string]any { return map[string]any{"name": eid.New(), "type": "Device", "isAdmin": false} },
		"edge-router":                func() map[string]any { return map[string]any{"name": eid.New()} },
	}
	createChange := func(entityType string, label string, overrides map[string]any) changeset.Change {
		fields := bodies[entityType]()
		for k, v := range overrides {
			fields[k] = v
		}
		return changeset.Change{EntityType: entityType, Action: changeset.ActionCreate, ReferenceId: label, Body: body(t, fields)}
	}
	config := func(configTypeId string) func(label string) changeset.Change {
		return func(label string) changeset.Change {
			return createChange("config", label, map[string]any{"configTypeId": configTypeId})
		}
	}
	service := func(label string) changeset.Change { return createChange("service", label, nil) }
	identity := func(label string) changeset.Change { return createChange("identity", label, nil) }
	edgeRouter := func(label string) changeset.Change { return createChange("edge-router", label, nil) }

	asId := func(ref string) any { return ref }
	asIds := func(ref string) any { return []string{ref} }
	asRole := func(ref string) any { return []string{"@" + ref} }

	type typeUnderTest struct {
		store  boltz.Store
		fields map[string]referenceField // store symbol -> the request field that sets it
		exempt map[string]string         // store symbol -> why no request field sets it
	}
	reverse := "reverse side of a link another type's request sets"
	derived := "derived from policies, never set directly"
	owned := "created with the entity or by other paths, never referenced on create or update"
	types := map[string]typeUnderTest{
		"config": {
			store:  ae.Stores.Config,
			fields: map[string]referenceField{"type": {name: "configTypeId", target: "config-type", value: asId}},
			exempt: map[string]string{"services": reverse, "routers": reverse},
		},
		"service": {
			store:  ae.Stores.Service,
			fields: map[string]referenceField{"configs": {name: "configs", target: "config", value: asIds, create: config(serviceConfigType.Id)}},
			exempt: map[string]string{"servicePolicies": reverse, "serviceEdgeRouterPolicies": reverse, "bindIdentities": derived, "dialIdentities": derived, "bindPostureChecks": derived, "dialPostureChecks": derived, "edgeRouters": derived, "terminators": owned},
		},
		"service-policy": {
			store: ae.Stores.ServicePolicy,
			fields: map[string]referenceField{
				"identities":    {name: "identityRoles", target: "identity", value: asRole, create: identity},
				"services":      {name: "serviceRoles", target: "service", value: asRole, create: service},
				"postureChecks": {name: "postureCheckRoles", target: "posture-check", value: asRole},
			},
		},
		"edge-router-policy": {
			store: ae.Stores.EdgeRouterPolicy,
			fields: map[string]referenceField{
				"identities": {name: "identityRoles", target: "identity", value: asRole, create: identity},
				"routers":    {name: "edgeRouterRoles", target: "edge-router", value: asRole, create: edgeRouter},
			},
		},
		"service-edge-router-policy": {
			store: ae.Stores.ServiceEdgeRouterPolicy,
			fields: map[string]referenceField{
				"services": {name: "serviceRoles", target: "service", value: asRole, create: service},
				"routers":  {name: "edgeRouterRoles", target: "edge-router", value: asRole, create: edgeRouter},
			},
		},
		"identity": {
			store:  ae.Stores.Identity,
			fields: map[string]referenceField{"authPolicyId": {name: "authPolicyId", target: "auth-policy", value: asId}},
			exempt: map[string]string{"type": "set by name through the identity type table, not by id", "edgeRouterPolicies": reverse, "servicePolicies": reverse, "bindServices": derived, "dialServices": derived, "routers": derived, "authenticators": owned, "enrollments": owned},
		},
		"edge-router": {
			store:  ae.Stores.EdgeRouter,
			fields: map[string]referenceField{"configs": {name: "configs", target: "config", value: asIds, create: config(routerConfigType.Id)}},
			exempt: map[string]string{"edgeRouterPolicies": reverse, "serviceEdgeRouterPolicies": reverse, "identities": derived, "services": derived, "enrollments": owned, "terminators": owned},
		},
	}

	registry := ae.ChangeSetRegistry
	var listed []string
	for entityType := range types {
		listed = append(listed, entityType)
	}
	ctx.Req.ElementsMatch(registry.EntityTypes(), listed, "every registered type has its store and fields listed")

	for _, entityType := range registry.EntityTypes() {
		tt := types[entityType]
		checked := 0
		for _, symbolName := range tt.store.GetSymbolNames() {
			symbol := tt.store.GetSymbol(symbolName)
			if symbol == nil || symbol.GetLinkedType() == nil {
				continue
			}
			if reason, ok := tt.exempt[symbolName]; ok {
				t.Logf("%s.%s exempt: %s", entityType, symbolName, reason)
				continue
			}
			field, ok := tt.fields[symbolName]
			if !ok {
				t.Errorf("%s store symbol %q links to %s but no request field is listed for it and it is not exempt", entityType, symbolName, symbol.GetLinkedType().GetEntityType())
				continue
			}
			checked++

			t.Run(entityType+"."+field.name, func(t *testing.T) {
				ctx.testContextChanged(t)
				subject := map[string]any{field.name: field.value(changeset.Token("target"))}

				if field.create == nil {
					b := ctx.newAdminChangeSetBuilder()
					err := b.Add(service("target"), createChange(entityType, "", subject))
					apiErr := requireChangeSetError(t, err, 1, "")
					var fieldErr *errorz.FieldError
					ctx.Req.True(errors.As(apiErr.Cause, &fieldErr), "cause is %T: %v", apiErr.Cause, apiErr.Cause)
					ctx.Req.Equal(field.name, fieldErr.FieldName)
					ctx.Req.Contains(fieldErr.Reason, "not a "+field.target)
					return
				}

				target := field.create("target")
				ctx.Req.Equal(field.target, target.EntityType)
				b := ctx.newAdminChangeSetBuilder()
				ctx.Req.NoError(b.Add(target, createChange(entityType, "", subject)))
				results, err := b.Complete(changeSetPrincipal(permissions.AdminPermission))
				ctx.Req.NoError(err)
				targetId, subjectId := results[0].Id, results[1].Id

				ctx.Req.NoError(ae.GetDb().View(func(tx *bbolt.Tx) error {
					if symbol.IsSet() {
						linked := symbol.GetStore().GetRelatedEntitiesIdList(tx, subjectId, symbolName)
						ctx.Req.Equal([]string{targetId}, linked)
					} else {
						_, value := symbol.Eval(tx, []byte(subjectId))
						ctx.Req.Equal(targetId, string(value))
					}
					return nil
				}))
			})
		}
		if checked != len(tt.fields) {
			t.Errorf("%s lists %d reference fields but only %d name a linked store symbol", entityType, len(tt.fields), checked)
		}
	}
}
