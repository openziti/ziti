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

package command

import (
	"fmt"
	"sync"

	"github.com/openziti/ziti/v2/controller/change"
)

// Collector gathers the commands dispatched under one change context, in dispatch order, in place
// of applying them. Attach it with change.Context.SetCollector. Safe for concurrent use. After
// Close, a command dispatched under that context is refused with an error rather than collected
// or applied.
type Collector struct {
	lock     sync.Mutex
	closed   bool
	commands []Command
}

func NewCollector() *Collector {
	return &Collector{}
}

var _ change.Collector = (*Collector)(nil)

// change.Command restates Command so the change package can name it; either gaining a method the
// other lacks fails here.
var (
	_ change.Command = (Command)(nil)
	_ Command        = (change.Command)(nil)
)

// Collect implements change.Collector.
func (self *Collector) Collect(cmd change.Command) error {
	self.lock.Lock()
	defer self.lock.Unlock()

	if self.closed {
		return fmt.Errorf("command of type %T dispatched after its change set was closed", cmd)
	}
	self.commands = append(self.commands, cmd)
	return nil
}

// Take returns the commands collected since the last Take, in dispatch order, and clears them.
// Collection continues; a closed collector returns nil.
func (self *Collector) Take() []Command {
	self.lock.Lock()
	defer self.lock.Unlock()
	result := self.commands
	self.commands = nil
	return result
}

// Close ends collection and returns the commands collected so far, in dispatch order. Later calls
// return nil.
func (self *Collector) Close() []Command {
	self.lock.Lock()
	defer self.lock.Unlock()

	if self.closed {
		return nil
	}
	self.closed = true
	result := self.commands
	self.commands = nil
	return result
}

// Collect hands cmd to the collector on its change context, if one is attached, and reports
// whether the collector took it. A dispatcher applies cmd only when it was not taken.
func Collect(cmd Command) (bool, error) {
	collector := cmd.GetChangeContext().GetCollector()
	if collector == nil {
		return false, nil
	}
	return true, collector.Collect(cmd)
}
