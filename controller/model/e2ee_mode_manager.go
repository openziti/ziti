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
	"sync"
	"time"

	"github.com/michaelquigley/pfxlog"
	"github.com/openziti/ziti/v2/common/pb/edge_cmd_pb"
	"github.com/openziti/ziti/v2/controller/change"
	"github.com/openziti/ziti/v2/controller/command"
	"github.com/openziti/ziti/v2/controller/db"
	"github.com/openziti/ziti/v2/controller/fields"
	"github.com/openziti/ziti/v2/controller/models"
	"github.com/openziti/ziti/v2/controller/storage/ast"
	"github.com/openziti/ziti/v2/controller/storage/boltz"
	"go.etcd.io/bbolt"
	"google.golang.org/protobuf/proto"
)

var _ boltz.EntityConstraint[*db.E2EEMode] = (*E2EEModeManager)(nil)

// NewE2EEModeManager returns the manager of E2EE modes and registers its command decoders. Its
// cache of mode names holds every stored mode before it returns.
func NewE2EEModeManager(env Env) *E2EEModeManager {
	manager := &E2EEModeManager{
		baseEntityManager: newBaseEntityManager[*E2EEMode, *db.E2EEMode](env, env.GetStores().E2EEMode),
		allowedFieldsChecker: fields.UpdatedFieldsMap{
			db.FieldE2EEModeDescription: struct{}{},
			boltz.FieldTags:             struct{}{},
		},
		names: map[string]struct{}{},
	}
	manager.impl = manager

	RegisterManagerDecoder[*E2EEMode](env, manager)

	manager.Store.AddEntityConstraint(manager)
	manager.seedNames()

	return manager
}

// E2EEModeManager creates, updates, and deletes E2EE modes through replicated commands. A mode's
// name is set at create. An update changes its description and tags only. A built-in mode rejects
// update and delete. A delete removes the mode's name from e2ee.allowedModes in the same command.
type E2EEModeManager struct {
	baseEntityManager[*E2EEMode, *db.E2EEMode]
	allowedFieldsChecker fields.UpdatedFieldsMap
	namesLock            sync.RWMutex
	names                map[string]struct{}
}

// HasName reports whether a stored mode is named name. It reads a cache that committed creates
// and deletes keep current.
func (self *E2EEModeManager) HasName(name string) bool {
	self.namesLock.RLock()
	defer self.namesLock.RUnlock()
	_, found := self.names[name]
	return found
}

func (self *E2EEModeManager) seedNames() {
	self.namesLock.Lock()
	defer self.namesLock.Unlock()

	err := self.GetDb().View(func(tx *bbolt.Tx) error {
		for cursor := self.Store.IterateIds(tx, ast.BoolNodeTrue); cursor.IsValid(); cursor.Next() {
			mode, err := self.Store.LoadById(tx, string(cursor.Current()))
			if err != nil {
				return err
			}
			self.names[mode.Name] = struct{}{}
		}
		return nil
	})
	if err != nil {
		pfxlog.Logger().WithError(err).Error("could not load stored E2EE mode names")
	}
}

func (self *E2EEModeManager) ProcessPreCommit(*boltz.EntityChangeState[*db.E2EEMode]) error {
	return nil
}

// ProcessPostCommit stores a committed create or delete into the cache of mode names.
func (self *E2EEModeManager) ProcessPostCommit(state *boltz.EntityChangeState[*db.E2EEMode]) {
	self.namesLock.Lock()
	defer self.namesLock.Unlock()

	if state.ChangeType.IsCreate() {
		self.names[state.FinalState.Name] = struct{}{}
	} else if state.ChangeType.IsDelete() {
		delete(self.names, state.InitialState.Name)
	}
}

// Delete removes a mode and takes its name out of e2ee.allowedModes. It is refused for a built-in
// mode and for the only entry in e2ee.allowedModes.
func (self *E2EEModeManager) Delete(id string, ctx *change.Context) error {
	ctx.Attributes[networkSettingChangedAtKey] = time.Now().UTC().Format(time.RFC3339Nano)
	return self.baseEntityManager.Delete(id, ctx)
}

