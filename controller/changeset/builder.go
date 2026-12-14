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
	"bytes"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/openziti/foundation/v2/errorz"
	"github.com/openziti/ziti/v2/controller/change"
	"github.com/openziti/ziti/v2/controller/command"
	"github.com/openziti/ziti/v2/controller/permissions"
)

// Env is what the builder needs from the controller: the change set limits, the database and the
// dispatcher the finished change set goes to.
type Env interface {
	command.ChangeSetEnv
	GetCommandDispatcher() command.Dispatcher
}

// Change is one entry of a change set as a front end hands it to the Builder. Body is the JSON the
// single-entity endpoint accepts for EntityType and Action. ReferenceId declares a label and is
// allowed on a create only; Id is required on every other action and may be a reference token;
// IfExists applies to a delete only.
type Change struct {
	EntityType  string
	Action      Action
	ReferenceId string
	Id          string
	IfExists    bool
	Body        json.RawMessage
}

// Result is the outcome of one change, in change order: the change's type and action, the
// entity id it targeted or created, and the label it declared, if any.
type Result struct {
	Index       int
	EntityType  EntityType
	Action      Action
	ReferenceId string
	Id          string
}

// Builder accumulates a change set. Each change is run through its registered entry in order,
// which validates it, resolves its references, checks the caller's permission and makes the same
// manager call the single-entity endpoint makes; the command that call dispatches is captured
// rather than applied and kept with the change. Complete checks every change's permission again,
// for the principal completing the change set, and dispatches the kept commands as one change set
// command. Any failure aborts the change set: nothing is written, the error names the
// change, and the builder takes no further changes. Not safe for concurrent use.
type Builder struct {
	env       Env
	registry  *Registry
	actor     *actor
	collector *command.Collector
	labels    map[string]*label
	records   []*record
	done      bool
}

type actor struct {
	Principal
	changeCtx *change.Context
}

func (a *actor) ChangeContext() *change.Context {
	return a.changeCtx
}

// record is one accepted change: what it asked for, the id it was assigned and the command the
// manager produced for it.
type record struct {
	entityType  EntityType
	action      Action
	referenceId string
	id          string
	command     command.Command
}

// NewBuilder starts a change set for principal under changeCtx, which gains the change set's
// collector and must be used for nothing else.
func NewBuilder(env Env, registry *Registry, principal Principal, changeCtx *change.Context) *Builder {
	collector := command.NewCollector()
	changeCtx.SetCollector(collector)
	return &Builder{
		env:       env,
		registry:  registry,
		actor:     &actor{Principal: principal, changeCtx: changeCtx},
		collector: collector,
		labels:    map[string]*label{},
	}
}

// CheckChangeCount returns the error a change set of count changes is refused with when it
// exceeds the configured maximum, nil when it fits or no maximum is set. A front end that has
// the whole change set in hand checks it before examining any change.
func CheckChangeCount(env Env, count int) error {
	if limit := env.GetChangeSetConfig().MaxChanges; limit > 0 && count > int(limit) {
		return errorz.NewFieldApiError(&errorz.FieldError{
			Reason:     fmt.Sprintf("change set has %d changes, the configured maximum is %d", count, limit),
			FieldName:  "changes",
			FieldValue: count,
		})
	}
	return nil
}

// Add appends changes, in order, to the change set. A change set that would exceed the configured
// change limit is refused with CheckChangeCount's error; any other failure is returned attributed
// to its change. Either aborts the change set.
func (b *Builder) Add(changes ...Change) error {
	if b.done {
		return errors.New("change set is already complete or aborted")
	}

	if err := CheckChangeCount(b.env, len(b.records)+len(changes)); err != nil {
		b.Abort()
		return err
	}

	for _, c := range changes {
		index := len(b.records)
		if err := b.add(index, c); err != nil {
			b.Abort()
			return command.NewChangeSetError(index, c.ReferenceId, err, b.idTokens())
		}
	}
	return nil
}

