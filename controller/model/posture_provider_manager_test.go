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
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/openziti/foundation/v2/errorz"
	"github.com/openziti/ziti/v2/common/eid"
	"github.com/openziti/ziti/v2/common/pb/edge_ctrl_pb"
	"github.com/openziti/ziti/v2/controller/change"
	"github.com/openziti/ziti/v2/controller/command"
	"github.com/openziti/ziti/v2/controller/db"
	"github.com/openziti/ziti/v2/controller/fields"
	"github.com/openziti/ziti/v2/controller/storage/boltz"
	"github.com/stretchr/testify/require"
)

var postureProviderTestTime = time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)

func newTestModelPostureProvider() *PostureProvider {
	return &PostureProvider{
		Name:                eid.New(),
		Type:                "crowdstrike",
		Enabled:             true,
		Enforcement:         db.PostureProviderEnforcementObserve,
		Endpoint:            "https://api.crowdstrike.com",
		CredentialRef:       "crowdstrike-prod",
		PollIntervalSeconds: 300,
		PollMode:            db.PostureProviderPollModePerIdentity,
		Source:              db.PostureProviderSourceManualMapping,
		Config:              map[string]interface{}{"filter": "platform_name:'Windows'"},
	}
}

func (ctx *TestContext) requireNewPostureProvider() *PostureProvider {
	provider := newTestModelPostureProvider()
	ctx.NoError(ctx.managers.PostureProvider.Create(provider, change.New()))
	return provider
}

func (ctx *TestContext) readPostureProvider(id string) *PostureProvider {
	provider, err := ctx.managers.PostureProvider.Read(id)
	ctx.NoError(err)
	return provider
}

func TestPostureProviderManager(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Cleanup()

	t.Run("create ignores system fields", ctx.testPostureProviderCreateIgnoresSystemFields)
	t.Run("update ignores system fields", ctx.testPostureProviderUpdateIgnoresSystemFields)
	t.Run("unknown type", ctx.testPostureProviderUnknownType)
	t.Run("config numbers keep their type", ctx.testPostureProviderConfigNumbers)
	t.Run("enable and disable bump the generation", ctx.testPostureProviderEnableDisable)
	t.Run("assignment", ctx.testPostureProviderAssignment)
	t.Run("poller start", ctx.testPostureProviderPollerStart)
	t.Run("generation ends are pruned", ctx.testPostureProviderGenerationEndsPruned)
	t.Run("concurrent toggles get distinct generations", ctx.testPostureProviderConcurrentToggles)
	t.Run("mappings", ctx.testPostureProviderMappings)
	t.Run("mapping validation", ctx.testPostureProviderMappingValidation)
	t.Run("mapping list", ctx.testPostureProviderMappingList)
	t.Run("applies refuse a command with no timestamp", ctx.testPostureProviderApplyRefusesMissingTimestamp)
}

func (ctx *TestContext) testPostureProviderApplyRefusesMissingTimestamp(*testing.T) {
	pm := ctx.managers.PostureProvider
	requireNoTimestamp := func(err error) {
		var apiErr *errorz.ApiError
		ctx.ErrorAs(err, &apiErr)
		ctx.ErrorContains(apiErr.Cause, "no timestamp")
	}

	provider := newTestModelPostureProvider()
	provider.Id = eid.New()
	err := pm.ApplyCreate(&command.CreateEntityCommand[*PostureProvider]{Entity: provider}, change.New().NewMutateContext())
	requireNoTimestamp(err)
	_, err = pm.Read(provider.Id)
	ctx.Error(err, "the refused create stored nothing")

	existing := ctx.requireNewPostureProvider()
	renamed := ctx.readPostureProvider(existing.Id)
	renamed.Name = eid.New()
	err = pm.ApplyUpdate(&command.UpdateEntityCommand[*PostureProvider]{Entity: renamed}, change.New().NewMutateContext())
	requireNoTimestamp(err)
	ctx.Equal(existing.Name, ctx.readPostureProvider(existing.Id).Name)
}

