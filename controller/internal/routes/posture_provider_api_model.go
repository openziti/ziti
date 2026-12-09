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

	"github.com/go-openapi/strfmt"
	"github.com/openziti/edge-api/rest_model"
	"github.com/openziti/foundation/v2/errorz"
	"github.com/openziti/foundation/v2/stringz"
	"github.com/openziti/ziti/v2/controller/apierror"
	"github.com/openziti/ziti/v2/controller/env"
	"github.com/openziti/ziti/v2/controller/model"
	"github.com/openziti/ziti/v2/controller/models"
	"github.com/openziti/ziti/v2/controller/response"
)

const EntityNamePostureProvider = "posture-providers"

var PostureProviderLinkFactory = NewBasicLinkFactory(EntityNamePostureProvider)

func MapPostureProviderToRestEntity(_ *env.AppEnv, _ *response.RequestContext, provider *model.PostureProvider) (interface{}, error) {
	return MapPostureProviderToRestModel(provider), nil
}

func MapPostureProviderToRestModel(provider *model.PostureProvider) *rest_model.PostureProviderDetail {
	providerType := rest_model.PostureProviderType(provider.Type)
	enforcement := rest_model.PostureProviderEnforcement(provider.Enforcement)
	pollMode := rest_model.PostureProviderPollMode(provider.PollMode)
	source := rest_model.PostureProviderSource(provider.Source)
	generation := int64(provider.Generation)
	generationFloor := int64(provider.GenerationFloor)
	keepPaths := provider.KeepPaths
	if keepPaths == nil {
		keepPaths = []string{}
	}
	config := provider.Config
	if config == nil {
		config = map[string]interface{}{}
	}

	base := BaseEntityToRestModel(provider, PostureProviderLinkFactory)
	ret := &rest_model.PostureProviderDetail{
		ID:                  base.ID,
		CreatedAt:           base.CreatedAt,
		UpdatedAt:           base.UpdatedAt,
		Links:               base.Links,
		Tags:                base.Tags,
		Name:                &provider.Name,
		Type:                &providerType,
		Enabled:             &provider.Enabled,
		Enforcement:         &enforcement,
		Endpoint:            &provider.Endpoint,
		CredentialRef:       &provider.CredentialRef,
		PollIntervalSeconds: &provider.PollIntervalSeconds,
		PollMode:            &pollMode,
		Source:              &source,
		KeepPaths:           keepPaths,
		Config:              config,
		Assignee:            &provider.Assignee,
		Generation:          &generation,
		GenerationFloor:     &generationFloor,
		GenerationEnds:      []*rest_model.PostureProviderGenerationEnd{},
	}

	if provider.AssignedAt != nil {
		assignedAt := strfmt.DateTime(*provider.AssignedAt)
		ret.AssignedAt = &assignedAt
	}

	for _, end := range provider.GenerationEnds {
		endGeneration := int64(end.Generation)
		endedAt := strfmt.DateTime(end.EndedAt)
		ret.GenerationEnds = append(ret.GenerationEnds, &rest_model.PostureProviderGenerationEnd{
			Generation: &endGeneration,
			EndedAt:    &endedAt,
		})
	}

	return ret
}

// configFromRest returns the request's config object with its numbers narrowed, or nil if none was
// given. A config that isn't an object, or holds a number that can't be narrowed, is a 400.
func configFromRest(config any) (map[string]interface{}, error) {
	if config == nil {
		return nil, nil
	}
	if m, ok := config.(map[string]interface{}); ok {
		if err := model.NarrowJsonTypesMap(m); err != nil {
			if fieldErr := model.JsonNumberFieldError("config", err); fieldErr != nil {
				return nil, apierror.NewBadRequestFieldError(*fieldErr)
			}
			return nil, err
		}
		return m, nil
	}
	return nil, apierror.NewBadRequestFieldError(*errorz.NewFieldError("config must be an object", "config", config))
}

// enumFromRest returns the value of a REST enum field, or "" if it is nil.
func enumFromRest[T ~string](value *T) string {
	if value == nil {
		return ""
	}
	return string(*value)
}

