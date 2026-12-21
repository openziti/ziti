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
	"github.com/openziti/foundation/v2/errorz"
	"github.com/openziti/ziti/v2/common/netsettings"
	"github.com/openziti/ziti/v2/controller/db"
	"github.com/openziti/ziti/v2/controller/models"
	"github.com/openziti/ziti/v2/controller/storage/boltz"
	"go.etcd.io/bbolt"
)

// E2EEMode is an end-to-end encryption mode endpoints can negotiate. IsSystem is true for a
// built-in mode.
type E2EEMode struct {
	models.BaseEntity
	Name        string
	Description string
}

func (entity *E2EEMode) toBoltEntity() *db.E2EEMode {
	return &db.E2EEMode{
		BaseExtEntity: *boltz.NewExtEntity(entity.Id, entity.Tags),
		Name:          entity.Name,
		Description:   entity.Description,
	}
}

func (entity *E2EEMode) toBoltEntityForCreate(*bbolt.Tx, Env) (*db.E2EEMode, error) {
	if err := netsettings.ValidateE2EEModeName(entity.Name); err != nil {
		return nil, errorz.NewFieldError(err.Error(), db.FieldName, entity.Name)
	}
	return entity.toBoltEntity(), nil
}

func (entity *E2EEMode) toBoltEntityForUpdate(*bbolt.Tx, Env, boltz.FieldChecker) (*db.E2EEMode, error) {
	return entity.toBoltEntity(), nil
}

func (entity *E2EEMode) fillFrom(_ Env, _ *bbolt.Tx, boltEntity *db.E2EEMode) error {
	entity.FillCommon(boltEntity)
	entity.Name = boltEntity.Name
	entity.Description = boltEntity.Description
	return nil
}