// DeleteIfExists does what Delete does and returns nil when no mode has the id.
func (self *E2EEModeManager) DeleteIfExists(id string, ctx *change.Context) error {
	ctx.Attributes[networkSettingChangedAtKey] = time.Now().UTC().Format(time.RFC3339Nano)
	return self.baseEntityManager.DeleteIfExists(id, ctx)
}

// ApplyDelete removes the mode and its name from the stored e2ee.allowedModes in one transaction.
func (self *E2EEModeManager) ApplyDelete(cmd *command.DeleteEntityCommand, ctx boltz.MutateContext) error {
	return self.GetDb().Update(ctx, func(ctx boltz.MutateContext) error {
		mode, found, err := self.Store.FindById(ctx.Tx(), cmd.Id)
		if err != nil {
			return err
		}
		if !found {
			if cmd.IfExists() {
				return nil
			}
			return boltz.NewNotFoundError(self.Store.GetSingularEntityType(), "id", cmd.Id)
		}
		if err = self.Store.DeleteById(ctx, cmd.Id); err != nil {
			return err
		}
		return self.env.GetManagers().NetworkSetting.removeE2EEAllowedMode(ctx, mode.Name)
	})
}

func (self *E2EEModeManager) NewModelEntity() *E2EEMode {
	return &E2EEMode{}
}

func (self *E2EEModeManager) Create(entity *E2EEMode, ctx *change.Context) error {
	return DispatchCreate[*E2EEMode](self, entity, ctx)
}

func (self *E2EEModeManager) ApplyCreate(cmd *command.CreateEntityCommand[*E2EEMode], ctx boltz.MutateContext) error {
	_, err := self.createEntity(cmd.Entity, ctx)
	return err
}

func (self *E2EEModeManager) Update(entity *E2EEMode, checker fields.UpdatedFields, ctx *change.Context) error {
	return DispatchUpdate[*E2EEMode](self, entity, checker, ctx)
}

func (self *E2EEModeManager) ApplyUpdate(cmd *command.UpdateEntityCommand[*E2EEMode], ctx boltz.MutateContext) error {
	var checker boltz.FieldChecker = cmd.UpdatedFields
	if checker == nil {
		checker = self.allowedFieldsChecker
	} else {
		checker = &AndFieldChecker{first: self.allowedFieldsChecker, second: cmd.UpdatedFields}
	}
	return self.updateEntity(cmd.Entity, checker, ctx)
}

func (self *E2EEModeManager) Read(id string) (*E2EEMode, error) {
	modelEntity := &E2EEMode{}
	if err := self.readEntity(id, modelEntity); err != nil {
		return nil, err
	}
	return modelEntity, nil
}

// ReadByName returns the mode named name.
func (self *E2EEModeManager) ReadByName(name string) (*E2EEMode, error) {
	modelEntity := &E2EEMode{}
	nameIndex := self.env.GetStores().E2EEMode.GetNameIndex()
	if err := self.readEntityWithIndex("name", []byte(name), nameIndex, modelEntity); err != nil {
		return nil, err
	}
	return modelEntity, nil
}

func (self *E2EEModeManager) Marshall(entity *E2EEMode) ([]byte, error) {
	tags, err := edge_cmd_pb.EncodeTags(entity.Tags)
	if err != nil {
		return nil, err
	}

	msg := &edge_cmd_pb.E2EEMode{
		Id:          entity.Id,
		Name:        entity.Name,
		Description: entity.Description,
		Tags:        tags,
	}

	return proto.Marshal(msg)
}

func (self *E2EEModeManager) Unmarshall(bytes []byte) (*E2EEMode, error) {
	msg := &edge_cmd_pb.E2EEMode{}
	if err := proto.Unmarshal(bytes, msg); err != nil {
		return nil, err
	}

	return &E2EEMode{
		BaseEntity: models.BaseEntity{
			Id:   msg.Id,
			Tags: edge_cmd_pb.DecodeTags(msg.Tags),
		},
		Name:        msg.Name,
		Description: msg.Description,
	}, nil
}