func (ctx *TestContext) testPostureProviderCreateIgnoresSystemFields(t *testing.T) {
	provider := newTestModelPostureProvider()
	assignedAt := postureProviderTestTime
	provider.Assignee = "ctrl1"
	provider.Generation = 7
	provider.AssignedAt = &assignedAt
	provider.GenerationFloor = 6
	provider.GenerationEnds = []db.PostureProviderGenerationEnd{{Generation: 6, EndedAt: assignedAt}}
	ctx.NoError(ctx.managers.PostureProvider.Create(provider, change.New()))

	loaded := ctx.readPostureProvider(provider.Id)
	ctx.Equal("", loaded.Assignee)
	ctx.Equal(uint32(0), loaded.Generation)
	ctx.Nil(loaded.AssignedAt)
	ctx.Equal(uint32(0), loaded.GenerationFloor)
	ctx.Empty(loaded.GenerationEnds)
}

func (ctx *TestContext) testPostureProviderUpdateIgnoresSystemFields(t *testing.T) {
	provider := ctx.requireNewPostureProvider()
	ctx.NoError(ctx.managers.PostureProvider.Assign(map[string]string{provider.Id: "ctrl1"}, changeAt(postureProviderTestTime)))

	assigned := ctx.readPostureProvider(provider.Id)
	ctx.Equal(uint32(1), assigned.Generation)

	update := ctx.readPostureProvider(provider.Id)
	update.Assignee = "ctrl2"
	update.Generation = 99
	update.GenerationFloor = 98
	update.GenerationEnds = nil
	update.Endpoint = "https://api.us-2.crowdstrike.com"
	ctx.NoError(ctx.managers.PostureProvider.Update(update, nil, change.New()))

	loaded := ctx.readPostureProvider(provider.Id)
	ctx.Equal("https://api.us-2.crowdstrike.com", loaded.Endpoint)
	ctx.Equal(assigned.Assignee, loaded.Assignee)
	ctx.Equal(assigned.Generation, loaded.Generation)
	ctx.Equal(assigned.GenerationFloor, loaded.GenerationFloor)
	ctx.Equal(assigned.GenerationEnds, loaded.GenerationEnds)

	patch := &PostureProvider{}
	patch.Id = provider.Id
	patch.Generation = 99
	patch.Assignee = "ctrl2"
	checker := fields.UpdatedFieldsMap{
		db.FieldPostureProviderGeneration: struct{}{},
		db.FieldPostureProviderAssignee:   struct{}{},
	}
	ctx.NoError(ctx.managers.PostureProvider.Update(patch, checker, change.New()))

	loaded = ctx.readPostureProvider(provider.Id)
	ctx.Equal(assigned.Assignee, loaded.Assignee)
	ctx.Equal(assigned.Generation, loaded.Generation)
}

func (ctx *TestContext) testPostureProviderUnknownType(t *testing.T) {
	provider := newTestModelPostureProvider()
	provider.Type = "intune"
	err := ctx.managers.PostureProvider.Create(provider, change.New())
	ctx.Error(err)
	ctx.Contains(err.Error(), `unknown posture provider type "intune"`)

	provider = ctx.requireNewPostureProvider()
	patch := &PostureProvider{}
	patch.Id = provider.Id
	patch.Type = "intune"
	err = ctx.managers.PostureProvider.Update(patch, fields.UpdatedFieldsMap{db.FieldPostureProviderType: struct{}{}}, change.New())
	ctx.Error(err)
}

