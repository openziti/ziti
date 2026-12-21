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

	"github.com/openziti/ziti/v2/common/netsettings"
	"github.com/openziti/ziti/v2/controller/change"
	"github.com/openziti/ziti/v2/controller/storage/boltz"
	"go.etcd.io/bbolt"
)

// Test_NewDatastoreHoldsBuiltInE2EEModes verifies that a new datastore starts with the built-in
// E2EE modes.
func Test_NewDatastoreHoldsBuiltInE2EEModes(t *testing.T) {
	// the test context initializes a new datastore
	ctx := NewTestContext(t)
	defer ctx.Cleanup()

	for _, name := range []netsettings.E2EEMode{netsettings.E2EEModeTLS13, netsettings.E2EEModeLibsodium} {
		mode, err := loadE2EEModeByName(ctx, string(name))

		ctx.NoError(err)
		ctx.NotNil(mode, "a new datastore should hold mode %v", name)
		ctx.Equal(string(name), mode.Id, "a built-in mode's id is its name on every controller")
		ctx.True(mode.IsSystem, "mode %v should be a system entity", name)
	}
}

// Test_Migration_AddBuiltInE2EEModes verifies that the migration adds the built-in E2EE modes a
// datastore lacks and leaves the ones it holds as they are.
func Test_Migration_AddBuiltInE2EEModes(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Cleanup()
	ctx.NoError(deleteE2EEMode(ctx, string(netsettings.E2EEModeTLS13)))
	kept, err := loadE2EEModeByName(ctx, string(netsettings.E2EEModeLibsodium))
	ctx.NoError(err)

	err = runAddBuiltInE2EEModes(ctx)

	ctx.NoError(err)
	added, err := loadE2EEModeByName(ctx, string(netsettings.E2EEModeTLS13))
	ctx.NoError(err)
	ctx.NotNil(added, "the migration should add the missing mode")
	ctx.True(added.IsSystem, "an added built-in mode should be a system entity")
	after, err := loadE2EEModeByName(ctx, string(netsettings.E2EEModeLibsodium))
	ctx.NoError(err)
	ctx.Equal(kept.UpdatedAt, after.UpdatedAt, "the migration should not write a mode the datastore holds")
}

// loadE2EEModeByName returns the stored mode named name, or nil if there is none.
func loadE2EEModeByName(ctx *TestContext, name string) (*E2EEMode, error) {
	var result *E2EEMode
	err := ctx.GetDb().View(func(tx *bbolt.Tx) error {
		var err error
		result, err = ctx.stores.E2EEMode.LoadOneByName(tx, name)
		return err
	})
	return result, err
}

// deleteE2EEMode deletes a mode in a system context, which a built-in mode requires.
func deleteE2EEMode(ctx *TestContext, id string) error {
	return ctx.GetDb().Update(change.New().NewMutateContext(), func(mctx boltz.MutateContext) error {
		return ctx.stores.E2EEMode.DeleteById(mctx.GetSystemContext(), id)
	})
}

// runAddBuiltInE2EEModes runs the built-in E2EE mode migration against the datastore.
func runAddBuiltInE2EEModes(ctx *TestContext) error {
	return ctx.GetDb().Update(change.New().NewMutateContext(), func(mctx boltz.MutateContext) error {
		step := &boltz.MigrationStep{Component: edgeComponent, Ctx: mctx, CurrentVersion: NamedMigrationsDbVersion}
		newMigrations(ctx.stores, nil).addBuiltInE2EEModes(step)
		return step.GetError()
	})
}
