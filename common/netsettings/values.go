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
	"sync"
	"sync/atomic"
	"time"
)

// Values holds the value in effect of every registered Network Setting for one controller or
// one router. A path holds its registered default until a value is stored for it.
type Values struct {
	lock  sync.Mutex
	slots atomic.Pointer[[]slotOps]
}

// NewValues returns a Values with every registered Network Setting at its default.
func NewValues() *Values {
	return &Values{}
}

// Store puts a value for the entry's path into self and notifies the path's subscribers.
// Storing a value equal to the one in effect notifies nobody.
func (self *Values) Store(entry *Entry, value Value, source Source, changedAt time.Time) error {
	return self.slot(entry).store(value, source, changedAt)
}

// StoreDefault puts the registered default for the entry's path into self.
func (self *Values) StoreDefault(entry *Entry, changedAt time.Time) {
	self.slot(entry).storeDefault(changedAt)
}

// State returns the value in effect for the entry's path, its source, and when it changed.
func (self *Values) State(entry *Entry) (Value, Source, time.Time) {
	return self.slot(entry).state()
}

func (self *Values) slot(entry *Entry) slotOps {
	if slots := self.slots.Load(); slots != nil && entry.index < len(*slots) {
		if result := (*slots)[entry.index]; result != nil {
			return result
		}
	}

	self.lock.Lock()
	defer self.lock.Unlock()

	var current []slotOps
	if slots := self.slots.Load(); slots != nil {
		current = *slots
	}
	if entry.index < len(current) && current[entry.index] != nil {
		return current[entry.index]
	}

	grown := make([]slotOps, max(len(current), entry.index+1))
	copy(grown, current)
	grown[entry.index] = entry.ops.newSlot()
	self.slots.Store(&grown)
	return grown[entry.index]
}