func (ctx *TestContext) testPostureProviderEnableDisable(t *testing.T) {
	provider := ctx.requireNewPostureProvider()
	ctx.NoError(ctx.managers.PostureProvider.Assign(map[string]string{provider.Id: "ctrl1"}, changeAt(postureProviderTestTime)))

	disableAt := postureProviderTestTime.Add(time.Minute)
	patch := &PostureProvider{Enabled: false}
	patch.Id = provider.Id
	enabledField := fields.UpdatedFieldsMap{db.FieldPostureProviderEnabled: struct{}{}}
	ctx.NoError(ctx.managers.PostureProvider.Update(patch, enabledField, changeAt(disableAt)))

	loaded := ctx.readPostureProvider(provider.Id)
	ctx.False(loaded.Enabled)
	ctx.Equal(uint32(2), loaded.Generation)
	ctx.Equal(uint32(2), loaded.GenerationFloor)
	ctx.Equal("", loaded.Assignee)
	ctx.Nil(loaded.AssignedAt)
	ctx.Equal([]db.PostureProviderGenerationEnd{
		{Generation: 0, EndedAt: postureProviderTestTime},
		{Generation: 1, EndedAt: disableAt},
	}, loaded.GenerationEnds)

	// disabling again changes nothing
	ctx.NoError(ctx.managers.PostureProvider.Update(patch, enabledField, changeAt(disableAt.Add(time.Minute))))
	ctx.Equal(uint32(2), ctx.readPostureProvider(provider.Id).Generation)

	enableAt := disableAt.Add(time.Hour)
	patch.Enabled = true
	ctx.NoError(ctx.managers.PostureProvider.Update(patch, enabledField, changeAt(enableAt)))

	loaded = ctx.readPostureProvider(provider.Id)
	ctx.True(loaded.Enabled)
	ctx.Equal(uint32(3), loaded.Generation)
	ctx.Equal(uint32(2), loaded.GenerationFloor)
	ctx.Equal("", loaded.Assignee)
	ctx.Nil(loaded.AssignedAt)
	ctx.Equal(db.PostureProviderGenerationEnd{Generation: 2, EndedAt: enableAt}, loaded.GenerationEnds[2])
}

func (ctx *TestContext) testPostureProviderAssignment(t *testing.T) {
	provider := ctx.requireNewPostureProvider()
	disabled := newTestModelPostureProvider()
	disabled.Enabled = false
	ctx.NoError(ctx.managers.PostureProvider.Create(disabled, change.New()))

	ctx.NoError(ctx.managers.PostureProvider.Assign(map[string]string{
		provider.Id: "ctrl1",
		disabled.Id: "ctrl1",
		eid.New():   "ctrl1",
	}, changeAt(postureProviderTestTime)))

	loaded := ctx.readPostureProvider(provider.Id)
	ctx.Equal("ctrl1", loaded.Assignee)
	ctx.Equal(uint32(1), loaded.Generation)
	ctx.Equal(postureProviderTestTime, *loaded.AssignedAt)

	loadedDisabled := ctx.readPostureProvider(disabled.Id)
	ctx.Equal("", loadedDisabled.Assignee)
	ctx.Equal(uint32(0), loadedDisabled.Generation)

	// same assignee is a no-op
	ctx.NoError(ctx.managers.PostureProvider.Assign(map[string]string{provider.Id: "ctrl1"}, changeAt(postureProviderTestTime.Add(time.Minute))))
	ctx.Equal(uint32(1), ctx.readPostureProvider(provider.Id).Generation)

	reassignAt := postureProviderTestTime.Add(time.Hour)
	ctx.NoError(ctx.managers.PostureProvider.Assign(map[string]string{provider.Id: "ctrl2"}, changeAt(reassignAt)))
	loaded = ctx.readPostureProvider(provider.Id)
	ctx.Equal("ctrl2", loaded.Assignee)
	ctx.Equal(uint32(2), loaded.Generation)
	ctx.Equal(reassignAt, *loaded.AssignedAt)
	ctx.Equal(uint32(0), loaded.GenerationFloor)

	ctx.NoError(ctx.managers.PostureProvider.Assign(map[string]string{provider.Id: ""}, changeAt(reassignAt.Add(time.Minute))))
	loaded = ctx.readPostureProvider(provider.Id)
	ctx.Equal("", loaded.Assignee)
	ctx.Equal(uint32(3), loaded.Generation)
	ctx.Nil(loaded.AssignedAt)
}

