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

	"github.com/openziti/edge-api/rest_model"
	"github.com/openziti/ziti/v2/common/netsettings"
)

// Test_NetworkSettings_Ha runs a three-controller cluster. A Network Setting written through
// one controller must reach the store, the REST API, the version endpoint and the router data
// model of every other controller.
func Test_NetworkSettings_Ha(t *testing.T) {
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

	t.Run("a value stored through the primary controller reaches every peer controller", func(t *testing.T) {
		ctx.NextTest(t)

		err := primaryClient.UpdateNetworkSetting(allowedModesPath, []string{"libsodium", "tls13"})

		ctx.Req.NoError(err)
		primaryDetail, err := primaryClient.GetNetworkSetting(allowedModesPath)
		ctx.Req.NoError(err)
		ctx.Req.NotNil(primaryDetail.UpdatedAt)
		for i, peerClient := range peerClients {
			peerDetail, err := peerClient.WaitForNetworkSetting(allowedModesPath, []any{"libsodium", "tls13"}, rest_model.NetworkSettingSourceEnumStored, 10*time.Second)
			ctx.Req.NoError(err, "peer controller %d should report the value in the order it was stored", i)
			ctx.Req.NotNil(peerDetail.UpdatedAt)
			ctx.Req.True(time.Time(*primaryDetail.UpdatedAt).Equal(time.Time(*peerDetail.UpdatedAt)),
				"peer controller %d should hold the change time the dispatching controller stamped", i)
		}

		t.Run("every peer controller holds the value in memory and in its router data model", func(t *testing.T) {
			ctx.NextTest(t)
			expected := netsettings.Value{Type: netsettings.TypeStringList, StringList: []string{"libsodium", "tls13"}}

			for _, peerAppEnv := range ctx.PeerControllerAppEnvs() {
				err := waitForNetworkSettingInEffect(peerAppEnv, allowedModesPath, expected, netsettings.SourceStored, 10*time.Second)

				ctx.Req.NoError(err)
				ctx.Req.Equal([]netsettings.E2EEMode{netsettings.E2EEModeLibsodium, netsettings.E2EEModeTLS13},
					netsettings.E2EEAllowedModes.Load(peerAppEnv.GetNetworkSettings()))
			}
		})

		t.Run("the version endpoint of a peer controller publishes the value", func(t *testing.T) {
			ctx.NextTest(t)
			peerClientApi := ctx.NewEdgeClientApiForHost(peerHosts[0], nil)

			version, err := peerClientApi.GetVersion()

			ctx.Req.NoError(err)
			ctx.Req.Equal([]any{"libsodium", "tls13"}, version.NetworkSettings[allowedModesPath])
		})

		t.Run("a peer controller holds the value after it restarts", func(t *testing.T) {
			ctx.NextTest(t)
			expected := netsettings.Value{Type: netsettings.TypeStringList, StringList: []string{"libsodium", "tls13"}}

			ctx.restartPeerController(1, nil, nil)

			restartedClient := ctx.NewEdgeManagementApiForHost(peerHosts[1], nil)
			_, err := restartedClient.Authenticate(ctx.NewAdminCredentials(), nil)
			ctx.Req.NoError(err)
			peerClients[1] = restartedClient
			_, err = restartedClient.WaitForNetworkSetting(allowedModesPath, []any{"libsodium", "tls13"}, rest_model.NetworkSettingSourceEnumStored, 10*time.Second)
			ctx.Req.NoError(err, "a restarted peer controller should read the value from its own store")
			ctx.Req.NoError(waitForNetworkSettingInEffect(ctx.PeerControllerAppEnvs()[1], allowedModesPath, expected, netsettings.SourceStored, 10*time.Second),
				"a restarted peer controller should load the value into memory from its own store")
		})
	})

	t.Run("a value stored through a peer controller reaches every other controller", func(t *testing.T) {
		ctx.NextTest(t)

		err := peerClients[0].UpdateNetworkSetting(allowLegacyPath, false)

		ctx.Req.NoError(err)
		_, err = primaryClient.WaitForNetworkSetting(allowLegacyPath, false, rest_model.NetworkSettingSourceEnumStored, 10*time.Second)
		ctx.Req.NoError(err, "the primary controller should report a value stored through a peer controller")
		_, err = peerClients[1].WaitForNetworkSetting(allowLegacyPath, false, rest_model.NetworkSettingSourceEnumStored, 10*time.Second)
		ctx.Req.NoError(err, "the other peer controller should report it too")
		stored := netsettings.Value{Type: netsettings.TypeBool, Bool: false}
		ctx.Req.NoError(waitForNetworkSettingInEffect(ctx.EdgeController.AppEnv, allowLegacyPath, stored, netsettings.SourceStored, 10*time.Second),
			"the primary controller should hold in memory a value stored through a peer controller")
		ctx.Req.NoError(waitForNetworkSettingInEffect(ctx.PeerControllerAppEnvs()[1], allowLegacyPath, stored, netsettings.SourceStored, 10*time.Second),
			"the other peer controller should hold the value in memory")
		ctx.Req.False(netsettings.E2EEAllowLegacy.Load(ctx.PeerControllerAppEnvs()[1].GetNetworkSettings()),
			"the handle should load the stored value from the other peer controller's values")

		t.Run("a delete through a peer controller returns every controller to the default", func(t *testing.T) {
			ctx.NextTest(t)
			expected := netsettings.Value{Type: netsettings.TypeBool, Bool: true}

			err := peerClients[0].DeleteNetworkSetting(allowLegacyPath)

			ctx.Req.NoError(err)
			_, err = primaryClient.WaitForNetworkSetting(allowLegacyPath, true, rest_model.NetworkSettingSourceEnumDefault, 10*time.Second)
			ctx.Req.NoError(err, "the primary controller should report the default")
			_, err = peerClients[1].WaitForNetworkSetting(allowLegacyPath, true, rest_model.NetworkSettingSourceEnumDefault, 10*time.Second)
			ctx.Req.NoError(err, "the other peer controller should report the default")
			ctx.Req.NoError(waitForNetworkSettingInEffect(ctx.EdgeController.AppEnv, allowLegacyPath, expected, netsettings.SourceDefault, 10*time.Second),
				"a delete should return the primary controller to the default in memory")
			for _, peerAppEnv := range ctx.PeerControllerAppEnvs() {
				ctx.Req.NoError(waitForNetworkSettingInEffect(peerAppEnv, allowLegacyPath, expected, netsettings.SourceDefault, 10*time.Second),
					"a delete should return every peer controller to the default in memory")
			}
		})
	})
}
