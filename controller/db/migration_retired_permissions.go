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
	"fmt"

	"github.com/openziti/ziti/v2/controller/permissions"
	"github.com/openziti/ziti/v2/controller/storage/ast"
	"github.com/openziti/ziti/v2/controller/storage/boltz"
)

// replaceRetiredPermissions rewrites the permissions of every identity holding a retired permission
// name, as permissions.ReplaceRetired defines. Identities holding none are not written. Each identity
// is saved through the identity store, so one holding a value the store refuses fails the migration;
// the error names the identity.
func (m *Migrations) replaceRetiredPermissions(step *boltz.MigrationStep) {
	tx := step.Ctx.Tx()

	var ids []string
	for cursor := m.stores.Identity.IterateIds(tx, ast.BoolNodeTrue); cursor.IsValid(); cursor.Next() {
		id := cursor.Current()
		bucket := m.stores.Identity.GetEntityBucket(tx, id)
		if bucket == nil {
			continue
		}
		if _, changed := permissions.ReplaceRetired(bucket.GetStringList(FieldIdentityPermissions)); changed {
			ids = append(ids, string(id))
		}
	}

	for _, id := range ids {
		identity, err := m.stores.Identity.LoadById(tx, id)
		if err != nil {
			step.SetError(fmt.Errorf("unable to load identity %s to replace its retired permissions (%w)", id, err))
			return
		}
		identity.Permissions, _ = permissions.ReplaceRetired(identity.Permissions)
		err = m.stores.Identity.Update(step.Ctx, identity, boltz.MapFieldChecker{
			FieldIdentityPermissions: struct{}{},
		})
		if err != nil {
			step.SetError(fmt.Errorf("unable to replace the retired permissions of identity %s (%s) (%w)", id, identity.Name, err))
			return
		}
	}
}
