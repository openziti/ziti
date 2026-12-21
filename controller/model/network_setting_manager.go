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
	"errors"
	"fmt"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/michaelquigley/pfxlog"
	"github.com/openziti/foundation/v2/errorz"
	"github.com/openziti/ziti/v2/common/netsettings"
	"github.com/openziti/ziti/v2/common/pb/cmd_pb"
	"github.com/openziti/ziti/v2/common/pb/edge_cmd_pb"
	"github.com/openziti/ziti/v2/controller/apierror"
	"github.com/openziti/ziti/v2/controller/change"
	"github.com/openziti/ziti/v2/controller/command"
	"github.com/openziti/ziti/v2/controller/db"
	"github.com/openziti/ziti/v2/controller/models"
	"github.com/openziti/ziti/v2/controller/storage/ast"
	"github.com/openziti/ziti/v2/controller/storage/boltz"
	"github.com/openziti/ziti/v2/controller/storage/objectz"
	"go.etcd.io/bbolt"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const networkSettingChangedAtKey = "networkSetting.changedAt"

var networkSettingValueFields = boltz.MapFieldChecker{
	db.FieldNetworkSettingType:              struct{}{},
	db.FieldNetworkSettingStringValue:       struct{}{},
	db.FieldNetworkSettingIntValue:          struct{}{},
	db.FieldNetworkSettingBoolValue:         struct{}{},
	db.FieldNetworkSettingDurationValue:     struct{}{},
	db.FieldNetworkSettingStringListValue:   struct{}{},
	db.FieldNetworkSettingIntListValue:      struct{}{},
	db.FieldNetworkSettingBoolListValue:     struct{}{},
	db.FieldNetworkSettingDurationListValue: struct{}{},
}

var _ boltz.EntityConstraint[*db.NetworkSetting] = (*NetworkSettingManager)(nil)

// NewNetworkSettingManager creates the manager and stores every stored Network Setting into the
// controller's Network Setting values before it returns.
func NewNetworkSettingManager(env Env) *NetworkSettingManager {
	manager := &NetworkSettingManager{
		baseEntityManager: newBaseEntityManager[*NetworkSetting, *db.NetworkSetting](env, env.GetStores().NetworkSetting),
	}
	manager.impl = manager

	RegisterManagerDecoder[*NetworkSetting](env, manager)
	RegisterCommand(env, &UpdateNetworkSettingsBatchCommand{}, &edge_cmd_pb.UpdateNetworkSettingsBatchCommand{})

	manager.initDetails()

	manager.Store.AddEntityConstraint(manager)
	manager.seed()

	return manager
}

// NetworkSettingManager writes Network Settings through Raft and keeps the controller's Network
// Setting values current with the store.
type NetworkSettingManager struct {
	baseEntityManager[*NetworkSetting, *db.NetworkSetting]
	details    models.BaseObjectStoreManager[*NetworkSettingDetail]
	valuesLock sync.Mutex
}

func (self *NetworkSettingManager) NewModelEntity() *NetworkSetting {
	return &NetworkSetting{}
}

// Set stores a value for a registered path, replacing any value already stored. The value is
// validated before it is dispatched.
func (self *NetworkSettingManager) Set(path string, value netsettings.Value, tags map[string]interface{}, ctx *change.Context) error {
	if netsettings.Lookup(path) == nil {
		return boltz.NewNotFoundError(self.Store.GetSingularEntityType(), "path", path)
	}
	if err := self.validate(map[string]netsettings.Value{path: value}); err != nil {
		return err
	}

	entity := &NetworkSetting{
		BaseEntity: models.BaseEntity{
			Id:        path,
			Tags:      tags,
			UpdatedAt: time.Now(),
		},
		Value: value,
	}

	present, err := self.IsEntityPresent(path)
	if err != nil {
		return err
	}
	if present {
		return DispatchUpdate[*NetworkSetting](self, entity, nil, ctx)
	}
	return DispatchCreate[*NetworkSetting](self, entity, ctx)
}

