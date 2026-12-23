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

package netsettings

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sync"
	"time"

	"github.com/openziti/foundation/v2/concurrenz"
)

// Change describes one change to a Network Setting's value.
type Change[T any] struct {
	Path      string
	Old       T
	New       T
	ChangedAt time.Time
	Source    Source
}

// Handle is the typed key of one registered Network Setting. It holds no value. Load and
// Subscribe read the value from the Values of one controller or router.
type Handle[T any] struct {
	setting Setting[T]
	codec   codec[T]
	entry   *Entry
}

type listener[T any] struct {
	onChange func(Change[T])
}

// Path returns the dotted path of the Network Setting.
func (self *Handle[T]) Path() string {
	return self.setting.Path
}

// Load returns the value in effect in values. A list is returned as a fresh copy.
func (self *Handle[T]) Load(values *Values) T {
	return self.codec.copy(self.slot(values).value.Load())
}

// Subscribe registers onChange with values and returns the value in effect and a function that
// removes the registration. onChange receives every change stored into values after Subscribe
// returns. It runs on the goroutine that stored the change, one change at a time, and must not
// call Subscribe for the same Handle and Values.
func (self *Handle[T]) Subscribe(values *Values, onChange func(Change[T])) (T, func()) {
	entry := &listener[T]{onChange: onChange}
	target := self.slot(values)

	target.lock.Lock()
	defer target.lock.Unlock()

	target.listeners.Append(entry)
	return self.codec.copy(target.value.Load()), func() {
		target.listeners.Delete(entry)
	}
}

func (self *Handle[T]) slot(values *Values) *slot[T] {
	return values.slot(self.entry).(*slot[T])
}

func (self *Handle[T]) newSlot() slotOps {
	result := &slot[T]{
		handle:  self,
		current: self.entry.Default,
		source:  SourceDefault,
	}
	result.value.Store(self.codec.copy(self.setting.Default))
	return result
}

var _ slotOps = (*slot[bool])(nil)

type slot[T any] struct {
	handle    *Handle[T]
	value     concurrenz.AtomicValue[T]
	lock      sync.Mutex
	current   Value
	source    Source
	changedAt time.Time
	listeners concurrenz.CopyOnWriteSlice[*listener[T]]
}

func (self *slot[T]) store(value Value, source Source, changedAt time.Time) error {
	value = value.Dedupe()
	newValue, err := self.handle.codec.decode(value)
	if err != nil {
		return fmt.Errorf("network setting '%s': %w", self.handle.setting.Path, err)
	}

	self.lock.Lock()
	defer self.lock.Unlock()

	self.source = source
	self.changedAt = changedAt

	if self.current.Equal(value) {
		return nil
	}

	oldValue := self.value.Load()
	self.current = value
	self.value.Store(newValue)

	for _, entry := range self.listeners.Value() {
		entry.onChange(Change[T]{
			Path:      self.handle.setting.Path,
			Old:       self.handle.codec.copy(oldValue),
			New:       self.handle.codec.copy(newValue),
			ChangedAt: changedAt,
			Source:    source,
		})
	}
	return nil
}

func (self *slot[T]) storeDefault(changedAt time.Time) {
	_ = self.store(self.handle.entry.Default, SourceDefault, changedAt)
}

func (self *slot[T]) state() (Value, Source, time.Time) {
	self.lock.Lock()
	defer self.lock.Unlock()
	return self.current.Dedupe(), self.source, self.changedAt
}

func (self *Handle[T]) defaultValue() Value {
	return self.codec.encode(self.setting.Default)
}

func (self *Handle[T]) validate(value Value) error {
	if value.Type != self.setting.Type.Storage() {
		return fmt.Errorf("expected a value of type %s, got %s", self.setting.Type, value.Type)
	}
	if value.HasDuplicates() {
		return errors.New("the list holds a value more than once")
	}
	if len(self.setting.Allowed) > 0 {
		for _, item := range enumItems(value) {
			if !slices.Contains(self.setting.Allowed, item) {
				return fmt.Errorf("'%s' is not one of the allowed values %v", item, self.setting.Allowed)
			}
		}
	}
	typed, err := self.codec.decode(value)
	if err != nil {
		return err
	}
	if self.setting.Validate != nil {
		return self.setting.Validate(typed)
	}
	return nil
}

func enumItems(value Value) []string {
	switch value.Type {
	case TypeString:
		return []string{value.String}
	case TypeStringList:
		return value.StringList
	}
	return nil
}