func (ctx *TestContext) testPostureProviderPollerStart(t *testing.T) {
	provider := ctx.requireNewPostureProvider()

	// an unassigned provider has no assignee for an empty controller id to match
	err := ctx.managers.PostureProvider.StartPoller(provider.Id, "", changeAt(postureProviderTestTime))
	ctx.Error(err)
	ctx.Contains(err.Error(), "is not the assignee")
	unassigned := ctx.readPostureProvider(provider.Id)
	ctx.Equal(uint32(0), unassigned.Generation)
	ctx.Nil(unassigned.AssignedAt)
	ctx.Empty(unassigned.GenerationEnds)

	ctx.NoError(ctx.managers.PostureProvider.Assign(map[string]string{provider.Id: "ctrl1"}, changeAt(postureProviderTestTime)))

	err = ctx.managers.PostureProvider.StartPoller(provider.Id, "ctrl2", changeAt(postureProviderTestTime.Add(time.Minute)))
	ctx.Error(err)
	ctx.Contains(err.Error(), "is not the assignee")
	ctx.Equal(uint32(1), ctx.readPostureProvider(provider.Id).Generation)

	startAt := postureProviderTestTime.Add(2 * time.Minute)
	ctx.NoError(ctx.managers.PostureProvider.StartPoller(provider.Id, "ctrl1", changeAt(startAt)))
	loaded := ctx.readPostureProvider(provider.Id)
	ctx.Equal("ctrl1", loaded.Assignee)
	ctx.Equal(uint32(2), loaded.Generation)
	ctx.Equal(startAt, *loaded.AssignedAt)
}

func (ctx *TestContext) testPostureProviderGenerationEndsPruned(t *testing.T) {
	provider := ctx.requireNewPostureProvider()
	ctx.NoError(ctx.managers.PostureProvider.Assign(map[string]string{provider.Id: "ctrl1"}, changeAt(postureProviderTestTime)))

	// exactly a TTL later, the first end is still kept
	atTtl := postureProviderTestTime.Add(db.PostureTombstoneTTL)
	ctx.NoError(ctx.managers.PostureProvider.Assign(map[string]string{provider.Id: "ctrl2"}, changeAt(atTtl)))
	ctx.Len(ctx.readPostureProvider(provider.Id).GenerationEnds, 2)

	pastTtl := atTtl.Add(time.Second)
	ctx.NoError(ctx.managers.PostureProvider.Assign(map[string]string{provider.Id: "ctrl1"}, changeAt(pastTtl)))
	loaded := ctx.readPostureProvider(provider.Id)
	ctx.Equal([]db.PostureProviderGenerationEnd{
		{Generation: 1, EndedAt: atTtl},
		{Generation: 2, EndedAt: pastTtl},
	}, loaded.GenerationEnds)
}

func (ctx *TestContext) testPostureProviderConcurrentToggles(t *testing.T) {
	provider := ctx.requireNewPostureProvider()

	const updates = 10
	errs := make(chan error, updates)
	var wg sync.WaitGroup
	for i := 0; i < updates; i++ {
		wg.Add(1)
		go func(enabled bool) {
			defer wg.Done()
			patch := &PostureProvider{Enabled: enabled}
			patch.Id = provider.Id
			errs <- ctx.managers.PostureProvider.Update(patch, fields.UpdatedFieldsMap{db.FieldPostureProviderEnabled: struct{}{}}, change.New())
		}(i%2 == 0)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		ctx.NoError(err)
	}

	loaded := ctx.readPostureProvider(provider.Id)
	// the provider starts enabled and half the updates disable it, so at least one must bump
	ctx.GreaterOrEqual(loaded.Generation, uint32(1))
	ctx.Equal(int(loaded.Generation), len(loaded.GenerationEnds), "every bump must end a distinct generation")
	for i, end := range loaded.GenerationEnds {
		ctx.Equal(uint32(i), end.Generation)
	}
}

type recordingPostureProviderChanges struct {
	sync.Mutex
	changes []*edge_ctrl_pb.DataState_PostureProviderChange
}

func (self *recordingPostureProviderChanges) HandlePostureProviderChange(_ boltz.MutateContext, change *edge_ctrl_pb.DataState_PostureProviderChange) {
	self.Lock()
	defer self.Unlock()
	self.changes = append(self.changes, change)
}

