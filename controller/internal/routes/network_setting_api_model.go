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
	"github.com/go-openapi/strfmt"
	"github.com/openziti/edge-api/rest_model"
	"github.com/openziti/foundation/v2/errorz"
	"github.com/openziti/ziti/v2/common/netsettings"
	"github.com/openziti/ziti/v2/controller/env"
	"github.com/openziti/ziti/v2/controller/model"
	"github.com/openziti/ziti/v2/controller/response"
)

const EntityNameNetworkSettings = "network-settings"

// secretNetworkSettingValue is the value reported for a secret Network Setting.
const secretNetworkSettingValue = "<secret>"

// MapNetworkSettingDetailToRestEntity maps a Network Setting row to its REST representation for
// use with the list handlers.
func MapNetworkSettingDetailToRestEntity(_ *env.AppEnv, _ *response.RequestContext, detail *model.NetworkSettingDetail) (interface{}, error) {
	return MapNetworkSettingDetailToRestModel(detail), nil
}

// MapNetworkSettingDetailToRestModel converts a Network Setting row to a rest_model
// NetworkSettingDetail. A secret setting reports "<secret>" as its value and omits its default.
func MapNetworkSettingDetailToRestModel(detail *model.NetworkSettingDetail) *rest_model.NetworkSettingDetail {
	settingType := rest_model.NetworkSettingTypeEnum(detail.Type)
	source := rest_model.NetworkSettingSourceEnum(detail.Source)

	result := &rest_model.NetworkSettingDetail{
		Path:                     &detail.Path,
		Type:                     &settingType,
		AllowedValues:            append([]string{}, detail.Allowed...),
		Description:              detail.Description,
		Supported:                detail.Supported,
		RestartRequired:          detail.RestartRequired,
		Secret:                   detail.Secret,
		PublishToRouters:         detail.PublishToRouters,
		PublishToVersionEndpoint: rest_model.NetworkSettingPublishToVersionEndpointEnum(detail.PublishToVersionEndpoint),
		Source:                   &source,
		Valid:                    detail.Valid,
	}

	if detail.Secret {
		result.Value = secretNetworkSettingValue
	} else {
		result.Value = detail.Value.ToJSON()
		if detail.Supported {
			result.Default = detail.Default.ToJSON()
		}
	}

	if detail.UpdatedAt != nil {
		updatedAt := strfmt.DateTime(*detail.UpdatedAt)
		result.UpdatedAt = &updatedAt
	}

	if detail.Tags != nil {
		result.Tags = &rest_model.Tags{SubTags: detail.Tags}
	}

	return result
}

// networkSettingValueFromRest converts the JSON value submitted for a path to the type the
// registry holds for it. A path that is not registered or a value of the wrong type is a field
// error named for the path.
func networkSettingValueFromRest(path string, raw any) (netsettings.Value, error) {
	entry := netsettings.Lookup(path)
	if entry == nil {
		return netsettings.Value{}, errorz.NewFieldError("not a registered network setting", path, raw)
	}
	value, err := netsettings.ValueFromJSON(entry.Type, raw)
	if err != nil {
		return netsettings.Value{}, errorz.NewFieldError(err.Error(), path, raw)
	}
	return value, nil
}