// SetBatch stores a value for each path in one Raft command. The values are validated together
// before the command is dispatched, and all of them are stored or none are.
func (self *NetworkSettingManager) SetBatch(values map[string]netsettings.Value, ctx *change.Context) error {
	if len(values) == 0 {
		return nil
	}
	for path := range values {
		if netsettings.Lookup(path) == nil {
			return errorz.NewFieldError("not a registered network setting", path, values[path].ToJSON())
		}
	}
	if err := self.validate(values); err != nil {
		return err
	}

	paths := make([]string, 0, len(values))
	for path := range values {
		paths = append(paths, path)
	}
	sort.Strings(paths)

	changedAt := time.Now()
	cmd := &UpdateNetworkSettingsBatchCommand{
		Context: ctx,
		Manager: self,
	}
	for _, path := range paths {
		cmd.Settings = append(cmd.Settings, &NetworkSetting{
			BaseEntity: models.BaseEntity{
				Id:        path,
				UpdatedAt: changedAt,
			},
			Value: values[path],
		})
	}
	return self.Dispatch(cmd)
}

// Delete removes the stored value for a path, which returns the setting to its default. Deleting
// a path with no stored value succeeds.
func (self *NetworkSettingManager) Delete(path string, ctx *change.Context) error {
	ctx.Attributes[networkSettingChangedAtKey] = time.Now().UTC().Format(time.RFC3339Nano)
	return self.DeleteIfExists(path, ctx)
}

// Read returns the stored value for a path.
func (self *NetworkSettingManager) Read(path string) (*NetworkSetting, error) {
	entity := &NetworkSetting{}
	if err := self.readEntity(path, entity); err != nil {
		return nil, err
	}
	return entity, nil
}

func (self *NetworkSettingManager) validate(values map[string]netsettings.Value) error {
	err := self.env.GetNetworkSettings().Validate(values)
	var validationErr *netsettings.ValidationError
	if errors.As(err, &validationErr) {
		return errorz.NewFieldError(validationErr.Reason, validationErr.Path, validationErr.Value)
	}
	if err != nil {
		return err
	}

	if value, found := values[netsettings.E2EEAllowedModes.Path()]; found {
		return checkE2EEAllowedModes(value, self.env.GetManagers().E2EEMode.HasName)
	}
	return nil
}

// checkE2EEAllowedModes returns a field error for the first name in value that hasName does not
// report as a mode's name.
func checkE2EEAllowedModes(value netsettings.Value, hasName func(name string) bool) error {
	for _, name := range value.StringList {
		if !hasName(name) {
			reason := fmt.Sprintf("'%s' is not an end-to-end encryption mode", name)
			return errorz.NewFieldError(reason, netsettings.E2EEAllowedModes.Path(), value.ToJSON())
		}
	}
	return nil
}

// removeE2EEAllowedMode takes name out of the stored e2ee.allowedModes in ctx's transaction and
// keeps the order of the other names. It is refused when name is the only entry.
func (self *NetworkSettingManager) removeE2EEAllowedMode(ctx boltz.MutateContext, name string) error {
	path := netsettings.E2EEAllowedModes.Path()
	stored, _, err := self.Store.FindById(ctx.Tx(), path)
	if err != nil || stored == nil {
		return err
	}

	index := slices.Index(stored.Value.StringList, name)
	if index < 0 {
		return nil
	}
	if len(stored.Value.StringList) == 1 {
		return &errorz.ApiError{
			AppCode:     apierror.CanNotDeleteReferencedEntityCode,
			Message:     apierror.CanNotDeleteReferencedEntityMessage,
			Status:      apierror.CanNotDeleteReferencedEntityStatus,
			Cause:       errorz.NewFieldError(fmt.Sprintf("the mode is the only entry in %s", path), "name", name),
			AppendCause: true,
		}
	}

	setting := &NetworkSetting{
		BaseEntity: models.BaseEntity{
			Id:        path,
			UpdatedAt: NetworkSettingChangedAt(ctx),
		},
		Value: netsettings.Value{
			Type:       stored.Value.Type,
			StringList: slices.Delete(slices.Clone(stored.Value.StringList), index, index+1),
		},
	}
	return self.putInTx(ctx, setting, networkSettingValueFields)
}

