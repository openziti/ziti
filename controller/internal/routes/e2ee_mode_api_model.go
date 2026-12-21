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
	"github.com/openziti/edge-api/rest_model"
	"github.com/openziti/foundation/v2/stringz"
	"github.com/openziti/ziti/v2/controller/env"
	"github.com/openziti/ziti/v2/controller/model"
	"github.com/openziti/ziti/v2/controller/models"
	"github.com/openziti/ziti/v2/controller/response"
)

const EntityNameE2EEModes = "e2ee-modes"

// E2EEModeLinkFactory is the link factory for E2EE modes.
var E2EEModeLinkFactory = NewBasicLinkFactory(EntityNameE2EEModes)

// MapCreateE2EEModeToModel converts a create request to an E2EE mode.
func MapCreateE2EEModeToModel(mode *rest_model.E2eeModeCreate) *model.E2EEMode {
	return &model.E2EEMode{
		BaseEntity: models.BaseEntity{
			Tags: TagsOrDefault(mode.Tags),
		},
		Name:        stringz.OrEmpty(mode.Name),
		Description: mode.Description,
	}
}

// MapUpdateE2EEModeToModel converts a PUT request to the E2EE mode with the given id.
func MapUpdateE2EEModeToModel(id string, mode *rest_model.E2eeModeUpdate) *model.E2EEMode {
	return &model.E2EEMode{
		BaseEntity: models.BaseEntity{
			Tags: TagsOrDefault(mode.Tags),
			Id:   id,
		},
		Description: mode.Description,
	}
}

// MapPatchE2EEModeToModel converts a PATCH request to the E2EE mode with the given id.
func MapPatchE2EEModeToModel(id string, mode *rest_model.E2eeModePatch) *model.E2EEMode {
	return &model.E2EEMode{
		BaseEntity: models.BaseEntity{
			Tags: TagsOrDefault(mode.Tags),
			Id:   id,
		},
		Description: mode.Description,
	}
}

// MapE2EEModeToRestEntity converts an E2EE mode to its REST detail for the list and detail handlers.
func MapE2EEModeToRestEntity(_ *env.AppEnv, _ *response.RequestContext, mode *model.E2EEMode) (interface{}, error) {
	return MapE2EEModeToRestModel(mode), nil
}

// MapE2EEModeToRestModel converts an E2EE mode to its REST detail. builtIn is true for a system entity.
func MapE2EEModeToRestModel(mode *model.E2EEMode) *rest_model.E2eeModeDetail {
	return &rest_model.E2eeModeDetail{
		BaseEntity:  BaseEntityToRestModel(mode, E2EEModeLinkFactory),
		Name:        &mode.Name,
		Description: &mode.Description,
		BuiltIn:     &mode.IsSystem,
	}
}
