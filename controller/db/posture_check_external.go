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
	"fmt"
	"time"

	"github.com/openziti/foundation/v2/errorz"
	"github.com/openziti/ziti/v2/common/posture/rule"
	"github.com/openziti/ziti/v2/controller/storage/boltz"
)

const (
	FieldPostureCheckExternalProviderId     = "providerId"
	FieldPostureCheckExternalRule           = "rule"
	FieldPostureCheckExternalMaxAgeSeconds  = "maxAgeSeconds"
	FieldPostureCheckExternalOnUnmapped     = "onUnmapped"
	FieldPostureCheckExternalOnNoRecord     = "onNoRecord"
	FieldPostureCheckExternalOnStale        = "onStale"
	FieldPostureCheckExternalOnNoValue      = "onNoValue"
	FieldPostureCheckExternalOnTypeMismatch = "onTypeMismatch"

	PostureCheckExternalOutcomeFail = "fail"
	PostureCheckExternalOutcomePass = "pass"

	// PostureCheckExternalMaxAgeSecondsMax is the largest maxAgeSeconds an EXTERNAL check may have:
	// PostureTombstoneTTL, so data a tombstone removes is stale before the tombstone is reaped.
	PostureCheckExternalMaxAgeSecondsMax = int64(PostureTombstoneTTL / time.Second)
)

// PostureCheckExternal is an EXTERNAL posture check: a rule over a posture provider's data, the age
// past which that data is stale, and the outcome for each state the rule doesn't decide. Rule holds
// the rule's compact JSON, as rule.Node.Encode writes it.
type PostureCheckExternal struct {
	ProviderId     string `json:"providerId"`
	Rule           string `json:"rule"`
	MaxAgeSeconds  int64  `json:"maxAgeSeconds"`
	OnUnmapped     string `json:"onUnmapped"`
	OnNoRecord     string `json:"onNoRecord"`
	OnStale        string `json:"onStale"`
	OnNoValue      string `json:"onNoValue"`
	OnTypeMismatch string `json:"onTypeMismatch"`
}

func newPostureCheckExternal() PostureCheckSubType {
	return &PostureCheckExternal{}
}

func (entity *PostureCheckExternal) GetTypeId() string {
	return PostureCheckTypeExternal
}

func (entity *PostureCheckExternal) LoadValues(bucket *boltz.TypedBucket) {
	entity.ProviderId = bucket.GetStringOrError(FieldPostureCheckExternalProviderId)
	entity.Rule = bucket.GetStringOrError(FieldPostureCheckExternalRule)
	entity.MaxAgeSeconds = bucket.GetInt64WithDefault(FieldPostureCheckExternalMaxAgeSeconds, 0)
	entity.OnUnmapped = bucket.GetStringOrError(FieldPostureCheckExternalOnUnmapped)
	entity.OnNoRecord = bucket.GetStringOrError(FieldPostureCheckExternalOnNoRecord)
	entity.OnStale = bucket.GetStringOrError(FieldPostureCheckExternalOnStale)
	entity.OnNoValue = bucket.GetStringOrError(FieldPostureCheckExternalOnNoValue)
	entity.OnTypeMismatch = bucket.GetStringOrError(FieldPostureCheckExternalOnTypeMismatch)
}

func (entity *PostureCheckExternal) outcomes() []struct{ field, value string } {
	return []struct{ field, value string }{
		{FieldPostureCheckExternalOnUnmapped, entity.OnUnmapped},
		{FieldPostureCheckExternalOnNoRecord, entity.OnNoRecord},
		{FieldPostureCheckExternalOnStale, entity.OnStale},
		{FieldPostureCheckExternalOnNoValue, entity.OnNoValue},
		{FieldPostureCheckExternalOnTypeMismatch, entity.OnTypeMismatch},
	}
}