func (self *recordingPostureProviderChanges) take() []*edge_ctrl_pb.DataState_PostureProviderChange {
	self.Lock()
	defer self.Unlock()
	result := self.changes
	self.changes = nil
	return result
}

func (ctx *TestContext) recordPostureProviderChanges() *recordingPostureProviderChanges {
	recorder := &recordingPostureProviderChanges{}
	ctx.GetDb().SetContextDecorator(func(mctx boltz.MutateContext) {
		mctx.UpdateContext(func(c context.Context) context.Context {
			return context.WithValue(c, db.AppEnvKey, recorder)
		})
	})
	return recorder
}

func (ctx *TestContext) requireMappings(providerId string, expected map[string]string) {
	mappings, total, err := ctx.managers.PostureProvider.ListMappings(providerId, 0, 1000, "", "")
	ctx.NoError(err)
	actual := map[string]string{}
	for _, m := range mappings {
		actual[m.IdentityId] = m.ExternalId
	}
	ctx.Equal(expected, actual)
	ctx.Equal(int64(len(expected)), total)
}

func requireChange(t *testing.T, change *edge_ctrl_pb.DataState_PostureProviderChange, providerId string, add bool, ids ...string) {
	t.Helper()
	require.Equal(t, providerId, change.ProviderId)
	require.Equal(t, add, change.Add)
	require.Equal(t, ids, change.IdentityIds)
}

func (ctx *TestContext) testPostureProviderMappings(t *testing.T) {
	recorder := ctx.recordPostureProviderChanges()
	defer ctx.GetDb().SetContextDecorator(nil)

	provider := ctx.requireNewPostureProvider()
	pm := ctx.managers.PostureProvider

	var ids []string
	for i := 0; i < 4; i++ {
		ids = append(ids, ctx.requireNewIdentity(false).Id)
	}
	recorder.take()

	ctx.NoError(pm.SetMappings(provider.Id, []PostureProviderMapping{
		{IdentityId: ids[0], ExternalId: "ext-0"},
		{IdentityId: ids[1], ExternalId: "ext-1"},
	}, change.New()))
	ctx.requireMappings(provider.Id, map[string]string{ids[0]: "ext-0", ids[1]: "ext-1"})
	changes := recorder.take()
	ctx.Len(changes, 1)
	requireChange(t, changes[0], provider.Id, true, sortedIds(ids[0], ids[1])...)

	// set: drop ids[0], re-key ids[1], add ids[2]
	ctx.NoError(pm.SetMappings(provider.Id, []PostureProviderMapping{
		{IdentityId: ids[1], ExternalId: "ext-1b"},
		{IdentityId: ids[2], ExternalId: "ext-2"},
	}, change.New()))
	ctx.requireMappings(provider.Id, map[string]string{ids[1]: "ext-1b", ids[2]: "ext-2"})
	changes = recorder.take()
	ctx.Len(changes, 2)
	requireChange(t, changes[0], provider.Id, true, ids[2])
	requireChange(t, changes[1], provider.Id, false, ids[0])

	// re-key only emits nothing
	ctx.NoError(pm.AddMappings(provider.Id, []PostureProviderMapping{{IdentityId: ids[1], ExternalId: "ext-1c"}}, change.New()))
	ctx.Empty(recorder.take())

	// swap two identities' keys in one command
	ctx.NoError(pm.AddMappings(provider.Id, []PostureProviderMapping{
		{IdentityId: ids[1], ExternalId: "ext-2"},
		{IdentityId: ids[2], ExternalId: "ext-1c"},
	}, change.New()))
	ctx.requireMappings(provider.Id, map[string]string{ids[1]: "ext-2", ids[2]: "ext-1c"})
	ctx.Empty(recorder.take())

	// an external id held by an identity that keeps it is a conflict
	err := pm.AddMappings(provider.Id, []PostureProviderMapping{{IdentityId: ids[3], ExternalId: "ext-2"}}, change.New())
	ctx.Error(err)
	ctx.Contains(err.Error(), "already mapped to other identities")

	// unless the same command removes or re-keys the holder, which only set can do
	ctx.NoError(pm.SetMappings(provider.Id, []PostureProviderMapping{
		{IdentityId: ids[2], ExternalId: "ext-1c"},
		{IdentityId: ids[3], ExternalId: "ext-2"},
	}, change.New()))
	ctx.requireMappings(provider.Id, map[string]string{ids[2]: "ext-1c", ids[3]: "ext-2"})
	recorder.take()

	ctx.NoError(pm.RemoveMappings(provider.Id, []string{ids[3], ids[0], eid.New()}, change.New()))
	ctx.requireMappings(provider.Id, map[string]string{ids[2]: "ext-1c"})
	changes = recorder.take()
	ctx.Len(changes, 1)
	requireChange(t, changes[0], provider.Id, false, ids[3])

	// identity delete clears its mapping and notifies
	ctx.NoError(ctx.managers.Identity.Delete(ids[2], change.New()))
	ctx.requireMappings(provider.Id, map[string]string{})
	changes = recorder.take()
	ctx.Len(changes, 1)
	requireChange(t, changes[0], provider.Id, false, ids[2])
}

