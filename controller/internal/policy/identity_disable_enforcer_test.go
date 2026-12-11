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

package policy

import (
	"testing"
	"time"

	"github.com/openziti/ziti/v2/common/eid"
	"github.com/openziti/ziti/v2/controller/change"
	"github.com/openziti/ziti/v2/controller/model"
	"github.com/stretchr/testify/require"
)

func Test_IdentityDisableEnforcer(t *testing.T) {
	ctx := model.NewTestContext(t)
	defer ctx.Cleanup()

	identities := ctx.GetManagers().Identity
	enforcer := NewIdentityDisableEnforcer(ctx, time.Minute, ctx.GetCommandDispatcher())
	enforcer.batchSize = 2

	disableBriefly := func(count int) []string {
		var ids []string
		for range count {
			identity := ctx.RequireNewIdentity(eid.New(), false)
			require.NoError(t, identities.Disable(identity.Id, time.Millisecond, change.New()))
			ids = append(ids, identity.Id)
		}
		require.Eventually(t, func() bool {
			expired, err := identities.ListExpiredDisables(time.Now(), 1000)
			require.NoError(t, err)
			return len(expired) == count
		}, time.Second, 5*time.Millisecond)
		return ids
	}

	isDisabled := func(identityId string) bool {
		identity, err := identities.Read(identityId)
		require.NoError(t, err)
		return identity.DisabledAt != nil
	}

	t.Run("a run enables every expired identity across batches and keeps a permanent disable", func(t *testing.T) {
		permanent := ctx.RequireNewIdentity(eid.New(), false)
		require.NoError(t, identities.Disable(permanent.Id, 0, change.New()))
		timed := disableBriefly(5)

		require.NoError(t, enforcer.Run())

		for _, identityId := range timed {
			require.False(t, isDisabled(identityId), "identity %s", identityId)
		}
		require.True(t, isDisabled(permanent.Id))
	})
}
