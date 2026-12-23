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
	"time"

	"github.com/openziti/ziti/v2/common/netsettings"
	"github.com/openziti/ziti/v2/controller/db"
	"github.com/openziti/ziti/v2/controller/models"
	"github.com/openziti/ziti/v2/controller/storage/boltz"
	"go.etcd.io/bbolt"
)

// NetworkSetting is the stored value of one Network Setting. Its Id is the setting's dotted path
// and its UpdatedAt is the time the dispatching controller stamped on the change.
type NetworkSetting struct {
	models.BaseEntity
	Value netsettings.Value
}

func (entity *NetworkSetting) toBoltEntityForUpdate(tx *bbolt.Tx, env Env, _ boltz.FieldChecker) (*db.NetworkSetting, error) {
	return entity.toBoltEntityForCreate(tx, env)
}

func (entity *NetworkSetting) fillFrom(_ Env, _ *bbolt.Tx, boltNetworkSetting *db.NetworkSetting) error {
	entity.FillCommon(boltNetworkSetting)
	entity.Value = boltNetworkSetting.Value
	return nil
}

func (entity *NetworkSetting) toBoltEntityForCreate(*bbolt.Tx, Env) (*db.NetworkSetting, error) {
	boltEntity := &db.NetworkSetting{
		BaseExtEntity: *boltz.NewExtEntity(entity.Id, entity.Tags),
		Value:         entity.Value,
	}
	boltEntity.UpdatedAt = entity.UpdatedAt
	return boltEntity, nil
}

// NetworkSettingDetail is one row of the Network Setting list: a registered setting with its
// value in effect, or a stored value whose path is no longer registered.
type NetworkSettingDetail struct {
	netsettings.Descriptor

	// Supported is false for a stored value whose path the registry does not hold.
	Supported bool

	// Value is the value in effect. A list has no repeated items.
	Value netsettings.Value

	// Source says whether Value is stored or is the registered default.
	Source netsettings.Source

	// Valid is false when Value fails the setting's validation.
	Valid bool

	// UpdatedAt is when the stored value last changed. It is nil when Source is the default.
	UpdatedAt *time.Time

	Tags map[string]interface{}
}

// GetId returns the setting's dotted path.
func (self *NetworkSettingDetail) GetId() string {
	return self.Path
}