func sortedIds(ids ...string) []string {
	result := append([]string(nil), ids...)
	for i := 1; i < len(result); i++ {
		for j := i; j > 0 && result[j] < result[j-1]; j-- {
			result[j], result[j-1] = result[j-1], result[j]
		}
	}
	return result
}

func (ctx *TestContext) testPostureProviderMappingValidation(t *testing.T) {
	provider := ctx.requireNewPostureProvider()
	pm := ctx.managers.PostureProvider
	identity := ctx.requireNewIdentity(false)
	other := ctx.requireNewIdentity(false)

	err := pm.AddMappings(provider.Id, []PostureProviderMapping{{IdentityId: eid.New(), ExternalId: "ext"}}, change.New())
	ctx.Error(err)
	ctx.Contains(err.Error(), "identities not found")

	err = pm.AddMappings(eid.New(), []PostureProviderMapping{{IdentityId: identity.Id, ExternalId: "ext"}}, change.New())
	ctx.Error(err)

	err = pm.AddMappings(provider.Id, []PostureProviderMapping{
		{IdentityId: identity.Id, ExternalId: "ext"},
		{IdentityId: other.Id, ExternalId: "ext"},
	}, change.New())
	ctx.Error(err)
	ctx.Contains(err.Error(), "appears more than once")

	for _, bad := range []string{"", " ext", "ext\n", "e\x00xt", string(make([]byte, db.PostureProviderMaxExternalIdBytes+1))} {
		err = pm.AddMappings(provider.Id, []PostureProviderMapping{{IdentityId: identity.Id, ExternalId: bad}}, change.New())
		ctx.Errorf(err, "external id %q should be refused", bad)
	}

	tooMany := make([]PostureProviderMapping, PostureProviderMaxMappingsPerCommand+1)
	for i := range tooMany {
		tooMany[i] = PostureProviderMapping{IdentityId: fmt.Sprintf("id-%d", i), ExternalId: fmt.Sprintf("ext-%d", i)}
	}
	err = pm.AddMappings(provider.Id, tooMany, change.New())
	ctx.Error(err)
	ctx.Contains(err.Error(), "at most 10000")

	ctx.requireMappings(provider.Id, map[string]string{})
}

