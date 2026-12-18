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

package sync_strats

import (
	"testing"
	"time"

	"github.com/openziti/ziti/v2/common/pb/edge_ctrl_pb"
	"github.com/openziti/ziti/v2/controller/db"
	"github.com/openziti/ziti/v2/controller/env"
	"github.com/openziti/ziti/v2/controller/model"
	"github.com/openziti/ziti/v2/controller/models"
	"github.com/openziti/ziti/v2/controller/storage/boltz"
	"github.com/stretchr/testify/require"
)

// Test_RouterConnected_adoptsSubscribeCreatedSender covers a subscribe that beats
// RouterConnected and creates the sender for the connecting channel first. The connect path must
// take that sender over and still do its work: skipping it as a duplicate leaves the router with no
// server hello, so it never replies with a client hello and never synchronizes, while still being
// reported online with no protocols and no sync status.
func Test_RouterConnected_adoptsSubscribeCreatedSender(t *testing.T) {
	req := require.New(t)

	strategy := &InstantStrategy{
		rtxMap:               newRouterTxMap(),
		routerConnectedQueue: make(chan *RouterSender, 1),
	}

	ch := &stubCtrlChannel{id: "current"}
	router := &model.Router{BaseEntity: models.BaseEntity{Id: "r1"}, Control: ch}

	// as receiveSubscribeRequest leaves it: online and subscribed, but never queued for a hello
	existing := newStubSender("r1", ch, false)
	existing.SupportsRouterModel = true
	existing.SetIsOnline(true)
	seedSender(strategy.rtxMap, existing)

	strategy.RouterConnected(router)

	req.Same(existing, strategy.rtxMap.Get("r1"), "the sender for the connecting channel must be adopted, not replaced")
	req.False(isStopped(existing), "an adopted sender must not be stopped")
	req.True(existing.isEdge(), "the connect path is authoritative for edge classification")
	req.Equal(env.RouterSyncQueued, existing.SyncStatus())
	req.True(existing.GetState().IsOnline)

	select {
	case queued := <-strategy.routerConnectedQueue:
		req.Same(existing, queued, "the adopted sender must be queued so the hello gets sent")
	case <-time.After(2 * time.Second):
		t.Fatal("adopted sender was never queued on routerConnectedQueue")
	}
}

func Test_RouterConnected_ignoresClosedChannel(t *testing.T) {
	req := require.New(t)

	strategy := &InstantStrategy{
		rtxMap:               newRouterTxMap(),
		routerConnectedQueue: make(chan *RouterSender, 1),
	}

	ch := &stubCtrlChannel{id: "closed", closed: true}
	strategy.RouterConnected(&model.Router{BaseEntity: models.BaseEntity{Id: "r1"}, Control: ch})

	req.Nil(strategy.rtxMap.Get("r1"), "no sender should be created for a closed channel")
	req.Len(strategy.routerConnectedQueue, 0, "nothing should be queued for a closed channel")
}

// Test_newPostureCheck_ProcessWithoutFingerprint covers a process check the administrator
// configured no signer for. Routers treat every entry in the fingerprint list as a signer the
// client must report, and no client reports an empty one, so an unconfigured fingerprint must
// reach the router as no entries at all.
func Test_newPostureCheck_ProcessWithoutFingerprint(t *testing.T) {
	req := require.New(t)

	stored := &db.PostureCheck{
		BaseExtEntity: boltz.BaseExtEntity{Id: "pc1"},
		Name:          "proc",
		TypeId:        db.PostureCheckTypeProcess,
		SubType: &db.PostureCheckProcess{
			OperatingSystem: "Windows",
			Path:            "C:\\Windows\\System32\\notepad.exe",
			Fingerprint:     "",
		},
	}

	result := newPostureCheck(stored)

	process := result.Subtype.(*edge_ctrl_pb.DataState_PostureCheck_Process_).Process
	req.Len(process.Fingerprints, 0)
}

// Test_newPostureCheck_ProcessWithFingerprint covers the configured case, where the single stored
// signer is the one entry the router must match against.
func Test_newPostureCheck_ProcessWithFingerprint(t *testing.T) {
	req := require.New(t)

	stored := &db.PostureCheck{
		BaseExtEntity: boltz.BaseExtEntity{Id: "pc1"},
		Name:          "proc",
		TypeId:        db.PostureCheckTypeProcess,
		SubType: &db.PostureCheckProcess{
			OperatingSystem: "Windows",
			Path:            "C:\\Windows\\System32\\notepad.exe",
			Fingerprint:     "a1b2c3d4e5f60718293a4b5c6d7e8f9012345678",
		},
	}

	result := newPostureCheck(stored)

	process := result.Subtype.(*edge_ctrl_pb.DataState_PostureCheck_Process_).Process
	req.Equal([]string{"a1b2c3d4e5f60718293a4b5c6d7e8f9012345678"}, process.Fingerprints)
}

func Test_newPostureCheck_External(t *testing.T) {
	req := require.New(t)

	stored := &db.PostureCheck{
		BaseExtEntity: boltz.BaseExtEntity{Id: "pc1"},
		Name:          "compliant",
		TypeId:        db.PostureCheckTypeExternal,
		SubType: &db.PostureCheckExternal{
			ProviderId:     "provider1",
			Rule:           `{"path":"/compliant","op":"eq","value":true}`,
			MaxAgeSeconds:  3600,
			OnUnmapped:     db.PostureCheckExternalOutcomeFail,
			OnNoRecord:     db.PostureCheckExternalOutcomePass,
			OnStale:        db.PostureCheckExternalOutcomeFail,
			OnNoValue:      db.PostureCheckExternalOutcomePass,
			OnTypeMismatch: db.PostureCheckExternalOutcomeFail,
		},
	}

	result := newPostureCheck(stored)

	req.Equal(db.PostureCheckTypeExternal, result.TypeId)
	external := result.Subtype.(*edge_ctrl_pb.DataState_PostureCheck_External_).External
	req.Equal("provider1", external.ProviderId)
	req.Equal(`{"path":"/compliant","op":"eq","value":true}`, external.Rule)
	req.Equal(int64(3600), external.MaxAgeSeconds)
	req.Equal(edge_ctrl_pb.DataState_PostureCheck_External_Fail, external.OnUnmapped)
	req.Equal(edge_ctrl_pb.DataState_PostureCheck_External_Pass, external.OnNoRecord)
	req.Equal(edge_ctrl_pb.DataState_PostureCheck_External_Fail, external.OnStale)
	req.Equal(edge_ctrl_pb.DataState_PostureCheck_External_Pass, external.OnNoValue)
	req.Equal(edge_ctrl_pb.DataState_PostureCheck_External_Fail, external.OnTypeMismatch)
}
