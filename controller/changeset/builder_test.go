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
	"errors"
	"testing"

	"github.com/openziti/edge-api/rest_model"
	"github.com/openziti/foundation/v2/errorz"
	"github.com/openziti/ziti/v2/common/eid"
	"github.com/openziti/ziti/v2/controller/apierror"
	"github.com/openziti/ziti/v2/controller/change"
	"github.com/openziti/ziti/v2/controller/fields"
	"github.com/openziti/ziti/v2/controller/model"
	"github.com/openziti/ziti/v2/controller/models"
	"github.com/openziti/ziti/v2/controller/permissions"
	"github.com/openziti/ziti/v2/controller/storage/boltz"
	"github.com/stretchr/testify/require"
)

// configTypeRegistry registers config types the way an entity router would, against the test
// context's managers. Config types have no reference fields, so a "parent" field is added to the
// create resolver to exercise references end to end: it must name a config-type label.
func configTypeRegistry(ctx *model.TestContext) *Registry {
	registry := NewRegistry()
	typ := EntityType{Name: "config-type", Permission: "config-type"}
	managers := ctx.GetManagers()

	registry.RegisterCreate(typ, func(m *rest_model.ConfigTypeCreate, r *Resolver) {
		if m.Tags != nil && m.Tags.SubTags != nil {
			if parent, ok := m.Tags.SubTags["parent"].(string); ok {
				r.Id("tags.parent", &parent, "config-type")
				m.Tags.SubTags["parent"] = parent
			}
		}
	}, func(actor Actor, m *rest_model.ConfigTypeCreate) (string, error) {
		entity := &model.ConfigType{Name: *m.Name}
		if m.Tags != nil {
			entity.Tags = m.Tags.SubTags
		}
		if err := managers.ConfigType.Create(entity, actor.ChangeContext()); err != nil {
			return "", err
		}
		return entity.Id, nil
	})

	registry.RegisterPatch(typ, nil, func(actor Actor, id string, m *rest_model.ConfigTypePatch, updated fields.UpdatedFields) error {
		entity := &model.ConfigType{Name: m.Name}
		entity.Id = id
		return managers.ConfigType.Update(entity, updated, actor.ChangeContext())
	})

	registry.RegisterDelete(typ, managers.ConfigType)
	return registry
}

func createBody(t *testing.T, name string, tags map[string]any) json.RawMessage {
	t.Helper()
	body := map[string]any{"name": name}
	if tags != nil {
		body["tags"] = tags
	}
	data, err := json.Marshal(body)
	require.NoError(t, err)
	return data
}

func adminPrincipal() PermissionSet {
	return NewPermissionSet(permissions.AuthenticatedPermission, permissions.AdminPermission)
}

func newTestBuilder(ctx *model.TestContext, registry *Registry, principal Principal) *Builder {
	return NewBuilder(ctx, registry, principal, change.New())
}

func requireChangeError(t *testing.T, err error, index int, label string) *errorz.ApiError {
	t.Helper()
	req := require.New(t)
	req.Error(err)
	var changeErr *apierror.ChangeSetError
	req.True(errors.As(err, &changeErr), "got %T: %v", err, err)
	req.Equal(index, changeErr.Index)
	req.Equal(label, changeErr.Label)
	var apiErr *errorz.ApiError
	req.True(errors.As(changeErr.Cause, &apiErr))
	return apiErr
}

func requireConfigTypeAbsent(t *testing.T, ctx *model.TestContext, id string) {
	t.Helper()
	_, err := ctx.GetManagers().ConfigType.Read(id)
	require.True(t, boltz.IsErrNotFoundErr(err), "config type %v should not exist, got %v", id, err)
}

