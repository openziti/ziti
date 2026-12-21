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
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/openziti/edge-api/rest_management_api_client/e2ee_mode"
	"github.com/openziti/edge-api/rest_model"
	"github.com/openziti/foundation/v2/util"
)

func Test_E2EEModes(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Teardown()
	ctx.StartServer()

	mgmtClient := ctx.NewEdgeManagementApi(nil)
	_, err := mgmtClient.Authenticate(ctx.NewAdminCredentials(), nil)
	ctx.Req.NoError(err)

	t.Run("list holds the built-in modes", func(t *testing.T) {
		ctx.NextTest(t)

		resp, err := mgmtClient.API.E2eeMode.ListE2eeModes(&e2ee_mode.ListE2eeModesParams{
			Filter: util.Ptr(`name in ["tls13", "libsodium"] sort by name`),
		}, nil)

		ctx.Req.NoError(err)
		ctx.Req.Len(resp.Payload.Data, 2, "a new network holds both built-in modes")
		ctx.Req.Equal("libsodium", *resp.Payload.Data[0].Name)
		ctx.Req.True(*resp.Payload.Data[0].BuiltIn)
		ctx.Req.Equal("tls13", *resp.Payload.Data[1].Name)
		ctx.Req.True(*resp.Payload.Data[1].BuiltIn)
	})

	t.Run("list does not hold legacy", func(t *testing.T) {
		ctx.NextTest(t)

		resp, err := mgmtClient.API.E2eeMode.ListE2eeModes(&e2ee_mode.ListE2eeModesParams{
			Filter: util.Ptr(`name = "legacy"`),
		}, nil)

		ctx.Req.NoError(err)
		ctx.Req.Empty(resp.Payload.Data, "legacy is implicit and is not an entity")
	})

	t.Run("a built-in mode rejects patch", func(t *testing.T) {
		ctx.NextTest(t)

		_, err := mgmtClient.API.E2eeMode.PatchE2eeMode(&e2ee_mode.PatchE2eeModeParams{
			ID:       "tls13",
			E2eeMode: &rest_model.E2eeModePatch{Description: "changed"},
		}, nil)

		var badRequest *e2ee_mode.PatchE2eeModeBadRequest
		ctx.Req.ErrorAs(err, &badRequest)
		detail, err := mgmtClient.GetE2EEMode("tls13")
		ctx.Req.NoError(err)
		ctx.Req.NotEqual("changed", *detail.Description, "a rejected patch stores nothing")
	})

	t.Run("a built-in mode rejects update", func(t *testing.T) {
		ctx.NextTest(t)

		_, err := mgmtClient.API.E2eeMode.UpdateE2eeMode(&e2ee_mode.UpdateE2eeModeParams{
			ID:       "libsodium",
			E2eeMode: &rest_model.E2eeModeUpdate{Description: "changed"},
		}, nil)

		var badRequest *e2ee_mode.UpdateE2eeModeBadRequest
		ctx.Req.ErrorAs(err, &badRequest)
		detail, err := mgmtClient.GetE2EEMode("libsodium")
		ctx.Req.NoError(err)
		ctx.Req.NotEqual("changed", *detail.Description, "a rejected update stores nothing")
	})

	t.Run("a built-in mode rejects delete", func(t *testing.T) {
		ctx.NextTest(t)

		_, err := mgmtClient.API.E2eeMode.DeleteE2eeMode(&e2ee_mode.DeleteE2eeModeParams{ID: "tls13"}, nil)

		var badRequest *e2ee_mode.DeleteE2eeModeBadRequest
		ctx.Req.ErrorAs(err, &badRequest)
		_, err = mgmtClient.GetE2EEMode("tls13")
		ctx.Req.NoError(err, "a rejected delete leaves the mode in place")
	})

	t.Run("create rejects the reserved name legacy", func(t *testing.T) {
		ctx.NextTest(t)

		_, err := mgmtClient.API.E2eeMode.CreateE2eeMode(&e2ee_mode.CreateE2eeModeParams{
			E2eeMode: &rest_model.E2eeModeCreate{Name: util.Ptr("legacy")},
		}, nil)

		var badRequest *e2ee_mode.CreateE2eeModeBadRequest
		ctx.Req.ErrorAs(err, &badRequest)
	})

	t.Run("create rejects a name with a comma", func(t *testing.T) {
		ctx.NextTest(t)

		_, err := mgmtClient.API.E2eeMode.CreateE2eeMode(&e2ee_mode.CreateE2eeModeParams{
			E2eeMode: &rest_model.E2eeModeCreate{Name: util.Ptr("mode-" + uuid.NewString()[:8] + ",tls13")},
		}, nil)

		var badRequest *e2ee_mode.CreateE2eeModeBadRequest
		ctx.Req.ErrorAs(err, &badRequest)
	})

	t.Run("create rejects a name longer than 64 characters", func(t *testing.T) {
		ctx.NextTest(t)

		_, err := mgmtClient.API.E2eeMode.CreateE2eeMode(&e2ee_mode.CreateE2eeModeParams{
			E2eeMode: &rest_model.E2eeModeCreate{Name: util.Ptr(strings.Repeat("a", 65))},
		}, nil)

		var badRequest *e2ee_mode.CreateE2eeModeBadRequest
		ctx.Req.ErrorAs(err, &badRequest)
	})

	t.Run("create rejects the name of a built-in mode", func(t *testing.T) {
		ctx.NextTest(t)

		_, err := mgmtClient.API.E2eeMode.CreateE2eeMode(&e2ee_mode.CreateE2eeModeParams{
			E2eeMode: &rest_model.E2eeModeCreate{Name: util.Ptr("tls13")},
		}, nil)

		var badRequest *e2ee_mode.CreateE2eeModeBadRequest
		ctx.Req.ErrorAs(err, &badRequest)
	})

	t.Run("create stores a custom mode", func(t *testing.T) {
		ctx.NextTest(t)
		name := "mode-" + uuid.NewString()[:8]

		created, err := mgmtClient.API.E2eeMode.CreateE2eeMode(&e2ee_mode.CreateE2eeModeParams{
			E2eeMode: &rest_model.E2eeModeCreate{
				Name:        util.Ptr(name),
				Description: "first",
				Tags:        &rest_model.Tags{SubTags: rest_model.SubTags{"owner": "a"}},
			},
		}, nil)

		ctx.Req.NoError(err)
		id := created.Payload.Data.ID

		t.Run("detail reports the custom mode", func(t *testing.T) {
			ctx.NextTest(t)

			detail, err := mgmtClient.GetE2EEMode(id)

			ctx.Req.NoError(err)
			ctx.Req.Equal(name, *detail.Name)
			ctx.Req.Equal("first", *detail.Description)
			ctx.Req.False(*detail.BuiltIn, "a mode an operator creates is not built in")
			ctx.Req.Equal("a", detail.Tags.SubTags["owner"])
		})

		t.Run("create rejects a second mode with the same name", func(t *testing.T) {
			ctx.NextTest(t)

			_, err := mgmtClient.API.E2eeMode.CreateE2eeMode(&e2ee_mode.CreateE2eeModeParams{
				E2eeMode: &rest_model.E2eeModeCreate{Name: util.Ptr(name)},
			}, nil)

			var badRequest *e2ee_mode.CreateE2eeModeBadRequest
			ctx.Req.ErrorAs(err, &badRequest)
		})

		t.Run("patch changes the description and keeps the name and tags", func(t *testing.T) {
			ctx.NextTest(t)

			_, err := mgmtClient.API.E2eeMode.PatchE2eeMode(&e2ee_mode.PatchE2eeModeParams{
				ID:       id,
				E2eeMode: &rest_model.E2eeModePatch{Description: "second"},
			}, nil)

			ctx.Req.NoError(err)
			detail, err := mgmtClient.GetE2EEMode(id)
			ctx.Req.NoError(err)
			ctx.Req.Equal("second", *detail.Description)
			ctx.Req.Equal(name, *detail.Name)
			ctx.Req.Equal("a", detail.Tags.SubTags["owner"], "a patch that holds no tags keeps the stored tags")

			t.Run("update replaces the description and tags and keeps the name", func(t *testing.T) {
				ctx.NextTest(t)

				_, err := mgmtClient.API.E2eeMode.UpdateE2eeMode(&e2ee_mode.UpdateE2eeModeParams{
					ID:       id,
					E2eeMode: &rest_model.E2eeModeUpdate{Description: "third"},
				}, nil)

				ctx.Req.NoError(err)
				detail, err := mgmtClient.GetE2EEMode(id)
				ctx.Req.NoError(err)
				ctx.Req.Equal("third", *detail.Description)
				ctx.Req.Equal(name, *detail.Name)
				ctx.Req.Empty(detail.Tags.SubTags, "an update that holds no tags clears the stored tags")

				t.Run("delete removes the custom mode", func(t *testing.T) {
					ctx.NextTest(t)

					_, err := mgmtClient.API.E2eeMode.DeleteE2eeMode(&e2ee_mode.DeleteE2eeModeParams{ID: id}, nil)

					ctx.Req.NoError(err)
					_, err = mgmtClient.API.E2eeMode.DetailE2eeMode(&e2ee_mode.DetailE2eeModeParams{ID: id}, nil)
					var notFound *e2ee_mode.DetailE2eeModeNotFound
					ctx.Req.ErrorAs(err, &notFound)
				})
			})
		})
	})

	t.Run("an identity that is not an admin", func(t *testing.T) {
		ctx.NextTest(t)
		_, certCreds, err := mgmtClient.CreateAndEnrollOttIdentity(false)
		ctx.Req.NoError(err)
		nonAdminClient := ctx.NewEdgeManagementApi(nil)
		_, err = nonAdminClient.Authenticate(certCreds, nil)
		ctx.Req.NoError(err)

		t.Run("is refused the list", func(t *testing.T) {
			ctx.NextTest(t)

			_, err := nonAdminClient.API.E2eeMode.ListE2eeModes(&e2ee_mode.ListE2eeModesParams{}, nil)

			var unauthorized *e2ee_mode.ListE2eeModesUnauthorized
			ctx.Req.ErrorAs(err, &unauthorized)
		})

		t.Run("is refused a create", func(t *testing.T) {
			ctx.NextTest(t)
			name := "mode-" + uuid.NewString()[:8]

			_, err := nonAdminClient.API.E2eeMode.CreateE2eeMode(&e2ee_mode.CreateE2eeModeParams{
				E2eeMode: &rest_model.E2eeModeCreate{Name: util.Ptr(name)},
			}, nil)

			var unauthorized *e2ee_mode.CreateE2eeModeUnauthorized
			ctx.Req.ErrorAs(err, &unauthorized)
			resp, err := mgmtClient.API.E2eeMode.ListE2eeModes(&e2ee_mode.ListE2eeModesParams{
				Filter: util.Ptr(`name = "` + name + `"`),
			}, nil)
			ctx.Req.NoError(err)
			ctx.Req.Empty(resp.Payload.Data, "a refused create stores nothing")
		})

		t.Run("is refused a delete", func(t *testing.T) {
			ctx.NextTest(t)
			name := "mode-" + uuid.NewString()[:8]
			created, err := mgmtClient.API.E2eeMode.CreateE2eeMode(&e2ee_mode.CreateE2eeModeParams{
				E2eeMode: &rest_model.E2eeModeCreate{Name: util.Ptr(name)},
			}, nil)
			ctx.Req.NoError(err)

			_, err = nonAdminClient.API.E2eeMode.DeleteE2eeMode(&e2ee_mode.DeleteE2eeModeParams{ID: created.Payload.Data.ID}, nil)

			var unauthorized *e2ee_mode.DeleteE2eeModeUnauthorized
			ctx.Req.ErrorAs(err, &unauthorized)
			_, err = mgmtClient.GetE2EEMode(created.Payload.Data.ID)
			ctx.Req.NoError(err, "a refused delete leaves the mode in place")
		})
	})
}
