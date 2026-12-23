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

	"github.com/openziti/edge-api/rest_management_api_client/network_setting"
	"github.com/openziti/edge-api/rest_model"
	"github.com/openziti/foundation/v2/util"
	"github.com/openziti/ziti/v2/common"
	"github.com/openziti/ziti/v2/common/eid"
	"github.com/openziti/ziti/v2/common/netsettings"
	"github.com/openziti/ziti/v2/common/pb/edge_ctrl_pb"
	"github.com/openziti/ziti/v2/controller/sync_strats"
)

const (
	allowLegacyPath  = "e2ee.allowLegacy"
	allowedModesPath = "e2ee.allowedModes"
)

func Test_NetworkSettings(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Teardown()
	ctx.StartServer()

	mgmtClient := ctx.NewEdgeManagementApi(nil)
	_, err := mgmtClient.Authenticate(ctx.NewAdminCredentials(), nil)
	ctx.Req.NoError(err)

	t.Run("list returns a registered path at its default with its descriptor", func(t *testing.T) {
		ctx.NextTest(t)
		ctx.Req.NoError(mgmtClient.DeleteNetworkSetting(allowedModesPath))

		resp, err := mgmtClient.API.NetworkSetting.ListNetworkSettings(&network_setting.ListNetworkSettingsParams{
			Filter: util.Ptr(`path = "` + allowedModesPath + `"`),
		}, nil)

		ctx.Req.NoError(err)
		ctx.Req.Len(resp.Payload.Data, 1, "the filter names one registered path")
		detail := resp.Payload.Data[0]
		ctx.Req.Equal(allowedModesPath, *detail.Path)
		ctx.Req.Equal(rest_model.NetworkSettingTypeEnumEnumList, *detail.Type)
		ctx.Req.Equal(rest_model.NetworkSettingSourceEnumDefault, *detail.Source)
		ctx.Req.Equal([]any{"tls13", "libsodium"}, detail.Value, "a path with nothing stored reports its default as the value in effect")
		ctx.Req.Equal([]any{"tls13", "libsodium"}, detail.Default)
		ctx.Req.Nil(detail.UpdatedAt, "a path at its default has no stored change time")
		ctx.Req.True(detail.Supported)
		ctx.Req.True(detail.Valid)
		ctx.Req.True(detail.PublishToRouters)
		ctx.Req.NotEmpty(detail.Description)
	})

	t.Run("detail of an unregistered path is not found", func(t *testing.T) {
		ctx.NextTest(t)
		path := "test." + eid.New()

		_, err := mgmtClient.API.NetworkSetting.DetailNetworkSetting(&network_setting.DetailNetworkSettingParams{Path: path}, nil)

		var notFound *network_setting.DetailNetworkSettingNotFound
		ctx.Req.ErrorAs(err, &notFound)
	})

	t.Run("update of an unregistered path is not found", func(t *testing.T) {
		ctx.NextTest(t)
		path := "test." + eid.New()

		_, err := mgmtClient.API.NetworkSetting.UpdateNetworkSetting(&network_setting.UpdateNetworkSettingParams{
			Path:           path,
			NetworkSetting: &rest_model.NetworkSettingUpdate{Value: true},
		}, nil)

		var notFound *network_setting.UpdateNetworkSettingNotFound
		ctx.Req.ErrorAs(err, &notFound)
	})

	t.Run("update stores a value", func(t *testing.T) {
		ctx.NextTest(t)
		before := time.Now().Add(-time.Second)

		_, err := mgmtClient.API.NetworkSetting.UpdateNetworkSetting(&network_setting.UpdateNetworkSettingParams{
			Path:           allowLegacyPath,
			NetworkSetting: &rest_model.NetworkSettingUpdate{Value: false},
		}, nil)

		ctx.Req.NoError(err)

		t.Run("detail reports the stored value", func(t *testing.T) {
			ctx.NextTest(t)

			detail, err := mgmtClient.GetNetworkSetting(allowLegacyPath)

			ctx.Req.NoError(err)
			ctx.Req.Equal(false, detail.Value)
			ctx.Req.Equal(rest_model.NetworkSettingSourceEnumStored, *detail.Source)
			ctx.Req.NotNil(detail.UpdatedAt, "a stored value carries the time it changed")
			ctx.Req.True(time.Time(*detail.UpdatedAt).After(before), "updatedAt should be the time of the update")
		})

		t.Run("the handle loads the stored value without a restart", func(t *testing.T) {
			ctx.NextTest(t)

			value := netsettings.E2EEAllowLegacy.Load(ctx.EdgeController.AppEnv.GetNetworkSettings())

			ctx.Req.False(value)
		})

		t.Run("the version endpoint publishes the value to an anonymous caller", func(t *testing.T) {
			ctx.NextTest(t)
			clientApi := ctx.NewEdgeClientApi(nil)

			version, err := clientApi.GetVersion()

			ctx.Req.NoError(err)
			ctx.Req.Equal(false, version.NetworkSettings[allowLegacyPath])
			ctx.Req.Contains(version.NetworkSettings, allowedModesPath, "a path at its default is published too")
		})

		t.Run("the controller's router data model holds the stored value and validates clean", func(t *testing.T) {
			ctx.NextTest(t)
			appEnv := ctx.EdgeController.AppEnv
			strategy, ok := appEnv.Broker.GetRouterSyncStrategy().(*sync_strats.InstantStrategy)
			ctx.Req.True(ok, "the controller should run the instant sync strategy")

			errs := strategy.ValidateAll(appEnv.Broker.GetRouterDataModel())

			ctx.Req.Empty(errs, "the change should have reached the controller's router data model")
		})

		t.Run("a model built from the store holds the stored value and every default", func(t *testing.T) {
			ctx.NextTest(t)
			appEnv := ctx.EdgeController.AppEnv
			strategy, ok := appEnv.Broker.GetRouterSyncStrategy().(*sync_strats.InstantStrategy)
			ctx.Req.True(ok, "the controller should run the instant sync strategy")
			ctx.Req.NoError(mgmtClient.DeleteNetworkSetting(allowedModesPath))
			built := common.NewRouterDataModelSender(appEnv, 16, 1)

			err := strategy.BuildAll(built)

			ctx.Req.NoError(err)
			stored, found := built.NetworkSettings.Get(allowLegacyPath)
			ctx.Req.True(found, "a stored value should be in a model built from the store")
			ctx.Req.False(stored.Value.GetBoolValue())
			ctx.Req.Equal(netsettings.SourceStored, edge_ctrl_pb.DecodeNetworkSettingSource(stored.Source))
			atDefault, found := built.NetworkSettings.Get(allowedModesPath)
			ctx.Req.True(found, "a path with nothing stored should be in the model at its default")
			ctx.Req.Equal([]string{"tls13", "libsodium"}, atDefault.Value.GetStringListValue().GetValues())
			ctx.Req.Equal(netsettings.SourceDefault, edge_ctrl_pb.DecodeNetworkSettingSource(atDefault.Source))
		})

		t.Run("delete returns the path to its default", func(t *testing.T) {
			ctx.NextTest(t)

			_, err := mgmtClient.API.NetworkSetting.DeleteNetworkSetting(&network_setting.DeleteNetworkSettingParams{Path: allowLegacyPath}, nil)

			ctx.Req.NoError(err)
			detail, err := mgmtClient.GetNetworkSetting(allowLegacyPath)
			ctx.Req.NoError(err)
			ctx.Req.Equal(true, detail.Value)
			ctx.Req.Equal(rest_model.NetworkSettingSourceEnumDefault, *detail.Source)
			ctx.Req.True(netsettings.E2EEAllowLegacy.Load(ctx.EdgeController.AppEnv.GetNetworkSettings()), "the handle should return to the default")
		})
	})

	t.Run("update keeps the order of a list", func(t *testing.T) {
		ctx.NextTest(t)

		err := mgmtClient.UpdateNetworkSetting(allowedModesPath, []string{"libsodium", "tls13"})

		ctx.Req.NoError(err)
		detail, err := mgmtClient.GetNetworkSetting(allowedModesPath)
		ctx.Req.NoError(err)
		ctx.Req.Equal([]any{"libsodium", "tls13"}, detail.Value, "the order of the list is the precedence of the modes")
		ctx.Req.Equal([]netsettings.E2EEMode{netsettings.E2EEModeLibsodium, netsettings.E2EEModeTLS13}, netsettings.E2EEAllowedModes.Load(ctx.EdgeController.AppEnv.GetNetworkSettings()))
	})

	t.Run("update rejects a value of the wrong type", func(t *testing.T) {
		ctx.NextTest(t)
		ctx.Req.NoError(mgmtClient.DeleteNetworkSetting(allowLegacyPath))

		_, err := mgmtClient.API.NetworkSetting.UpdateNetworkSetting(&network_setting.UpdateNetworkSettingParams{
			Path:           allowLegacyPath,
			NetworkSetting: &rest_model.NetworkSettingUpdate{Value: "false"},
		}, nil)

		var badRequest *network_setting.UpdateNetworkSettingBadRequest
		ctx.Req.ErrorAs(err, &badRequest, "the controller does no string-to-type conversion")
		detail, err := mgmtClient.GetNetworkSetting(allowLegacyPath)
		ctx.Req.NoError(err)
		ctx.Req.Equal(rest_model.NetworkSettingSourceEnumDefault, *detail.Source, "a rejected update stores nothing")
	})

	t.Run("update rejects a list that fails the setting's validation", func(t *testing.T) {
		ctx.NextTest(t)
		rejected := map[string][]string{
			"an empty list":          {},
			"a name that is no mode": {"tls13", "rot13"},
			"a duplicate":            {"tls13", "tls13"},
		}

		for name, value := range rejected {
			_, err := mgmtClient.API.NetworkSetting.UpdateNetworkSetting(&network_setting.UpdateNetworkSettingParams{
				Path:           allowedModesPath,
				NetworkSetting: &rest_model.NetworkSettingUpdate{Value: value},
			}, nil)

			var badRequest *network_setting.UpdateNetworkSettingBadRequest
			ctx.Req.ErrorAs(err, &badRequest, "%s should be rejected", name)
		}
	})

	t.Run("patch stores every value", func(t *testing.T) {
		ctx.NextTest(t)
		ctx.Req.NoError(mgmtClient.DeleteNetworkSetting(allowLegacyPath))
		ctx.Req.NoError(mgmtClient.DeleteNetworkSetting(allowedModesPath))

		_, err := mgmtClient.API.NetworkSetting.PatchNetworkSettings(&network_setting.PatchNetworkSettingsParams{
			NetworkSettings: rest_model.NetworkSettingValues{
				allowLegacyPath:  false,
				allowedModesPath: []string{"tls13"},
			},
		}, nil)

		ctx.Req.NoError(err)
		allowLegacy, err := mgmtClient.GetNetworkSetting(allowLegacyPath)
		ctx.Req.NoError(err)
		ctx.Req.Equal(false, allowLegacy.Value)
		allowedModes, err := mgmtClient.GetNetworkSetting(allowedModesPath)
		ctx.Req.NoError(err)
		ctx.Req.Equal([]any{"tls13"}, allowedModes.Value)
		ctx.Req.True(time.Time(*allowLegacy.UpdatedAt).Equal(time.Time(*allowedModes.UpdatedAt)), "values stored by one patch share one change time")
	})

	t.Run("patch with one invalid value stores none of them", func(t *testing.T) {
		ctx.NextTest(t)
		ctx.Req.NoError(mgmtClient.DeleteNetworkSetting(allowLegacyPath))
		ctx.Req.NoError(mgmtClient.DeleteNetworkSetting(allowedModesPath))

		_, err := mgmtClient.API.NetworkSetting.PatchNetworkSettings(&network_setting.PatchNetworkSettingsParams{
			NetworkSettings: rest_model.NetworkSettingValues{
				allowLegacyPath:  false,
				allowedModesPath: []string{"rot13"},
			},
		}, nil)

		var badRequest *network_setting.PatchNetworkSettingsBadRequest
		ctx.Req.ErrorAs(err, &badRequest)
		allowLegacy, err := mgmtClient.GetNetworkSetting(allowLegacyPath)
		ctx.Req.NoError(err)
		ctx.Req.Equal(rest_model.NetworkSettingSourceEnumDefault, *allowLegacy.Source, "the valid value in a rejected patch should not be stored")
	})

	t.Run("an identity that is not an admin cannot list network settings", func(t *testing.T) {
		ctx.NextTest(t)
		_, creds, err := mgmtClient.CreateAndEnrollOttIdentity(false)
		ctx.Req.NoError(err)
		nonAdminClient := ctx.NewEdgeManagementApi(nil)
		_, err = nonAdminClient.Authenticate(creds, nil)
		ctx.Req.NoError(err)

		_, err = nonAdminClient.API.NetworkSetting.ListNetworkSettings(nil, nil)

		var unauthorized *network_setting.ListNetworkSettingsUnauthorized
		ctx.Req.ErrorAs(err, &unauthorized)
	})
}

