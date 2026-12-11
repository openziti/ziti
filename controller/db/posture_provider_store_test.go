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

package db

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/openziti/ziti/v2/common/eid"
	"github.com/openziti/ziti/v2/common/pb/edge_ctrl_pb"
	"github.com/openziti/ziti/v2/controller/storage/boltz"
	"github.com/openziti/ziti/v2/controller/storage/boltztest"
	"go.etcd.io/bbolt"
)

func Test_PostureProviderStore(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Cleanup()

	t.Run("crud", ctx.testPostureProviderCrud)
	t.Run("validation", ctx.testPostureProviderValidation)
	t.Run("mappings", ctx.testPostureProviderMappings)
	t.Run("identity delete clears mappings", ctx.testPostureProviderIdentityDelete)
	t.Run("provider delete clears index", ctx.testPostureProviderDelete)
}

func newTestPostureProvider() *PostureProvider {
	return &PostureProvider{
		BaseExtEntity:       *boltz.NewExtEntity(eid.New(), nil),
		Name:                eid.New(),
		Type:                "crowdstrike",
		Enabled:             true,
		Enforcement:         PostureProviderEnforcementObserve,
		Endpoint:            "https://api.crowdstrike.com",
		CredentialRef:       "crowdstrike-prod",
		PollIntervalSeconds: 300,
		PollMode:            PostureProviderPollModePerIdentity,
		Source:              PostureProviderSourceManualMapping,
		KeepPaths:           []string{"/device/platform"},
		Config:              map[string]interface{}{"filter": "platform_name:'Windows'"},
	}
}

func (ctx *TestContext) testPostureProviderCrud(*testing.T) {
	ctx.CleanupAll()

	provider := newTestPostureProvider()
	boltztest.RequireCreate(ctx, provider)
	boltztest.ValidateBaseline(ctx, provider)

	assignedAt := time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)
	provider.Assignee = "ctrl1"
	provider.Generation = 3
	provider.AssignedAt = &assignedAt
	provider.GenerationFloor = 2
	provider.GenerationEnds = []PostureProviderGenerationEnd{
		{Generation: 1, EndedAt: assignedAt.Add(-2 * time.Hour)},
		{Generation: 2, EndedAt: assignedAt},
	}
	boltztest.RequireUpdate(ctx, provider)
	boltztest.ValidateUpdated(ctx, provider)

	provider.Name = ""
	ctx.Error(boltztest.Update(ctx, provider))
}

func (ctx *TestContext) testPostureProviderValidation(*testing.T) {
	ctx.CleanupAll()

	cases := []struct {
		name   string
		modify func(p *PostureProvider)
		err    string
	}{
		{"missing type", func(p *PostureProvider) { p.Type = "" }, "type is required"},
		{"bad enforcement", func(p *PostureProvider) { p.Enforcement = "audit" }, "enforcement must be"},
		{"http endpoint", func(p *PostureProvider) { p.Endpoint = "http://api.crowdstrike.com" }, "must be an https URL"},
		{"relative endpoint", func(p *PostureProvider) { p.Endpoint = "api.crowdstrike.com" }, "must be an https URL"},
		{"no host", func(p *PostureProvider) { p.Endpoint = "https:///path" }, "must include a host"},
		{"blank credential ref", func(p *PostureProvider) { p.CredentialRef = " " }, "credentialRef is required"},
		{"scheme-prefixed credential ref", func(p *PostureProvider) { p.CredentialRef = "inline:abc" }, "must not contain ':'"},
		{"short interval", func(p *PostureProvider) { p.PollIntervalSeconds = 59 }, "pollIntervalSeconds must be between"},
		{"long interval", func(p *PostureProvider) { p.PollIntervalSeconds = 86401 }, "pollIntervalSeconds must be between"},
		{"enumerate", func(p *PostureProvider) { p.PollMode = "enumerate" }, "pollMode must be perIdentity"},
		{"derived source", func(p *PostureProvider) { p.Source = "identity.externalId" }, "source must be manual-mapping"},
		{"relative pointer", func(p *PostureProvider) { p.KeepPaths = []string{"device"} }, "invalid keep path"},
		{"unknown escape", func(p *PostureProvider) { p.KeepPaths = []string{"/device/~2score"} }, "invalid escape"},
		{"trailing tilde", func(p *PostureProvider) { p.KeepPaths = []string{"/device/~"} }, "invalid escape"},
		{"root pointer", func(p *PostureProvider) { p.KeepPaths = []string{""} }, "root pointer"},
		{"slash alone", func(p *PostureProvider) { p.KeepPaths = []string{"/"} }, "segment 1 is empty"},
		{"empty segment", func(p *PostureProvider) { p.KeepPaths = []string{"/device//os"} }, "segment 2 is empty"},
		{"too many keep paths", func(p *PostureProvider) {
			p.KeepPaths = nil
			for i := 0; i <= PostureProviderMaxKeepPaths; i++ {
				p.KeepPaths = append(p.KeepPaths, "/a")
			}
		}, "at most 32 keepPaths"},
	}

	for _, c := range cases {
		provider := newTestPostureProvider()
		c.modify(provider)
		err := boltztest.Create(ctx, provider)
		ctx.Errorf(err, c.name)
		if err != nil {
			ctx.Truef(strings.Contains(err.Error(), c.err), "%s: expected %q in %q", c.name, c.err, err.Error())
		}
	}

	provider := newTestPostureProvider()
	provider.PollIntervalSeconds = PostureProviderMinPollIntervalSeconds
	boltztest.RequireCreate(ctx, provider)

	provider = newTestPostureProvider()
	provider.PollIntervalSeconds = PostureProviderMaxPollIntervalSeconds
	boltztest.RequireCreate(ctx, provider)

	provider = newTestPostureProvider()
	provider.KeepPaths = []string{"/a~1b/c~0d"}
	boltztest.RequireCreate(ctx, provider)
}

