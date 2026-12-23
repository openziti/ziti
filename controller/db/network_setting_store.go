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
	"encoding/json"
	"fmt"
	"time"

	"github.com/openziti/ziti/v2/common/netsettings"
	"github.com/openziti/ziti/v2/controller/storage/ast"
	"github.com/openziti/ziti/v2/controller/storage/boltz"
)

const (
	FieldNetworkSettingType              = "type"
	FieldNetworkSettingStringValue       = "stringValue"
	FieldNetworkSettingIntValue          = "intValue"
	FieldNetworkSettingBoolValue         = "boolValue"
	FieldNetworkSettingDurationValue     = "durationValue"
	FieldNetworkSettingStringListValue   = "stringListValue"
	FieldNetworkSettingIntListValue      = "intListValue"
	FieldNetworkSettingBoolListValue     = "boolListValue"
	FieldNetworkSettingDurationListValue = "durationListValue"
)

// NetworkSetting is the stored value of one Network Setting. Its id is the setting's dotted path.
// A non-zero UpdatedAt is persisted as given, so every controller stores the same time for one
// change.
type NetworkSetting struct {
	boltz.BaseExtEntity
	Value netsettings.Value `json:"value"`
}

func (entity *NetworkSetting) GetEntityType() string {
	return EntityTypeNetworkSettings
}

// MarshalJSON renders the form entity change events carry. The value is omitted for a path
// registered as secret.
func (entity *NetworkSetting) MarshalJSON() ([]byte, error) {
	result := struct {
		boltz.BaseExtEntity
		Type  netsettings.Type `json:"type"`
		Value any              `json:"value,omitempty"`
	}{
		BaseExtEntity: entity.BaseExtEntity,
		Type:          entity.Value.Type,
	}
	if entry := netsettings.Lookup(entity.Id); entry == nil || !entry.Secret {
		result.Value = entity.Value.ToJSON()
	}
	return json.Marshal(result)
}

var _ NetworkSettingStore = (*networkSettingStoreImpl)(nil)

// NetworkSettingStore holds the stored Network Settings.
type NetworkSettingStore interface {
	Store[*NetworkSetting]
}

func newNetworkSettingStore(stores *stores) *networkSettingStoreImpl {
	store := &networkSettingStoreImpl{}
	store.baseStore = newBaseStore[*NetworkSetting](stores, store)
	store.InitImpl(store)
	return store
}

type networkSettingStoreImpl struct {
	*baseStore[*NetworkSetting]
}

func (store *networkSettingStoreImpl) initializeLocal() {
	store.AddExtEntitySymbols()
	store.AddSymbol(FieldNetworkSettingType, ast.NodeTypeString)
}

func (store *networkSettingStoreImpl) initializeLinked() {}

func (store *networkSettingStoreImpl) NewEntity() *NetworkSetting {
	return &NetworkSetting{}
}

func (store *networkSettingStoreImpl) FillEntity(entity *NetworkSetting, bucket *boltz.TypedBucket) {
	entity.LoadBaseValues(bucket)
	entity.Value = netsettings.Value{
		Type: netsettings.Type(bucket.GetStringOrError(FieldNetworkSettingType)),
	}

	switch entity.Value.Type {
	case netsettings.TypeString:
		entity.Value.String = bucket.GetStringWithDefault(FieldNetworkSettingStringValue, "")
	case netsettings.TypeInt:
		entity.Value.Int = bucket.GetInt64WithDefault(FieldNetworkSettingIntValue, 0)
	case netsettings.TypeBool:
		entity.Value.Bool = bucket.GetBoolWithDefault(FieldNetworkSettingBoolValue, false)
	case netsettings.TypeDuration:
		entity.Value.Duration = time.Duration(bucket.GetInt64WithDefault(FieldNetworkSettingDurationValue, 0))
	case netsettings.TypeStringList:
		entity.Value.StringList = getNetworkSettingList[string](bucket, FieldNetworkSettingStringListValue)
	case netsettings.TypeIntList:
		entity.Value.IntList = getNetworkSettingList[int64](bucket, FieldNetworkSettingIntListValue)
	case netsettings.TypeBoolList:
		entity.Value.BoolList = getNetworkSettingList[bool](bucket, FieldNetworkSettingBoolListValue)
	case netsettings.TypeDurationList:
		for _, item := range getNetworkSettingList[int64](bucket, FieldNetworkSettingDurationListValue) {
			entity.Value.DurationList = append(entity.Value.DurationList, time.Duration(item))
		}
	default:
		bucket.SetError(fmt.Errorf("network setting '%s' has unknown type '%s'", entity.Id, entity.Value.Type))
	}
}

func (store *networkSettingStoreImpl) PersistEntity(entity *NetworkSetting, ctx *boltz.PersistContext) {
	entity.SetBaseValues(ctx)
	if !entity.UpdatedAt.IsZero() {
		if ctx.IsCreate {
			ctx.Bucket.SetTimeP(boltz.FieldCreatedAt, &entity.UpdatedAt, nil)
		}
		ctx.Bucket.SetTimeP(boltz.FieldUpdatedAt, &entity.UpdatedAt, nil)
	}

	ctx.SetString(FieldNetworkSettingType, string(entity.Value.Type))

	switch entity.Value.Type {
	case netsettings.TypeString:
		ctx.SetString(FieldNetworkSettingStringValue, entity.Value.String)
	case netsettings.TypeInt:
		ctx.SetInt64(FieldNetworkSettingIntValue, entity.Value.Int)
	case netsettings.TypeBool:
		ctx.SetBool(FieldNetworkSettingBoolValue, entity.Value.Bool)
	case netsettings.TypeDuration:
		ctx.SetInt64(FieldNetworkSettingDurationValue, int64(entity.Value.Duration))
	case netsettings.TypeStringList:
		putNetworkSettingList(ctx, FieldNetworkSettingStringListValue, entity.Value.StringList)
	case netsettings.TypeIntList:
		putNetworkSettingList(ctx, FieldNetworkSettingIntListValue, entity.Value.IntList)
	case netsettings.TypeBoolList:
		putNetworkSettingList(ctx, FieldNetworkSettingBoolListValue, entity.Value.BoolList)
	case netsettings.TypeDurationList:
		putNetworkSettingList(ctx, FieldNetworkSettingDurationListValue, entity.Value.DurationList)
	default:
		ctx.Bucket.SetError(fmt.Errorf("network setting '%s' has unknown type '%s'", entity.Id, entity.Value.Type))
	}
}

func getNetworkSettingList[E any](bucket *boltz.TypedBucket, field string) []E {
	var result []E
	for _, item := range bucket.GetList(field) {
		if typed, ok := item.(E); ok {
			result = append(result, typed)
		}
	}
	return result
}

func putNetworkSettingList[E string | int64 | bool | time.Duration](ctx *boltz.PersistContext, field string, list []E) {
	items := make([]interface{}, 0, len(list))
	for _, item := range list {
		if duration, ok := any(item).(time.Duration); ok {
			items = append(items, int64(duration))
		} else {
			items = append(items, item)
		}
	}
	ctx.Bucket.PutList(field, items, ctx.FieldChecker)
}
