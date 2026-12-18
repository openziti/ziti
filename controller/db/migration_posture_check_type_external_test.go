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

	"github.com/openziti/ziti/v2/controller/storage/boltz"
	"go.etcd.io/bbolt"
)

// Test_AddExternalPostureCheckType verifies that a new datastore has the EXTERNAL posture check type,
// and that the migration adds it to a datastore without it.
func Test_AddExternalPostureCheckType(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Cleanup()

	requireType := func(msg string) {
		ctx.NoError(ctx.GetDb().View(func(tx *bbolt.Tx) error {
			checkType, err := ctx.stores.PostureCheckType.LoadById(tx, PostureCheckTypeExternal)
			ctx.NoError(err, msg)
			ctx.Equal("External Posture Check", checkType.Name, msg)
			ctx.Empty(checkType.OperatingSystems, "no SDK reports anything for an EXTERNAL check: "+msg)
			return nil
		}))
	}
	requireType("a new datastore has the type")

	ctx.NoError(ctx.GetDb().Update(nil, func(mctx boltz.MutateContext) error {
		if err := ctx.stores.PostureCheckType.DeleteById(mctx, PostureCheckTypeExternal); err != nil {
			return err
		}
		step := &boltz.MigrationStep{Component: "edge", Ctx: mctx, CurrentVersion: NamedMigrationsDbVersion}
		newMigrations(ctx.stores, nil).addExternalPostureCheckType(step)
		return step.GetError()
	}))
	requireType("the migration adds the type")
}