func Test_NetworkSettings_RouterPublication(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Teardown()
	ctx.StartServer()
	ctx.RequireAdminManagementApiLogin()

	mgmtClient := ctx.NewEdgeManagementApi(nil)
	_, err := mgmtClient.Authenticate(ctx.NewAdminCredentials(), nil)
	ctx.Req.NoError(err)

	ctx.Req.NoError(mgmtClient.UpdateNetworkSetting(allowedModesPath, []string{"libsodium"}))
	router := ctx.CreateEnrollAndStartEdgeRouter()

	t.Run("a router receives a stored value and a default when it syncs", func(t *testing.T) {
		ctx.NextTest(t)
		stored := netsettings.Value{Type: netsettings.TypeStringList, StringList: []string{"libsodium"}}
		atDefault := netsettings.Value{Type: netsettings.TypeBool, Bool: true}

		gotStored := router.WaitForNetworkSetting(allowedModesPath, stored, netsettings.SourceStored, 10*time.Second)
		gotDefault := router.WaitForNetworkSetting(allowLegacyPath, atDefault, netsettings.SourceDefault, 10*time.Second)

		ctx.Req.True(gotStored, "the router's data model should hold the value stored before it connected")
		ctx.Req.True(gotDefault, "the router's data model should hold a path at its default")
	})

	t.Run("a router receives an update", func(t *testing.T) {
		ctx.NextTest(t)
		expected := netsettings.Value{Type: netsettings.TypeBool, Bool: false}

		err := mgmtClient.UpdateNetworkSetting(allowLegacyPath, false)

		ctx.Req.NoError(err)
		ctx.Req.True(router.WaitForNetworkSetting(allowLegacyPath, expected, netsettings.SourceStored, 10*time.Second),
			"the router's data model should hold the updated value")

		t.Run("a router receives the default when the stored value is deleted", func(t *testing.T) {
			ctx.NextTest(t)
			expected := netsettings.Value{Type: netsettings.TypeBool, Bool: true}

			err := mgmtClient.DeleteNetworkSetting(allowLegacyPath)

			ctx.Req.NoError(err)
			ctx.Req.True(router.WaitForNetworkSetting(allowLegacyPath, expected, netsettings.SourceDefault, 10*time.Second),
				"a delete should send the router the default, since the router needs the value in force")
		})
	})
}
