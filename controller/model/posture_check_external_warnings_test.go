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
	"sort"
	"strings"
	"testing"

	"github.com/openziti/ziti/v2/common/eid"
	"github.com/openziti/ziti/v2/controller/change"
	"github.com/openziti/ziti/v2/controller/db"
	"github.com/openziti/ziti/v2/controller/event"
)

// alertRecorder is an event dispatcher that keeps the alert events it receives.
type alertRecorder struct {
	event.DispatcherMock
	alerts []*event.AlertEvent
}

func (self *alertRecorder) AcceptAlertEvent(evt *event.AlertEvent) {
	self.alerts = append(self.alerts, evt)
}

func TestExternalCheckWarningsAreBounded(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Cleanup()
	recorder := &alertRecorder{}
	ctx.eventDispatcher = recorder

	// Fresh edge routers have never connected, so none has RouterExternalPostureChecks.
	var routerNames []string
	for range 25 {
		routerNames = append(routerNames, ctx.requireNewEdgeRouter().Name)
	}
	sort.Strings(routerNames)

	provider := ctx.requireNewPostureProvider()
	attribute := eid.New()
	var checkIds, checkNames []string
	for range 15 {
		check := &PostureCheck{
			Name:           eid.New(),
			TypeId:         db.PostureCheckTypeExternal,
			RoleAttributes: []string{attribute},
			SubType: &PostureCheckExternal{
				ProviderId:     provider.Id,
				Rule:           `{"path":"/id","op":"eq","value":1}`,
				MaxAgeSeconds:  2 * provider.PollIntervalSeconds,
				OnUnmapped:     db.PostureCheckExternalOutcomeFail,
				OnNoRecord:     db.PostureCheckExternalOutcomeFail,
				OnStale:        db.PostureCheckExternalOutcomeFail,
				OnNoValue:      db.PostureCheckExternalOutcomeFail,
				OnTypeMismatch: db.PostureCheckExternalOutcomeFail,
			},
		}
		ctx.NoError(ctx.managers.PostureCheck.Create(check, change.New()))
		checkIds = append(checkIds, check.Id)
		checkNames = append(checkNames, check.Name)
	}
	sort.Strings(checkNames)

	policy := &ServicePolicy{
		Name:              eid.New(),
		Semantic:          db.SemanticAllOf,
		PolicyType:        db.PolicyTypeDialName,
		PostureCheckRoles: []string{"#" + attribute},
	}
	ctx.NoError(ctx.managers.ServicePolicy.Create(policy, change.New()))
	secondPolicy := &ServicePolicy{
		Name:              eid.New(),
		Semantic:          db.SemanticAllOf,
		PolicyType:        db.PolicyTypeDialName,
		PostureCheckRoles: []string{"#" + attribute},
	}
	ctx.NoError(ctx.managers.ServicePolicy.Create(secondPolicy, change.New()))

	routerSummary := strings.Join(routerNames[:10], ", ") + " and 15 more"

	warnings := ctx.managers.ServicePolicy.ExternalCheckWarnings(policy.Id)
	ctx.Len(warnings, 1)
	ctx.Contains(warnings[0], "uses EXTERNAL posture checks ("+strings.Join(checkNames[:10], ", ")+" and 5 more)")
	ctx.NotContains(warnings[0], checkNames[10])
	ctx.Contains(warnings[0], "Routers without support: "+routerSummary)
	ctx.NotContains(warnings[0], routerNames[10])
	ctx.Contains(warnings[0], "Support starts with "+externalCheckMinRouterVersion)
	ctx.Contains(warnings[0], "ziti fabric list routers")

	ctx.Len(recorder.alerts, 1)
	ctx.Equal(warnings[0], recorder.alerts[0].Message)
	ctx.Equal(routerNames[:10], recorder.alerts[0].Details, "the event names the routers the message names, no more")

	warnings = ctx.managers.PostureCheck.ExternalCheckWarnings(checkIds[0])
	ctx.Len(warnings, 1, "the max age is twice the poll interval, so only the routers warn")
	ctx.Contains(warnings[0], "the 2 service policies that use it")
	ctx.Contains(warnings[0], "Routers without support: "+routerSummary)
	ctx.Contains(warnings[0], "Support starts with "+externalCheckMinRouterVersion)

	ctx.Len(recorder.alerts, 2)
	ctx.Equal(routerNames[:10], recorder.alerts[1].Details)
}
