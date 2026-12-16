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

	"github.com/openziti/ziti/v2/controller/db"
	"github.com/openziti/ziti/v2/controller/models"
	"github.com/stretchr/testify/require"
)

func TestPostureCheckExternalCommandRoundTrip(t *testing.T) {
	check := &PostureCheck{
		BaseEntity: models.BaseEntity{Id: "check1", Tags: map[string]interface{}{}},
		Name:       "not jailbroken",
		TypeId:     db.PostureCheckTypeExternal,
		SubType: &PostureCheckExternal{
			ProviderId:     "provider1",
			Rule:           `{"path":"/id","op":"in","value":[9007199254740993,1.0]}`,
			MaxAgeSeconds:  3600,
			OnUnmapped:     "fail",
			OnNoRecord:     "pass",
			OnStale:        "fail",
			OnNoValue:      "pass",
			OnTypeMismatch: "Fail",
		},
	}

	manager := &PostureCheckManager{}
	encoded, err := manager.Marshall(check)
	require.NoError(t, err)
	decoded, err := manager.Unmarshall(encoded)
	require.NoError(t, err)

	require.Equal(t, check.SubType, decoded.SubType, "every field round-trips as written, an invalid outcome included")
	require.Equal(t, db.PostureCheckTypeExternal, decoded.TypeId)
}

func TestPostureCheckExternalFailsClosed(t *testing.T) {
	check := &PostureCheckExternal{}
	require.False(t, check.Evaluate("session1", &PostureData{}))
	require.Equal(t, PostureCheckNoTimeout, check.GetTimeoutSeconds())
	require.Equal(t, PostureCheckNoTimeout, check.GetTimeoutRemainingSeconds("session1", &PostureData{}))
	require.Nil(t, check.LastUpdatedAt("session1", &PostureData{}))
}