func (ctx *TestContext) testPostureProviderMappings(*testing.T) {
	ctx.CleanupAll()

	provider := newTestPostureProvider()
	boltztest.RequireCreate(ctx, provider)
	store := ctx.stores.PostureProvider

	ctx.update(func(mctx boltz.MutateContext) {
		ctx.NoError(store.SetMapping(mctx, provider.Id, "id-b", "ext-2"))
		ctx.NoError(store.SetMapping(mctx, provider.Id, "id-a", "ext-1"))
		ctx.NoError(store.SetMapping(mctx, provider.Id, "id-c", "ext-3"))

		err := store.SetMapping(mctx, provider.Id, "id-d", "ext-1")
		ctx.Error(err)
		ctx.Contains(err.Error(), "already mapped to identity id-a")
	})

	ctx.view(func(tx *bbolt.Tx) {
		externalId, found := store.GetMappedExternalId(tx, provider.Id, "id-a")
		ctx.True(found)
		ctx.Equal("ext-1", externalId)

		identityId, found := store.GetMappedIdentityId(tx, provider.Id, "ext-2")
		ctx.True(found)
		ctx.Equal("id-b", identityId)

		ctx.Equal(int64(3), store.CountMappings(tx, provider.Id))
		ctx.Equal([]string{provider.Id}, store.GetProviderIdsForIdentity(tx, "id-c"))

		var order []string
		store.IterateMappings(tx, provider.Id, "", func(identityId, _ string) bool {
			order = append(order, identityId)
			return true
		})
		ctx.Equal([]string{"id-a", "id-b", "id-c"}, order)

		order = nil
		store.IterateMappings(tx, provider.Id, "id-b", func(identityId, _ string) bool {
			order = append(order, identityId)
			return len(order) < 1
		})
		ctx.Equal([]string{"id-b"}, order)
	})

	// remapping an identity frees its previous external id
	ctx.update(func(mctx boltz.MutateContext) {
		ctx.NoError(store.SetMapping(mctx, provider.Id, "id-a", "ext-9"))
		ctx.NoError(store.SetMapping(mctx, provider.Id, "id-d", "ext-1"))
	})

	ctx.update(func(mctx boltz.MutateContext) {
		removed, err := store.RemoveMapping(mctx, provider.Id, "id-b")
		ctx.NoError(err)
		ctx.True(removed)

		removed, err = store.RemoveMapping(mctx, provider.Id, "id-b")
		ctx.NoError(err)
		ctx.False(removed)
	})

	ctx.view(func(tx *bbolt.Tx) {
		_, found := store.GetMappedIdentityId(tx, provider.Id, "ext-2")
		ctx.False(found)
		ctx.Empty(store.GetProviderIdsForIdentity(tx, "id-b"))

		identityId, _ := store.GetMappedIdentityId(tx, provider.Id, "ext-1")
		ctx.Equal("id-d", identityId)
		ctx.Equal(int64(3), store.CountMappings(tx, provider.Id))
	})
}

