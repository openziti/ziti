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

package model

import (
	"fmt"
	"testing"
	"time"

	"github.com/openziti/ziti/v2/common/eid"
	"github.com/openziti/ziti/v2/common/pb/cmd_pb"
	"github.com/openziti/ziti/v2/common/pb/edge_cmd_pb"
	"github.com/openziti/ziti/v2/controller/change"
	"github.com/openziti/ziti/v2/controller/command"
	"github.com/openziti/ziti/v2/controller/db"
	"github.com/stretchr/testify/require"
)

// replicatingDispatcher applies every command on all of its controllers, the way a raft cluster does. The command is
// encoded once and each controller decodes and applies its own copy.
type replicatingDispatcher struct {
	command.LocalDispatcher
	controllers []*TestContext
}

func (self *replicatingDispatcher) Dispatch(cmd command.Command) error {
	encoded, err := cmd.Encode()
	if err != nil {
		return err
	}

	for _, controller := range self.controllers {
		decoded, err := controller.managers.Command.Decoders.Decode(encoded)
		if err != nil {
			return err
		}
		if err = decoded.Apply(change.New().NewMutateContext()); err != nil {
			return err
		}
	}
	return nil
}

func requireSameEnrollment(t *testing.T, controllers []*TestContext, ownerField, ownerId string) *Enrollment {
	t.Helper()

	var first *Enrollment
	for _, controller := range controllers {
		result, err := controller.managers.Enrollment.BaseList(fmt.Sprintf(`%s = "%s"`, ownerField, ownerId))
		require.NoError(t, err)
		require.Len(t, result.Entities, 1)

		enrollment := result.Entities[0]
		require.NotEmpty(t, enrollment.Id)
		require.NotEmpty(t, enrollment.Token)
		require.NotEmpty(t, enrollment.Jwt)
		require.NotNil(t, enrollment.ExpiresAt)

		if first == nil {
			first = enrollment
			continue
		}
		require.Equal(t, first.Id, enrollment.Id, "enrollment id differs between controllers")
		require.Equal(t, first.Token, enrollment.Token, "enrollment token differs between controllers")
		require.Equal(t, *first.ExpiresAt, *enrollment.ExpiresAt, "enrollment expiration differs between controllers")
	}
	return first
}

// TestEnrollmentIsSameOnAllControllers checks that controllers applying the same command store the same
// enrollment. If they don't, an enrollment can't be found or removed through any controller but the one that issued it.
func TestEnrollmentIsSameOnAllControllers(t *testing.T) {
	controllers := []*TestContext{NewTestContext(t), NewTestContext(t)}
	dispatcher := &replicatingDispatcher{controllers: controllers}
	for _, controller := range controllers {
		defer controller.Cleanup()
		controller.managers.Dispatcher = dispatcher
	}
	managers := controllers[0].managers

	t.Run("edge router create", func(t *testing.T) {
		router := &EdgeRouter{Name: eid.New()}
		require.NoError(t, managers.EdgeRouter.Create(router, change.New()))
		requireSameEnrollment(t, controllers, db.FieldEnrollEdgeRouter, router.Id)
	})

	t.Run("edge router re-enroll", func(t *testing.T) {
		router := &EdgeRouter{Name: eid.New()}
		require.NoError(t, managers.EdgeRouter.Create(router, change.New()))
		require.NoError(t, managers.EdgeRouter.ReEnroll(router, change.New()))
		enrollment := requireSameEnrollment(t, controllers, db.FieldEnrollEdgeRouter, router.Id)

		// this is what completing the enrollment does, it has to work on every controller
		require.NoError(t, managers.Enrollment.Delete(enrollment.Id, change.New()))
	})

	t.Run("transit router create", func(t *testing.T) {
		router := &TransitRouter{Name: eid.New()}
		require.NoError(t, managers.TransitRouter.Create(router, change.New()))
		requireSameEnrollment(t, controllers, db.FieldEnrollTransitRouter, router.Id)
	})

	t.Run("identity enrollment create", func(t *testing.T) {
		identity := controllers[0].requireNewIdentity(false)
		expiresAt := time.Now().Add(time.Hour)
		require.NoError(t, managers.Enrollment.Create(&Enrollment{
			Method:     db.MethodEnrollOtt,
			IdentityId: &identity.Id,
			ExpiresAt:  &expiresAt,
		}, change.New()))
		requireSameEnrollment(t, controllers, db.FieldEnrollIdentity, identity.Id)
	})
}

// TestReEnrollEdgeRouterCmdWithoutEnrollment checks that a command from a raft log which was written by an older version
// can still be applied.
func TestReEnrollEdgeRouterCmdWithoutEnrollment(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Cleanup()

	router := ctx.requireNewEdgeRouter()

	encoded, err := cmd_pb.EncodeProtobuf(&edge_cmd_pb.ReEnrollEdgeRouterCmd{EdgeRouterId: router.Id})
	ctx.NoError(err)
	cmd, err := ctx.managers.Command.Decoders.Decode(encoded)
	ctx.NoError(err)
	ctx.NoError(cmd.Apply(change.New().NewMutateContext()))

	requireSameEnrollment(t, []*TestContext{ctx}, db.FieldEnrollEdgeRouter, router.Id)
}
