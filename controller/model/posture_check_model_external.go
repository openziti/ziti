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
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/openziti/ziti/v2/common/pb/edge_cmd_pb"
	"github.com/openziti/ziti/v2/controller/db"
	"github.com/pkg/errors"
	"go.etcd.io/bbolt"
)

var _ PostureCheckSubType = &PostureCheckExternal{}

// PostureCheckExternal is an EXTERNAL posture check: a rule over a posture provider's data. Routers
// evaluate it for OIDC sessions. The controller never authorizes with it, and fails it closed when a
// legacy session's posture is checked against it. Rule holds the rule's compact JSON; the outcomes are
// "fail" or "pass".
type PostureCheckExternal struct {
	ProviderId     string
	Rule           string
	MaxAgeSeconds  int64
	OnUnmapped     string
	OnNoRecord     string
	OnStale        string
	OnNoValue      string
	OnTypeMismatch string
}

// SetRuleValue sets Rule from a rule decoded from JSON, as a REST request carries it. Numbers must be
// json.Number, as the API's consumer decodes them. A nil value, or one that can't be encoded, leaves
// Rule empty, which the store refuses. The store reads the rule strictly and stores its compact form.
func (p *PostureCheckExternal) SetRuleValue(value any) {
	p.Rule = ""
	if value == nil {
		return
	}
	if encoded, err := json.Marshal(value); err == nil {
		p.Rule = string(encoded)
	}
}

// RuleValue returns Rule decoded from JSON with numbers as json.Number, so it renders as stored.
func (p *PostureCheckExternal) RuleValue() (any, error) {
	decoder := json.NewDecoder(strings.NewReader(p.Rule))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	return value, nil
}

func newPostureCheckExternal() PostureCheckSubType {
	return &PostureCheckExternal{}
}

func (p *PostureCheckExternal) TypeId() string {
	return db.PostureCheckTypeExternal
}

// Evaluate returns false: the controller can't evaluate an EXTERNAL check.
func (p *PostureCheckExternal) Evaluate(string, *PostureData) bool {
	return false
}

func (p *PostureCheckExternal) FailureValues(string, *PostureData) PostureCheckFailureValues {
	return PostureCheckFailureValuesExternal{Reason: "not evaluable for controller-authorized sessions"}
}

func (p *PostureCheckExternal) GetTimeoutSeconds() int64 {
	return PostureCheckNoTimeout
}

func (p *PostureCheckExternal) GetTimeoutRemainingSeconds(string, *PostureData) int64 {
	return PostureCheckNoTimeout
}

func (p *PostureCheckExternal) LastUpdatedAt(string, *PostureData) *time.Time {
	return nil
}

func (p *PostureCheckExternal) fillProtobuf(msg *edge_cmd_pb.PostureCheck) {
	msg.Subtype = &edge_cmd_pb.PostureCheck_External_{
		External: &edge_cmd_pb.PostureCheck_External{
			ProviderId:     p.ProviderId,
			Rule:           p.Rule,
			MaxAgeSeconds:  p.MaxAgeSeconds,
			OnUnmapped:     p.OnUnmapped,
			OnNoRecord:     p.OnNoRecord,
			OnStale:        p.OnStale,
			OnNoValue:      p.OnNoValue,
			OnTypeMismatch: p.OnTypeMismatch,
		},
	}
}

func (p *PostureCheckExternal) fillFromProtobuf(msg *edge_cmd_pb.PostureCheck) error {
	external_, ok := msg.Subtype.(*edge_cmd_pb.PostureCheck_External_)
	if !ok {
		return errors.Errorf("expected posture check sub type data of external, but got %T", msg.Subtype)
	}
	if external := external_.External; external != nil {
		p.ProviderId = external.ProviderId
		p.Rule = external.Rule
		p.MaxAgeSeconds = external.MaxAgeSeconds
		p.OnUnmapped = external.OnUnmapped
		p.OnNoRecord = external.OnNoRecord
		p.OnStale = external.OnStale
		p.OnNoValue = external.OnNoValue
		p.OnTypeMismatch = external.OnTypeMismatch
	}
	return nil
}

func (p *PostureCheckExternal) fillFrom(_ Env, _ *bbolt.Tx, _ *db.PostureCheck, subType db.PostureCheckSubType) error {
	subCheck, ok := subType.(*db.PostureCheckExternal)
	if !ok || subCheck == nil {
		return fmt.Errorf("could not convert external check to bolt type")
	}

	p.ProviderId = subCheck.ProviderId
	p.Rule = subCheck.Rule
	p.MaxAgeSeconds = subCheck.MaxAgeSeconds
	p.OnUnmapped = subCheck.OnUnmapped
	p.OnNoRecord = subCheck.OnNoRecord
	p.OnStale = subCheck.OnStale
	p.OnNoValue = subCheck.OnNoValue
	p.OnTypeMismatch = subCheck.OnTypeMismatch
	return nil
}

func (p *PostureCheckExternal) toBoltEntityForCreate(*bbolt.Tx, Env) (db.PostureCheckSubType, error) {
	return &db.PostureCheckExternal{
		ProviderId:     p.ProviderId,
		Rule:           p.Rule,
		MaxAgeSeconds:  p.MaxAgeSeconds,
		OnUnmapped:     p.OnUnmapped,
		OnNoRecord:     p.OnNoRecord,
		OnStale:        p.OnStale,
		OnNoValue:      p.OnNoValue,
		OnTypeMismatch: p.OnTypeMismatch,
	}, nil
}

// PostureCheckFailureValuesExternal is the failure an EXTERNAL check reports when a legacy session's
// posture is checked against it.
type PostureCheckFailureValuesExternal struct {
	Reason string
}

func (p PostureCheckFailureValuesExternal) Expected() interface{} {
	return nil
}

func (p PostureCheckFailureValuesExternal) Actual() interface{} {
	return p.Reason
}
