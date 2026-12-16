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

package db

import (
	"errors"
	"strings"
	"testing"

	"github.com/openziti/foundation/v2/errorz"
	"github.com/openziti/ziti/v2/common/eid"
	"github.com/openziti/ziti/v2/controller/storage/boltz"
	"github.com/openziti/ziti/v2/controller/storage/boltztest"
	"go.etcd.io/bbolt"
)

func newExternalPostureCheck(providerId string) *PostureCheck {
	return &PostureCheck{
		BaseExtEntity: boltz.BaseExtEntity{Id: eid.New()},
		Name:          eid.New(),
		TypeId:        PostureCheckTypeExternal,
		SubType: &PostureCheckExternal{
			ProviderId:     providerId,
			Rule:           `{"path":"/compliant","op":"eq","value":true}`,
			MaxAgeSeconds:  3600,
			OnUnmapped:     PostureCheckExternalOutcomeFail,
			OnNoRecord:     PostureCheckExternalOutcomeFail,
			OnStale:        PostureCheckExternalOutcomeFail,
			OnNoValue:      PostureCheckExternalOutcomeFail,
			OnTypeMismatch: PostureCheckExternalOutcomeFail,
		},
	}
}

func Test_PostureCheckExternalStore(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Cleanup()

	t.Run("crud", ctx.testPostureCheckExternalCrud)
	t.Run("a provider can't be deleted while a check references it", ctx.testPostureCheckExternalProviderDelete)
	t.Run("validation", ctx.testPostureCheckExternalValidation)
}

func (ctx *TestContext) testPostureCheckExternalCrud(*testing.T) {
	ctx.CleanupAll()

	provider := newTestPostureProvider()
	boltztest.RequireCreate(ctx, provider)

	check := newExternalPostureCheck(provider.Id)
	boltztest.RequireCreate(ctx, check)
	boltztest.ValidateBaseline(ctx, check)

	check.SubType.(*PostureCheckExternal).OnNoValue = PostureCheckExternalOutcomePass
	check.SubType.(*PostureCheckExternal).Rule = `{"not":{"path":"/jailBroken","op":"eq","value":"True"}}`
	boltztest.RequireUpdate(ctx, check)
	boltztest.ValidateUpdated(ctx, check)

	spaced := newExternalPostureCheck(provider.Id)
	spaced.SubType.(*PostureCheckExternal).Rule = `{ "value": 1.50, "op": "eq", "path": "/score" }`
	boltztest.RequireCreate(ctx, spaced)
	ctx.NoError(ctx.GetDb().View(func(tx *bbolt.Tx) error {
		loaded, err := ctx.stores.PostureCheck.LoadById(tx, spaced.Id)
		ctx.NoError(err)
		ctx.Equal(`{"path":"/score","op":"eq","value":1.50}`, loaded.SubType.(*PostureCheckExternal).Rule,
			"the store keeps the rule's compact form, numbers as written")
		return nil
	}))

	boltztest.RequireDelete(ctx, spaced)
	boltztest.RequireDelete(ctx, check)
	boltztest.RequireDelete(ctx, provider)
}

func (ctx *TestContext) testPostureCheckExternalProviderDelete(*testing.T) {
	ctx.CleanupAll()

	provider := newTestPostureProvider()
	boltztest.RequireCreate(ctx, provider)
	check := newExternalPostureCheck(provider.Id)
	boltztest.RequireCreate(ctx, check)

	err := ctx.GetDb().Update(nil, func(mctx boltz.MutateContext) error {
		return ctx.stores.PostureProvider.DeleteById(mctx, provider.Id)
	})
	var referenced *boltz.ReferenceExistsError
	ctx.True(errors.As(err, &referenced), "expected a reference error, got %v", err)
	ctx.Equal([]string{check.Id}, referenced.RemoteIds)

	boltztest.RequireDelete(ctx, check)
	boltztest.RequireDelete(ctx, provider)

	missing := newExternalPostureCheck(eid.New())
	var fieldErr *errorz.FieldError
	ctx.True(errors.As(boltztest.Create(ctx, missing), &fieldErr), "a check naming no provider is a field error")
	ctx.Equal(FieldPostureCheckExternalProviderId, fieldErr.FieldName)
}

func (ctx *TestContext) testPostureCheckExternalValidation(*testing.T) {
	ctx.CleanupAll()

	provider := newTestPostureProvider()
	boltztest.RequireCreate(ctx, provider)

	for field, modify := range map[string]func(e *PostureCheckExternal){
		FieldPostureCheckExternalProviderId: func(e *PostureCheckExternal) { e.ProviderId = "" },
		FieldPostureCheckExternalRule:       func(e *PostureCheckExternal) { e.Rule = "" },
		"rule/allOf/1/op": func(e *PostureCheckExternal) {
			e.Rule = `{"allOf":[{"path":"/a","op":"exists"},{"path":"/b","op":"EQ","value":1}]}`
		},
		"rule/path":                             func(e *PostureCheckExternal) { e.Rule = `{"path":"compliant","op":"exists"}` },
		FieldPostureCheckExternalMaxAgeSeconds:  func(e *PostureCheckExternal) { e.MaxAgeSeconds = 0 },
		FieldPostureCheckExternalOnStale:        func(e *PostureCheckExternal) { e.OnStale = "" },
		FieldPostureCheckExternalOnTypeMismatch: func(e *PostureCheckExternal) { e.OnTypeMismatch = "Fail" },
	} {
		check := newExternalPostureCheck(provider.Id)
		modify(check.SubType.(*PostureCheckExternal))
		err := boltztest.Create(ctx, check)
		var fieldErr *errorz.FieldError
		ctx.True(errors.As(err, &fieldErr), "%s: expected a field error, got %v", field, err)
		ctx.Equal(field, fieldErr.FieldName)
	}

	check := newExternalPostureCheck(provider.Id)
	check.SubType.(*PostureCheckExternal).MaxAgeSeconds = PostureCheckExternalMaxAgeSecondsMax + 1
	ctx.Error(boltztest.Create(ctx, check), "maxAgeSeconds above the tombstone TTL is refused")

	// not JSON at all, so an error about its size shows the size was checked before parsing
	_, err := CanonicalPostureCheckExternalRule(strings.Repeat("x", postureCheckExternalRuleMaxInputBytes+1))
	var fieldErr *errorz.FieldError
	ctx.True(errors.As(err, &fieldErr))
	ctx.Equal(FieldPostureCheckExternalRule, fieldErr.FieldName)
	ctx.Contains(fieldErr.Reason, "a rule is at most 4096 bytes as compact JSON")
}
