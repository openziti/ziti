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
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/openziti/edge-api/rest_management_api_client/network_setting"
	"github.com/openziti/edge-api/rest_model"
	"github.com/openziti/foundation/v2/util"
	"github.com/openziti/ziti/v2/common/eid"
	"github.com/openziti/ziti/v2/common/netsettings"
	"github.com/openziti/ziti/v2/controller/db"
	"github.com/openziti/ziti/v2/controller/event"
)

const (
	secretSettingPath        = "test.apitests.secret"
	secretSettingDefault     = "default-secret-value"
	secretSettingPlaceholder = "<secret>"
)

// secretTestSetting is a secret Network Setting that exists only in the integration test binary.
// No Network Setting the controller ships is secret.
var secretTestSetting = netsettings.Register(netsettings.Setting[string]{
	Path:        secretSettingPath,
	Type:        netsettings.TypeString,
	Default:     secretSettingDefault,
	Description: "A secret Network Setting registered for the integration tests",
	Secret:      true,
})

var _ event.EntityChangeEventHandler = (*networkSettingChangeCollector)(nil)

// networkSettingChangeCollector collects the entity change events that carry a stored Network
// Setting.
type networkSettingChangeCollector struct {
	events chan *event.EntityChangeEvent
}

func newNetworkSettingChangeCollector() *networkSettingChangeCollector {
	return &networkSettingChangeCollector{
		events: make(chan *event.EntityChangeEvent, 50),
	}
}

func (self *networkSettingChangeCollector) AcceptEntityChangeEvent(evt *event.EntityChangeEvent) {
	if evt.EntityType == db.EntityTypeNetworkSettings && evt.FinalState != nil {
		self.events <- evt
	}
}

// waitForChange returns the next collected event whose final state is the Network Setting at
// path. Events for other paths are discarded.
func (self *networkSettingChangeCollector) waitForChange(path string, timeout time.Duration) (*event.EntityChangeEvent, error) {
	deadline := time.After(timeout)
	for {
		select {
		case evt := <-self.events:
			if entity, ok := evt.FinalState.(*db.NetworkSetting); ok && entity.Id == path {
				return evt, nil
			}
		case <-deadline:
			return nil, errors.New("timed out waiting for an entity change event for network setting " + path)
		}
	}
}

func Test_NetworkSettings_Secret(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Teardown()
	ctx.StartServer()

	mgmtClient := ctx.NewEdgeManagementApi(nil)
	_, err := mgmtClient.Authenticate(ctx.NewAdminCredentials(), nil)
	ctx.Req.NoError(err)

	collector := newNetworkSettingChangeCollector()
	dispatcher := ctx.fabricController.GetEventDispatcher()
	dispatcher.AddEntityChangeEventHandler(collector)
	defer dispatcher.RemoveEntityChangeEventHandler(collector)

	t.Run("detail of a secret path at its default reports the placeholder", func(t *testing.T) {
		ctx.NextTest(t)
		ctx.Req.NoError(mgmtClient.DeleteNetworkSetting(secretSettingPath))

		detail, err := mgmtClient.GetNetworkSetting(secretSettingPath)

		ctx.Req.NoError(err)
		ctx.Req.True(detail.Secret)
		ctx.Req.Equal(secretSettingPlaceholder, detail.Value, "the default of a secret path must not be reported as the value in effect")
		ctx.Req.Nil(detail.Default, "the default of a secret path must be omitted")
		ctx.Req.Equal(rest_model.NetworkSettingSourceEnumDefault, *detail.Source)
	})

	t.Run("update stores a secret value", func(t *testing.T) {
		ctx.NextTest(t)
		storedValue := "stored-" + eid.New()

		err := mgmtClient.UpdateNetworkSetting(secretSettingPath, storedValue)

		ctx.Req.NoError(err)

		t.Run("detail reports the placeholder and the stored source", func(t *testing.T) {
			ctx.NextTest(t)

			detail, err := mgmtClient.GetNetworkSetting(secretSettingPath)

			ctx.Req.NoError(err)
			ctx.Req.True(detail.Secret)
			ctx.Req.Equal(secretSettingPlaceholder, detail.Value, "the stored value of a secret path must not be reported")
			ctx.Req.Nil(detail.Default)
			ctx.Req.Equal(rest_model.NetworkSettingSourceEnumStored, *detail.Source)
			ctx.Req.NotNil(detail.UpdatedAt)
		})

		t.Run("list reports the placeholder", func(t *testing.T) {
			ctx.NextTest(t)

			resp, err := mgmtClient.API.NetworkSetting.ListNetworkSettings(&network_setting.ListNetworkSettingsParams{
				Filter: util.Ptr(`path = "` + secretSettingPath + `"`),
			}, nil)

			ctx.Req.NoError(err)
			ctx.Req.Len(resp.Payload.Data, 1, "the filter names one registered path")
			ctx.Req.Equal(secretSettingPlaceholder, resp.Payload.Data[0].Value)
			ctx.Req.Nil(resp.Payload.Data[0].Default)
		})

		t.Run("the handle loads the stored value", func(t *testing.T) {
			ctx.NextTest(t)

			value := secretTestSetting.Load(ctx.EdgeController.AppEnv.GetNetworkSettings())

			ctx.Req.Equal(storedValue, value, "the controller must still hold the real value of a secret path")
		})

		t.Run("the version endpoint does not publish the path", func(t *testing.T) {
			ctx.NextTest(t)

			version, err := mgmtClient.GetVersion()

			ctx.Req.NoError(err)
			ctx.Req.NotContains(version.NetworkSettings, secretSettingPath, "a secret path must not reach an authenticated caller of the version endpoint")
		})

		t.Run("the entity change event omits the value", func(t *testing.T) {
			ctx.NextTest(t)

			evt, err := collector.waitForChange(secretSettingPath, 5*time.Second)

			ctx.Req.NoError(err)
			body, err := json.Marshal(evt)
			ctx.Req.NoError(err)
			ctx.Req.Contains(string(body), secretSettingPath, "the event names the path that changed")
			ctx.Req.NotContains(string(body), storedValue, "the event must not carry the value of a secret path")
		})
	})
}