type codec[T any] struct {
	storage Type
	encode  func(T) Value
	decode  func(Value) (T, error)
	copy    func(T) T
}

var durationType = reflect.TypeFor[time.Duration]()

func scalarStorage(t reflect.Type) (Type, bool) {
	switch {
	case t == durationType:
		return TypeDuration, true
	case t.Kind() == reflect.String:
		return TypeString, true
	case t.Kind() == reflect.Int64:
		return TypeInt, true
	case t.Kind() == reflect.Bool:
		return TypeBool, true
	}
	return "", false
}

func newCodec[T any]() (codec[T], error) {
	goType := reflect.TypeFor[T]()

	if storage, ok := scalarStorage(goType); ok {
		return codec[T]{
			storage: storage,
			encode: func(typed T) Value {
				result := Value{Type: storage}
				setScalar(&result, reflect.ValueOf(typed))
				return result
			},
			decode: func(value Value) (T, error) {
				var result T
				if value.Type != storage {
					return result, fmt.Errorf("expected a value of type %s, got %s", storage, value.Type)
				}
				getScalar(value, reflect.ValueOf(&result).Elem())
				return result, nil
			},
			copy: func(typed T) T { return typed },
		}, nil
	}

	if goType.Kind() == reflect.Slice {
		itemStorage, ok := scalarStorage(goType.Elem())
		if !ok {
			return codec[T]{}, fmt.Errorf("unsupported list item type %s", goType.Elem())
		}
		storage := listStorage(itemStorage)
		return codec[T]{
			storage: storage,
			encode: func(typed T) Value {
				result := Value{Type: storage}
				list := reflect.ValueOf(typed)
				for i := 0; i < list.Len(); i++ {
					item := Value{Type: itemStorage}
					setScalar(&item, list.Index(i))
					appendItem(&result, item)
				}
				return result
			},
			decode: func(value Value) (T, error) {
				var result T
				if value.Type != storage {
					return result, fmt.Errorf("expected a value of type %s, got %s", storage, value.Type)
				}
				items := listItems(value)
				list := reflect.MakeSlice(goType, len(items), len(items))
				for i, item := range items {
					getScalar(item, list.Index(i))
				}
				reflect.ValueOf(&result).Elem().Set(list)
				return result, nil
			},
			copy: func(typed T) T {
				source := reflect.ValueOf(typed)
				list := reflect.MakeSlice(goType, source.Len(), source.Len())
				reflect.Copy(list, source)
				return list.Interface().(T)
			},
		}, nil
	}

	return codec[T]{}, fmt.Errorf("unsupported type %s", goType)
}

func listStorage(item Type) Type {
	switch item {
	case TypeString:
		return TypeStringList
	case TypeInt:
		return TypeIntList
	case TypeBool:
		return TypeBoolList
	}
	return TypeDurationList
}

func setScalar(target *Value, source reflect.Value) {
	switch target.Type {
	case TypeString:
		target.String = source.String()
	case TypeInt:
		target.Int = source.Int()
	case TypeBool:
		target.Bool = source.Bool()
	case TypeDuration:
		target.Duration = time.Duration(source.Int())
	}
}

func getScalar(source Value, target reflect.Value) {
	switch source.Type {
	case TypeString:
		target.SetString(source.String)
	case TypeInt:
		target.SetInt(source.Int)
	case TypeBool:
		target.SetBool(source.Bool)
	case TypeDuration:
		target.SetInt(int64(source.Duration))
	}
}

func appendItem(list *Value, item Value) {
	switch list.Type {
	case TypeStringList:
		list.StringList = append(list.StringList, item.String)
	case TypeIntList:
		list.IntList = append(list.IntList, item.Int)
	case TypeBoolList:
		list.BoolList = append(list.BoolList, item.Bool)
	case TypeDurationList:
		list.DurationList = append(list.DurationList, item.Duration)
	}
}

func listItems(list Value) []Value {
	var result []Value
	switch list.Type {
	case TypeStringList:
		for _, item := range list.StringList {
			result = append(result, Value{Type: TypeString, String: item})
		}
	case TypeIntList:
		for _, item := range list.IntList {
			result = append(result, Value{Type: TypeInt, Int: item})
		}
	case TypeBoolList:
		for _, item := range list.BoolList {
			result = append(result, Value{Type: TypeBool, Bool: item})
		}
	case TypeDurationList:
		for _, item := range list.DurationList {
			result = append(result, Value{Type: TypeDuration, Duration: item})
		}
	}
	return result
}
