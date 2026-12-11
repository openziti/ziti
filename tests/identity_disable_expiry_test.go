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

	managementIdentity "github.com/openziti/edge-api/rest_management_api_client/identity"
	"github.com/openziti/ziti/v2/common/eid"
	"github.com/openziti/ziti/v2/controller/change"
	"github.com/openziti/ziti/v2/controller/config"
)

// A timed disable reaches routers as disabled, and once it has passed, clearing it reaches routers
// as an ordinary identity update, so the identity can use them again.
func Test_IdentityDisableExpiry(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Teardown()
	// keeps the background enforcer, which shares this frequency, from ending the disable mid-test
	ctx.StartServerWithConfigModifier(func(cfg *config.Config) {
		cfg.Edge.Oidc.RevocationEnforcerFrequency = time.Hour
	})
	ctx.RequireAdminManagementApiLogin()

	mgmtClient := ctx.NewEdgeManagementApi(nil)
	_, err := mgmtClient.Authenticate(ctx.NewAdminCredentials(), nil)
	ctx.Req.NoError(err)

	router := ctx.CreateEnrollAndStartEdgeRouter()

	created, err := mgmtClient.CreateIdentity("disable-expiry-"+eid.New(), false)
	ctx.Req.NoError(err)
	identityId := created.ID

	requireRouterDisabled := func(disabled bool) {
		ctx.Req.Eventually(func() bool {
			return router.GetRouterDataModel().IsIdentityDisabled(identityId) == disabled
		}, 5*time.Second, 50*time.Millisecond)
	}

	// Arrange: a short timed disable, the way a password lockout sets one
	identities := ctx.EdgeController.AppEnv.Managers.Identity
	ctx.Req.NoError(identities.Disable(identityId, time.Second, change.New()))
	requireRouterDisabled(true)

	// Act: once it has passed, end it as the enforcer does
	ctx.Req.Eventually(func() bool {
		asOf := time.Now()
		ids, err := identities.ListExpiredDisables(asOf, 100)
		ctx.Req.NoError(err)
		if len(ids) == 0 {
			return false
		}
		ctx.Req.NoError(identities.EnableExpired(ids, asOf, change.New()))
		return true
	}, 5*time.Second, 100*time.Millisecond)

	// Assert: the router and the management API both see it enabled
	requireRouterDisabled(false)

	detail, err := mgmtClient.API.Identity.DetailIdentity(&managementIdentity.DetailIdentityParams{ID: identityId}, nil)
	ctx.Req.NoError(err)
	ctx.Req.False(*detail.Payload.Data.Disabled)
	ctx.Req.Nil(detail.Payload.Data.DisabledAt)
	ctx.Req.Nil(detail.Payload.Data.DisabledUntil)
}
