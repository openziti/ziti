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
	"errors"

	"github.com/michaelquigley/pfxlog"
	"github.com/openziti/ziti/v2/controller/storage/boltz"
)

// rebuildIdentityDisabledUntilIndex brings the identity disabledUntil index in line with the stored
// identities, adding missing entries and removing stale ones. Only that index is checked.
func (m *Migrations) rebuildIdentityDisabledUntilIndex(step *boltz.MigrationStep) {
	checkable, ok := m.stores.Identity.GetDisabledUntilIndex().(boltz.Checkable)
	if !ok {
		step.SetError(errors.New("identity disabledUntil index is not checkable, cannot rebuild"))
		return
	}

	log := pfxlog.Logger().WithField("store", EntityTypeIdentities).WithField("field", FieldIdentityDisabledUntil)

	var fixed, unfixable int
	err := checkable.CheckIntegrity(step.Ctx, true, func(err error, wasFixed bool) {
		if wasFixed {
			fixed++
			return
		}
		unfixable++
		log.WithError(err).Error("unfixable error during identity disabledUntil index rebuild")
	})
	log.WithField("fixed", fixed).WithField("unfixable", unfixable).Info("identity disabledUntil index rebuild summary")
	step.SetError(err)
}
