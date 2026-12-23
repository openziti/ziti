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

package routes

import (
	"testing"

	"github.com/openziti/ziti/v2/common/netsettings"
	"github.com/openziti/ziti/v2/controller/model"
	"github.com/stretchr/testify/require"
)

func Test_MapNetworkSettingDetailToRestModel_Secret(t *testing.T) {
	req := require.New(t)
	detail := &model.NetworkSettingDetail{
		Descriptor: netsettings.Descriptor{
			Path:    "test.secret",
			Type:    netsettings.TypeString,
			Default: netsettings.Value{Type: netsettings.TypeString, String: "default-value"},
			Secret:  true,
		},
		Supported: true,
		Value:     netsettings.Value{Type: netsettings.TypeString, String: "stored-value"},
		Source:    netsettings.SourceStored,
		Valid:     true,
	}

	result := MapNetworkSettingDetailToRestModel(detail)

	req.True(result.Secret)
	req.Equal("<secret>", result.Value, "a secret value must be replaced by the placeholder")
	req.Nil(result.Default, "a secret default must be omitted")
}

func Test_MapNetworkSettingDetailToRestModel_NotSecret(t *testing.T) {
	req := require.New(t)
	detail := &model.NetworkSettingDetail{
		Descriptor: netsettings.Descriptor{
			Path:    "test.plain",
			Type:    netsettings.TypeString,
			Default: netsettings.Value{Type: netsettings.TypeString, String: "default-value"},
		},
		Supported: true,
		Value:     netsettings.Value{Type: netsettings.TypeString, String: "stored-value"},
		Source:    netsettings.SourceStored,
		Valid:     true,
	}

	result := MapNetworkSettingDetailToRestModel(detail)

	req.False(result.Secret)
	req.Equal("stored-value", result.Value)
	req.Equal("default-value", result.Default)
}
