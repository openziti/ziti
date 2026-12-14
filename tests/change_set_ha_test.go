//go:build apitests

package tests

import (
	"errors"
	"testing"
	"time"

	"github.com/openziti/foundation/v2/errorz"
	"github.com/openziti/ziti/v2/common/eid"
	"github.com/openziti/ziti/v2/controller/apierror"
	"github.com/openziti/ziti/v2/controller/change"
	"github.com/openziti/ziti/v2/controller/command"
	"github.com/openziti/ziti/v2/controller/config"
	"github.com/openziti/ziti/v2/controller/model"
	"github.com/openziti/ziti/v2/controller/storage/boltz"
)

// requireLeaderAndFollower waits until the members agree on a leader and returns it with one
// follower. Joining peers can move leadership away from the primary, so neither role is assumed.
func (ctx *TestContext) requireLeaderAndFollower(timeout time.Duration) (leader, follower *peerController) {
	deadline := time.Now().Add(timeout)
	for {
		if leader, others, agreed := ctx.leaderAgreement(); agreed && len(others) > 0 {
			return leader, others[0]
		}
		if time.Now().After(deadline) {
			ctx.Req.Fail("cluster members do not agree on a leader")
			return nil, nil
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// collectConfigTypeChangeSet builds a change set on member from the given config type creates and
// deletes, labelling each entry with the given reference ids by index.
func collectConfigTypeChangeSet(member *peerController, changeCtx *change.Context, collector *command.Collector, referenceIds map[int]string, entityIds map[int]string) *command.ChangeSetCommand {
	var entries []*command.ChangeSetEntry
	for idx, cmd := range collector.Close() {
		entries = append(entries, &command.ChangeSetEntry{
			Command:     cmd,
			ReferenceId: referenceIds[idx],
			EntityId:    entityIds[idx],
		})
	}
	return command.NewChangeSetCommand(changeCtx, entries, member.EdgeController.AppEnv)
}

// Test_ChangeSetForwardedToLeader submits a change set to a follower, whose dispatcher forwards it
// to the leader. A failure inside Apply on the leader comes back to the follower's caller with the
// change index, the label and the structured cause intact, and nothing from the change set is
// written on any member.
func Test_ChangeSetForwardedToLeader(t *testing.T) {
	ctx := NewTestContextWithConfigSet(t, Ha3)
	defer ctx.Teardown()
	ctx.StartHaCluster(Ha3DataDir)

	leader, follower := ctx.requireLeaderAndFollower(30 * time.Second)

	managers := follower.EdgeController.AppEnv.Managers
	collector := command.NewCollector()
	changeCtx := change.New().SetCollector(collector)

	first := &model.ConfigType{Name: eid.New()}
	ctx.Req.NoError(managers.ConfigType.Create(first, changeCtx))
	second := &model.ConfigType{Name: eid.New()}
	ctx.Req.NoError(managers.ConfigType.Create(second, changeCtx))
	ctx.Req.NoError(managers.ConfigType.Delete(first.Id, changeCtx))
	ctx.Req.NoError(managers.ConfigType.Delete(first.Id, changeCtx))

	cmd := collectConfigTypeChangeSet(follower, changeCtx, collector,
		map[int]string{0: "first", 1: "second", 3: "again"},
		map[int]string{0: first.Id, 1: second.Id})
	ctx.Req.Len(cmd.Entries, 4)

	err := follower.fabricController.GetCommandDispatcher().Dispatch(cmd)
	ctx.Req.Error(err)

	var apiErr *errorz.ApiError
	ctx.Req.True(errors.As(err, &apiErr), "got %T: %v", err, err)
	ctx.Req.Equal(errorz.NotFoundStatus, apiErr.Status)
	ctx.Req.Equal("change 3 (again): "+errorz.NotFoundMessage, apiErr.Message)
	notFound, ok := apiErr.Cause.(*boltz.RecordNotFoundError)
	ctx.Req.True(ok, "cause is %T: %v", apiErr.Cause, apiErr.Cause)
	ctx.Req.Equal("${first}", notFound.Id)

	for _, id := range []string{first.Id, second.Id} {
		_, err = leader.EdgeController.AppEnv.Managers.ConfigType.Read(id)
		ctx.Req.True(boltz.IsErrNotFoundErr(err), "config type %v should not exist on the leader, got %v", id, err)
		_, err = managers.ConfigType.Read(id)
		ctx.Req.True(boltz.IsErrNotFoundErr(err), "config type %v should not exist on the follower, got %v", id, err)
	}

	t.Run("the configured apply timeout bounds the forwarding wait", func(t *testing.T) {
		ctx.testContextChanged(t)

		follower.config.ChangeSets.ApplyTimeout = time.Nanosecond
		defer func() { follower.config.ChangeSets.ApplyTimeout = config.DefaultChangeSetApplyTimeout }()

		collector := command.NewCollector()
		changeCtx := change.New().SetCollector(collector)
		ctx.Req.NoError(managers.ConfigType.Create(&model.ConfigType{Name: eid.New()}, changeCtx))
		cmd := collectConfigTypeChangeSet(follower, changeCtx, collector, nil, nil)

		err := follower.fabricController.GetCommandDispatcher().Dispatch(cmd)
		ctx.Req.Error(err, "a nanosecond wait for the leader's reply must time out")
		var apiErr *errorz.ApiError
		ctx.Req.True(errors.As(err, &apiErr), "got %T: %v", err, err)
		ctx.Req.Equal(apierror.ServerTooManyRequestsCode, apiErr.AppCode)
	})
}
