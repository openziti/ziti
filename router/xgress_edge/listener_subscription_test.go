package xgress_edge

import (
	"testing"
	"time"

	"github.com/openziti/sdk-golang/v2/pb/edge_client_pb"
	"github.com/openziti/ziti/v2/common"
	"github.com/openziti/ziti/v2/common/pb/edge_ctrl_pb"
	"github.com/stretchr/testify/require"
)

// A snapshot built while the RDM applies a change set waits for it, so the snapshot's index never
// claims a change its contents lack.
func Test_BuildServiceSnapshot_WaitsForChangeSetBeingApplied(t *testing.T) {
	policyChange := func(entityType edge_ctrl_pb.ServicePolicyRelatedEntityType, entityId string) *edge_ctrl_pb.DataState_Event {
		return &edge_ctrl_pb.DataState_Event{Action: edge_ctrl_pb.DataState_Create, Model: &edge_ctrl_pb.DataState_Event_ServicePolicyChange{
			ServicePolicyChange: &edge_ctrl_pb.DataState_ServicePolicyChange{
				PolicyId:          pushTestServicePolicyId,
				RelatedEntityIds:  []string{entityId},
				RelatedEntityType: entityType,
				Add:               true,
			},
		}}
	}

	rdm := common.NewBareRouterDataModel("r1")
	base := []*edge_ctrl_pb.DataState_Event{
		{Action: edge_ctrl_pb.DataState_Create, Model: &edge_ctrl_pb.DataState_Event_Identity{Identity: &edge_ctrl_pb.DataState_Identity{
			Id:   pushTestIdentityId,
			Name: pushTestIdentityId,
		}}},
		{Action: edge_ctrl_pb.DataState_Create, Model: &edge_ctrl_pb.DataState_Event_ServicePolicy{ServicePolicy: &edge_ctrl_pb.DataState_ServicePolicy{
			Id:         pushTestServicePolicyId,
			Name:       pushTestServicePolicyId,
			PolicyType: edge_ctrl_pb.PolicyType_DialPolicy,
		}}},
		policyChange(edge_ctrl_pb.ServicePolicyRelatedEntityType_RelatedIdentity, pushTestIdentityId),
	}
	for i, event := range base {
		rdm.Handle(uint64(i+1), event)
	}
	rdm.SetCurrentIndex(uint64(len(base)))

	grant := &edge_ctrl_pb.DataState_ChangeSet{
		Index:         uint64(len(base)) + 1,
		PreviousIndex: uint64(len(base)),
		Changes: []*edge_ctrl_pb.DataState_Event{
			{Action: edge_ctrl_pb.DataState_Create, Model: &edge_ctrl_pb.DataState_Event_Service{Service: &edge_ctrl_pb.DataState_Service{
				Id:   pushTestEnabledService,
				Name: pushTestEnabledService,
			}}},
			policyChange(edge_ctrl_pb.ServicePolicyRelatedEntityType_RelatedService, pushTestEnabledService),
		},
	}

	snapshots := make(chan *edge_client_pb.ServiceChangeSet, 1)
	err := rdm.Store(grant, func(index uint64, changeSet *edge_ctrl_pb.DataState_ChangeSet) {
		building := make(chan struct{})
		go func() {
			close(building)
			snapshots <- buildServiceSnapshot(rdm, pushTestIdentityId)
		}()
		<-building
		// The index has advanced and nothing is applied yet. A snapshot that doesn't wait for the
		// apply finishes here; one that waits can't be seen waiting, so it gets a bounded chance.
		select {
		case snapshot := <-snapshots:
			snapshots <- snapshot
		case <-time.After(100 * time.Millisecond):
		}
		for _, change := range changeSet.Changes {
			rdm.Handle(index, change)
		}
	})
	require.NoError(t, err)

	select {
	case snapshot := <-snapshots:
		require.Equal(t, int64(grant.Index), snapshot.Index)
		require.Equal(t, map[string]edge_client_pb.Op{pushTestEnabledService: edge_client_pb.Op_Added}, serviceDefOps(snapshot))
	case <-time.After(5 * time.Second):
		require.FailNow(t, "the snapshot never finished")
	}
}

