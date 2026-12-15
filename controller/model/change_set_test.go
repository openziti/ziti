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

package model

import (
	"errors"
	"strings"
	"testing"

	"github.com/openziti/foundation/v2/errorz"
	"github.com/openziti/ziti/v2/common/eid"
	"github.com/openziti/ziti/v2/controller/apierror"
	"github.com/openziti/ziti/v2/controller/change"
	"github.com/openziti/ziti/v2/controller/command"
	"github.com/openziti/ziti/v2/controller/models"
	"github.com/openziti/ziti/v2/controller/storage/boltz"
)

// Test_ChangeSet drives change sets through the managers and the test context's dispatcher, which
// encodes and decodes every command, so each dispatched change set round-trips its encoding.
func Test_ChangeSet(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Cleanup()

	t.Run("a context with a collector captures and one without dispatches", ctx.testChangeSetCollects)
	t.Run("two collectors do not interfere", ctx.testChangeSetCollectorsIndependent)
	t.Run("a dispatch after the collector is closed fails", ctx.testChangeSetLateDispatchFails)
	t.Run("the command round-trips its encoding", ctx.testChangeSetRoundTrip)
	t.Run("a change set applies as a unit", ctx.testChangeSetApplies)
	t.Run("a failure at change N writes nothing", ctx.testChangeSetAllOrNothing)
	t.Run("an error names the change and rewrites its ids", ctx.testChangeSetErrorAttribution)
	t.Run("the change limit is enforced before anything applies", ctx.testChangeSetLimit)
}

// newChangeSetContext returns a change context with a fresh collector attached.
func (ctx *TestContext) newChangeSetContext() (*change.Context, *command.Collector) {
	collector := command.NewCollector()
	return change.New().SetCollector(collector), collector
}

// collectConfigType dispatches a config type create under changeCtx and returns the entity, which
// carries its assigned id whether or not the create was collected.
func (ctx *TestContext) collectConfigType(changeCtx *change.Context) *ConfigType {
	configType := &ConfigType{Name: eid.New()}
	ctx.NoError(ctx.managers.ConfigType.Create(configType, changeCtx))
	return configType
}

// completeChangeSet closes the collector and builds the change set command over its commands,
// labelling each command whose entity id has a label.
func (ctx *TestContext) completeChangeSet(changeCtx *change.Context, collector *command.Collector, labels map[string]string) *command.ChangeSetCommand {
	var entries []*command.ChangeSetEntry
	for _, cmd := range collector.Close() {
		entry := &command.ChangeSetEntry{Command: cmd}
		switch typed := cmd.(type) {
		case *command.CreateEntityCommand[*ConfigType]:
			entry.EntityId = typed.Entity.Id
		case *command.DeleteEntityCommand:
			entry.EntityId = typed.Id
		}
		entry.ReferenceId = labels[entry.EntityId]
		entries = append(entries, entry)
	}
	return command.NewChangeSetCommand(changeCtx, entries, ctx)
}

func (ctx *TestContext) requireConfigTypeAbsent(id string) {
	_, err := ctx.managers.ConfigType.Read(id)
	ctx.True(boltz.IsErrNotFoundErr(err), "config type %v should not exist, got %v", id, err)
}

func (ctx *TestContext) requireConfigTypePresent(id string) {
	_, err := ctx.managers.ConfigType.Read(id)
	ctx.NoError(err, "config type %v should exist", id)
}

func (ctx *TestContext) testChangeSetCollects(t *testing.T) {
	changeCtx, collector := ctx.newChangeSetContext()

	collected := ctx.collectConfigType(changeCtx)
	ctx.NotEmpty(collected.Id, "the id is assigned before dispatch")
	ctx.requireConfigTypeAbsent(collected.Id)

	dispatched := ctx.collectConfigType(change.New())
	ctx.requireConfigTypePresent(dispatched.Id)

	commands := collector.Close()
	ctx.Len(commands, 1)
	createCmd, ok := commands[0].(*command.CreateEntityCommand[*ConfigType])
	ctx.True(ok, "collected a %T", commands[0])
	ctx.Equal(collected.Id, createCmd.Entity.Id)
}