func (ctx *TestContext) testPostureProviderMappingList(t *testing.T) {
	provider := ctx.requireNewPostureProvider()
	pm := ctx.managers.PostureProvider

	var mappings []PostureProviderMapping
	for i := 0; i < 5; i++ {
		identity := ctx.requireNewIdentity(false)
		mappings = append(mappings, PostureProviderMapping{IdentityId: identity.Id, ExternalId: fmt.Sprintf("ext-%d", i)})
	}
	ctx.NoError(pm.SetMappings(provider.Id, mappings, change.New()))

	all, total, err := pm.ListMappings(provider.Id, 0, 10, "", "")
	ctx.NoError(err)
	ctx.Equal(int64(5), total)
	ctx.Len(all, 5)

	page, total, err := pm.ListMappings(provider.Id, 2, 2, "", "")
	ctx.NoError(err)
	ctx.Equal(int64(5), total)
	ctx.Equal(all[2:4], page)

	byIdentity, total, err := pm.ListMappings(provider.Id, 0, 10, mappings[3].IdentityId, "")
	ctx.NoError(err)
	ctx.Equal(int64(1), total)
	ctx.Equal([]PostureProviderMapping{mappings[3]}, byIdentity)

	byExternal, _, err := pm.ListMappings(provider.Id, 0, 10, "", "ext-1")
	ctx.NoError(err)
	ctx.Equal([]PostureProviderMapping{mappings[1]}, byExternal)

	mismatch, total, err := pm.ListMappings(provider.Id, 0, 10, mappings[1].IdentityId, "ext-2")
	ctx.NoError(err)
	ctx.Equal(int64(0), total)
	ctx.Empty(mismatch)

	_, _, err = pm.ListMappings(eid.New(), 0, 10, "", "")
	ctx.Error(err)
}

func (ctx *TestContext) testPostureProviderConfigNumbers(*testing.T) {
	provider := newTestModelPostureProvider()
	provider.Config = map[string]interface{}{
		"pageSize": int64(9007199254740993),
		"ratio":    1.5,
		"whole":    float64(5),
		"big":      float64(1e20),
		"edge":     float64(9.3e18),
		"nested":   map[string]interface{}{"ids": []interface{}{int64(1), int64(2)}},
	}
	// the test dispatcher encodes and decodes the command, so this covers the round trip
	ctx.NoError(ctx.managers.PostureProvider.Create(provider, change.New()))

	config := ctx.readPostureProvider(provider.Id).Config
	ctx.Equal(int64(9007199254740993), config["pageSize"])
	ctx.Equal(1.5, config["ratio"])
	ctx.Equal(float64(5), config["whole"])
	ctx.Equal(float64(1e20), config["big"])
	ctx.Equal(float64(9.3e18), config["edge"])
	ctx.Equal([]interface{}{int64(1), int64(2)}, config["nested"].(map[string]interface{})["ids"])
}

// TestPostureProviderApplyIsDeterministic applies the same commands on two controllers and compares
// the system-managed fields, which must come from the command and not from the applying controller.
func TestPostureProviderApplyIsDeterministic(t *testing.T) {
	run := func() *PostureProvider {
		ctx := NewTestContext(t)
		defer ctx.Cleanup()

		provider := newTestModelPostureProvider()
		provider.Id = "pp1"
		provider.Name = "pp1"
		ctx.NoError(ctx.managers.PostureProvider.Create(provider, changeAt(postureProviderTestTime.Add(-time.Minute))))

		pm := ctx.managers.PostureProvider
		ctx.NoError(pm.Assign(map[string]string{"pp1": "ctrl1"}, changeAt(postureProviderTestTime)))
		ctx.NoError(pm.StartPoller("pp1", "ctrl1", changeAt(postureProviderTestTime.Add(time.Minute))))
		patch := &PostureProvider{Enabled: false}
		patch.Id = "pp1"
		ctx.NoError(pm.Update(patch, fields.UpdatedFieldsMap{db.FieldPostureProviderEnabled: struct{}{}}, changeAt(postureProviderTestTime.Add(time.Hour))))

		time.Sleep(10 * time.Millisecond)
		return ctx.readPostureProvider("pp1")
	}

	first := run()
	second := run()

	require.Equal(t, first.Generation, second.Generation)
	require.Equal(t, first.GenerationFloor, second.GenerationFloor)
	require.Equal(t, first.GenerationEnds, second.GenerationEnds)
	require.Equal(t, first.Assignee, second.Assignee)
	require.Equal(t, first.AssignedAt, second.AssignedAt)
	require.Equal(t, first.CreatedAt, second.CreatedAt)
	require.Equal(t, first.UpdatedAt, second.UpdatedAt)
}
