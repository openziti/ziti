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
	"slices"
	"testing"
	"time"

	"github.com/openziti/ziti/v2/common/eid"
	"github.com/openziti/ziti/v2/controller/change"
	"github.com/openziti/ziti/v2/controller/storage/boltz"
	"github.com/openziti/ziti/v2/controller/storage/boltztest"
	"go.etcd.io/bbolt"
)

func Test_RebuildIdentityDisabledUntilIndex(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Cleanup()

	disabledAt := time.Now().UTC().Truncate(time.Second)
	newDisabledIdentity := func(disabledUntil *time.Time) *Identity {
		identity := &Identity{
			BaseExtEntity: *boltz.NewExtEntity(eid.New(), nil),
			Name:          eid.New(),
			DisabledAt:    &disabledAt,
			DisabledUntil: disabledUntil,
		}
		boltztest.RequireCreate(ctx, identity)
		return identity
	}

	until := disabledAt.Add(time.Hour)
	timed := newDisabledIdentity(&until)
	newDisabledIdentity(nil)
	enabled := ctx.RequireNewIdentity(eid.New(), false)

	index := ctx.stores.Identity.GetDisabledUntilIndex()
	// indexEntries returns the index as disabledUntil -> ids, with each key's ids sorted
	indexEntries := func() map[time.Time][]string {
		result := map[time.Time][]string{}
		ctx.NoError(ctx.GetDb().View(func(tx *bbolt.Tx) error {
			index.ReadKeys(tx, func(key []byte) {
				at := boltz.BytesToDatetime(key, FieldIdentityDisabledUntil)
				ctx.NotNil(at)
				index.Read(tx, key, func(id []byte) {
					result[*at] = append(result[*at], string(id))
				})
			})
			return nil
		}))
		for _, ids := range result {
			slices.Sort(ids)
		}
		return result
	}
	expected := map[time.Time][]string{until: {timed.Id}}
	ctx.Equal(expected, indexEntries())

	rebuild := func() {
		migrations := &Migrations{stores: ctx.stores}
		ctx.NoError(ctx.GetDb().Update(change.New().NewMutateContext(), func(mctx boltz.MutateContext) error {
			step := &boltz.MigrationStep{Component: edgeComponent, Ctx: mctx, CurrentVersion: NamedMigrationsDbVersion}
			migrations.rebuildIdentityDisabledUntilIndex(step)
			return step.GetError()
		}))
	}

	// replaceIndex swaps the index's contents for the given entries, as written by something that
	// didn't maintain it
	replaceIndex := func(entries map[time.Time][]string) {
		for _, ids := range entries {
			slices.Sort(ids)
		}
		ctx.NoError(ctx.GetDb().Update(nil, func(mctx boltz.MutateContext) error {
			parent := boltz.Path(mctx.Tx(), RootBucket, boltz.IndexesBucket, EntityTypeIdentities)
			ctx.NotNil(parent)
			ctx.NoError(parent.DeleteBucket([]byte(FieldIdentityDisabledUntil)))
			indexBucket := parent.GetOrCreateBucket(FieldIdentityDisabledUntil)
			for at, ids := range entries {
				key, err := at.MarshalBinary()
				ctx.NoError(err)
				for _, id := range ids {
					ctx.NoError(indexBucket.GetOrCreateBucket(string(key)).SetListEntry(boltz.TypeString, []byte(id)).Err)
				}
			}
			return indexBucket.Err
		}))
		ctx.Equal(entries, indexEntries())
	}

	t.Run("builds the index for a datastore from before it existed", func(t *testing.T) {
		ctx.NextTest(t)
		replaceIndex(map[time.Time][]string{})
		rebuild()
		ctx.Equal(expected, indexEntries())
	})

	t.Run("repairs disables an earlier controller changed after a rollback", func(t *testing.T) {
		ctx.NextTest(t)
		// the identity's disable was renewed, and a since-enabled identity was left in the index
		replaceIndex(map[time.Time][]string{disabledAt.Add(time.Minute): {timed.Id, enabled.Id}})
		rebuild()
		ctx.Equal(expected, indexEntries())
	})
}
