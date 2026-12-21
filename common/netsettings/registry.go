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
	"sort"
	"strings"
	"sync"
	"time"
)

// Setting describes one Network Setting. T is a string, int64, bool, or time.Duration type, a
// named string type for an enum, or a slice of one of those.
type Setting[T any] struct {
	// Path is the dotted path that names the setting.
	Path string

	// Type is the kind of value the setting holds. It must agree with T.
	Type Type

	// Allowed lists the values an enum accepts. For a list it lists the values an item accepts.
	Allowed []string

	// Default is the value in effect when none is stored.
	Default T

	// Description is shown to operators.
	Description string

	// Validate checks a proposed value before it is written.
	Validate func(T) error

	// RestartRequired says a change takes effect only after a restart.
	RestartRequired bool

	// Secret keeps the value out of API reads and change events.
	Secret bool

	// PublishToRouters puts the value in effect in the Router Data Model.
	PublishToRouters bool

	// PublishToVersionEndpoint puts the value in effect on the version endpoint. The zero value
	// is DoNotPublish.
	PublishToVersionEndpoint PublishToVersionEndpoint
}

// Descriptor is the untyped description of a registered Network Setting.
type Descriptor struct {
	Path                     string
	Type                     Type
	Allowed                  []string
	Default                  Value
	Description              string
	RestartRequired          bool
	Secret                   bool
	PublishToRouters         bool
	PublishToVersionEndpoint PublishToVersionEndpoint
}

type entryOps interface {
	newSlot() slotOps
	validate(value Value) error
}

type slotOps interface {
	store(value Value, source Source, changedAt time.Time) error
	storeDefault(changedAt time.Time)
	state() (Value, Source, time.Time)
}

// Entry is the untyped view of a registered Network Setting. The controller and the router use
// it to store values into their Values.
type Entry struct {
	Descriptor
	index int
	ops   entryOps
}

// Validate checks a proposed value against the setting's type, allowed values, and Validate
// function.
func (self *Entry) Validate(value Value) error {
	return self.ops.validate(value)
}

// ValidationError reports a proposed Network Setting value that was rejected.
type ValidationError struct {
	Path   string
	Value  any
	Reason string
}

func (self *ValidationError) Error() string {
	return fmt.Sprintf("network setting '%s' is invalid: %s", self.Path, self.Reason)
}

// GroupValidator checks the values in effect after a proposed change, keyed by path.
type GroupValidator func(effective map[string]Value) error

type groupValidator struct {
	prefix   string
	validate GroupValidator
}

var registry = struct {
	lock            sync.RWMutex
	entries         map[string]*Entry
	groupValidators []groupValidator
}{
	entries: map[string]*Entry{},
}

// Register adds a Network Setting to the registry and returns its Handle. It panics if the
// setting is not valid or its path is already registered.
func Register[T any](setting Setting[T]) *Handle[T] {
	handle, err := register(setting)
	if err != nil {
		panic(err)
	}
	return handle
}

func register[T any](setting Setting[T]) (*Handle[T], error) {
	if setting.Path == "" {
		return nil, errors.New("network setting has no path")
	}
	if !setting.Type.IsValid() {
		return nil, fmt.Errorf("network setting '%s' has unknown type '%s'", setting.Path, setting.Type)
	}
	if setting.PublishToVersionEndpoint == "" {
		setting.PublishToVersionEndpoint = DoNotPublish
	}
	if setting.Secret && setting.PublishToVersionEndpoint != DoNotPublish {
		return nil, fmt.Errorf("network setting '%s' is secret and cannot be published on the version endpoint", setting.Path)
	}

	valueCodec, err := newCodec[T]()
	if err != nil {
		return nil, fmt.Errorf("network setting '%s': %w", setting.Path, err)
	}
	if valueCodec.storage != setting.Type.Storage() {
		return nil, fmt.Errorf("network setting '%s' has type %s, which does not hold a %s value", setting.Path, setting.Type, valueCodec.storage)
	}

	setting.Default = valueCodec.copy(setting.Default)
	handle := &Handle[T]{
		setting: setting,
		codec:   valueCodec,
	}
	defaultValue := handle.defaultValue().Dedupe()
	if handle.setting.Default, err = valueCodec.decode(defaultValue); err != nil {
		return nil, fmt.Errorf("network setting '%s': %w", setting.Path, err)
	}

	entry := &Entry{
		Descriptor: Descriptor{
			Path:                     setting.Path,
			Type:                     setting.Type,
			Allowed:                  append([]string{}, setting.Allowed...),
			Default:                  defaultValue,
			Description:              setting.Description,
			RestartRequired:          setting.RestartRequired,
			Secret:                   setting.Secret,
			PublishToRouters:         setting.PublishToRouters,
			PublishToVersionEndpoint: setting.PublishToVersionEndpoint,
		},
		ops: handle,
	}
	handle.entry = entry

	registry.lock.Lock()
	defer registry.lock.Unlock()

	if _, found := registry.entries[setting.Path]; found {
		return nil, fmt.Errorf("network setting '%s' is already registered", setting.Path)
	}
	entry.index = len(registry.entries)
	registry.entries[setting.Path] = entry
	return handle, nil
}

// Lookup returns the Entry registered for the path, or nil if there is none.
func Lookup(path string) *Entry {
	registry.lock.RLock()
	defer registry.lock.RUnlock()
	return registry.entries[path]
}

// All returns every registered Entry, ordered by path.
func All() []*Entry {
	registry.lock.RLock()
	defer registry.lock.RUnlock()

	result := make([]*Entry, 0, len(registry.entries))
	for _, entry := range registry.entries {
		result = append(result, entry)
	}
	sort.Slice(result, func(i, j int) bool {
		return result[i].Path < result[j].Path
	})
	return result
}

// RegisterGroupValidator adds a check that runs when a proposed change touches the prefix or a
// path beneath it.
func RegisterGroupValidator(prefix string, validate GroupValidator) {
	registry.lock.Lock()
	defer registry.lock.Unlock()
	registry.groupValidators = append(registry.groupValidators, groupValidator{prefix: prefix, validate: validate})
}

// Validate checks a proposed change, keyed by path. Each value is checked on its own, then every
// group validator the change touches runs against the values in effect in self merged with the
// change. A rejected value is reported as a *ValidationError.
func (self *Values) Validate(changes map[string]Value) error {
	for path, value := range changes {
		entry := Lookup(path)
		if entry == nil {
			return &ValidationError{Path: path, Value: value.ToJSON(), Reason: "not a registered network setting"}
		}
		if err := entry.Validate(value); err != nil {
			return &ValidationError{Path: path, Value: value.ToJSON(), Reason: err.Error()}
		}
	}

	registry.lock.RLock()
	validators := append([]groupValidator{}, registry.groupValidators...)
	registry.lock.RUnlock()

	var effective map[string]Value
	for _, validator := range validators {
		touched := ""
		for path := range changes {
			if path == validator.prefix || strings.HasPrefix(path, validator.prefix+".") {
				touched = path
				break
			}
		}
		if touched == "" {
			continue
		}

		if effective == nil {
			effective = map[string]Value{}
			for _, entry := range All() {
				effective[entry.Path], _, _ = self.State(entry)
			}
			for path, value := range changes {
				effective[path] = value
			}
		}

		if err := validator.validate(effective); err != nil {
			return &ValidationError{Path: touched, Value: changes[touched].ToJSON(), Reason: err.Error()}
		}
	}
	return nil
}
