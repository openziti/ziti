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

package state

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/openziti/identity"
	"github.com/openziti/ziti/v2/common"
	"github.com/openziti/ziti/v2/common/pb/edge_ctrl_pb"
	"github.com/openziti/ziti/v2/router/env"
	"github.com/stretchr/testify/require"
)

// loadModelTestEnv provides only what LoadRouterModel uses; any other RouterEnv call panics.
type loadModelTestEnv struct {
	env.RouterEnv
	closeNotify chan struct{}
}

func (self *loadModelTestEnv) GetRouterId() *identity.TokenId {
	return &identity.TokenId{Token: "r1"}
}

func (self *loadModelTestEnv) GetCloseNotify() <-chan struct{} {
	return self.closeNotify
}

func saveTestRouterModel(t *testing.T, features []string) string {
	t.Helper()
	closeNotify := make(chan struct{})
	defer close(closeNotify)

	rdm := common.NewReceiverRouterDataModel("r1", closeNotify)
	rdm.SetModelFeatures(features)
	rdm.Handle(42, &edge_ctrl_pb.DataState_Event{
		Action: edge_ctrl_pb.DataState_Create,
		Model: &edge_ctrl_pb.DataState_Event_ConfigType{
			ConfigType: &edge_ctrl_pb.DataState_ConfigType{Id: "ct1", Name: "intercept.v1"},
		},
	})
	rdm.SetCurrentIndex(42)

	path := filepath.Join(t.TempDir(), "rdm.gz")
	rdm.Save(path)
	return path
}

func newLoadModelTestManager(t *testing.T) *ManagerImpl {
	t.Helper()
	closeNotify := make(chan struct{})
	t.Cleanup(func() { close(closeNotify) })
	return &ManagerImpl{
		env:          &loadModelTestEnv{closeNotify: closeNotify},
		modelChanged: make(chan struct{}, 1),
	}
}

func Test_LoadRouterModel_featureMismatchIgnoresFile(t *testing.T) {
	tests := []struct {
		name     string
		features []string
	}{
		{name: "older build", features: nil},
		{name: "newer build", features: append(slices.Clone(common.RouterDataModelFeatures), "future-feature")},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := require.New(t)
			path := saveTestRouterModel(t, tt.features)
			mgr := newLoadModelTestManager(t)

			mgr.LoadRouterModel(path)

			rdm := mgr.RouterDataModel()
			req.NotNil(rdm)
			req.Equal(uint64(0), rdm.CurrentIndex())
			_, found := rdm.ConfigTypes.Get("ct1")
			req.False(found, "a model built with other features must not be served")
			req.Equal(uint64(0), mgr.dataModelSubscriptionIndex(), "the subscription must ask for a full sync")

			fullSync := common.NewReceiverRouterDataModel("r1", mgr.env.GetCloseNotify())
			fullSync.SetModelFeatures(common.RouterDataModelFeatures)
			fullSync.SetCurrentIndex(50)
			mgr.SetRouterDataModel(fullSync, false)
			req.Equal(uint64(50), mgr.dataModelSubscriptionIndex(), "once a full state lands, subscriptions resume from its index")
		})
	}
}

func Test_LoadRouterModel_matchingFeaturesResumesFromIndex(t *testing.T) {
	req := require.New(t)
	path := saveTestRouterModel(t, common.RouterDataModelFeatures)
	mgr := newLoadModelTestManager(t)

	mgr.LoadRouterModel(path)

	req.Equal(uint64(42), mgr.RouterDataModel().CurrentIndex())
	req.Equal(uint64(42), mgr.dataModelSubscriptionIndex())
	req.Len(mgr.modelChanged, 0)
}
