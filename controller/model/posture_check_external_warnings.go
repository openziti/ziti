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
	"fmt"
	"math/big"
	"sort"
	"strings"
	"time"

	"github.com/openziti/ziti/v2/common/capabilities"
	"github.com/openziti/ziti/v2/controller/db"
	"github.com/openziti/ziti/v2/controller/event"
	"github.com/openziti/ziti/v2/controller/storage/ast"
	"go.etcd.io/bbolt"
)

// externalCheckWarningsMaxNames is the most router or check names a warning lists before summarizing
// the rest.
const externalCheckWarningsMaxNames = 10

// externalCheckMinRouterVersion is the first router release that supports EXTERNAL posture checks.
const externalCheckMinRouterVersion = "v2.1.0"

// externalCheckWarnings works out the warnings a write touching EXTERNAL posture checks succeeds
// despite, and emits each as an alert event.
type externalCheckWarnings struct {
	env Env
}

// ExternalCheckWarnings returns the warnings for a write that left the posture check as it now is, and
// emits each as an alert event: an EXTERNAL check whose maxAgeSeconds is under twice its provider's
// poll interval, and one that service policies reference while edge routers lack
// RouterExternalPostureChecks. It returns nil for any other check, and when the check can't be read.
func (self *PostureCheckManager) ExternalCheckWarnings(checkId string) []string {
	return externalCheckWarnings{env: self.env}.forCheck(checkId)
}

// ExternalCheckWarnings returns the warning for a write that left the service policy as it now is,
// and emits it as an alert event: the policy references an EXTERNAL posture check while edge routers
// lack RouterExternalPostureChecks. It returns nil otherwise, and when the policy can't be read.
func (self *ServicePolicyManager) ExternalCheckWarnings(policyId string) []string {
	return externalCheckWarnings{env: self.env}.forPolicy(policyId)
}

func (self externalCheckWarnings) forCheck(checkId string) []string {
	var warnings []string
	_ = self.env.GetDb().View(func(tx *bbolt.Tx) error {
		stores := self.env.GetStores()
		check, err := stores.PostureCheck.LoadById(tx, checkId)
		if err != nil {
			return err
		}
		external, ok := check.SubType.(*db.PostureCheckExternal)
		if !ok {
			return nil
		}
		related := map[string]string{stores.PostureCheck.GetSingularEntityType(): checkId}

		if provider, err := stores.PostureProvider.LoadById(tx, external.ProviderId); err == nil &&
			external.MaxAgeSeconds < 2*provider.PollIntervalSeconds {
			warnings = append(warnings, self.emit(related, nil,
				"Posture check %s has maxAgeSeconds %d, under twice its provider's poll interval of %d seconds, "+
					"so it takes onStale whenever a poll round runs long", check.Name, external.MaxAgeSeconds, provider.PollIntervalSeconds))
		}

		if policyIds := stores.PostureCheck.GetRelatedEntitiesIdList(tx, checkId, db.EntityTypeServicePolicies); len(policyIds) > 0 {
			if routers := self.routersWithoutExternalChecks(tx); len(routers) > 0 {
				policies := fmt.Sprintf("the %d service policies that use it", len(policyIds))
				if len(policyIds) == 1 {
					policies = "the service policy that uses it"
				}
				warnings = append(warnings, self.emit(related, routers,
					"Posture check %s is EXTERNAL. Edge routers that don't support EXTERNAL checks aren't sent it or %s, "+
						"so on those routers, those policies' services are reachable only through other policies without "+
						"EXTERNAL checks. %s",
					check.Name, policies, self.summarizeRouters(routers)))
			}
		}
		return nil
	})
	return warnings
}

func (self externalCheckWarnings) forPolicy(policyId string) []string {
	var warnings []string
	_ = self.env.GetDb().View(func(tx *bbolt.Tx) error {
		stores := self.env.GetStores()
		policy, err := stores.ServicePolicy.LoadById(tx, policyId)
		if err != nil {
			return err
		}
		var externalChecks []string
		for _, checkId := range stores.ServicePolicy.GetRelatedEntitiesIdList(tx, policyId, db.EntityTypePostureChecks) {
			if check, err := stores.PostureCheck.LoadById(tx, checkId); err == nil && check.TypeId == db.PostureCheckTypeExternal {
				externalChecks = append(externalChecks, check.Name)
			}
		}
		if len(externalChecks) == 0 {
			return nil
		}
		sort.Strings(externalChecks)
		if routers := self.routersWithoutExternalChecks(tx); len(routers) > 0 {
			related := map[string]string{stores.ServicePolicy.GetSingularEntityType(): policyId}
			uses := fmt.Sprintf("EXTERNAL posture checks (%s)", self.summarize(externalChecks))
			if len(externalChecks) == 1 {
				uses = "the EXTERNAL posture check " + externalChecks[0]
			}
			warnings = append(warnings, self.emit(related, routers,
				"Service policy %s uses %s. Edge routers that don't support EXTERNAL checks aren't sent it, so on those "+
					"routers, its services are reachable only through other policies without EXTERNAL checks. %s",
				policy.Name, uses, self.summarizeRouters(routers)))
		}
		return nil
	})
	return warnings
}

// routersWithoutExternalChecks returns the sorted names of the edge routers whose persisted
// capabilities lack RouterExternalPostureChecks, connected or not. A router that has never connected
// has no capabilities, and is included.
func (self externalCheckWarnings) routersWithoutExternalChecks(tx *bbolt.Tx) []string {
	var result []string
	store := self.env.GetStores().EdgeRouter
	for cursor := store.IterateIds(tx, ast.BoolNodeTrue); cursor.IsValid(); cursor.Next() {
		router, err := store.LoadById(tx, string(cursor.Current()))
		if err != nil {
			continue
		}
		mask := capabilities.MaskFromBytes[capabilities.RouterCapability](new(big.Int).SetInt64(router.CapabilitiesMask).Bytes())
		if !mask.IsSet(capabilities.RouterExternalPostureChecks) {
			result = append(result, router.Name)
		}
	}
	sort.Strings(result)
	return result
}

func (self externalCheckWarnings) summarize(names []string) string {
	if len(names) <= externalCheckWarningsMaxNames {
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(names[:externalCheckWarningsMaxNames], ", "),
		len(names)-externalCheckWarningsMaxNames)
}

// summarizeRouters names the routers lacking RouterExternalPostureChecks and says how to find the
// rest by version, since the capability isn't queryable.
func (self externalCheckWarnings) summarizeRouters(routers []string) string {
	return fmt.Sprintf("Routers without support: %s. Support starts with %s; 'ziti fabric list routers' shows "+
		"each router's version.", self.summarize(routers), externalCheckMinRouterVersion)
}

// emit sends the warning as an alert event and returns its message. The event's details carry the
// first externalCheckWarningsMaxNames of routers, the ones the message names.
func (self externalCheckWarnings) emit(related map[string]string, routers []string, format string, args ...any) string {
	message := fmt.Sprintf(format, args...)
	self.env.GetEventDispatcher().AcceptAlertEvent(&event.AlertEvent{
		Namespace:       event.AlertEventNS,
		EventSrcId:      self.env.GetId(),
		Timestamp:       time.Now(),
		AlertSourceType: event.AlertSourceTypeController,
		AlertSourceId:   self.env.GetId(),
		Severity:        event.AlertSeverityWarning,
		Message:         message,
		Details:         routers[:min(len(routers), externalCheckWarningsMaxNames)],
		RelatedEntities: related,
	})
	return message
}
