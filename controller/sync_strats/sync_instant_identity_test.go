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

package sync_strats

import (
	"testing"
	"time"

	"github.com/openziti/ziti/v2/controller/db"
	"github.com/stretchr/testify/require"
)

// The projected disabled flag follows the stored disable, not the clock, so every controller builds
// the same router data model entry; a timed disable that has passed stays disabled until it's cleared.
func Test_newIdentity_disabledFollowsStoredDisable(t *testing.T) {
	past := time.Now().Add(-time.Hour)
	future := time.Now().Add(time.Hour)

	cases := map[string]struct {
		disabledAt    *time.Time
		disabledUntil *time.Time
		want          bool
	}{
		"enabled":             {nil, nil, false},
		"permanently":         {&past, nil, true},
		"until a future time": {&past, &future, true},
		"until a past time":   {&past, &past, true},
	}

	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			identity := &db.Identity{DisabledAt: c.disabledAt, DisabledUntil: c.disabledUntil}
			identity.Disabled = c.disabledAt != nil && (c.disabledUntil == nil || c.disabledUntil.After(time.Now()))
			require.Equal(t, c.want, newIdentity(identity).Disabled)
		})
	}
}
