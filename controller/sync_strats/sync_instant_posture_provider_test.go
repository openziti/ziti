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
	"fmt"
	"testing"

	"github.com/openziti/ziti/v2/common"
	"github.com/openziti/ziti/v2/common/pb/edge_ctrl_pb"
	"github.com/openziti/ziti/v2/controller/storage/boltz"
	"github.com/stretchr/testify/require"
)

type fixedIndexProvider uint64

func (self fixedIndexProvider) NextIndex(boltz.MutateContext) (uint64, error) {
	return uint64(self), nil
}

func (self fixedIndexProvider) CurrentIndex() uint64 {
	return uint64(self)
}

func (self fixedIndexProvider) ContextIndex(boltz.MutateContext) *uint64 {
	index := uint64(self)
	return &index
}

func Test_HandlePostureProviderChange_splitsLargeChanges(t *testing.T) {
	req := require.New(t)

	strategy := &InstantStrategy{
		indexProvider: fixedIndexProvider(7),
		changeSets:    map[uint64]*edge_ctrl_pb.DataState_ChangeSet{},
	}

	identityIds := make([]string, 2*common.PostureProviderChangeMaxIds+5)
	for i := range identityIds {
		identityIds[i] = fmt.Sprintf("identity-%06d", i)
	}

	strategy.HandlePostureProviderChange(nil, &edge_ctrl_pb.DataState_PostureProviderChange{
		ProviderId:  "p1",
		IdentityIds: identityIds,
		Add:         false,
	})

	changeSet := strategy.changeSets[7]
	req.NotNil(changeSet)
	req.Len(changeSet.Changes, 3)

	var delivered []string
	for _, event := range changeSet.Changes {
		change := event.GetPostureProviderChange()
		req.NotNil(change)
		req.Equal("p1", change.ProviderId)
		req.False(change.Add)
		req.LessOrEqual(len(change.IdentityIds), common.PostureProviderChangeMaxIds)
		delivered = append(delivered, change.IdentityIds...)
	}
	req.Equal(identityIds, delivered)
}
