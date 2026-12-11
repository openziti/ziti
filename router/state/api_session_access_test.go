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
	"testing"
	"time"

	"github.com/openziti/ziti/v2/common"
	"github.com/openziti/ziti/v2/common/pb/edge_ctrl_pb"
	"github.com/stretchr/testify/require"
	"github.com/zitadel/oidc/v3/pkg/oidc"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestApiSessionDenial(t *testing.T) {
	closeNotify := make(chan struct{})
	defer close(closeNotify)
	rdm := common.NewReceiverRouterDataModel("r1", closeNotify)

	cutoff := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	rdm.Identities.Set("disabled", &common.Identity{Id: "disabled", Disabled: true})
	rdm.Identities.Set("enabled", &common.Identity{Id: "enabled"})
	rdm.Identities.Set("revoked", &common.Identity{Id: "revoked"})
	rdm.Revocations.Set("revoked", &edge_ctrl_pb.DataState_Revocation{
		Id:           "revoked",
		Type:         common.RevocationTypeIdentity,
		ExpiresAt:    timestamppb.New(cutoff.Add(time.Hour)),
		IssuedBefore: timestamppb.New(cutoff),
	})
	rdm.Revocations.Set("revoked-session", &edge_ctrl_pb.DataState_Revocation{
		Id:        "revoked-session",
		Type:      common.RevocationTypeApiSession,
		ExpiresAt: timestamppb.New(cutoff.Add(time.Hour)),
	})

	jwtSession := func(apiSessionId, identityId string, issuedAt time.Time) *ApiSessionToken {
		claims := &common.AccessClaims{}
		claims.TokenClaims.IssuedAt = oidc.FromTime(issuedAt)
		return &ApiSessionToken{
			ApiSession: &edge_ctrl_pb.ApiSession{Id: apiSessionId, IdentityId: identityId},
			Type:       ApiSessionTokenJwt,
			Claims:     claims,
		}
	}
	legacySession := func(identityId string) *ApiSessionToken {
		return &ApiSessionToken{
			ApiSession: &edge_ctrl_pb.ApiSession{Id: "legacy", IdentityId: identityId},
			Type:       ApiSessionTokenLegacyProtobuf,
		}
	}

	require.Equal(t, "", ApiSessionDenial(rdm, jwtSession("s1", "enabled", cutoff)))
	require.Equal(t, "", ApiSessionDenial(rdm, jwtSession("s1", "unknown", cutoff)), "an identity the model doesn't hold")
	require.Equal(t, "", ApiSessionDenial(nil, jwtSession("s1", "disabled", cutoff)), "no model yet")

	require.Equal(t, "identity disabled", ApiSessionDenial(rdm, jwtSession("s1", "disabled", cutoff)))
	require.Equal(t, "identity disabled", ApiSessionDenial(rdm, legacySession("disabled")))

	require.Equal(t, "api session revoked", ApiSessionDenial(rdm, jwtSession("revoked-session", "enabled", cutoff)))

	require.Equal(t, "identity revoked", ApiSessionDenial(rdm, jwtSession("s1", "revoked", cutoff)))
	require.Equal(t, "", ApiSessionDenial(rdm, jwtSession("s1", "revoked", cutoff.Add(time.Second))), "issued after the cutoff")
	require.Equal(t, "", ApiSessionDenial(rdm, legacySession("revoked")), "identity revocations cover JWT sessions only")
}
