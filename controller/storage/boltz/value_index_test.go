/*
	Copyright NetFoundry, Inc.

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

package boltz

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/openziti/ziti/v2/controller/storage/ast"
	"github.com/stretchr/testify/require"
	"go.etcd.io/bbolt"
)

const (
	entityTypeTask = "tasks"
	fieldDueAt     = "dueAt"
	fieldStatus    = "status"
)

type task struct {
	Id     string
	DueAt  *time.Time
	Status string
}

func (e *task) GetId() string         { return e.Id }
func (e *task) SetId(id string)       { e.Id = id }
func (e *task) GetEntityType() string { return entityTypeTask }

type taskEntityStrategy struct{}

func (taskEntityStrategy) NewEntity() *task {
	return new(task)
}

func (taskEntityStrategy) FillEntity(entity *task, bucket *TypedBucket) {
	entity.DueAt = bucket.GetTime(fieldDueAt)
	entity.Status = bucket.GetStringWithDefault(fieldStatus, "")
}

func (taskEntityStrategy) PersistEntity(entity *task, ctx *PersistContext) {
	ctx.SetTimeP(fieldDueAt, entity.DueAt)
	ctx.SetString(fieldStatus, entity.Status)
}

type taskStore struct {
	*BaseStore[*task]
	indexDueAt ValueReadIndex
	// indexOpenStatus indexes status values other than "closed"
	indexOpenStatus ValueReadIndex
}

func newTaskStore() *taskStore {
	storeDef := StoreDefinition[*task]{
		EntityType:     entityTypeTask,
		EntityStrategy: taskEntityStrategy{},
		EntityNotFoundF: func(id string) error {
			return NewNotFoundError(entityTypeTask, "id", id)
		},
		BasePath: []string{"stores"},
	}
	store := &taskStore{
		BaseStore: NewBaseStore(storeDef),
	}
	store.InitImpl(store)

	store.AddIdSymbol("id", ast.NodeTypeString)
	store.indexDueAt = store.AddValueIndex(store.AddSymbol(fieldDueAt, ast.NodeTypeDatetime))
	store.indexOpenStatus = store.AddValueIndexWithTransform(store.AddSymbol(fieldStatus, ast.NodeTypeString),
		func(fieldType FieldType, value []byte) (bool, FieldType, []byte) {
			return string(value) != "closed", fieldType, value
		})
	return store
}

type valueIndexTest struct {
	dbTest
	store *taskStore
}

func newValueIndexTest(t *testing.T) *valueIndexTest {
	test := &valueIndexTest{}
	test.Assertions = require.New(t)
	test.init()
	t.Cleanup(test.cleanup)
	test.store = newTaskStore()
	test.NoError(test.db.Update(func(tx *bbolt.Tx) error {
		test.store.InitializeIndexes(tx, test)
		return nil
	}))
	test.NoError(test.GetError())
	return test
}

func (test *valueIndexTest) mutate(fn func(ctx MutateContext) error) {
	test.NoError(test.db.Update(func(tx *bbolt.Tx) error {
		return fn(NewTxMutateContext(context.Background(), tx))
	}))
}

// dueAtEntries returns the dueAt index as (time, ids) pairs, in key cursor order.
func (test *valueIndexTest) dueAtEntries() []dueAtEntry {
	var result []dueAtEntry
	test.NoError(test.db.View(func(tx *bbolt.Tx) error {
		for cursor := test.store.indexDueAt.OpenKeyCursor(tx, true); cursor.IsValid(); cursor.Next() {
			var at time.Time
			test.NoError(at.UnmarshalBinary(cursor.Current()))
			entry := dueAtEntry{at: at}
			test.store.indexDueAt.Read(tx, cursor.Current(), func(id []byte) {
				entry.ids = append(entry.ids, string(id))
			})
			result = append(result, entry)
		}
		return nil
	}))
	return result
}

type dueAtEntry struct {
	at  time.Time
	ids []string
}

func (test *valueIndexTest) openStatusKeys() []string {
	var result []string
	test.NoError(test.db.View(func(tx *bbolt.Tx) error {
		test.store.indexOpenStatus.ReadKeys(tx, func(key []byte) {
			result = append(result, string(key))
		})
		return nil
	}))
	return result
}

func TestValueIndex_TracksCreateUpdateDelete(t *testing.T) {
	test := newValueIndexTest(t)

	base := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	later := base.Add(time.Hour)
	earliest := base.Add(-24 * time.Hour)

	t1 := &task{Id: uuid.NewString(), DueAt: &later, Status: "open"}
	t2 := &task{Id: uuid.NewString(), DueAt: &earliest, Status: "closed"}
	t3 := &task{Id: uuid.NewString(), Status: "open"}

	test.mutate(func(ctx MutateContext) error {
		test.NoError(test.store.Create(ctx, t1))
		test.NoError(test.store.Create(ctx, t2))
		test.NoError(test.store.Create(ctx, t3))
		return nil
	})

	t.Run("keys walk in time order and an unset value isn't indexed", func(t *testing.T) {
		test.switchTestContext(t)
		test.Equal([]dueAtEntry{
			{at: earliest, ids: []string{t2.Id}},
			{at: later, ids: []string{t1.Id}},
		}, test.dueAtEntries())
	})

	t.Run("the transform leaves out filtered values", func(t *testing.T) {
		test.switchTestContext(t)
		test.Equal([]string{"open"}, test.openStatusKeys())
	})

	t.Run("an update moves the entity to its new key and drops emptied keys", func(t *testing.T) {
		test.switchTestContext(t)
		t1.DueAt = &earliest
		t2.DueAt = nil
		t3.DueAt = &base
		t3.Status = "closed"
		test.mutate(func(ctx MutateContext) error {
			test.NoError(test.store.Update(ctx, t1, nil))
			test.NoError(test.store.Update(ctx, t2, nil))
			test.NoError(test.store.Update(ctx, t3, nil))
			return nil
		})
		test.Equal([]dueAtEntry{
			{at: earliest, ids: []string{t1.Id}},
			{at: base, ids: []string{t3.Id}},
		}, test.dueAtEntries())
		test.Equal([]string{"open"}, test.openStatusKeys())
	})

	t.Run("entities sharing a value share a key", func(t *testing.T) {
		test.switchTestContext(t)
		t2.DueAt = &earliest
		test.mutate(func(ctx MutateContext) error {
			return test.store.Update(ctx, t2, nil)
		})
		entries := test.dueAtEntries()
		test.Len(entries, 2)
		test.Equal(earliest, entries[0].at)
		test.ElementsMatch([]string{t1.Id, t2.Id}, entries[0].ids)
	})

	t.Run("a delete removes the entity", func(t *testing.T) {
		test.switchTestContext(t)
		test.mutate(func(ctx MutateContext) error {
			test.NoError(test.store.DeleteById(ctx, t1.Id))
			return test.store.DeleteById(ctx, t3.Id)
		})
		test.Equal([]dueAtEntry{{at: earliest, ids: []string{t2.Id}}}, test.dueAtEntries())
		test.Empty(test.openStatusKeys())
	})
}

func TestValueIndex_CheckIntegrity(t *testing.T) {
	test := newValueIndexTest(t)

	due := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	t1 := &task{Id: uuid.NewString(), DueAt: &due, Status: "open"}
	t2 := &task{Id: uuid.NewString(), Status: "open"}
	test.mutate(func(ctx MutateContext) error {
		test.NoError(test.store.Create(ctx, t1))
		return test.store.Create(ctx, t2)
	})

	noErrors := func(ctx MutateContext) error {
		return test.store.CheckIntegrity(ctx, false, func(err error, fixed bool) {
			test.Failf("unexpected integrity error", "%v", err)
		})
	}

	t.Run("a maintained index checks clean", func(t *testing.T) {
		test.switchTestContext(t)
		test.mutate(noErrors)
	})

	index := test.store.indexDueAt.(*nonUniqueIndex)
	stale := due.Add(time.Hour)
	staleKey, err := stale.MarshalBinary()
	test.NoError(err)

	// Empties the index, then adds an entry for a value t2 doesn't hold, as a database from before the
	// index existed, plus one stray write, would look.
	test.mutate(func(ctx MutateContext) error {
		indexBase := Path(ctx.Tx(), index.indexPath...)
		var keys [][]byte
		cursor := indexBase.Cursor()
		for k, _ := cursor.First(); k != nil; k, _ = cursor.Next() {
			keys = append(keys, append([]byte{}, k...))
		}
		for _, k := range keys {
			test.NoError(indexBase.DeleteBucket(k))
		}
		return index.getIndexBucket(ctx.Tx(), staleKey).SetListEntry(TypeString, []byte(t2.Id)).Err
	})
	test.Equal([]dueAtEntry{{at: stale, ids: []string{t2.Id}}}, test.dueAtEntries())

	t.Run("fix removes the stale entry and backfills the missing one", func(t *testing.T) {
		test.switchTestContext(t)
		var reported int
		test.mutate(func(ctx MutateContext) error {
			return index.CheckIntegrity(ctx, true, func(err error, fixed bool) {
				reported++
				test.True(fixed)
			})
		})
		test.Equal(2, reported)
		test.Equal([]dueAtEntry{{at: due, ids: []string{t1.Id}}}, test.dueAtEntries())
		test.mutate(noErrors)
	})
}