// SetValues validates each field being written, then writes them. The store checks that the
// provider exists.
func (entity *PostureCheckExternal) SetValues(ctx *boltz.PersistContext, bucket *boltz.TypedBucket) {
	fieldErr := func(field string, value any, msg string, args ...any) {
		ctx.Bucket.SetError(errorz.NewFieldError(fmt.Sprintf(msg, args...), field, value))
	}

	if ctx.ProceedWithSet(FieldPostureCheckExternalProviderId) && entity.ProviderId == "" {
		fieldErr(FieldPostureCheckExternalProviderId, entity.ProviderId, "providerId is required")
	}

	if ctx.ProceedWithSet(FieldPostureCheckExternalRule) {
		if canonical, err := CanonicalPostureCheckExternalRule(entity.Rule); err != nil {
			ctx.Bucket.SetError(err)
		} else {
			entity.Rule = canonical
		}
	}

	if ctx.ProceedWithSet(FieldPostureCheckExternalMaxAgeSeconds) &&
		(entity.MaxAgeSeconds < 1 || entity.MaxAgeSeconds > PostureCheckExternalMaxAgeSecondsMax) {
		fieldErr(FieldPostureCheckExternalMaxAgeSeconds, entity.MaxAgeSeconds, "maxAgeSeconds must be from 1 to %d",
			PostureCheckExternalMaxAgeSecondsMax)
	}

	for _, outcome := range entity.outcomes() {
		if ctx.ProceedWithSet(outcome.field) &&
			outcome.value != PostureCheckExternalOutcomeFail && outcome.value != PostureCheckExternalOutcomePass {
			fieldErr(outcome.field, outcome.value, "%s must be %s or %s", outcome.field,
				PostureCheckExternalOutcomeFail, PostureCheckExternalOutcomePass)
		}
	}

	if ctx.Bucket.HasError() {
		return
	}

	bucket.SetString(FieldPostureCheckExternalProviderId, entity.ProviderId, ctx.FieldChecker)
	bucket.SetString(FieldPostureCheckExternalRule, entity.Rule, ctx.FieldChecker)
	bucket.SetInt64(FieldPostureCheckExternalMaxAgeSeconds, entity.MaxAgeSeconds, ctx.FieldChecker)
	for _, outcome := range entity.outcomes() {
		bucket.SetString(outcome.field, outcome.value, ctx.FieldChecker)
	}
}

// postureCheckExternalRuleMaxInputBytes bounds the rule text read on a write, before parsing. A rule's
// compact form is at most rule.MaxEncodedBytes; the margin allows for whitespace.
const postureCheckExternalRuleMaxInputBytes = 2 * rule.MaxEncodedBytes

// CanonicalPostureCheckExternalRule reads a rule's JSON with rule.Parse, applies rule.Validate, and
// returns the rule's compact form, as rule.Node.Encode writes it. Text over twice the compact limit is
// refused without being parsed. A problem in the rule is returned as a *errorz.FieldError named for its
// location, such as "rule/allOf/2".
func CanonicalPostureCheckExternalRule(text string) (string, error) {
	if text == "" {
		return "", errorz.NewFieldError("rule is required", FieldPostureCheckExternalRule, nil)
	}
	if len(text) > postureCheckExternalRuleMaxInputBytes {
		return "", errorz.NewFieldError(fmt.Sprintf("is %d bytes; a rule is at most %d bytes as compact JSON",
			len(text), rule.MaxEncodedBytes), FieldPostureCheckExternalRule, nil)
	}
	node, err := rule.Parse([]byte(text))
	if err == nil {
		err = rule.Validate(node)
	}
	if err == nil {
		return string(node.Encode()), nil
	}
	var ruleErr *rule.Error
	if errors.As(err, &ruleErr) {
		return "", errorz.NewFieldError(ruleErr.Reason, FieldPostureCheckExternalRule+ruleErr.Location, nil)
	}
	return "", errorz.NewFieldError(err.Error(), FieldPostureCheckExternalRule, nil)
}