// Complete dispatches the change set as principal and returns one Result per change, in change
// order. Every change is checked against principal's permissions before anything is dispatched;
// the first change principal may not make fails the change set with the unauthorized error,
// attributed to that change. A front end passes the caller as it stands at completion, which may
// differ from the principal the builder was started with. After Complete or Abort the builder is
// finished.
func (b *Builder) Complete(principal Principal) ([]Result, error) {
	if b.done {
		return nil, errors.New("change set is already complete or aborted")
	}
	b.done = true

	// every command a change produced was taken as it was made, so anything left was dispatched
	// under this context outside a change and must not ride along unexamined
	if stray := b.collector.Close(); len(stray) != 0 {
		return nil, fmt.Errorf("%d command(s) were dispatched outside the change set's changes, the first of type %T", len(stray), stray[0])
	}
	if len(b.records) == 0 {
		return nil, errorz.NewFieldApiError(&errorz.FieldError{
			Reason:     "a change set must have at least one change",
			FieldName:  "changes",
			FieldValue: 0,
		})
	}

	for i, rec := range b.records {
		if !permissions.DefaultManagementAccess().IsAllowed(newPermissionContext(principal, rec.entityType, rec.action)) {
			return nil, command.NewChangeSetError(i, rec.referenceId, errorz.NewUnauthorized(), b.idTokens())
		}
	}

	entries := make([]*command.ChangeSetEntry, len(b.records))
	for i, rec := range b.records {
		entries[i] = &command.ChangeSetEntry{
			Command:     rec.command,
			ReferenceId: rec.referenceId,
			EntityId:    rec.id,
		}
	}

	cmd := command.NewChangeSetCommand(b.actor.changeCtx, entries, b.env)
	if err := b.env.GetCommandDispatcher().Dispatch(cmd); err != nil {
		return nil, err
	}

	results := make([]Result, len(b.records))
	for i, rec := range b.records {
		results[i] = Result{Index: i, EntityType: rec.entityType, Action: rec.action, ReferenceId: rec.referenceId, Id: rec.id}
	}
	return results, nil
}

// Abort discards the change set. Nothing has been written. A later manager call made with this
// change set's context fails rather than being applied.
func (b *Builder) Abort() {
	b.done = true
	b.collector.Close()
}

func (b *Builder) add(index int, c Change) error {
	t, err := b.typeFor(c)
	if err != nil {
		return err
	}

	id := ""
	if c.Action != ActionCreate {
		if id, err = b.targetId(c); err != nil {
			return err
		}
	}

	// checked before the body is examined, so a caller without the permission learns nothing
	// about how the body would have validated
	if !permissions.DefaultManagementAccess().IsAllowed(newPermissionContext(b.actor, t.entityType, c.Action)) {
		return errorz.NewUnauthorized()
	}

	resolver := newResolver(b.labels)
	switch c.Action {
	case ActionCreate:
		if id, err = t.create(b.actor, c.Body, resolver); err != nil {
			return err
		}
		if id == "" {
			return fmt.Errorf("create of %s returned no id", c.EntityType)
		}
	case ActionUpdate:
		err = t.update(b.actor, id, c.Body, resolver)
	case ActionPatch:
		err = t.patch(b.actor, id, c.Body, resolver)
	case ActionDelete:
		if c.IfExists {
			err = t.delete.DeleteIfExists(id, b.actor.changeCtx)
		} else {
			err = t.delete.Delete(id, b.actor.changeCtx)
		}
	}
	if err != nil {
		return err
	}

	// a change is one command: the manager must not have dispatched elsewhere or not at all
	commands := b.collector.Take()
	if len(commands) != 1 {
		return fmt.Errorf("%s of %s produced %d commands", c.Action, c.EntityType, len(commands))
	}

	b.records = append(b.records, &record{
		entityType:  t.entityType,
		action:      c.Action,
		referenceId: c.ReferenceId,
		id:          id,
		command:     commands[0],
	})
	if c.ReferenceId != "" {
		b.labels[c.ReferenceId] = &label{name: c.ReferenceId, entityType: c.EntityType, id: id, index: index}
	}
	return nil
}