func TestBuilder(t *testing.T) {
	ctx := model.NewTestContext(t)
	defer ctx.Cleanup()
	registry := configTypeRegistry(ctx)

	t.Run("creates, references and applies as a unit", func(t *testing.T) {
		req := require.New(t)
		b := newTestBuilder(ctx, registry, adminPrincipal())

		parentName, childName := eid.New(), eid.New()
		req.NoError(b.Add(
			Change{EntityType: "config-type", Action: ActionCreate, ReferenceId: "parent", Body: createBody(t, parentName, nil)},
			Change{EntityType: "config-type", Action: ActionCreate, ReferenceId: "child", Body: createBody(t, childName, map[string]any{"parent": "${parent}"})},
			Change{EntityType: "config-type", Action: ActionPatch, Id: "${child}", Body: json.RawMessage(`{"name":"` + childName + `-renamed"}`)},
		))

		for _, name := range []string{parentName, childName} {
			_, err := ctx.GetManagers().ConfigType.ReadByName(name)
			req.True(boltz.IsErrNotFoundErr(err), "nothing is written before Complete")
		}

		results, err := b.Complete(adminPrincipal())
		req.NoError(err)
		req.Len(results, 3)
		req.Equal("parent", results[0].ReferenceId)
		req.Equal("child", results[1].ReferenceId)
		req.Equal(results[1].Id, results[2].Id, "the patch targeted the created entity")

		parent, err := ctx.GetManagers().ConfigType.Read(results[0].Id)
		req.NoError(err)
		child, err := ctx.GetManagers().ConfigType.Read(results[1].Id)
		req.NoError(err)
		req.Equal(childName+"-renamed", child.Name)
		req.Equal(parent.Id, child.Tags["parent"], "the reference resolved to the parent's id")
	})

	t.Run("a failure at change N writes nothing and names the change", func(t *testing.T) {
		req := require.New(t)
		b := newTestBuilder(ctx, registry, adminPrincipal())
		name := eid.New()
		req.NoError(b.Add(
			Change{EntityType: "config-type", Action: ActionCreate, ReferenceId: "a", Body: createBody(t, name, nil)},
			Change{EntityType: "config-type", Action: ActionCreate, ReferenceId: "dup", Body: createBody(t, name, nil)},
		))
		_, err := b.Complete(adminPrincipal())
		apiErr := requireChangeError(t, err, 1, "dup")
		req.Equal(errorz.InvalidFieldStatus, apiErr.Status)
		_, err = ctx.GetManagers().ConfigType.ReadByName(name)
		req.True(boltz.IsErrNotFoundErr(err))
	})

	t.Run("an error in Add aborts and is attributed", func(t *testing.T) {
		req := require.New(t)
		b := newTestBuilder(ctx, registry, adminPrincipal())
		err := b.Add(
			Change{EntityType: "config-type", Action: ActionCreate, ReferenceId: "a", Body: createBody(t, eid.New(), nil)},
			Change{EntityType: "config-type", Action: ActionCreate, Body: createBody(t, eid.New(), map[string]any{"parent": "${missing}"})},
		)
		apiErr := requireChangeError(t, err, 1, "")
		var fieldErr *errorz.FieldError
		req.True(errors.As(apiErr.Cause, &fieldErr))
		req.Equal("tags.parent", fieldErr.FieldName)

		_, err = b.Complete(adminPrincipal())
		req.Error(err, "the change set is aborted")
	})

	t.Run("shape errors name the change and field", func(t *testing.T) {
		body := createBody(t, eid.New(), nil)
		cases := []struct {
			name   string
			change Change
			field  string
		}{
			{"unknown type", Change{EntityType: "widget", Action: ActionCreate, Body: body}, "entityType"},
			{"unsupported action", Change{EntityType: "config-type", Action: ActionUpdate, Id: "x", Body: body}, "action"},
			{"bad action", Change{EntityType: "config-type", Action: "upsert", Body: body}, "action"},
			{"label on a delete", Change{EntityType: "config-type", Action: ActionDelete, Id: "x", ReferenceId: "l"}, "referenceId"},
			{"bad label", Change{EntityType: "config-type", Action: ActionCreate, ReferenceId: "1bad", Body: body}, "referenceId"},
			{"id on a create", Change{EntityType: "config-type", Action: ActionCreate, Id: "x", Body: body}, "id"},
			{"missing id", Change{EntityType: "config-type", Action: ActionDelete}, "id"},
			{"ifExists on a create", Change{EntityType: "config-type", Action: ActionCreate, IfExists: true, Body: body}, "ifExists"},
			{"missing body", Change{EntityType: "config-type", Action: ActionCreate}, "body"},
			{"body on a delete", Change{EntityType: "config-type", Action: ActionDelete, Id: "x", Body: body}, "body"},
			{"undeclared id token", Change{EntityType: "config-type", Action: ActionDelete, Id: "${nope}"}, "id"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				b := newTestBuilder(ctx, registry, adminPrincipal())
				err := b.Add(Change{EntityType: "config-type", Action: ActionCreate, ReferenceId: "first", Body: createBody(t, eid.New(), nil)}, tc.change)
				apiErr := requireChangeError(t, err, 1, tc.change.ReferenceId)
				var fieldErr *errorz.FieldError
				require.True(t, errors.As(apiErr.Cause, &fieldErr), "cause is %T: %v", apiErr.Cause, apiErr.Cause)
				require.Equal(t, tc.field, fieldErr.FieldName)
			})
		}
	})

	t.Run("a duplicate label and a label of the wrong type", func(t *testing.T) {
		req := require.New(t)
		b := newTestBuilder(ctx, registry, adminPrincipal())
		err := b.Add(
			Change{EntityType: "config-type", Action: ActionCreate, ReferenceId: "same", Body: createBody(t, eid.New(), nil)},
			Change{EntityType: "config-type", Action: ActionCreate, ReferenceId: "same", Body: createBody(t, eid.New(), nil)},
		)
		apiErr := requireChangeError(t, err, 1, "same")
		var fieldErr *errorz.FieldError
		req.True(errors.As(apiErr.Cause, &fieldErr))
		req.Equal("referenceId", fieldErr.FieldName)
	})

	t.Run("a body that does not parse or validate", func(t *testing.T) {
		req := require.New(t)
		b := newTestBuilder(ctx, registry, adminPrincipal())
		err := b.Add(Change{EntityType: "config-type", Action: ActionCreate, Body: json.RawMessage(`{"name": `)})
		apiErr := requireChangeError(t, err, 0, "")
		req.Equal(apierror.CouldNotParseBodyCode, apiErr.AppCode)

		b = newTestBuilder(ctx, registry, adminPrincipal())
		err = b.Add(Change{EntityType: "config-type", Action: ActionCreate, Body: json.RawMessage(`{}`)})
		apiErr = requireChangeError(t, err, 0, "")
		req.Equal(errorz.CouldNotValidateCode, apiErr.AppCode, "name is required by the model")
	})

	t.Run("each change is checked against its permission", func(t *testing.T) {
		req := require.New(t)
		principal := NewPermissionSet(permissions.AuthenticatedPermission, "config-type.create")
		b := newTestBuilder(ctx, registry, principal)
		req.NoError(b.Add(Change{EntityType: "config-type", Action: ActionCreate, ReferenceId: "ct", Body: createBody(t, eid.New(), nil)}))
		err := b.Add(Change{EntityType: "config-type", Action: ActionDelete, Id: "${ct}"})
		apiErr := requireChangeError(t, err, 1, "")
		req.Equal(errorz.UnauthorizedStatus, apiErr.Status)

		b = newTestBuilder(ctx, registry, NewPermissionSet(permissions.AuthenticatedPermission, "config-type"))
		req.NoError(b.Add(
			Change{EntityType: "config-type", Action: ActionCreate, ReferenceId: "ct", Body: createBody(t, eid.New(), nil)},
			Change{EntityType: "config-type", Action: ActionDelete, Id: "${ct}"},
		), "the bare type permission covers every action")
		_, err = b.Complete(NewPermissionSet(permissions.AuthenticatedPermission, "config-type"))
		req.NoError(err)
	})

	t.Run("complete checks every change against the completing principal", func(t *testing.T) {
		req := require.New(t)
		name := eid.New()
		b := newTestBuilder(ctx, registry, NewPermissionSet(permissions.AuthenticatedPermission, "config-type.create"))
		req.NoError(b.Add(Change{EntityType: "config-type", Action: ActionCreate, ReferenceId: "ct", Body: createBody(t, name, nil)}))

		_, err := b.Complete(NewPermissionSet(permissions.AuthenticatedPermission))

		apiErr := requireChangeError(t, err, 0, "ct")
		req.Equal(errorz.UnauthorizedStatus, apiErr.Status)
		_, err = ctx.GetManagers().ConfigType.ReadByName(name)
		req.True(boltz.IsErrNotFoundErr(err), "nothing is written")
	})

	t.Run("the change limit is enforced before any change is examined", func(t *testing.T) {
		req := require.New(t)
		ctx.GetConfig().ChangeSets.MaxChanges = 1
		defer func() { ctx.GetConfig().ChangeSets.MaxChanges = 0 }()

		b := newTestBuilder(ctx, registry, adminPrincipal())
		err := b.Add(
			Change{EntityType: "config-type", Action: ActionCreate, Body: createBody(t, eid.New(), nil)},
			Change{EntityType: "widget", Action: ActionCreate, Body: createBody(t, eid.New(), nil)},
		)
		req.Error(err)
		var changeErr *apierror.ChangeSetError
		req.False(errors.As(err, &changeErr), "the limit is not attributed to a change")
		var apiErr *errorz.ApiError
		req.True(errors.As(err, &apiErr))
		req.Equal(errorz.InvalidFieldStatus, apiErr.Status)
	})

	t.Run("ifExists deletes and a late dispatch", func(t *testing.T) {
		req := require.New(t)
		existing := &model.ConfigType{Name: eid.New()}
		req.NoError(ctx.GetManagers().ConfigType.Create(existing, change.New()))

		changeCtx := change.New()
		b := NewBuilder(ctx, registry, adminPrincipal(), changeCtx)
		req.NoError(b.Add(
			Change{EntityType: "config-type", Action: ActionDelete, Id: eid.New(), IfExists: true},
			Change{EntityType: "config-type", Action: ActionDelete, Id: existing.Id, IfExists: true},
		))
		results, err := b.Complete(adminPrincipal())
		req.NoError(err)
		req.Len(results, 2)
		requireConfigTypeAbsent(t, ctx, existing.Id)

		err = ctx.GetManagers().ConfigType.Create(&model.ConfigType{Name: eid.New()}, changeCtx)
		req.Error(err, "the change set's context refuses a dispatch after Complete")

		b = newTestBuilder(ctx, registry, adminPrincipal())
		req.NoError(b.Add(Change{EntityType: "config-type", Action: ActionDelete, Id: eid.New()}))
		_, err = b.Complete(adminPrincipal())
		apiErr := requireChangeError(t, err, 0, "")
		req.Equal(errorz.NotFoundStatus, apiErr.Status, "a plain delete of an absent target fails in Apply")
	})

	t.Run("a command dispatched under the context outside a change fails Complete", func(t *testing.T) {
		req := require.New(t)
		changeCtx := change.New()
		b := NewBuilder(ctx, registry, adminPrincipal(), changeCtx)
		req.NoError(b.Add(Change{EntityType: "config-type", Action: ActionCreate, Body: createBody(t, eid.New(), nil)}))

		stray := &model.ConfigType{Name: eid.New()}
		req.NoError(ctx.GetManagers().ConfigType.Create(stray, changeCtx), "the dispatch is captured, not applied")

		_, err := b.Complete(adminPrincipal())
		req.Error(err)
		req.Contains(err.Error(), "outside the change set's changes")
		requireConfigTypeAbsent(t, ctx, stray.Id)
	})

	t.Run("an empty change set and a finished builder are refused", func(t *testing.T) {
		req := require.New(t)
		b := newTestBuilder(ctx, registry, adminPrincipal())
		_, err := b.Complete(adminPrincipal())
		req.Error(err)
		req.Error(b.Add(Change{EntityType: "config-type", Action: ActionCreate, Body: createBody(t, eid.New(), nil)}))

		b = newTestBuilder(ctx, registry, adminPrincipal())
		b.Abort()
		_, err = b.Complete(adminPrincipal())
		req.Error(err)
	})

	t.Run("an error inside Apply rewrites ids to labels", func(t *testing.T) {
		req := require.New(t)
		b := newTestBuilder(ctx, registry, adminPrincipal())
		req.NoError(b.Add(
			Change{EntityType: "config-type", Action: ActionCreate, ReferenceId: "ct", Body: createBody(t, eid.New(), nil)},
			Change{EntityType: "config-type", Action: ActionDelete, Id: "${ct}"},
			Change{EntityType: "config-type", Action: ActionDelete, Id: "${ct}"},
		))
		_, err := b.Complete(adminPrincipal())
		apiErr := requireChangeError(t, err, 2, "")
		req.Equal(errorz.NotFoundStatus, apiErr.Status)
		notFound, ok := apiErr.Cause.(*boltz.RecordNotFoundError)
		req.True(ok, "cause is %T", apiErr.Cause)
		req.Equal("${ct}", notFound.Id)
		req.Equal("change 2: "+errorz.NotFoundMessage, models.ToApiError(err).Message)
	})
}
