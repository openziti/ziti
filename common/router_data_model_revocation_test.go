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

	"github.com/openziti/ziti/v2/common/pb/edge_ctrl_pb"
	"github.com/stretchr/testify/require"
)

func Test_RouterDataModel_IsCertRevoked(t *testing.T) {
	const fingerprint = "0123456789abcdef0123456789abcdef01234567"

	t.Run("true for a CERTFP revocation with the fingerprint as its id", func(t *testing.T) {
		rdm := NewBareRouterDataModel("")
		rdm.Revocations.Set(fingerprint, &edge_ctrl_pb.DataState_Revocation{Id: fingerprint, Type: RevocationTypeCertFp})

		isRevoked := rdm.IsCertRevoked(fingerprint)

		require.True(t, isRevoked)
	})

	t.Run("false when no revocation has the fingerprint as its id", func(t *testing.T) {
		rdm := NewBareRouterDataModel("")

		isRevoked := rdm.IsCertRevoked(fingerprint)

		require.False(t, isRevoked)
	})

	t.Run("false for a revocation of another type with the fingerprint as its id", func(t *testing.T) {
		rdm := NewBareRouterDataModel("")
		rdm.Revocations.Set(fingerprint, &edge_ctrl_pb.DataState_Revocation{Id: fingerprint, Type: RevocationTypeApiSession})

		isRevoked := rdm.IsCertRevoked(fingerprint)

		require.False(t, isRevoked)
	})
}
