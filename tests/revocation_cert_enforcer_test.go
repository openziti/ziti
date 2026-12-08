//go:build apitests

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

package tests

import (
	"testing"
	"time"

	"github.com/openziti/ziti/v2/controller/config"
)

// Test_Revocation_Cert_Enforcer tests that the revocation enforcer deletes a CERTFP revocation
// once its expiresAt time has passed.
func Test_Revocation_Cert_Enforcer(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Teardown()
	ctx.StartServerWithConfigModifier(func(cfg *config.Config) {
		cfg.Edge.Oidc.RevocationEnforcerFrequency = time.Second
	})

	adminClient := ctx.NewEdgeManagementApi(nil)
	_, err := adminClient.Authenticate(ctx.NewAdminCredentials(), nil)
	ctx.Req.NoError(err)

	t.Run("a CERTFP revocation is deleted after its expiresAt time", func(t *testing.T) {
		ctx.testContextChanged(t)

		fingerprint := "89abcdef0123456789abcdef0123456789abcdef"
		loc, err := adminClient.CreateRevocationWithFingerprint(fingerprint, time.Now().Add(3*time.Second))
		ctx.Req.NoError(err)
		_, err = adminClient.GetRevocation(loc.ID)
		ctx.Req.NoError(err, "the revocation must exist before its expiresAt time")

		ctx.Req.Eventually(func() bool {
			_, err := adminClient.GetRevocation(loc.ID)
			return err != nil
		}, 20*time.Second, 250*time.Millisecond, "the enforcer should delete the expired CERTFP revocation")
	})
}
