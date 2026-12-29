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
	"time"

	"github.com/google/uuid"
	"github.com/openziti/edge-api/rest_management_api_client/e2ee_mode"
	"github.com/openziti/edge-api/rest_management_api_client/network_setting"
	"github.com/openziti/edge-api/rest_model"
	"github.com/openziti/foundation/v2/util"
	"github.com/openziti/ziti/v2/common/netsettings"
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

func Test_E2EEModes_AllowedModes(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Teardown()
	ctx.StartServer()

	mgmtClient := ctx.NewEdgeManagementApi(nil)
	_, err := mgmtClient.Authenticate(ctx.NewAdminCredentials(), nil)
	ctx.Req.NoError(err)

	t.Run("a custom mode can be allowed", func(t *testing.T) {
		ctx.NextTest(t)
		name := "mode-" + uuid.NewString()[:8]
		id, err := mgmtClient.CreateE2EEMode(name)
		ctx.Req.NoError(err)

		err = mgmtClient.UpdateNetworkSetting(allowedModesPath, []string{name, "tls13"})

		ctx.Req.NoError(err)
		detail, err := mgmtClient.GetNetworkSetting(allowedModesPath)
		ctx.Req.NoError(err)
		ctx.Req.Equal([]any{name, "tls13"}, detail.Value)
		ctx.Req.True(detail.Valid)

		t.Run("deleting it removes its name from the allowed modes", func(t *testing.T) {
			ctx.NextTest(t)

			_, err := mgmtClient.API.E2eeMode.DeleteE2eeMode(&e2ee_mode.DeleteE2eeModeParams{ID: id}, nil)

			ctx.Req.NoError(err)
			detail, err := mgmtClient.GetNetworkSetting(allowedModesPath)
			ctx.Req.NoError(err)
			ctx.Req.Equal([]any{"tls13"}, detail.Value, "the other names keep their order")
			ctx.Req.Equal(rest_model.NetworkSettingSourceEnumStored, *detail.Source)
			ctx.Req.True(detail.Valid)
			clientApi := ctx.NewEdgeClientApi(nil)
			version, err := clientApi.GetVersion()
			ctx.Req.NoError(err)
			ctx.Req.Equal([]any{"tls13"}, version.NetworkSettings[allowedModesPath], "the version endpoint publishes the list without the deleted mode")

			t.Run("its name can no longer be allowed", func(t *testing.T) {
				ctx.NextTest(t)

				_, err := mgmtClient.API.NetworkSetting.UpdateNetworkSetting(&network_setting.UpdateNetworkSettingParams{
					Path:           allowedModesPath,
					NetworkSetting: &rest_model.NetworkSettingUpdate{Value: []string{name, "tls13"}},
				}, nil)

				var badRequest *network_setting.UpdateNetworkSettingBadRequest
				ctx.Req.ErrorAs(err, &badRequest)
			})
		})
	})

	t.Run("deleting the only allowed mode is a conflict", func(t *testing.T) {
		ctx.NextTest(t)
		name := "mode-" + uuid.NewString()[:8]
		id, err := mgmtClient.CreateE2EEMode(name)
		ctx.Req.NoError(err)
		ctx.Req.NoError(mgmtClient.UpdateNetworkSetting(allowedModesPath, []string{name}))

		_, err = mgmtClient.API.E2eeMode.DeleteE2eeMode(&e2ee_mode.DeleteE2eeModeParams{ID: id}, nil)

		var conflict *e2ee_mode.DeleteE2eeModeConflict
		ctx.Req.ErrorAs(err, &conflict)
		_, err = mgmtClient.GetE2EEMode(id)
		ctx.Req.NoError(err, "a refused delete leaves the only allowed mode in place")
		detail, err := mgmtClient.GetNetworkSetting(allowedModesPath)
		ctx.Req.NoError(err)
		ctx.Req.Equal([]any{name}, detail.Value, "a refused delete leaves the allowed modes as they were")

		t.Run("it can be deleted once another mode is allowed", func(t *testing.T) {
			ctx.NextTest(t)
			ctx.Req.NoError(mgmtClient.UpdateNetworkSetting(allowedModesPath, []string{"libsodium", name}))

			_, err := mgmtClient.API.E2eeMode.DeleteE2eeMode(&e2ee_mode.DeleteE2eeModeParams{ID: id}, nil)

			ctx.Req.NoError(err)
			detail, err := mgmtClient.GetNetworkSetting(allowedModesPath)
			ctx.Req.NoError(err)
			ctx.Req.Equal([]any{"libsodium"}, detail.Value)
		})
	})

	t.Run("a patch that allows a name no mode has stores none of its values", func(t *testing.T) {
		ctx.NextTest(t)
		ctx.Req.NoError(mgmtClient.DeleteNetworkSetting(allowLegacyPath))

		_, err := mgmtClient.API.NetworkSetting.PatchNetworkSettings(&network_setting.PatchNetworkSettingsParams{
			NetworkSettings: rest_model.NetworkSettingValues{
				allowLegacyPath:  false,
				allowedModesPath: []string{"mode-" + uuid.NewString()[:8]},
			},
		}, nil)

		var badRequest *network_setting.PatchNetworkSettingsBadRequest
		ctx.Req.ErrorAs(err, &badRequest)
		allowLegacy, err := mgmtClient.GetNetworkSetting(allowLegacyPath)
		ctx.Req.NoError(err)
		ctx.Req.Equal(rest_model.NetworkSettingSourceEnumDefault, *allowLegacy.Source)
	})
}