type recordingPostureProviderChangeHandler struct {
	sync.Mutex
	changes []*edge_ctrl_pb.DataState_PostureProviderChange
}

func (self *recordingPostureProviderChangeHandler) HandlePostureProviderChange(_ boltz.MutateContext, change *edge_ctrl_pb.DataState_PostureProviderChange) {
	self.Lock()
	defer self.Unlock()
	self.changes = append(self.changes, change)
}

func (ctx *TestContext) testPostureProviderIdentityDelete(*testing.T) {
	ctx.CleanupAll()

	identity := ctx.RequireNewIdentity(eid.New(), false)
	other := ctx.RequireNewIdentity(eid.New(), false)
	provider1 := newTestPostureProvider()
	boltztest.RequireCreate(ctx, provider1)
	provider2 := newTestPostureProvider()
	boltztest.RequireCreate(ctx, provider2)
	store := ctx.stores.PostureProvider

	ctx.update(func(mctx boltz.MutateContext) {
		ctx.NoError(store.SetMapping(mctx, provider1.Id, identity.Id, "ext-1"))
		ctx.NoError(store.SetMapping(mctx, provider2.Id, identity.Id, "ext-2"))
		ctx.NoError(store.SetMapping(mctx, provider1.Id, other.Id, "ext-3"))
	})

	handler := &recordingPostureProviderChangeHandler{}
	mctx := boltz.NewMutateContext(context.WithValue(context.Background(), AppEnvKey, handler))
	ctx.NoError(ctx.GetDb().Update(mctx, func(mctx boltz.MutateContext) error {
		return ctx.stores.Identity.DeleteById(mctx, identity.Id)
	}))

	ctx.view(func(tx *bbolt.Tx) {
		_, found := store.GetMappedExternalId(tx, provider1.Id, identity.Id)
		ctx.False(found)
		_, found = store.GetMappedIdentityId(tx, provider2.Id, "ext-2")
		ctx.False(found)
		ctx.Empty(store.GetProviderIdsForIdentity(tx, identity.Id))

		_, found = store.GetMappedExternalId(tx, provider1.Id, other.Id)
		ctx.True(found)
	})

	handler.Lock()
	defer handler.Unlock()
	ctx.Len(handler.changes, 2)
	providerIds := map[string]bool{}
	for _, change := range handler.changes {
		ctx.False(change.Add)
		ctx.Equal([]string{identity.Id}, change.IdentityIds)
		providerIds[change.ProviderId] = true
	}
	ctx.Equal(map[string]bool{provider1.Id: true, provider2.Id: true}, providerIds)
}

func (ctx *TestContext) testPostureProviderDelete(*testing.T) {
	ctx.CleanupAll()

	provider1 := newTestPostureProvider()
	boltztest.RequireCreate(ctx, provider1)
	provider2 := newTestPostureProvider()
	boltztest.RequireCreate(ctx, provider2)
	store := ctx.stores.PostureProvider

	ctx.update(func(mctx boltz.MutateContext) {
		ctx.NoError(store.SetMapping(mctx, provider1.Id, "id-a", "ext-1"))
		ctx.NoError(store.SetMapping(mctx, provider2.Id, "id-a", "ext-1"))
	})

	boltztest.RequireDelete(ctx, provider1)

	ctx.view(func(tx *bbolt.Tx) {
		ctx.Equal([]string{provider2.Id}, store.GetProviderIdsForIdentity(tx, "id-a"))
		ctx.Equal(int64(0), store.CountMappings(tx, provider1.Id))
	})
}

func (ctx *TestContext) update(f func(mctx boltz.MutateContext)) {
	ctx.NoError(ctx.GetDb().Update(nil, func(mctx boltz.MutateContext) error {
		f(mctx)
		return nil
	}))
}

func (ctx *TestContext) view(f func(tx *bbolt.Tx)) {
	ctx.NoError(ctx.GetDb().View(func(tx *bbolt.Tx) error {
		f(tx)
		return nil
	}))
}
