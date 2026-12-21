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
	"testing"
	"time"

	"github.com/openziti/ziti/v2/common/netsettings"
	"github.com/openziti/ziti/v2/controller/db"
	"github.com/openziti/ziti/v2/controller/models"
	"github.com/openziti/ziti/v2/controller/storage/boltz"
	"github.com/stretchr/testify/require"
)

func Test_NetworkSettingManager_UnsupportedRow(t *testing.T) {
	manager := &NetworkSettingManager{}
	stored := &db.NetworkSetting{
		BaseExtEntity: boltz.BaseExtEntity{Id: "old.feature.flag", UpdatedAt: time.Now().UTC()},
		Value:         netsettings.Value{Type: netsettings.TypeBool, Bool: true},
	}

	detail := manager.newDetail(nil, stored)

	require.False(t, detail.Supported, "a stored path the registry does not hold is not supported")
	require.False(t, detail.Valid)
	require.Equal(t, "old.feature.flag", detail.Path)
	require.Equal(t, netsettings.TypeBool, detail.Type)
	require.Equal(t, netsettings.SourceStored, detail.Source)
	require.Equal(t, netsettings.DoNotPublish, detail.PublishToVersionEndpoint, "an unsupported path is not published on the version endpoint")
}

func Test_NetworkSettingManager_MarshallRoundTrip(t *testing.T) {
	values := map[string]netsettings.Value{
		"string":       {Type: netsettings.TypeString, String: "a"},
		"int":          {Type: netsettings.TypeInt, Int: -7},
		"bool":         {Type: netsettings.TypeBool, Bool: true},
		"false bool":   {Type: netsettings.TypeBool},
		"duration":     {Type: netsettings.TypeDuration, Duration: 30 * time.Minute},
		"stringList":   {Type: netsettings.TypeStringList, StringList: []string{"tls13", "libsodium"}},
		"intList":      {Type: netsettings.TypeIntList, IntList: []int64{3, 1, 2}},
		"boolList":     {Type: netsettings.TypeBoolList, BoolList: []bool{true, false}},
		"durationList": {Type: netsettings.TypeDurationList, DurationList: []time.Duration{time.Second, time.Hour}},
	}

	for name, value := range values {
		t.Run(name, func(t *testing.T) {
			manager := &NetworkSettingManager{}
			entity := &NetworkSetting{
				BaseEntity: models.BaseEntity{
					Id:        "test.path",
					Tags:      map[string]interface{}{"owner": "ops"},
					UpdatedAt: time.Now().UTC(),
				},
				Value: value,
			}

			encoded, err := manager.Marshall(entity)
			require.NoError(t, err)
			decoded, err := manager.Unmarshall(encoded)

			require.NoError(t, err)
			require.Equal(t, entity.Id, decoded.Id)
			require.True(t, value.Equal(decoded.Value), "value %v should survive the command encoding, got %v", value, decoded.Value)
			require.Equal(t, value.Type, decoded.Value.Type)
			require.Equal(t, entity.Tags, decoded.Tags)
			require.True(t, entity.UpdatedAt.Equal(decoded.UpdatedAt), "the dispatching controller's timestamp should survive the command encoding")
		})
	}
}
