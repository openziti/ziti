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

package enroll

import (
	"testing"

	"github.com/openziti/ziti/v2/ziti/cmd/common"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

func newEnrollIdentityCmdForTest() *cobra.Command {
	return NewEnrollIdentityCommand(func() common.CommonOptions { return common.CommonOptions{} })
}

func TestEnrollIdentityKeyAlg(t *testing.T) {
	t.Run("defaults to EC", func(t *testing.T) {
		cmd := newEnrollIdentityCmdForTest()
		require.NoError(t, cmd.ParseFlags(nil))

		flag := cmd.Flags().Lookup("keyAlg")
		require.NotNil(t, flag)
		require.Equal(t, "EC", flag.Value.String())
		require.Equal(t, "EC", flag.DefValue)
	})

	t.Run("RSA can still be requested", func(t *testing.T) {
		cmd := newEnrollIdentityCmdForTest()
		require.NoError(t, cmd.ParseFlags([]string{"--keyAlg", "RSA"}))
		require.Equal(t, "RSA", cmd.Flags().Lookup("keyAlg").Value.String())
	})

	t.Run("rejects an unknown algorithm", func(t *testing.T) {
		cmd := newEnrollIdentityCmdForTest()
		require.Error(t, cmd.ParseFlags([]string{"--keyAlg", "DSA"}))
	})
}
