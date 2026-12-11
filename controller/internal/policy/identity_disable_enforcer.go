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

package policy

import (
	"time"

	"github.com/michaelquigley/pfxlog"
	"github.com/openziti/metrics"
	"github.com/openziti/ziti/v2/common/runner"
	"github.com/openziti/ziti/v2/controller/change"
	"github.com/openziti/ziti/v2/controller/command"
	"github.com/openziti/ziti/v2/controller/model"
)

const (
	IdentityDisableEnforcerRun     = "identity.disable.enforcer.run"
	IdentityDisableEnforcerEnabled = "identity.disable.enforcer.enabled"
	IdentityDisableEnforcerSource  = "identity.disable.enforcer"

	identityDisableEnforcerBatchSize = 1000
)

// IdentityDisableEnforcer ends timed identity disables, such as password lockouts, once their
// disabledUntil has passed, by clearing them with a replicated write so routers see the identity
// enabled again. It runs each interval on the raft leader, or without raft. A leader that hasn't
// yet applied every committed entry may miss an expiry until its next run; the command re-checks each
// identity when it applies, so a stale read never clears a newer disable.
type IdentityDisableEnforcer struct {
	env          model.Env
	dispatcher   command.Dispatcher
	runTimer     metrics.Timer
	enabledMeter metrics.Meter
	batchSize    int
	*runner.BaseOperation
}

// NewIdentityDisableEnforcer creates an IdentityDisableEnforcer that runs at the given frequency.
func NewIdentityDisableEnforcer(env model.Env, frequency time.Duration, dispatcher command.Dispatcher) *IdentityDisableEnforcer {
	return &IdentityDisableEnforcer{
		env:           env,
		dispatcher:    dispatcher,
		runTimer:      env.GetMetricsRegistry().Timer(IdentityDisableEnforcerRun),
		enabledMeter:  env.GetMetricsRegistry().Meter(IdentityDisableEnforcerEnabled),
		batchSize:     identityDisableEnforcerBatchSize,
		BaseOperation: runner.NewBaseOperation("IdentityDisableEnforcer", frequency),
	}
}

// Run enables, in batches, every identity whose timed disable had ended when the run began. It is a
// no-op on a node that isn't the leader. Failures are logged, not returned.
func (e *IdentityDisableEnforcer) Run() error {
	// not IsLeaderAndCaughtUp: a leader whose catch-up barrier failed is never caught up for its term,
	// so it would stop ending disables until leadership changed
	if !e.dispatcher.IsLeader() {
		return nil
	}

	startTime := time.Now()
	defer func() {
		e.runTimer.UpdateSince(startTime)
	}()

	log := pfxlog.Logger().WithField("enforcer", IdentityDisableEnforcerSource)
	asOf := startTime.UTC()
	identityManager := e.env.GetManagers().Identity
	ctx := change.New().SetSourceType(IdentityDisableEnforcerSource).SetChangeAuthorType(change.AuthorTypeController)

	var previousFirst string
	for {
		ids, err := identityManager.ListExpiredDisables(asOf, e.batchSize)
		if err != nil {
			log.WithError(err).Error("failed to list identities with expired disables")
			return nil
		}
		if len(ids) == 0 {
			return nil
		}

		// A successful batch clears every identity it listed, so seeing one again means the index
		// disagrees with the identity; stop rather than dispatch the same batch indefinitely.
		if ids[0] == previousFirst {
			log.WithField("identityId", ids[0]).Warn("identity listed with an expired disable was not enabled, stopping run")
			return nil
		}
		previousFirst = ids[0]

		if err = identityManager.EnableExpired(ids, asOf, ctx); err != nil {
			log.WithError(err).Error("failed to enable identities with expired disables")
			return nil
		}

		log.Debugf("enabled %d identities whose disables expired", len(ids))
		e.enabledMeter.Mark(int64(len(ids)))

		if len(ids) < e.batchSize {
			return nil
		}
	}
}