func (self *NetworkSettingManager) ApplyCreate(cmd *command.CreateEntityCommand[*NetworkSetting], ctx boltz.MutateContext) error {
	return self.GetDb().Update(ctx, func(ctx boltz.MutateContext) error {
		return self.putInTx(ctx, cmd.Entity, nil)
	})
}

func (self *NetworkSettingManager) ApplyUpdate(cmd *command.UpdateEntityCommand[*NetworkSetting], ctx boltz.MutateContext) error {
	return self.GetDb().Update(ctx, func(ctx boltz.MutateContext) error {
		return self.putInTx(ctx, cmd.Entity, nil)
	})
}

// ApplyBatch stores every value in the command in one transaction. Tags on a value already
// stored are kept.
func (self *NetworkSettingManager) ApplyBatch(cmd *UpdateNetworkSettingsBatchCommand, ctx boltz.MutateContext) error {
	return self.GetDb().Update(ctx, func(ctx boltz.MutateContext) error {
		for _, setting := range cmd.Settings {
			if err := self.putInTx(ctx, setting, networkSettingValueFields); err != nil {
				return err
			}
		}
		return nil
	})
}

// putInTx stores entity in ctx's transaction. A value for e2ee.allowedModes is refused when it
// holds a name no stored mode has.
func (self *NetworkSettingManager) putInTx(ctx boltz.MutateContext, entity *NetworkSetting, checker boltz.FieldChecker) error {
	if entity.Id == netsettings.E2EEAllowedModes.Path() {
		nameIndex := self.env.GetStores().E2EEMode.GetNameIndex()
		err := checkE2EEAllowedModes(entity.Value, func(name string) bool {
			return nameIndex.Read(ctx.Tx(), []byte(name)) != nil
		})
		if err != nil {
			return err
		}
	}

	boltEntity, err := entity.toBoltEntityForCreate(ctx.Tx(), self.env)
	if err != nil {
		return err
	}
	if self.Store.IsEntityPresent(ctx.Tx(), entity.Id) {
		return self.Store.Update(ctx, boltEntity, checker)
	}
	return self.Store.Create(ctx, boltEntity)
}

func (self *NetworkSettingManager) Marshall(entity *NetworkSetting) ([]byte, error) {
	msg, err := networkSettingToProtobuf(entity)
	if err != nil {
		return nil, err
	}
	return proto.Marshal(msg)
}

func (self *NetworkSettingManager) Unmarshall(bytes []byte) (*NetworkSetting, error) {
	msg := &edge_cmd_pb.NetworkSetting{}
	if err := proto.Unmarshal(bytes, msg); err != nil {
		return nil, err
	}
	return protobufToNetworkSetting(msg)
}

func networkSettingToProtobuf(entity *NetworkSetting) (*edge_cmd_pb.NetworkSetting, error) {
	tags, err := edge_cmd_pb.EncodeTags(entity.Tags)
	if err != nil {
		return nil, err
	}
	return &edge_cmd_pb.NetworkSetting{
		Id:        entity.Id,
		Value:     edge_cmd_pb.EncodeNetworkSettingValue(entity.Value),
		ChangedAt: timestamppb.New(entity.UpdatedAt),
		Tags:      tags,
	}, nil
}

