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

// Package changeset builds a change set from the changes a front end hands it, runs each change
// through the same mapping, validation and manager call as its single-entity endpoint, and
// dispatches the collected commands as one change set command.
package changeset

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"sort"

	"github.com/go-openapi/strfmt"
	"github.com/openziti/foundation/v2/errorz"
	"github.com/openziti/ziti/v2/controller/api"
	"github.com/openziti/ziti/v2/controller/apierror"
	"github.com/openziti/ziti/v2/controller/change"
	"github.com/openziti/ziti/v2/controller/fields"
)

// Action is what a change does to its entity.
type Action string

const (
	ActionCreate Action = "create"
	ActionUpdate Action = "update"
	ActionPatch  Action = "patch"
	ActionDelete Action = "delete"
)

// EntityType names a type as a change set calls it, as the permission context names it and as
// its single-entity endpoints are mounted. Name and Permission differ only for edge routers,
// which are edge-router to a change set and router to the permission context. Path is the
// collection segment of the type's endpoints, which a result's link to the entity is built under.
type EntityType struct {
	Name       string
	Permission string
	Path       string
}

// Model is a generated request model: the body of a create, update or patch.
type Model interface {
	Validate(formats strfmt.Registry) error
	ContextValidate(ctx context.Context, formats strfmt.Registry) error
}

// Principal answers whether the caller holds a permission, the way the request's security
// context does for the single-entity routes.
type Principal interface {
	HasPermission(permission string) bool
}

// Actor is what a registered function receives: the caller's permission checks and the change
// set's change context, which every manager call takes. Nothing from the transport.
type Actor interface {
	Principal
	ChangeContext() *change.Context
}

// Deleter is the manager a delete entry calls, choosing Delete or DeleteIfExists by the change's
// ifExists flag.
type Deleter interface {
	Delete(id string, ctx *change.Context) error
	DeleteIfExists(id string, ctx *change.Context) error
}

// ResolveFunc names a model's reference fields to the Resolver, which resolves the tokens in them.
// A model with no reference fields registers a nil ResolveFunc.
type ResolveFunc[M any] func(model *M, r *Resolver)

// CreateFunc does what the create route does minus the response: the checks the route makes,
// the mapping to the model entity and the manager call, returning the new entity's id.
type CreateFunc[M any] func(actor Actor, model *M) (string, error)

// UpdateFunc does what the update route does minus the response, for the entity with the given id.
type UpdateFunc[M any] func(actor Actor, id string, model *M) error

// PatchFunc does what the patch route does minus the response. updated names the fields the
// body carried, as the route's own patch helper computes them.
type PatchFunc[M any] func(actor Actor, id string, model *M, updated fields.UpdatedFields) error

// Registry holds the entity types a change set accepts and, for each, the actions registered on
// it. Each entity router registers its own type beside its handlers. Registration is not safe for
// concurrent use and is complete before the first change set is built.
type Registry struct {
	types map[string]*typeEntry
}

func NewRegistry() *Registry {
	return &Registry{types: map[string]*typeEntry{}}
}

// typeEntry is one registered entity type with a slot per action; a nil slot is an action the
// type does not support in change sets. Each slot closes over its generated model type, so the
// builder only ever hands a slot the raw body and gets back the result of the manager call.
type typeEntry struct {
	entityType EntityType
	create     createRun
	update     modifyRun
	patch      modifyRun
	delete     Deleter
}

// createRun runs a create from its body: unmarshal, generated validation, reference resolution
// through r, then the registered function.
type createRun func(actor Actor, body json.RawMessage, r *Resolver) (string, error)

// modifyRun is an update or a patch of the entity with the given id, run the same way as a create.
type modifyRun func(actor Actor, id string, body json.RawMessage, r *Resolver) error

// typeFor returns the entry for entityType, creating it on first registration. A later
// registration must name the same permission type.
func (r *Registry) typeFor(entityType EntityType) *typeEntry {
	existing := r.types[entityType.Name]
	if existing == nil {
		existing = &typeEntry{entityType: entityType}
		r.types[entityType.Name] = existing
	} else if existing.entityType != entityType {
		panic(fmt.Sprintf("change set type %s registered with permission %q and again with %q",
			entityType.Name, existing.entityType.Permission, entityType.Permission))
	}
	return existing
}