// typeFor checks the shape of c and returns its registered type, which supports c's action.
func (b *Builder) typeFor(c Change) (*typeEntry, error) {
	switch c.Action {
	case ActionCreate, ActionUpdate, ActionPatch, ActionDelete:
	default:
		return nil, fieldError("action", string(c.Action), "action must be one of create, update, patch and delete")
	}

	t := b.registry.lookup(c.EntityType)
	if t == nil {
		return nil, fieldError("entityType", c.EntityType, fmt.Sprintf("entity type %q is not supported in change sets", c.EntityType))
	}
	if !t.supports(c.Action) {
		return nil, fieldError("action", string(c.Action), fmt.Sprintf("entity type %q does not support %s in change sets", c.EntityType, c.Action))
	}

	if c.ReferenceId != "" {
		if c.Action != ActionCreate {
			return nil, fieldError("referenceId", c.ReferenceId, "referenceId may only be declared by a create")
		}
		if !IsValidLabel(c.ReferenceId) {
			return nil, fieldError("referenceId", c.ReferenceId, "referenceId must match "+labelPattern.String())
		}
		if b.labels[c.ReferenceId] != nil {
			return nil, fieldError("referenceId", c.ReferenceId, fmt.Sprintf("referenceId %q is already declared by change %d", c.ReferenceId, b.labels[c.ReferenceId].index))
		}
	}

	if c.Action == ActionCreate && c.Id != "" {
		return nil, fieldError("id", c.Id, "a create takes no id; the controller assigns it")
	}
	if c.Action != ActionCreate && c.Id == "" {
		return nil, fieldError("id", c.Id, fmt.Sprintf("id is required for %s", c.Action))
	}
	if c.IfExists && c.Action != ActionDelete {
		return nil, fieldError("ifExists", true, "ifExists applies to delete only")
	}

	if hasBody := len(bytes.TrimSpace(c.Body)) > 0 && !bytes.Equal(bytes.TrimSpace(c.Body), []byte("null")); c.Action == ActionDelete && hasBody {
		return nil, fieldError("body", nil, "a delete takes no body")
	} else if c.Action != ActionDelete && !hasBody {
		return nil, fieldError("body", nil, fmt.Sprintf("body is required for %s", c.Action))
	}

	return t, nil
}

// targetId resolves the id of an update, patch or delete, which may be a reference token naming
// a create of the same type.
func (b *Builder) targetId(c Change) (string, error) {
	name, isToken := ParseToken(c.Id)
	if !isToken {
		return c.Id, nil
	}
	declared := b.labels[name]
	if declared == nil {
		return "", fieldError("id", c.Id, fmt.Sprintf("no earlier create declares referenceId %q", name))
	}
	if declared.entityType != c.EntityType {
		return "", fieldError("id", c.Id, fmt.Sprintf("referenceId %q names a %s, not a %s", name, declared.entityType, c.EntityType))
	}
	return declared.id, nil
}

// newPermissionContext returns the permissions.Context for principal making action on entityType.
func newPermissionContext(principal Principal, entityType EntityType, action Action) permissions.Context {
	permAction := permissions.Update
	switch action {
	case ActionCreate:
		permAction = permissions.Create
	case ActionDelete:
		permAction = permissions.Delete
	}
	return &permissionContext{Principal: principal, entityType: entityType.Permission, action: permAction}
}

// idTokens maps the id of every labelled create so far to its token, for error attribution.
func (b *Builder) idTokens() map[string]string {
	result := map[string]string{}
	for name, l := range b.labels {
		result[l.id] = Token(name)
	}
	return result
}

func fieldError(field string, value any, reason string) error {
	return errorz.NewFieldApiError(&errorz.FieldError{
		Reason:     reason,
		FieldName:  field,
		FieldValue: value,
	})
}

// permissionContext is the permissions.Context a management request context would hold for action
// on entityType, with the Principal answering the permission checks.
type permissionContext struct {
	Principal
	entityType string
	action     permissions.Action
}

func (c *permissionContext) GetApi() permissions.Api {
	return permissions.Management
}

func (c *permissionContext) GetEntityType() string {
	return c.entityType
}

func (c *permissionContext) GetEntityAction() string {
	return c.entityType + "." + string(c.action)
}

func (c *permissionContext) GetAction() permissions.Action {
	return c.action
}

// PermissionSet is a Principal holding a fixed set of permissions.
type PermissionSet map[string]struct{}

// NewPermissionSet returns a PermissionSet holding the given permissions.
func NewPermissionSet(perms ...string) PermissionSet {
	result := PermissionSet{}
	for _, perm := range perms {
		result[perm] = struct{}{}
	}
	return result
}

func (p PermissionSet) HasPermission(permission string) bool {
	_, found := p[permission]
	return found
}