func protobufToNetworkSetting(msg *edge_cmd_pb.NetworkSetting) (*NetworkSetting, error) {
	value, ok := edge_cmd_pb.DecodeNetworkSettingValue(msg.Value)
	if !ok {
		return nil, fmt.Errorf("network setting msg for path '%v' has no value", msg.Id)
	}
	if msg.ChangedAt == nil {
		return nil, fmt.Errorf("network setting msg for path '%v' has nil ChangedAt", msg.Id)
	}
	return &NetworkSetting{
		BaseEntity: models.BaseEntity{
			Id:        msg.Id,
			Tags:      edge_cmd_pb.DecodeTags(msg.Tags),
			UpdatedAt: msg.ChangedAt.AsTime(),
		},
		Value: value,
	}, nil
}

// UpdateNetworkSettingsBatchCommand stores a set of Network Setting values through Raft in a
// single log entry and a single DB transaction.
type UpdateNetworkSettingsBatchCommand struct {
	Context  *change.Context
	Manager  *NetworkSettingManager
	Settings []*NetworkSetting
}

func (self *UpdateNetworkSettingsBatchCommand) Apply(ctx boltz.MutateContext) error {
	return self.Manager.ApplyBatch(self, ctx)
}

func (self *UpdateNetworkSettingsBatchCommand) Encode() ([]byte, error) {
	msg := &edge_cmd_pb.UpdateNetworkSettingsBatchCommand{
		Ctx: ContextToProtobuf(self.Context),
	}
	for _, setting := range self.Settings {
		pbSetting, err := networkSettingToProtobuf(setting)
		if err != nil {
			return nil, err
		}
		msg.Settings = append(msg.Settings, pbSetting)
	}
	return cmd_pb.EncodeProtobuf(msg)
}

func (self *UpdateNetworkSettingsBatchCommand) Decode(env Env, msg *edge_cmd_pb.UpdateNetworkSettingsBatchCommand) error {
	self.Manager = env.GetManagers().NetworkSetting
	self.Context = ProtobufToContext(msg.Ctx)
	for _, pbSetting := range msg.Settings {
		setting, err := protobufToNetworkSetting(pbSetting)
		if err != nil {
			return err
		}
		self.Settings = append(self.Settings, setting)
	}
	return nil
}

func (self *UpdateNetworkSettingsBatchCommand) GetChangeContext() *change.Context {
	return self.Context
}

// NetworkSettingChangedAt returns the time the dispatching controller stamped on the Network
// Setting delete that ctx belongs to, or the current time if ctx carries none.
func NetworkSettingChangedAt(ctx boltz.MutateContext) time.Time {
	if changeCtx := change.FromContext(ctx.Context()); changeCtx != nil {
		if changedAt, err := time.Parse(time.RFC3339Nano, changeCtx.Attributes[networkSettingChangedAtKey]); err == nil {
			return changedAt
		}
	}
	return time.Now()
}

func (self *NetworkSettingManager) ProcessPreCommit(*boltz.EntityChangeState[*db.NetworkSetting]) error {
	return nil
}

// ProcessPostCommit stores a committed change into this controller's Network Setting values. A
// delete stores the registered default.
func (self *NetworkSettingManager) ProcessPostCommit(state *boltz.EntityChangeState[*db.NetworkSetting]) {
	entry := netsettings.Lookup(state.EntityId)
	if entry == nil {
		return
	}
	values := self.env.GetNetworkSettings()

	self.valuesLock.Lock()
	defer self.valuesLock.Unlock()

	if state.ChangeType.IsDelete() {
		values.StoreDefault(entry, NetworkSettingChangedAt(state.Ctx))
		return
	}

	if err := values.Store(entry, state.FinalState.Value, netsettings.SourceStored, state.FinalState.UpdatedAt); err != nil {
		pfxlog.Logger().WithError(err).WithField("path", state.EntityId).Error("could not apply stored network setting")
	}
}

