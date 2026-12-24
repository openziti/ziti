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
	"fmt"
	"testing"
	"time"

	"github.com/openziti/sdk-golang/v2/ziti"
	"github.com/openziti/ziti/v2/controller/change"
	"github.com/openziti/ziti/v2/controller/model"
	"github.com/openziti/ziti/v2/router/enroll"
	routerEnv "github.com/openziti/ziti/v2/router/env"
	"github.com/stretchr/testify/assert"
)

// Test_RouterReEnroll_ThroughFollower re-enrolls an edge router through a controller which isn't the
// raft leader. That controller issues the certs and then has the enrollment removed by id, which
// only works if every controller stored the same enrollment.
func Test_RouterReEnroll_ThroughFollower(t *testing.T) {
	ctx := NewTestContextWithConfigSet(t, Ha3)
	defer ctx.Teardown()
	ctx.StartHaCluster(Ha3DataDir)
	ctx.requireLeader("ctrl1")
	ctx.RequireAdminManagementApiLogin()

	leader := ctx.EdgeController.AppEnv.Managers
	follower := ctx.peerControllers[0].EdgeController.AppEnv.Managers

	// Wait until the follower knows that the initial enrollment is done.
	edgeRouterId := ctx.createAndEnrollEdgeRouter(false).id
	ctx.Req.EventuallyWithT(func(c *assert.CollectT) {
		router, err := follower.EdgeRouter.Read(edgeRouterId)
		if assert.NoError(c, err) {
			assert.True(c, router.IsVerified)
		}
		enrollments, err := edgeRouterEnrollments(follower, edgeRouterId)
		assert.NoError(c, err)
		assert.Empty(c, enrollments)
	}, 10*time.Second, 50*time.Millisecond)

	router, err := follower.EdgeRouter.Read(edgeRouterId)
	ctx.Req.NoError(err)
	ctx.Req.NoError(follower.EdgeRouter.ReEnroll(router, change.New()))

	enrollments, err := edgeRouterEnrollments(follower, edgeRouterId)
	ctx.Req.NoError(err)
	ctx.Req.Len(enrollments, 1)

	routerConfig, err := routerEnv.LoadConfigWithOptions(ctx.configSet.EdgeRouter, false)
	ctx.Req.NoError(err)
	var keyAlg ziti.KeyAlgVar
	ctx.Req.NoError(keyAlg.Set("RSA"))

	// The JWT stored by the follower was issued by the follower, so that's where the router enrolls.
	err = enroll.NewRestEnroller(routerConfig).Enroll([]byte(enrollments[0].Jwt), true, "", keyAlg)
	ctx.Req.NoError(err)

	ctx.Req.EventuallyWithT(func(c *assert.CollectT) {
		for _, managers := range []*model.Managers{leader, follower} {
			enrollments, err := edgeRouterEnrollments(managers, edgeRouterId)
			assert.NoError(c, err)
			assert.Empty(c, enrollments)
		}
	}, 10*time.Second, 50*time.Millisecond)
}

// edgeRouterEnrollments returns the outstanding enrollments one controller holds for an edge router.
func edgeRouterEnrollments(managers *model.Managers, edgeRouterId string) ([]*model.Enrollment, error) {
	result, err := managers.Enrollment.BaseList(fmt.Sprintf(`edgeRouter = "%s"`, edgeRouterId))
	if err != nil {
		return nil, err
	}
	return result.Entities, nil
}
