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
	"fmt"

	"github.com/openziti/edge-api/rest_model"
	"github.com/openziti/foundation/v2/errorz"
	"github.com/openziti/foundation/v2/stringz"
	"github.com/openziti/ziti/v2/controller/env"
	"github.com/openziti/ziti/v2/controller/model"
	"github.com/openziti/ziti/v2/controller/models"
	"github.com/openziti/ziti/v2/controller/response"
)

const EntityNameConfig = "configs"

var ConfigLinkFactory = NewBasicLinkFactory(EntityNameConfig)

func MapCreateConfigToModel(config *rest_model.ConfigCreate) (*model.Config, error) {
	ret := &model.Config{
		BaseEntity: models.BaseEntity{
			Tags: TagsOrDefault(config.Tags),
		},
		Name:   stringz.OrEmpty(config.Name),
		TypeId: stringz.OrEmpty(config.ConfigTypeID),
	}

	if config.Data != nil {
		if dataMap, ok := config.Data.(map[string]interface{}); ok {
			ret.Data = dataMap
			if err := narrowConfigData(ret.Data); err != nil {
				return nil, err
			}
		} else {
			return nil, errorz.NewFieldError("invalid type, expected object", "data", config.Data)
		}
	}

	return ret, nil
}

func MapUpdateConfigToModel(id string, config *rest_model.ConfigUpdate) (*model.Config, error) {
	ret := &model.Config{
		BaseEntity: models.BaseEntity{
			Tags: TagsOrDefault(config.Tags),
			Id:   id,
		},
		Name: stringz.OrEmpty(config.Name),
	}

	if config.Data != nil {
		if dataMap, ok := config.Data.(map[string]interface{}); ok {
			ret.Data = dataMap
			if err := narrowConfigData(ret.Data); err != nil {
				return nil, err
			}
		} else {
			return nil, errorz.NewFieldError("invalid type, expected object", "data", config.Data)
		}
	}

	return ret, nil
}

func MapPatchConfigToModel(id string, config *rest_model.ConfigPatch) (*model.Config, error) {
	ret := &model.Config{
		BaseEntity: models.BaseEntity{
			Tags: TagsOrDefault(config.Tags),
			Id:   id,
		},
		Name: config.Name,
	}

	if config.Data != nil {
		if dataMap, ok := config.Data.(map[string]interface{}); ok {
			ret.Data = dataMap
			if err := narrowConfigData(ret.Data); err != nil {
				return nil, err
			}
		} else {
			return nil, errorz.NewFieldError("invalid type, expected object", "data", config.Data)
		}
	}

	return ret, nil
}

// narrowConfigData narrows the numbers in a config's data, returning a field error under "data" for
// a number that can't be narrowed.
func narrowConfigData(data map[string]interface{}) error {
	if err := model.NarrowJsonTypesMap(data); err != nil {
		if fieldErr := model.JsonNumberFieldError("data", err); fieldErr != nil {
			return fieldErr
		}
		return err
	}
	return nil
}

func MapConfigToRestEntity(ae *env.AppEnv, _ *response.RequestContext, config *model.Config) (interface{}, error) {
	return MapConfigToRestModel(ae, config)
}

func MapConfigToRestModel(ae *env.AppEnv, config *model.Config) (*rest_model.ConfigDetail, error) {

	configType, err := ae.Managers.ConfigType.Read(config.TypeId)

	if err != nil {
		return nil, fmt.Errorf("could not find type [%s]: %v", config.TypeId, err)
	}

	ret := &rest_model.ConfigDetail{
		BaseEntity:   BaseEntityToRestModel(config, ConfigLinkFactory),
		Data:         config.Data,
		Name:         &config.Name,
		ConfigType:   ToEntityRef(configType.Name, configType, ConfigTypeLinkFactory),
		ConfigTypeID: &config.TypeId,
	}

	return ret, nil
}
