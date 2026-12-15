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
	"slices"
	"testing"
	"time"

	"github.com/openziti/ziti/v2/controller/change"
)

func TestIdentityExpiredDisables(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Cleanup()

	identities := ctx.managers.Identity
	read := func(id string) *Identity {
		identity, err := identities.Read(id)
		ctx.NoError(err)
		return identity
	}

	// listed returns which of ids ListExpiredDisables returns for asOf, in its order
	listed := func(asOf time.Time, ids ...string) []string {
		all, err := identities.ListExpiredDisables(asOf, 1000)
		ctx.NoError(err)
		var result []string
		for _, id := range all {
			if slices.Contains(ids, id) {
				result = append(result, id)
			}
		}
		return result
	}

	t.Run("the listing follows each disable's current end, earliest first", func(t *testing.T) {
		first := ctx.requireNewIdentity(false)
		second := ctx.requireNewIdentity(false)
		third := ctx.requireNewIdentity(false)
		ids := []string{first.Id, second.Id, third.Id}
		now := time.Now()

		ctx.NoError(identities.Disable(second.Id, 2*time.Minute, change.New()))
		ctx.NoError(identities.Disable(first.Id, time.Minute, change.New()))
		ctx.NoError(identities.Disable(third.Id, 3*time.Minute, change.New()))

		ctx.Equal([]string{first.Id, second.Id, third.Id}, listed(now.Add(10*time.Minute), ids...))
		ctx.Equal([]string{first.Id}, listed(now.Add(90*time.Second), ids...))

		ctx.NoError(identities.Enable(first.Id, change.New()))
		ctx.NoError(identities.Disable(second.Id, time.Hour, change.New()))
		ctx.NoError(identities.Delete(third.Id, change.New()))

		ctx.Empty(listed(now.Add(10*time.Minute), ids...))
		ctx.Equal([]string{second.Id}, listed(now.Add(2*time.Hour), ids...))
	})

	t.Run("expired disables are cleared, others are left alone", func(t *testing.T) {
		expired := ctx.requireNewIdentity(false)
		future := ctx.requireNewIdentity(false)
		permanent := ctx.requireNewIdentity(false)
		enabled := ctx.requireNewIdentity(false)

		ctx.NoError(identities.Disable(expired.Id, time.Minute, change.New()))
		ctx.NoError(identities.Disable(future.Id, time.Hour, change.New()))
		ctx.NoError(identities.Disable(permanent.Id, 0, change.New()))

		// expiry is judged against asOf, not the clock
		asOf := time.Now().Add(10 * time.Minute)

		ids, err := identities.ListExpiredDisables(asOf, 100)
		ctx.NoError(err)
		ctx.Contains(ids, expired.Id)
		ctx.NotContains(ids, future.Id)
		ctx.NotContains(ids, permanent.Id)
		ctx.NotContains(ids, enabled.Id)

		// the command re-checks every id it's given, so ids that don't qualify, and one that doesn't
		// exist, are skipped
		ctx.NoError(identities.EnableExpired([]string{expired.Id, future.Id, permanent.Id, enabled.Id, "missing"}, asOf, change.New()))

		ctx.Nil(read(expired.Id).DisabledAt)
		ctx.Nil(read(expired.Id).DisabledUntil)
		ctx.False(read(expired.Id).Disabled)
		ctx.NotNil(read(future.Id).DisabledAt)
		ctx.NotNil(read(permanent.Id).DisabledAt)
		ctx.Nil(read(enabled.Id).DisabledAt)
	})

	t.Run("a disable renewed after the listing is kept", func(t *testing.T) {
		identity := ctx.requireNewIdentity(false)
		ctx.NoError(identities.Disable(identity.Id, time.Minute, change.New()))

		asOf := time.Now().Add(10 * time.Minute)
		ids, err := identities.ListExpiredDisables(asOf, 100)
		ctx.NoError(err)
		ctx.Contains(ids, identity.Id)

		// disabled again, until after asOf, between the listing and the apply
		ctx.NoError(identities.Disable(identity.Id, time.Hour, change.New()))

		ctx.NoError(identities.EnableExpired(ids, asOf, change.New()))
		ctx.NotNil(read(identity.Id).DisabledAt)
		ctx.True(read(identity.Id).DisabledUntil.After(asOf))
	})

	t.Run("the listing honors its limit", func(t *testing.T) {
		for i := 0; i < 3; i++ {
			identity := ctx.requireNewIdentity(false)
			ctx.NoError(identities.Disable(identity.Id, time.Minute, change.New()))
		}

		ids, err := identities.ListExpiredDisables(time.Now().Add(10*time.Minute), 2)
		ctx.NoError(err)
		ctx.Len(ids, 2)
	})
}
