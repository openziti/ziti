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

package common

import (
	"testing"
	"time"

	"github.com/openziti/ziti/v2/common/pb/edge_ctrl_pb"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestRouterDataModel_IsIdentityRevoked(t *testing.T) {
	closeNotify := make(chan struct{})
	defer close(closeNotify)
	rdm := NewReceiverRouterDataModel("r1", closeNotify)

	second := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	revoke := func(id string, issuedBefore time.Time) {
		rdm.Revocations.Set(id, &edge_ctrl_pb.DataState_Revocation{
			Id:           id,
			Type:         RevocationTypeIdentity,
			ExpiresAt:    timestamppb.New(second.Add(time.Hour)),
			IssuedBefore: timestamppb.New(issuedBefore),
		})
	}

	// a JWT iat is whole seconds; a session issued in the cutoff's second is revoked
	for name, cutoff := range map[string]time.Time{
		"cutoff inside a second": second.Add(500 * time.Millisecond),
		"cutoff on a second":     second,
	} {
		t.Run(name, func(t *testing.T) {
			revoke("i1", cutoff)
			require.True(t, rdm.IsIdentityRevoked("i1", second.Add(-time.Second)), "issued the second before")
			require.True(t, rdm.IsIdentityRevoked("i1", second), "issued in the cutoff's second")
			require.False(t, rdm.IsIdentityRevoked("i1", second.Add(time.Second)), "issued the second after")
		})
	}

	t.Run("a revocation with no cutoff revokes every session", func(t *testing.T) {
		rdm.Revocations.Set("i2", &edge_ctrl_pb.DataState_Revocation{Id: "i2", Type: RevocationTypeIdentity})
		require.True(t, rdm.IsIdentityRevoked("i2", second.Add(time.Hour)))
	})

	t.Run("an identity with no revocation isn't revoked", func(t *testing.T) {
		require.False(t, rdm.IsIdentityRevoked("i3", second))
	})
}

func TestRouterDataModel_IsIdentityDisabled(t *testing.T) {
	closeNotify := make(chan struct{})
	defer close(closeNotify)
	rdm := NewReceiverRouterDataModel("r1", closeNotify)

	rdm.Identities.Set("disabled", &Identity{Id: "disabled", Disabled: true})
	rdm.Identities.Set("enabled", &Identity{Id: "enabled"})

	require.True(t, rdm.IsIdentityDisabled("disabled"))
	require.False(t, rdm.IsIdentityDisabled("enabled"))
	require.False(t, rdm.IsIdentityDisabled("unknown"), "an identity the model doesn't hold isn't reported disabled")
}
