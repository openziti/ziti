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

	"github.com/openziti/ziti/v2/common/eid"
	"github.com/openziti/ziti/v2/controller/models"
	"github.com/stretchr/testify/require"
)

func TestEdgeServiceMarshallRoundTrip(t *testing.T) {
	manager := &EdgeServiceManager{}
	service := &EdgeService{
		BaseEntity: models.BaseEntity{
			Id:   eid.New(),
			Tags: map[string]interface{}{"team": "ops"},
		},
		Name:               eid.New(),
		MaxIdleTime:        time.Minute,
		TerminatorStrategy: "smartrouting",
		RoleAttributes:     []string{"web"},
		Configs:            []string{eid.New()},
		EncryptionRequired: true,
		Disabled:           true,
	}

	data, err := manager.Marshall(service)
	require.NoError(t, err)

	decoded, err := manager.Unmarshall(data)
	require.NoError(t, err)
	require.Equal(t, service, decoded, "every field should survive the raft command encoding")
}
