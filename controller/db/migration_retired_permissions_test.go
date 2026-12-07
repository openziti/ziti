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
	"testing"

	"github.com/openziti/ziti/v2/common/eid"
	"github.com/openziti/ziti/v2/controller/change"
	"github.com/openziti/ziti/v2/controller/storage/boltz"
	"github.com/openziti/ziti/v2/controller/storage/boltztest"
	"go.etcd.io/bbolt"
)

// Test_ReplaceRetiredPermissions stores retired permission names on identities the way a datastore
// written by an earlier version holds them, runs the registered migration, and checks each identity's
// stored permissions. Running the migration again changes nothing. The stored names also stand in for
// what an earlier controller grants after a rollback, which the migration has to repair when it runs
// again on the next upgrade.
func Test_ReplaceRetiredPermissions(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Cleanup()

	tests := []struct {
		name     string
		stored   []string
		expected []string
	}{
		{"an entity permission becomes its read permission", []string{"service", "external-jwt-signer"}, []string{"service", "external-jwt-signer.read"}},
		{"write permissions are dropped", []string{"external-jwt-signer.create", "external-jwt-signer.update", "external-jwt-signer.delete", "identity.read"}, []string{"identity.read"}},
		{"only retired write permissions leaves none", []string{"external-jwt-signer.delete"}, nil},
		{"each retired entity type is handled", []string{"ca", "ca.update", "auth-policy", "auth-policy.delete", "external-jwt-signer.create"}, []string{"ca.read", "auth-policy.read"}},
		{"current permissions are kept", []string{"external-jwt-signer.read", "service"}, []string{"external-jwt-signer.read", "service"}},
		{"no permissions stays that way", nil, nil},
	}

	ids := make([]string, len(tests))
	for i, test := range tests {
		ids[i] = ctx.RequireNewIdentity(eid.New(), false).Id
		ctx.setStoredPermissions(ids[i], test.stored)
	}

	var migration *namedMigration
	for _, registered := range newMigrations(ctx.stores, nil).named {
		if registered.Name == "identity.replace-retired-permissions" {
			migration = registered
		}
	}
	ctx.NotNil(migration, "the migration should be registered")
	ctx.True(migration.RollbackSafe, "the migration should be rollback-safe")

	migrate := func() {
		err := ctx.GetDb().Update(change.New().NewMutateContext(), func(mctx boltz.MutateContext) error {
			step := &boltz.MigrationStep{Component: edgeComponent, Ctx: mctx, CurrentVersion: NamedMigrationsDbVersion}
			migration.Apply(step)
			return step.GetError()
		})
		ctx.NoError(err)
	}

	verify := func() {
		for i, test := range tests {
			ctx.ElementsMatch(test.expected, ctx.getStoredPermissions(ids[i]), test.name)
		}
	}

	migrate()
	verify()

	migrate()
	verify()
}

// Test_ReplaceRetiredPermissionsNamesFailingIdentity stores a retired permission alongside a name the
// store refuses, and checks the migration fails with an error naming the identity and the name.
func Test_ReplaceRetiredPermissionsNamesFailingIdentity(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Cleanup()

	identity := ctx.RequireNewIdentity(eid.New(), false)
	ctx.setStoredPermissions(identity.Id, []string{"external-jwt-signer", "not-a-permission"})

	migrations := newMigrations(ctx.stores, nil)
	err := ctx.GetDb().Update(change.New().NewMutateContext(), func(mctx boltz.MutateContext) error {
		step := &boltz.MigrationStep{Component: edgeComponent, Ctx: mctx, CurrentVersion: NamedMigrationsDbVersion}
		migrations.replaceRetiredPermissions(step)
		return step.GetError()
	})

	ctx.ErrorContains(err, identity.Id)
	ctx.ErrorContains(err, identity.Name)
	ctx.ErrorContains(err, "'not-a-permission' is not a valid permission")
	ctx.ElementsMatch([]string{"external-jwt-signer", "not-a-permission"}, ctx.getStoredPermissions(identity.Id),
		"a failed migration should leave the stored permissions as they were")
}

// Test_IdentityStoreReplacesRetiredPermissions checks that saving an identity carrying a retired
// permission name stores what replaces it, as happens when an older controller replicates one.
func Test_IdentityStoreReplacesRetiredPermissions(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Cleanup()

	identity := &Identity{
		BaseExtEntity: *boltz.NewExtEntity(eid.New(), nil),
		Name:          eid.New(),
		Permissions:   []string{"external-jwt-signer", "external-jwt-signer.update", "service"},
	}

	boltztest.RequireCreate(ctx, identity)

	ctx.ElementsMatch([]string{"external-jwt-signer.read", "service"}, ctx.getStoredPermissions(identity.Id))
}

// Test_IdentityStoreRejectsUnknownPermissions checks that a permission name that is neither valid
// nor retired still fails the save.
func Test_IdentityStoreRejectsUnknownPermissions(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Cleanup()

	identity := &Identity{
		BaseExtEntity: *boltz.NewExtEntity(eid.New(), nil),
		Name:          eid.New(),
		Permissions:   []string{"not-a-permission"},
	}

	err := boltztest.Create(ctx, identity)

	ctx.ErrorContains(err, "'not-a-permission' is not a valid permission")
}

// setStoredPermissions writes permissions straight into an identity's bucket, with none of the
// checks a save applies.
func (ctx *TestContext) setStoredPermissions(identityId string, permissions []string) {
	err := ctx.GetDb().Update(nil, func(mctx boltz.MutateContext) error {
		bucket := ctx.stores.Identity.GetEntityBucket(mctx.Tx(), []byte(identityId))
		bucket.SetStringList(FieldIdentityPermissions, permissions, nil)
		return bucket.GetError()
	})
	ctx.NoError(err)
}

func (ctx *TestContext) getStoredPermissions(identityId string) []string {
	var result []string
	err := ctx.GetDb().View(func(tx *bbolt.Tx) error {
		result = ctx.stores.Identity.GetEntityBucket(tx, []byte(identityId)).GetStringList(FieldIdentityPermissions)
		return nil
	})
	ctx.NoError(err)
	return result
}