func (ctx *TestContext) testChangeSetCollectorsIndependent(t *testing.T) {
	firstCtx, firstCollector := ctx.newChangeSetContext()
	secondCtx, secondCollector := ctx.newChangeSetContext()

	first := ctx.collectConfigType(firstCtx)
	second := ctx.collectConfigType(secondCtx)
	ctx.collectConfigType(firstCtx)

	ctx.Len(secondCollector.Close(), 1)
	firstCommands := firstCollector.Close()
	ctx.Len(firstCommands, 2)
	ctx.Equal(first.Id, firstCommands[0].(*command.CreateEntityCommand[*ConfigType]).Entity.Id)
	ctx.requireConfigTypeAbsent(first.Id)
	ctx.requireConfigTypeAbsent(second.Id)
}

func (ctx *TestContext) testChangeSetLateDispatchFails(t *testing.T) {
	changeCtx, collector := ctx.newChangeSetContext()
	ctx.collectConfigType(changeCtx)
	collector.Close()

	late := &ConfigType{Name: eid.New()}
	err := ctx.managers.ConfigType.Create(late, changeCtx)
	ctx.Error(err)
	ctx.Contains(err.Error(), "after its change set was closed")
	ctx.requireConfigTypeAbsent(late.Id)
}

func (ctx *TestContext) testChangeSetRoundTrip(t *testing.T) {
	changeCtx, collector := ctx.newChangeSetContext()
	changeCtx.SetChangeAuthorId("author").SetChangeAuthorType(change.AuthorTypeIdentity)

	first := ctx.collectConfigType(changeCtx)
	second := ctx.collectConfigType(changeCtx)
	ctx.NoError(ctx.managers.ConfigType.Delete(first.Id, changeCtx))

	cmd := ctx.completeChangeSet(changeCtx, collector, map[string]string{first.Id: "first", second.Id: "second"})
	ctx.Len(cmd.Entries, 3)

	encoded, err := cmd.Encode()
	ctx.NoError(err)
	decodedCmd, err := ctx.GetCommandDispatcher().GetDecoders().Decode(encoded)
	ctx.NoError(err)
	decoded, ok := decodedCmd.(*command.ChangeSetCommand)
	ctx.True(ok, "decoded a %T", decodedCmd)

	ctx.Equal("author", decoded.Context.GetAuthor().Id)
	ctx.Nil(decoded.Context.GetCollector())
	ctx.Same(ctx, decoded.Env, "the decoder links the command to the environment")
	ctx.Len(decoded.Entries, 3)

	for idx, entry := range cmd.Entries {
		ctx.Equal(entry.ReferenceId, decoded.Entries[idx].ReferenceId)
		ctx.Equal(entry.EntityId, decoded.Entries[idx].EntityId)
	}
	create, ok := decoded.Entries[0].Command.(*command.CreateEntityCommand[*ConfigType])
	ctx.True(ok, "change 0 decoded as %T", decoded.Entries[0].Command)
	ctx.Equal(first.Name, create.Entity.Name)
	ctx.Equal("first", decoded.Entries[0].ReferenceId)
	del, ok := decoded.Entries[2].Command.(*command.DeleteEntityCommand)
	ctx.True(ok, "change 2 decoded as %T", decoded.Entries[2].Command)
	ctx.Equal(first.Id, del.Id)
	ctx.Equal("first", decoded.Entries[2].ReferenceId)
}

