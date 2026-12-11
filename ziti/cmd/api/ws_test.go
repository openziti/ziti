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

package api

import (
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestWsTokenRefresherRefreshDelay(t *testing.T) {
	refresher := &wsTokenRefresher{}

	t.Run("is three quarters of the remaining lifetime, less up to a tenth of that", func(t *testing.T) {
		delay := refresher.refreshDelay(time.Now().Add(time.Hour))
		require.GreaterOrEqual(t, delay, 40*time.Minute+30*time.Second)
		require.LessOrEqual(t, delay, 45*time.Minute)
	})

	t.Run("is spread for tokens that expire together", func(t *testing.T) {
		expiresAt := time.Now().Add(time.Hour)
		shortest, longest := time.Duration(math.MaxInt64), time.Duration(0)
		for range 100 {
			delay := refresher.refreshDelay(expiresAt)
			shortest = min(shortest, delay)
			longest = max(longest, delay)
		}
		require.Greater(t, longest-shortest, time.Minute, "refreshes of tokens with the same expiry should not happen together")
	})

	t.Run("is zero for an expired token", func(t *testing.T) {
		require.Zero(t, refresher.refreshDelay(time.Now().Add(-time.Minute)))
	})

	t.Run("is positive for a token that expires in 150 years", func(t *testing.T) {
		delay := refresher.refreshDelay(time.Now().Add(150 * 365 * 24 * time.Hour))
		require.Positive(t, delay, "a long lived token should not be refreshed at once")
	})
}