// newSnapshotPendingConn returns a connection with an active push subscription whose subscribe
// snapshot is still being built, so the scan passes that complete stay buffered.
func newSnapshotPendingConn() *edgeClientConn {
	conn := &edgeClientConn{}
	conn.svcSubscription.Lock()
	conn.svcSubscription.active = true
	conn.svcSubscription.snapshotPending = true
	conn.svcSubscription.Unlock()
	return conn
}

// While a subscribe snapshot is pending, the push buffer spans scan passes and keeps each service's
// and posture check's latest op, so a removal doesn't outlive a re-add in a later pass.
func Test_PushBufferKeepsLatestOpWhileSnapshotPending(t *testing.T) {
	rdm := common.NewBareRouterDataModel("r1")
	service := &common.IdentityService{Service: &common.Service{Id: "svc-1", Name: "svc-1"}}

	t.Run("a service lost and then regained is buffered as added", func(t *testing.T) {
		conn := newSnapshotPendingConn()

		conn.NotifyServiceChange(nil, service, service, common.ServiceAccessLostEvent)
		conn.NotifyBatchComplete(rdm, 7)
		conn.NotifyServiceChange(nil, nil, service, common.ServiceAccessGainedEvent)
		conn.NotifyBatchComplete(rdm, 8)

		conn.svcSubscription.Lock()
		defer conn.svcSubscription.Unlock()
		require.Equal(t, map[string]edge_client_pb.Op{"svc-1": edge_client_pb.Op_Added}, conn.svcSubscription.pending)
		require.Equal(t, int64(8), conn.svcSubscription.pendingIndex)
	})

	t.Run("a service gained and then lost is buffered as removed", func(t *testing.T) {
		conn := newSnapshotPendingConn()

		conn.NotifyServiceChange(nil, nil, service, common.ServiceAccessGainedEvent)
		conn.NotifyBatchComplete(rdm, 7)
		conn.NotifyServiceChange(nil, service, service, common.ServiceAccessLostEvent)
		conn.NotifyBatchComplete(rdm, 8)

		conn.svcSubscription.Lock()
		defer conn.svcSubscription.Unlock()
		require.Equal(t, map[string]edge_client_pb.Op{"svc-1": edge_client_pb.Op_Removed}, conn.svcSubscription.pending)
	})

	t.Run("a posture check removed and then re-added is buffered as added", func(t *testing.T) {
		conn := newSnapshotPendingConn()

		conn.bufferPostureCheckChanges(map[string]common.PostureCheckChangeType{"chk-1": common.PostureCheckRemoved})
		conn.NotifyBatchComplete(rdm, 7)
		conn.bufferPostureCheckChanges(map[string]common.PostureCheckChangeType{"chk-1": common.PostureCheckAdded})
		conn.NotifyBatchComplete(rdm, 8)

		conn.svcSubscription.Lock()
		defer conn.svcSubscription.Unlock()
		require.Equal(t, map[string]edge_client_pb.Op{"chk-1": edge_client_pb.Op_Added}, conn.svcSubscription.pendingChecks)
	})
}

// Test_StateListenerPinnedWhileSubscriptionActive locks in that an active service push
// subscription pins the RDM identity listener: an otherwise idle connection (no conns, no
// terminators, idle past the removal window) must not become eligible for listener removal while
// the SDK relies on it for push, or push dies silently while the SDK has polling paused.
func Test_StateListenerPinnedWhileSubscriptionActive(t *testing.T) {
	conn := &edgeClientConn{}
	conn.stateListener.enabled.Store(true)
	conn.stateListener.lastRequired.Store(time.Now().Add(-time.Hour))

	conn.svcSubscription.Lock()
	conn.svcSubscription.active = true
	conn.svcSubscription.Unlock()

	require.False(t, conn.IsStateListenerEligibleForRemovalCheck(),
		"an active push subscription must pin the RDM identity listener")

	conn.svcSubscription.Lock()
	conn.svcSubscription.active = false
	conn.svcSubscription.Unlock()

	require.True(t, conn.IsStateListenerEligibleForRemovalCheck(),
		"once the subscription is inactive the idle listener is removable again")
}
