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

package change

import (
	"testing"
	"time"

	"github.com/openziti/ziti/v2/controller/storage/boltz"
	"github.com/stretchr/testify/require"
)

func TestContext_ToProtoBufStampsUnsetTimestamp(t *testing.T) {
	req := require.New(t)

	ctx := New()
	before := time.Now()
	pb := ctx.ToProtoBuf()
	after := time.Now()

	req.True(ctx.Timestamp.IsZero(), "encoding must not modify the context")
	encoded := TimestampFromProtoBuf(pb.Timestamp)
	req.False(encoded.Before(before))
	req.False(encoded.After(after))
	req.Equal(encoded, FromProtoBuf(pb).Timestamp)
}

func TestContext_ToProtoBufKeepsSetTimestamp(t *testing.T) {
	req := require.New(t)

	ctx := New()
	ctx.Timestamp = time.Date(2026, 10, 30, 12, 0, 0, 123, time.UTC)

	decoded := FromProtoBuf(ctx.ToProtoBuf())
	req.True(ctx.Timestamp.Equal(decoded.Timestamp))
}

func TestContext_WithTimestamp(t *testing.T) {
	req := require.New(t)

	now := time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)
	ctx := New()
	stamped := ctx.WithTimestamp(now)
	req.True(ctx.Timestamp.IsZero(), "the receiver must not be stamped")
	req.Equal(now, stamped.Timestamp)

	later := now.Add(time.Hour)
	req.Same(stamped, stamped.WithTimestamp(later))
	req.Equal(now, stamped.Timestamp)
}

func TestContext_NewMutateContextCarriesTimestamp(t *testing.T) {
	req := require.New(t)

	now := time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)
	stamped := New().WithTimestamp(now)
	req.Equal(now, boltz.MutationTime(stamped.NewMutateContext()))

	// a context decoded from a command carries the encoded time, so every replica stamps the same value
	decoded := FromProtoBuf(stamped.ToProtoBuf())
	req.True(now.Equal(boltz.MutationTime(decoded.NewMutateContext())))

	before := time.Now()
	unstamped := boltz.MutationTime(New().NewMutateContext())
	req.False(unstamped.Before(before), "a context with no timestamp falls back to the local clock")
}

func TestTimestampFromProtoBuf_Zero(t *testing.T) {
	require.True(t, TimestampFromProtoBuf(0).IsZero())
}
