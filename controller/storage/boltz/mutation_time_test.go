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

package boltz

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestMutationTime(t *testing.T) {
	stamped := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)

	t.Run("a context carrying a time returns it", func(t *testing.T) {
		ctx := NewMutateContext(WithMutationTime(context.Background(), stamped))
		require.Equal(t, stamped, MutationTime(ctx))
		require.Equal(t, stamped, MutationTime(ctx.GetSystemContext()), "a system context keeps the time")
	})

	requireNow := func(t *testing.T, ctx MutateContext) {
		before := time.Now()
		got := MutationTime(ctx)
		require.False(t, got.Before(before))
		require.False(t, got.After(time.Now()))
	}

	t.Run("no time falls back to now", func(t *testing.T) {
		requireNow(t, NewMutateContext(context.Background()))
	})

	t.Run("a zero time is not carried", func(t *testing.T) {
		requireNow(t, NewMutateContext(WithMutationTime(context.Background(), time.Time{})))
	})

	t.Run("nil contexts fall back to now", func(t *testing.T) {
		requireNow(t, nil)
		requireNow(t, NewMutateContext(nil))
	})
}
