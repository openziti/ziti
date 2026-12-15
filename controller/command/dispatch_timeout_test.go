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
	"time"

	"github.com/openziti/ziti/v2/controller/change"
	"github.com/stretchr/testify/require"
)

type timedTestCmd struct {
	collectableTestCmd
	timeout time.Duration
}

func (c *timedTestCmd) DispatchTimeout() time.Duration { return c.timeout }

func TestDispatchTimeoutFor(t *testing.T) {
	req := require.New(t)

	req.Equal(DefaultDispatchTimeout, DispatchTimeoutFor(&collectableTestCmd{}), "a command without a timeout gets the default")
	req.Equal(30*time.Second, DispatchTimeoutFor(&timedTestCmd{timeout: 30 * time.Second}))
	req.Equal(DefaultDispatchTimeout, DispatchTimeoutFor(&timedTestCmd{}), "a non-positive timeout gets the default")

	env := &testChangeSetEnv{config: ChangeSetConfig{ApplyTimeout: 42 * time.Second}}
	cmd := NewChangeSetCommand(change.New(), nil, env)
	req.Equal(42*time.Second, DispatchTimeoutFor(cmd), "a change set uses the configured apply timeout")
}