func (ctx *TestContext) testChangeSetApplies(t *testing.T) {
	changeCtx, collector := ctx.newChangeSetContext()
	first := ctx.collectConfigType(changeCtx)
	second := ctx.collectConfigType(changeCtx)
	ctx.NoError(ctx.managers.ConfigType.Delete(first.Id, changeCtx))

	ctx.NoError(ctx.GetCommandDispatcher().Dispatch(ctx.completeChangeSet(changeCtx, collector, nil)))

	ctx.requireConfigTypeAbsent(first.Id)
	ctx.requireConfigTypePresent(second.Id)
}

func (ctx *TestContext) testChangeSetAllOrNothing(t *testing.T) {
	changeCtx, collector := ctx.newChangeSetContext()
	first := ctx.collectConfigType(changeCtx)
	second := ctx.collectConfigType(changeCtx)
	duplicate := &ConfigType{Name: second.Name}
	ctx.NoError(ctx.managers.ConfigType.Create(duplicate, changeCtx))

	err := ctx.GetCommandDispatcher().Dispatch(ctx.completeChangeSet(changeCtx, collector, map[string]string{duplicate.Id: "dup"}))
	ctx.Error(err)
	var changeErr *apierror.ChangeSetError
	ctx.True(errors.As(err, &changeErr), "got %T: %v", err, err)
	ctx.Equal(2, changeErr.Index)
	ctx.Equal("dup", changeErr.Label)
	apiErr := models.ToApiError(err)
	ctx.Equal(errorz.InvalidFieldStatus, apiErr.Status)
	ctx.True(strings.HasPrefix(apiErr.Message, "change 2 (dup): "), "message: %v", apiErr.Message)
	var fieldErr *errorz.FieldError
	ctx.True(errors.As(apiErr.Cause, &fieldErr), "cause is %T: %v", apiErr.Cause, apiErr.Cause)
	ctx.Equal("name", fieldErr.FieldName)

	ctx.requireConfigTypeAbsent(first.Id)
	ctx.requireConfigTypeAbsent(second.Id)
	ctx.requireConfigTypeAbsent(duplicate.Id)
}

func (ctx *TestContext) testChangeSetErrorAttribution(t *testing.T) {
	changeCtx, collector := ctx.newChangeSetContext()
	created := ctx.collectConfigType(changeCtx)
	ctx.NoError(ctx.managers.ConfigType.Delete(created.Id, changeCtx))
	ctx.NoError(ctx.managers.ConfigType.Delete(created.Id, changeCtx))

	err := ctx.GetCommandDispatcher().Dispatch(ctx.completeChangeSet(changeCtx, collector, map[string]string{created.Id: "ct"}))
	ctx.Error(err)

	apiErr := models.ToApiError(err)
	ctx.Equal(errorz.NotFoundStatus, apiErr.Status)
	ctx.Equal("change 2 (ct): "+errorz.NotFoundMessage, apiErr.Message)
	notFound, ok := apiErr.Cause.(*boltz.RecordNotFoundError)
	ctx.True(ok, "cause is %T: %v", apiErr.Cause, apiErr.Cause)
	ctx.Equal("${ct}", notFound.Id)

	ctx.requireConfigTypeAbsent(created.Id)
}

// The limit is read from the environment when Validate runs, so a decoder registered before the
// limit was set still enforces it.
func (ctx *TestContext) testChangeSetLimit(t *testing.T) {
	ctx.config.ChangeSets.MaxChanges = 1
	defer func() { ctx.config.ChangeSets.MaxChanges = 0 }()

	changeCtx, collector := ctx.newChangeSetContext()
	first := ctx.collectConfigType(changeCtx)
	second := ctx.collectConfigType(changeCtx)

	err := ctx.GetCommandDispatcher().Dispatch(ctx.completeChangeSet(changeCtx, collector, nil))
	ctx.Error(err)
	apiErr := models.ToApiError(err)
	ctx.Equal(errorz.InvalidFieldStatus, apiErr.Status)
	ctx.Contains(apiErr.Error(), "configured maximum is 1")

	ctx.requireConfigTypeAbsent(first.Id)
	ctx.requireConfigTypeAbsent(second.Id)
}
