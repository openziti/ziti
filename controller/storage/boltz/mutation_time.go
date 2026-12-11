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
	"time"
)

type mutationTimeKeyType struct{}

var mutationTimeKey = mutationTimeKeyType{}

// WithMutationTime returns ctx carrying t as the time that writes made under it are stamped with. A zero
// t returns ctx unchanged.
func WithMutationTime(ctx context.Context, t time.Time) context.Context {
	if t.IsZero() {
		return ctx
	}
	return context.WithValue(ctx, mutationTimeKey, t)
}

// MutationTime returns the time a write under ctx is stamped with: the time set with WithMutationTime on
// its context, or the current time if there is none. A replicated write carries its command's
// timestamp, so every replica, and every replay, stamps the same value.
func MutationTime(ctx MutateContext) time.Time {
	if ctx != nil {
		if goCtx := ctx.Context(); goCtx != nil {
			if t, ok := goCtx.Value(mutationTimeKey).(time.Time); ok {
				return t
			}
		}
	}
	return time.Now()
}