// Test_E2EEModes_Ha verifies that an E2EE mode created on one controller of a three-controller
// cluster can be allowed on a second controller and deleted on a third. The delete removes its
// name from the allowed modes on every controller.
func Test_E2EEModes_Ha(t *testing.T) {
	ctx := NewTestContextWithConfigSet(t, Ha3)
	defer ctx.Teardown()
	ctx.StartHaCluster(Ha3DataDir)

	primaryClient := ctx.NewEdgeManagementApi(nil)
	_, err := primaryClient.Authenticate(ctx.NewAdminCredentials(), nil)
	ctx.Req.NoError(err)

	peerHosts := ctx.PeerControllerApiHosts()
	ctx.Req.Len(peerHosts, 2, "the Ha3 config set should start two peer controllers")

	var peerClients []*ManagementHelperClient
	for _, peerHost := range peerHosts {
		peerClient := ctx.NewEdgeManagementApiForHost(peerHost, nil)
		_, err = peerClient.Authenticate(ctx.NewAdminCredentials(), nil)
		ctx.Req.NoError(err, "the admin should authenticate at peer controller %s", peerHost)
		peerClients = append(peerClients, peerClient)
	}

	t.Run("every controller holds the built-in modes", func(t *testing.T) {
		ctx.NextTest(t)

		for i, peerClient := range peerClients {
			detail, err := peerClient.GetE2EEMode("tls13")

			ctx.Req.NoError(err, "peer controller %d should hold tls13", i)
			ctx.Req.True(*detail.BuiltIn)
		}
	})

	t.Run("a mode created through the primary controller reaches every peer controller", func(t *testing.T) {
		ctx.NextTest(t)
		name := "mode-" + uuid.NewString()[:8]

		id, err := primaryClient.CreateE2EEMode(name)

		ctx.Req.NoError(err)
		for i, peerClient := range peerClients {
			detail, err := peerClient.WaitForE2EEMode(id, 10*time.Second)
			ctx.Req.NoError(err, "peer controller %d should hold the mode", i)
			ctx.Req.Equal(name, *detail.Name)
			ctx.Req.False(*detail.BuiltIn)
		}

		t.Run("a peer controller allows it", func(t *testing.T) {
			ctx.NextTest(t)

			err := peerClients[0].UpdateNetworkSetting(allowedModesPath, []string{name, "tls13"})

			ctx.Req.NoError(err, "a peer controller should know the name of a mode created through the primary controller")
			_, err = primaryClient.WaitForNetworkSetting(allowedModesPath, []any{name, "tls13"}, rest_model.NetworkSettingSourceEnumStored, 10*time.Second)
			ctx.Req.NoError(err)
			_, err = peerClients[1].WaitForNetworkSetting(allowedModesPath, []any{name, "tls13"}, rest_model.NetworkSettingSourceEnumStored, 10*time.Second)
			ctx.Req.NoError(err)

			t.Run("a delete through the other peer controller removes its name on every controller", func(t *testing.T) {
				ctx.NextTest(t)
				expected := netsettings.Value{Type: netsettings.TypeStringList, StringList: []string{"tls13"}}

				_, err := peerClients[1].API.E2eeMode.DeleteE2eeMode(&e2ee_mode.DeleteE2eeModeParams{ID: id}, nil)

				ctx.Req.NoError(err)
				primaryDetail, err := primaryClient.WaitForNetworkSetting(allowedModesPath, []any{"tls13"}, rest_model.NetworkSettingSourceEnumStored, 10*time.Second)
				ctx.Req.NoError(err, "the primary controller should report the list without the deleted mode")
				ctx.Req.NoError(waitForNetworkSettingInEffect(ctx.EdgeController.AppEnv, allowedModesPath, expected, netsettings.SourceStored, 10*time.Second))
				for i, peerClient := range peerClients {
					peerDetail, err := peerClient.WaitForNetworkSetting(allowedModesPath, []any{"tls13"}, rest_model.NetworkSettingSourceEnumStored, 10*time.Second)
					ctx.Req.NoError(err, "peer controller %d should report the list without the deleted mode", i)
					ctx.Req.True(time.Time(*primaryDetail.UpdatedAt).Equal(time.Time(*peerDetail.UpdatedAt)),
						"peer controller %d should hold the change time the dispatching controller stamped", i)
				}
				for _, peerAppEnv := range ctx.PeerControllerAppEnvs() {
					ctx.Req.NoError(waitForNetworkSettingInEffect(peerAppEnv, allowedModesPath, expected, netsettings.SourceStored, 10*time.Second))
				}

				t.Run("no controller allows its name again", func(t *testing.T) {
					ctx.NextTest(t)

					for i, client := range append([]*ManagementHelperClient{primaryClient}, peerClients...) {
						_, err := client.API.NetworkSetting.UpdateNetworkSetting(&network_setting.UpdateNetworkSettingParams{
							Path:           allowedModesPath,
							NetworkSetting: &rest_model.NetworkSettingUpdate{Value: []string{name, "tls13"}},
						}, nil)

						var badRequest *network_setting.UpdateNetworkSettingBadRequest
						ctx.Req.ErrorAs(err, &badRequest, "controller %d should refuse the name of a deleted mode", i)
					}
				})
			})
		})
	})
}