func (self *NetworkSettingManager) seed() {
	self.valuesLock.Lock()
	defer self.valuesLock.Unlock()

	stored := map[string]*db.NetworkSetting{}
	err := self.GetDb().View(func(tx *bbolt.Tx) error {
		for cursor := self.Store.IterateIds(tx, ast.BoolNodeTrue); cursor.IsValid(); cursor.Next() {
			entity, err := self.Store.LoadById(tx, string(cursor.Current()))
			if err != nil {
				return err
			}
			stored[entity.Id] = entity
		}
		return nil
	})
	if err != nil {
		pfxlog.Logger().WithError(err).Error("could not load stored network settings")
		return
	}

	values := self.env.GetNetworkSettings()
	now := time.Now()
	for _, entry := range netsettings.All() {
		entity, found := stored[entry.Path]
		if !found {
			values.StoreDefault(entry, now)
			continue
		}
		if err = values.Store(entry, entity.Value, netsettings.SourceStored, entity.UpdatedAt); err != nil {
			pfxlog.Logger().WithError(err).WithField("path", entry.Path).Error("could not apply stored network setting")
			values.StoreDefault(entry, now)
		}
	}
}

// Details returns the lister for the merged view of the registry and the store.
func (self *NetworkSettingManager) Details() *models.BaseObjectStoreManager[*NetworkSettingDetail] {
	return &self.details
}

// Detail returns the row for a registered path, or a not found error.
func (self *NetworkSettingManager) Detail(path string) (*NetworkSettingDetail, error) {
	entry := netsettings.Lookup(path)
	if entry == nil {
		return nil, boltz.NewNotFoundError(self.Store.GetSingularEntityType(), "path", path)
	}

	var stored *db.NetworkSetting
	err := self.GetDb().View(func(tx *bbolt.Tx) error {
		var err error
		stored, _, err = self.Store.FindById(tx, path)
		return err
	})
	if err != nil {
		return nil, err
	}
	return self.newDetail(entry, stored), nil
}

func (self *NetworkSettingManager) listDetails() []*NetworkSettingDetail {
	stored := map[string]*db.NetworkSetting{}
	err := self.GetDb().View(func(tx *bbolt.Tx) error {
		for cursor := self.Store.IterateIds(tx, ast.BoolNodeTrue); cursor.IsValid(); cursor.Next() {
			entity, err := self.Store.LoadById(tx, string(cursor.Current()))
			if err != nil {
				return err
			}
			stored[entity.Id] = entity
		}
		return nil
	})
	if err != nil {
		pfxlog.Logger().WithError(err).Error("could not load stored network settings")
	}

	var result []*NetworkSettingDetail
	for _, entry := range netsettings.All() {
		result = append(result, self.newDetail(entry, stored[entry.Path]))
		delete(stored, entry.Path)
	}
	for _, entity := range stored {
		result = append(result, self.newDetail(nil, entity))
	}
	return result
}

func (self *NetworkSettingManager) newDetail(entry *netsettings.Entry, stored *db.NetworkSetting) *NetworkSettingDetail {
	result := &NetworkSettingDetail{}

	if entry != nil {
		result.Descriptor = entry.Descriptor
		result.Supported = true
		result.Value = entry.Default
		result.Source = netsettings.SourceDefault
	}

	if stored != nil {
		result.Path = stored.Id
		result.Value = stored.Value.Dedupe()
		result.Source = netsettings.SourceStored
		result.UpdatedAt = &stored.UpdatedAt
		result.Tags = stored.Tags
		if entry == nil {
			result.Type = stored.Value.Type
			result.PublishToVersionEndpoint = netsettings.DoNotPublish
		}
	}

	if entry != nil {
		result.Valid = self.validate(map[string]netsettings.Value{entry.Path: result.Value}) == nil
	}
	return result
}