func registeredTwice(entityType EntityType, action Action) string {
	return fmt.Sprintf("change set %s of %s registered twice", action, entityType.Name)
}

func (r *Registry) lookup(entityType string) *typeEntry {
	return r.types[entityType]
}

func (t *typeEntry) supports(action Action) bool {
	switch action {
	case ActionCreate:
		return t.create != nil
	case ActionUpdate:
		return t.update != nil
	case ActionPatch:
		return t.patch != nil
	case ActionDelete:
		return t.delete != nil
	}
	return false
}

// EntityTypes returns the names of the registered entity types, sorted.
func (r *Registry) EntityTypes() []string {
	var result []string
	for name := range r.types {
		result = append(result, name)
	}
	sort.Strings(result)
	return result
}

// parseBody decodes body as M the way the HTTP consumer does, numbers in free-form fields kept
// as json.Number, then runs the generated validation and resolves the model's reference fields
// through r.
func parseBody[M any, PM interface {
	*M
	Model
}](body json.RawMessage, resolve ResolveFunc[M], r *Resolver) (*M, error) {
	model := PM(new(M))
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if err := decoder.Decode(model); err != nil {
		return nil, apierror.NewCouldNotParseBody(apierror.GetJsonParseError(err, body))
	}
	if err := model.Validate(strfmt.Default); err != nil {
		return nil, errorz.NewCouldNotValidate(err)
	}
	if err := model.ContextValidate(context.Background(), strfmt.Default); err != nil {
		return nil, errorz.NewCouldNotValidate(err)
	}
	if resolve != nil {
		resolve(model, r)
		if err := r.Err(); err != nil {
			return nil, err
		}
	}
	return model, nil
}

// RegisterCreate registers the create of entityType: resolve names the model's reference fields
// and fn runs the create. M is the generated request model; its pointer type must be a Model.
func (r *Registry) RegisterCreate[M any, PM interface {
	*M
	Model
}](entityType EntityType, resolve ResolveFunc[M], fn CreateFunc[M]) {
	t := r.typeFor(entityType)
	if t.create != nil {
		panic(registeredTwice(entityType, ActionCreate))
	}
	t.create = func(actor Actor, body json.RawMessage, res *Resolver) (string, error) {
		model, err := parseBody[M, PM](body, resolve, res)
		if err != nil {
			return "", err
		}
		return fn(actor, model)
	}
}

// RegisterUpdate registers the update of entityType. See RegisterCreate.
func (r *Registry) RegisterUpdate[M any, PM interface {
	*M
	Model
}](entityType EntityType, resolve ResolveFunc[M], fn UpdateFunc[M]) {
	t := r.typeFor(entityType)
	if t.update != nil {
		panic(registeredTwice(entityType, ActionUpdate))
	}
	t.update = func(actor Actor, id string, body json.RawMessage, res *Resolver) error {
		model, err := parseBody[M, PM](body, resolve, res)
		if err != nil {
			return err
		}
		return fn(actor, id, model)
	}
}

// RegisterPatch registers the patch of entityType. See RegisterCreate. The fields the body
// carries are computed for fn the way the patch route computes them.
func (r *Registry) RegisterPatch[M any, PM interface {
	*M
	Model
}](entityType EntityType, resolve ResolveFunc[M], fn PatchFunc[M]) {
	t := r.typeFor(entityType)
	if t.patch != nil {
		panic(registeredTwice(entityType, ActionPatch))
	}
	t.patch = func(actor Actor, id string, body json.RawMessage, res *Resolver) error {
		model, err := parseBody[M, PM](body, resolve, res)
		if err != nil {
			return err
		}
		updated, err := api.GetFields(body)
		if err != nil {
			return apierror.NewCouldNotParseBody(err)
		}
		return fn(actor, id, model, updated)
	}
}

// RegisterDelete registers the delete of entityType, run through deleter.
func (r *Registry) RegisterDelete(entityType EntityType, deleter Deleter) {
	t := r.typeFor(entityType)
	if t.delete != nil {
		panic(registeredTwice(entityType, ActionDelete))
	}
	t.delete = deleter
}
