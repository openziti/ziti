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
	"github.com/openziti/ziti/v2/common/netsettings"
	"github.com/openziti/ziti/v2/controller/storage/ast"
	"github.com/openziti/ziti/v2/controller/storage/boltz"
	"go.etcd.io/bbolt"
)

const (
	FieldE2EEModeDescription = "description"
)

// builtInE2EEModes lists the E2EE modes every datastore holds. Each one's id is its name, so every
// controller creates the same entity.
var builtInE2EEModes = []*E2EEMode{
	{
		BaseExtEntity: boltz.BaseExtEntity{Id: string(netsettings.E2EEModeTLS13), IsSystem: true},
		Name:          string(netsettings.E2EEModeTLS13),
		Description:   "TLS 1.3 between the two endpoints, with each peer verified against the Circuit JWT.",
	},
	{
		BaseExtEntity: boltz.BaseExtEntity{Id: string(netsettings.E2EEModeLibsodium), IsSystem: true},
		Name:          string(netsettings.E2EEModeLibsodium),
		Description:   "The Libsodium key exchange and Secretstream, with each peer verified against the Circuit JWT.",
	},
}

// E2EEMode is an end-to-end encryption mode endpoints can negotiate. A built-in mode is a system
// entity: it can't be updated or deleted outside a system context.
type E2EEMode struct {
	boltz.BaseExtEntity
	Name        string `json:"name"`
	Description string `json:"description"`
}

func (entity *E2EEMode) GetName() string {
	return entity.Name
}

func (entity *E2EEMode) GetEntityType() string {
	return EntityTypeE2EEModes
}

var _ E2EEModeStore = (*e2eeModeStoreImpl)(nil)

type E2EEModeStore interface {
	Store[*E2EEMode]
	NameIndexed
	LoadOneByName(tx *bbolt.Tx, name string) (*E2EEMode, error)
}

func newE2EEModeStore(stores *stores) *e2eeModeStoreImpl {
	store := &e2eeModeStoreImpl{}
	store.baseStore = newBaseStore[*E2EEMode](stores, store)
	store.InitImpl(store)
	return store
}

type e2eeModeStoreImpl struct {
	*baseStore[*E2EEMode]

	indexName boltz.ReadIndex
}

func (store *e2eeModeStoreImpl) GetNameIndex() boltz.ReadIndex {
	return store.indexName
}

func (store *e2eeModeStoreImpl) initializeLocal() {
	store.AddExtEntitySymbols()
	store.indexName = store.addUniqueNameField()
	store.AddSymbol(FieldE2EEModeDescription, ast.NodeTypeString)
	store.AddConstraint(boltz.NewSystemEntityEnforcementConstraint(store))
}

func (store *e2eeModeStoreImpl) initializeLinked() {}

func (store *e2eeModeStoreImpl) NewEntity() *E2EEMode {
	return &E2EEMode{}
}

func (store *e2eeModeStoreImpl) FillEntity(entity *E2EEMode, bucket *boltz.TypedBucket) {
	entity.LoadBaseValues(bucket)
	entity.Name = bucket.GetStringOrError(FieldName)
	entity.Description = bucket.GetStringWithDefault(FieldE2EEModeDescription, "")
}

func (store *e2eeModeStoreImpl) PersistEntity(entity *E2EEMode, ctx *boltz.PersistContext) {
	entity.SetBaseValues(ctx)
	ctx.SetString(FieldName, entity.Name)
	ctx.SetString(FieldE2EEModeDescription, entity.Description)
}

func (store *e2eeModeStoreImpl) LoadOneByName(tx *bbolt.Tx, name string) (*E2EEMode, error) {
	id := store.indexName.Read(tx, []byte(name))
	if id != nil {
		return store.LoadById(tx, string(id))
	}
	return nil, nil
}

// addBuiltInE2EEModes creates each built-in E2EE mode the datastore doesn't hold.
func (m *Migrations) addBuiltInE2EEModes(step *boltz.MigrationStep) {
	ctx := step.Ctx.GetSystemContext()
	for _, builtIn := range builtInE2EEModes {
		if m.stores.E2EEMode.IsEntityPresent(ctx.Tx(), builtIn.Id) {
			continue
		}
		mode := *builtIn
		step.SetError(m.stores.E2EEMode.Create(ctx, &mode))
	}
}