func (self *NetworkSettingManager) initDetails() {
	store := objectz.NewObjectStore[*NetworkSettingDetail](func() objectz.ObjectIterator[*NetworkSettingDetail] {
		return &networkSettingDetailIterator{details: self.listDetails()}
	})

	store.AddStringSymbol("id", func(detail *NetworkSettingDetail) *string {
		return &detail.Path
	})
	store.AddStringSymbol("path", func(detail *NetworkSettingDetail) *string {
		return &detail.Path
	})
	store.AddStringSymbol("type", func(detail *NetworkSettingDetail) *string {
		val := string(detail.Type)
		return &val
	})
	store.AddStringSymbol("source", func(detail *NetworkSettingDetail) *string {
		val := string(detail.Source)
		return &val
	})
	store.AddBoolSymbol("secret", func(detail *NetworkSettingDetail) *bool {
		return &detail.Secret
	})
	store.AddBoolSymbol("restartRequired", func(detail *NetworkSettingDetail) *bool {
		return &detail.RestartRequired
	})
	store.AddBoolSymbol("publishToRouters", func(detail *NetworkSettingDetail) *bool {
		return &detail.PublishToRouters
	})
	store.AddBoolSymbol("valid", func(detail *NetworkSettingDetail) *bool {
		return &detail.Valid
	})
	store.AddDatetimeSymbol("updatedAt", func(detail *NetworkSettingDetail) *time.Time {
		return detail.UpdatedAt
	})

	self.details.InitStore(store)
}

type networkSettingDetailIterator struct {
	details []*NetworkSettingDetail
	index   int
}

func (self *networkSettingDetailIterator) IsValid() bool {
	return self.index < len(self.details)
}

func (self *networkSettingDetailIterator) Next() {
	self.index++
}

func (self *networkSettingDetailIterator) Current() *NetworkSettingDetail {
	if self.IsValid() {
		return self.details[self.index]
	}
	return nil
}

// String returns the string value in effect for a path. It returns false if the path is not
// registered or does not hold a string.
func (self *NetworkSettingManager) String(path string) (string, bool) {
	value, ok := self.value(path, netsettings.TypeString)
	return value.String, ok
}

// Int returns the integer value in effect for a path. It returns false if the path is not
// registered or does not hold an integer.
func (self *NetworkSettingManager) Int(path string) (int64, bool) {
	value, ok := self.value(path, netsettings.TypeInt)
	return value.Int, ok
}

// Bool returns the boolean value in effect for a path. It returns false if the path is not
// registered or does not hold a boolean.
func (self *NetworkSettingManager) Bool(path string) (bool, bool) {
	value, ok := self.value(path, netsettings.TypeBool)
	return value.Bool, ok
}

// Duration returns the duration value in effect for a path. It returns false if the path is not
// registered or does not hold a duration.
func (self *NetworkSettingManager) Duration(path string) (time.Duration, bool) {
	value, ok := self.value(path, netsettings.TypeDuration)
	return value.Duration, ok
}

// StringList returns the string list in effect for a path. It returns false if the path is not
// registered or does not hold a string list.
func (self *NetworkSettingManager) StringList(path string) ([]string, bool) {
	value, ok := self.value(path, netsettings.TypeStringList)
	return value.StringList, ok
}

// IntList returns the integer list in effect for a path. It returns false if the path is not
// registered or does not hold an integer list.
func (self *NetworkSettingManager) IntList(path string) ([]int64, bool) {
	value, ok := self.value(path, netsettings.TypeIntList)
	return value.IntList, ok
}

// BoolList returns the boolean list in effect for a path. It returns false if the path is not
// registered or does not hold a boolean list.
func (self *NetworkSettingManager) BoolList(path string) ([]bool, bool) {
	value, ok := self.value(path, netsettings.TypeBoolList)
	return value.BoolList, ok
}

// DurationList returns the duration list in effect for a path. It returns false if the path is
// not registered or does not hold a duration list.
func (self *NetworkSettingManager) DurationList(path string) ([]time.Duration, bool) {
	value, ok := self.value(path, netsettings.TypeDurationList)
	return value.DurationList, ok
}

func (self *NetworkSettingManager) value(path string, storage netsettings.Type) (netsettings.Value, bool) {
	entry := netsettings.Lookup(path)
	if entry == nil || entry.Type.Storage() != storage {
		return netsettings.Value{}, false
	}
	value, _, _ := self.env.GetNetworkSettings().State(entry)
	return value, true
}