func MapCreatePostureProviderToModel(provider *rest_model.PostureProviderCreate) (*model.PostureProvider, error) {
	config, err := configFromRest(provider.Config)
	if err != nil {
		return nil, err
	}

	return &model.PostureProvider{
		BaseEntity: models.BaseEntity{
			Tags: TagsOrDefault(provider.Tags),
		},
		Name:                stringz.OrEmpty(provider.Name),
		Type:                enumFromRest(provider.Type),
		Enabled:             BoolOrDefault(provider.Enabled),
		Enforcement:         enumFromRest(provider.Enforcement),
		Endpoint:            stringz.OrEmpty(provider.Endpoint),
		CredentialRef:       stringz.OrEmpty(provider.CredentialRef),
		PollIntervalSeconds: Int64OrDefault(provider.PollIntervalSeconds),
		PollMode:            enumFromRest(provider.PollMode),
		Source:              enumFromRest(provider.Source),
		KeepPaths:           provider.KeepPaths,
		Config:              config,
	}, nil
}

func MapUpdatePostureProviderToModel(id string, provider *rest_model.PostureProviderUpdate) (*model.PostureProvider, error) {
	config, err := configFromRest(provider.Config)
	if err != nil {
		return nil, err
	}

	return &model.PostureProvider{
		BaseEntity: models.BaseEntity{
			Id:   id,
			Tags: TagsOrDefault(provider.Tags),
		},
		Name:                stringz.OrEmpty(provider.Name),
		Type:                enumFromRest(provider.Type),
		Enabled:             BoolOrDefault(provider.Enabled),
		Enforcement:         enumFromRest(provider.Enforcement),
		Endpoint:            stringz.OrEmpty(provider.Endpoint),
		CredentialRef:       stringz.OrEmpty(provider.CredentialRef),
		PollIntervalSeconds: Int64OrDefault(provider.PollIntervalSeconds),
		PollMode:            enumFromRest(provider.PollMode),
		Source:              enumFromRest(provider.Source),
		KeepPaths:           provider.KeepPaths,
		Config:              config,
	}, nil
}

func MapPatchPostureProviderToModel(id string, provider *rest_model.PostureProviderPatch) (*model.PostureProvider, error) {
	config, err := configFromRest(provider.Config)
	if err != nil {
		return nil, err
	}

	return &model.PostureProvider{
		BaseEntity: models.BaseEntity{
			Id:   id,
			Tags: TagsOrDefault(provider.Tags),
		},
		Name:                stringz.OrEmpty(provider.Name),
		Type:                string(provider.Type),
		Enabled:             BoolOrDefault(provider.Enabled),
		Enforcement:         string(provider.Enforcement),
		Endpoint:            stringz.OrEmpty(provider.Endpoint),
		CredentialRef:       stringz.OrEmpty(provider.CredentialRef),
		PollIntervalSeconds: Int64OrDefault(provider.PollIntervalSeconds),
		PollMode:            string(provider.PollMode),
		Source:              string(provider.Source),
		KeepPaths:           provider.KeepPaths,
		Config:              config,
	}, nil
}

// MapPostureProviderMappingsToModel converts a request's mappings. A null list, which a JSON body of
// `null` decodes to, is a 400, as is a null entry, named by its index; an empty list is valid.
// Missing ids become empty strings, which the mapping command rejects.
func MapPostureProviderMappingsToModel(mappings rest_model.PostureProviderIdentityMappingList) ([]model.PostureProviderMapping, error) {
	if mappings == nil {
		return nil, apierror.NewBadRequestFieldError(*errorz.NewFieldError("identityMappings is required", "identityMappings", nil))
	}
	result := make([]model.PostureProviderMapping, 0, len(mappings))
	for i, m := range mappings {
		if m == nil {
			field := fmt.Sprintf("identityMappings[%d]", i)
			return nil, apierror.NewBadRequestFieldError(*errorz.NewFieldError(field+" must not be null", field, nil))
		}
		result = append(result, model.PostureProviderMapping{
			IdentityId: stringz.OrEmpty(m.IdentityID),
			ExternalId: stringz.OrEmpty(m.ExternalID),
		})
	}
	return result, nil
}

func MapPostureProviderMappingsToRestModel(mappings []model.PostureProviderMapping) rest_model.PostureProviderIdentityMappingList {
	result := rest_model.PostureProviderIdentityMappingList{}
	for _, m := range mappings {
		identityId := m.IdentityId
		externalId := m.ExternalId
		result = append(result, &rest_model.PostureProviderIdentityMapping{
			IdentityID: &identityId,
			ExternalID: &externalId,
		})
	}
	return result
}
