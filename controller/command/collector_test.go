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
	"testing"

	"github.com/openziti/foundation/v2/rate"
	"github.com/openziti/ziti/v2/controller/change"
	"github.com/openziti/ziti/v2/controller/storage/boltz"
	"github.com/stretchr/testify/require"
)

// collectableTestCmd carries whatever change context the test gives it.
type collectableTestCmd struct {
	ctx     *change.Context
	applied bool
}

func (c *collectableTestCmd) Apply(boltz.MutateContext) error   { c.applied = true; return nil }
func (c *collectableTestCmd) GetChangeContext() *change.Context { return c.ctx }
func (c *collectableTestCmd) Encode() ([]byte, error)           { return nil, nil }

func TestCollector(t *testing.T) {
	t.Run("collects in dispatch order until closed", func(t *testing.T) {
		req := require.New(t)
		collector := NewCollector()
		first := &collectableTestCmd{}
		second := &collectableTestCmd{}

		req.NoError(collector.Collect(first))
		req.NoError(collector.Collect(second))

		commands := collector.Close()
		req.Len(commands, 2)
		req.Same(first, commands[0])
		req.Same(second, commands[1])
		req.Nil(collector.Close(), "a second close returns nothing")
	})

	t.Run("take returns what was collected and clears it without closing", func(t *testing.T) {
		req := require.New(t)
		collector := NewCollector()
		first := &collectableTestCmd{}
		req.NoError(collector.Collect(first))

		taken := collector.Take()
		req.Len(taken, 1)
		req.Same(first, taken[0])
		req.Empty(collector.Take(), "nothing is left after a take")

		second := &collectableTestCmd{}
		req.NoError(collector.Collect(second), "collection continues after a take")
		req.Len(collector.Close(), 1)
		req.Nil(collector.Take(), "a closed collector has nothing to take")
	})

	t.Run("refuses a command after close", func(t *testing.T) {
		req := require.New(t)
		collector := NewCollector()
		collector.Close()

		err := collector.Collect(&collectableTestCmd{})
		req.Error(err)
		req.Contains(err.Error(), "after its change set was closed")
	})

}

func TestCollect(t *testing.T) {
	t.Run("a command with no context or no collector is not taken", func(t *testing.T) {
		req := require.New(t)

		collected, err := Collect(&collectableTestCmd{})
		req.NoError(err)
		req.False(collected)

		collected, err = Collect(&collectableTestCmd{ctx: change.New()})
		req.NoError(err)
		req.False(collected)
	})

	t.Run("a command whose context carries a collector is taken", func(t *testing.T) {
		req := require.New(t)
		collector := NewCollector()
		cmd := &collectableTestCmd{ctx: change.New().SetCollector(collector)}

		collected, err := Collect(cmd)
		req.NoError(err)
		req.True(collected)
		req.Len(collector.Close(), 1)
	})

	t.Run("the local dispatcher collects instead of applying", func(t *testing.T) {
		req := require.New(t)
		dispatcher := &LocalDispatcher{Limiter: rate.NoOpRateLimiter{}}
		collector := NewCollector()
		ctx := change.New().SetCollector(collector)

		collectedCmd := &collectableTestCmd{ctx: ctx}
		req.NoError(dispatcher.Dispatch(collectedCmd))
		req.False(collectedCmd.applied, "a collected command is not applied")

		appliedCmd := &collectableTestCmd{ctx: change.New()}
		req.NoError(dispatcher.Dispatch(appliedCmd))
		req.True(appliedCmd.applied, "a command without a collector is applied")

		req.Len(collector.Close(), 1)

		lateCmd := &collectableTestCmd{ctx: ctx}
		req.Error(dispatcher.Dispatch(lateCmd), "a dispatch after close fails")
		req.False(lateCmd.applied)
	})

	t.Run("the context a change set command carries has no collector", func(t *testing.T) {
		req := require.New(t)
		collector := NewCollector()
		ctx := change.New().SetChangeAuthorId("author").SetCollector(collector)

		cmd := NewChangeSetCommand(ctx, nil, nil)
		req.Nil(cmd.GetChangeContext().GetCollector())
		req.Equal("author", cmd.GetChangeContext().GetAuthor().Id)

		collected, err := Collect(cmd)
		req.NoError(err)
		req.False(collected)
	})
}
