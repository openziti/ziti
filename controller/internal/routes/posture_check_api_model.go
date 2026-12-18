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
	"strings"

	"github.com/go-openapi/strfmt"
	"github.com/michaelquigley/pfxlog"
	"github.com/openziti/edge-api/rest_model"
	"github.com/openziti/foundation/v2/stringz"
	"github.com/openziti/ziti/v2/controller/env"
	"github.com/openziti/ziti/v2/controller/model"
	"github.com/openziti/ziti/v2/controller/models"
	"github.com/openziti/ziti/v2/controller/response"
)

const EntityNamePostureCheck = "posture-checks"

var PostureCheckLinkFactory = NewPostureCheckLinkFactory()

type PostureCheckLinkFactoryImpl struct {
	BasicLinkFactory
}

func NewPostureCheckLinkFactory() *PostureCheckLinkFactoryImpl {
	return &PostureCheckLinkFactoryImpl{
		BasicLinkFactory: *NewBasicLinkFactory(EntityNamePostureCheck),
	}
}

func (factory *PostureCheckLinkFactoryImpl) Links(entity models.Entity) rest_model.Links {
	links := factory.BasicLinkFactory.Links(entity)
	return links
}

func MapCreatePostureCheckToModel(postureCheck rest_model.PostureCheckCreate) *model.PostureCheck {
	ret := &model.PostureCheck{
		BaseEntity: models.BaseEntity{
			Tags: TagsOrDefault(postureCheck.Tags()),
		},
		Name:           stringz.OrEmpty(postureCheck.Name()),
		TypeId:         string(postureCheck.TypeID()),
		Version:        1,
		RoleAttributes: AttributesOrDefault(postureCheck.RoleAttributes()),
	}

	switch apiSubType := postureCheck.(type) {
	case *rest_model.PostureCheckOperatingSystemCreate:
		subType := &model.PostureCheckOperatingSystem{
			OperatingSystems: []model.OperatingSystem{},
		}

		for _, os := range apiSubType.OperatingSystems {
			subType.OperatingSystems = append(subType.OperatingSystems, model.OperatingSystem{
				OsType:     string(*os.Type),
				OsVersions: os.Versions,
			})
		}
		ret.SubType = subType

	case *rest_model.PostureCheckDomainCreate:
		ret.SubType = &model.PostureCheckDomains{
			Domains: apiSubType.Domains,
		}
	case *rest_model.PostureCheckMacAddressCreate:
		ret.SubType = &model.PostureCheckMacAddresses{
			MacAddresses: apiSubType.MacAddresses,
		}
	case *rest_model.PostureCheckProcessCreate:
		ret.SubType = &model.PostureCheckProcess{
			OsType:      string(*apiSubType.Process.OsType),
			Path:        *apiSubType.Process.Path,
			Hashes:      apiSubType.Process.Hashes,
			Fingerprint: apiSubType.Process.SignerFingerprint,
		}
	case *rest_model.PostureCheckMfaCreate:
		ret.SubType = &model.PostureCheckMfa{
			TimeoutSeconds:        apiSubType.TimeoutSeconds,
			PromptOnWake:          apiSubType.PromptOnWake,
			PromptOnUnlock:        apiSubType.PromptOnUnlock,
			IgnoreLegacyEndpoints: apiSubType.IgnoreLegacyEndpoints,
		}
	case *rest_model.PostureCheckProcessMultiCreate:
		apiCheck := postureCheck.(*rest_model.PostureCheckProcessMultiCreate)
		modelCheck := &model.PostureCheckProcessMulti{
			Semantic: string(*apiCheck.Semantic),
		}

		for _, process := range apiCheck.Processes {
			newProc := &model.ProcessMulti{
				Hashes:             process.Hashes,
				OsType:             string(*process.OsType),
				Path:               *process.Path,
				SignerFingerprints: process.SignerFingerprints,
			}

			modelCheck.Processes = append(modelCheck.Processes, newProc)
		}

		ret.SubType = modelCheck
		ret.TypeId = model.PostureCheckTypeProcessMulti
	case *rest_model.PostureCheckExternalCreate:
		ret.SubType = mapPostureCheckExternalPropertiesToModel(&apiSubType.PostureCheckExternalProperties)
		ret.TypeId = model.PostureCheckTypeExternal
	}

	return ret
}

func mapPostureCheckExternalPropertiesToModel(props *rest_model.PostureCheckExternalProperties) *model.PostureCheckExternal {
	ret := &model.PostureCheckExternal{
		ProviderId:     ValueOrDefault(props.ProviderID),
		MaxAgeSeconds:  Int64OrDefault(props.MaxAgeSeconds),
		OnUnmapped:     string(ValueOrDefault(props.OnUnmapped)),
		OnNoRecord:     string(ValueOrDefault(props.OnNoRecord)),
		OnStale:        string(ValueOrDefault(props.OnStale)),
		OnNoValue:      string(ValueOrDefault(props.OnNoValue)),
		OnTypeMismatch: string(ValueOrDefault(props.OnTypeMismatch)),
	}
	ret.SetRuleValue(props.Rule)
	return ret
}

func MapUpdatePostureCheckToModel(id string, postureCheck rest_model.PostureCheckUpdate) *model.PostureCheck {
	ret := &model.PostureCheck{
		BaseEntity: models.BaseEntity{
			Tags: TagsOrDefault(postureCheck.Tags()),
			Id:   id,
		},
		Name:           stringz.OrEmpty(postureCheck.Name()),
		RoleAttributes: AttributesOrDefault(postureCheck.RoleAttributes()),
	}

	switch check := postureCheck.(type) {
	case *rest_model.PostureCheckDomainUpdate:
		ret.SubType = &model.PostureCheckDomains{
			Domains: check.Domains,
		}
	case *rest_model.PostureCheckMacAddressUpdate:
		ret.SubType = &model.PostureCheckMacAddresses{
			MacAddresses: check.MacAddresses,
		}
	case *rest_model.PostureCheckProcessUpdate:
		ret.SubType = &model.PostureCheckProcess{
			OsType:      string(*check.Process.OsType),
			Path:        stringz.OrEmpty(check.Process.Path),
			Hashes:      check.Process.Hashes,
			Fingerprint: check.Process.SignerFingerprint,
		}
	case *rest_model.PostureCheckOperatingSystemUpdate:
		osCheck := &model.PostureCheckOperatingSystem{}
		ret.SubType = osCheck

		for _, restOs := range check.OperatingSystems {
			modelOs := model.OperatingSystem{
				OsType:     string(*restOs.Type),
				OsVersions: restOs.Versions,
			}
			osCheck.OperatingSystems = append(osCheck.OperatingSystems, modelOs)
		}
	case *rest_model.PostureCheckMfaUpdate:
		ret.SubType = &model.PostureCheckMfa{
			TimeoutSeconds:        check.TimeoutSeconds,
			PromptOnWake:          check.PromptOnWake,
			PromptOnUnlock:        check.PromptOnUnlock,
			IgnoreLegacyEndpoints: check.IgnoreLegacyEndpoints,
		}
	case *rest_model.PostureCheckProcessMultiUpdate:
		modelCheck := &model.PostureCheckProcessMulti{
			Semantic: string(*check.Semantic),
		}

		for _, process := range check.Processes {
			newProc := &model.ProcessMulti{
				Hashes:             process.Hashes,
				OsType:             string(*process.OsType),
				Path:               *process.Path,
				SignerFingerprints: process.SignerFingerprints,
			}

			modelCheck.Processes = append(modelCheck.Processes, newProc)
		}

		ret.SubType = modelCheck
		ret.TypeId = model.PostureCheckTypeProcessMulti
	case *rest_model.PostureCheckExternalUpdate:
		ret.SubType = mapPostureCheckExternalPropertiesToModel(&check.PostureCheckExternalProperties)
		ret.TypeId = model.PostureCheckTypeExternal
	}

	return ret
}

func MapPatchPostureCheckToModel(id string, postureCheck rest_model.PostureCheckPatch) *model.PostureCheck {
	ret := &model.PostureCheck{
		BaseEntity: models.BaseEntity{
			Tags: TagsOrDefault(postureCheck.Tags()),
			Id:   id,
		},
		Name:           postureCheck.Name(),
		Version:        1,
		RoleAttributes: AttributesOrDefault(postureCheck.RoleAttributes()),
	}

	switch check := postureCheck.(type) {
	case *rest_model.PostureCheckDomainPatch:
		ret.SubType = &model.PostureCheckDomains{
			Domains: check.Domains,
		}
		ret.TypeId = model.PostureCheckTypeDomain

	case *rest_model.PostureCheckMacAddressPatch:
		ret.SubType = &model.PostureCheckMacAddresses{
			MacAddresses: check.MacAddresses,
		}
		ret.TypeId = model.PostureCheckTypeMAC

	case *rest_model.PostureCheckProcessPatch:
		subType := &model.PostureCheckProcess{}
		ret.SubType = subType

		if check.Process != nil {
			subType.OsType = string(*check.Process.OsType)
			subType.Path = stringz.OrEmpty(check.Process.Path)
			subType.Hashes = check.Process.Hashes
			subType.Fingerprint = check.Process.SignerFingerprint
		}
		ret.TypeId = model.PostureCheckTypeProcess

	case *rest_model.PostureCheckOperatingSystemPatch:
		osCheck := &model.PostureCheckOperatingSystem{}
		ret.SubType = osCheck

		for _, restOs := range check.OperatingSystems {
			modelOs := model.OperatingSystem{
				OsType:     string(*restOs.Type),
				OsVersions: restOs.Versions,
			}
			osCheck.OperatingSystems = append(osCheck.OperatingSystems, modelOs)
		}

		ret.TypeId = model.PostureCheckTypeOs
	case *rest_model.PostureCheckMfaPatch:
		ret.SubType = &model.PostureCheckMfa{
			TimeoutSeconds:        Int64OrDefault(check.TimeoutSeconds),
			PromptOnWake:          BoolOrDefault(check.PromptOnWake),
			PromptOnUnlock:        BoolOrDefault(check.PromptOnUnlock),
			IgnoreLegacyEndpoints: BoolOrDefault(check.IgnoreLegacyEndpoints),
		}
		ret.TypeId = model.PostureCheckTypeMFA
	case *rest_model.PostureCheckProcessMultiPatch:
		modelCheck := &model.PostureCheckProcessMulti{
			Semantic: string(check.Semantic),
		}

		for _, process := range check.Processes {
			newProc := &model.ProcessMulti{
				Hashes:             process.Hashes,
				OsType:             string(*process.OsType),
				Path:               *process.Path,
				SignerFingerprints: process.SignerFingerprints,
			}

			modelCheck.Processes = append(modelCheck.Processes, newProc)
		}

		ret.SubType = modelCheck
		ret.TypeId = model.PostureCheckTypeProcessMulti
	case *rest_model.PostureCheckExternalPatch:
		modelCheck := &model.PostureCheckExternal{
			ProviderId:     ValueOrDefault(check.ProviderID),
			MaxAgeSeconds:  Int64OrDefault(check.MaxAgeSeconds),
			OnUnmapped:     string(check.OnUnmapped),
			OnNoRecord:     string(check.OnNoRecord),
			OnStale:        string(check.OnStale),
			OnNoValue:      string(check.OnNoValue),
			OnTypeMismatch: string(check.OnTypeMismatch),
		}
		modelCheck.SetRuleValue(check.Rule)
		ret.SubType = modelCheck
		ret.TypeId = model.PostureCheckTypeExternal
	}

	return ret
}

func MapPostureChecksToRestEntity(ae *env.AppEnv, rc *response.RequestContext, es []*model.PostureCheck) ([]interface{}, error) {
	// can't use modelToApi b/c it require list of network.Entity
	restModel := make([]interface{}, 0)

	for _, e := range es {
		al, err := MapPostureCheckToRestEntity(ae, rc, e)

		if err != nil {
			return nil, err
		}

		restModel = append(restModel, al)
	}

	return restModel, nil
}

func MapPostureCheckToRestEntity(ae *env.AppEnv, rc *response.RequestContext, i *model.PostureCheck) (interface{}, error) {
	return MapPostureCheckToRestModel(ae, rc, i)
}

func MapPostureCheckToRestModel(ae *env.AppEnv, rc *response.RequestContext, i *model.PostureCheck) (rest_model.PostureCheckDetail, error) {
	var ret rest_model.PostureCheckDetail

	switch subType := i.SubType.(type) {
	case *model.PostureCheckOperatingSystem:
		osArray := []*rest_model.OperatingSystem{}

		for _, osMatch := range subType.OperatingSystems {
			osType := rest_model.OsType(osMatch.OsType)
			osArray = append(osArray, &rest_model.OperatingSystem{
				Type:     &osType,
				Versions: osMatch.OsVersions,
			})
		}

		ret = &rest_model.PostureCheckOperatingSystemDetail{
			OperatingSystems: osArray,
		}

		setBaseEntityDetailsOnPostureCheck(ret, i)

	case *model.PostureCheckProcess:
		osType := rest_model.OsType(subType.OsType)

		processMatch := &rest_model.Process{
			Hashes:            subType.Hashes,
			OsType:            &osType,
			Path:              &subType.Path,
			SignerFingerprint: subType.Fingerprint,
		}

		ret = &rest_model.PostureCheckProcessDetail{
			Process: processMatch,
		}

		setBaseEntityDetailsOnPostureCheck(ret, i)
	case *model.PostureCheckDomains:
		ret = &rest_model.PostureCheckDomainDetail{
			Domains: subType.Domains,
		}
		setBaseEntityDetailsOnPostureCheck(ret, i)
	case *model.PostureCheckMacAddresses:
		ret = &rest_model.PostureCheckMacAddressDetail{
			MacAddresses: subType.MacAddresses,
		}
		setBaseEntityDetailsOnPostureCheck(ret, i)
	case *model.PostureCheckMfa:
		ret = &rest_model.PostureCheckMfaDetail{
			PostureCheckMfaProperties: rest_model.PostureCheckMfaProperties{
				PromptOnUnlock:        subType.PromptOnUnlock,
				PromptOnWake:          subType.PromptOnWake,
				TimeoutSeconds:        subType.TimeoutSeconds,
				IgnoreLegacyEndpoints: subType.IgnoreLegacyEndpoints,
			},
		}
		setBaseEntityDetailsOnPostureCheck(ret, i)
	case *model.PostureCheckProcessMulti:
		semantic := rest_model.Semantic(subType.Semantic)
		detail := &rest_model.PostureCheckProcessMultiDetail{
			Processes: []*rest_model.ProcessMulti{},
			Semantic:  &semantic,
		}

		for _, process := range subType.Processes {
			osType := rest_model.OsType(process.OsType)
			newProc := &rest_model.ProcessMulti{
				Hashes:             process.Hashes,
				OsType:             &osType,
				Path:               &process.Path,
				SignerFingerprints: process.SignerFingerprints,
			}

			if newProc.Hashes == nil {
				newProc.Hashes = []string{}
			}

			if newProc.SignerFingerprints == nil {
				newProc.SignerFingerprints = []string{}
			}

			detail.Processes = append(detail.Processes, newProc)
		}

		ret = detail
		setBaseEntityDetailsOnPostureCheck(ret, i)
	case *model.PostureCheckExternal:
		ruleValue, err := subType.RuleValue()
		if err != nil {
			return nil, err
		}
		outcome := func(value string) *rest_model.PostureCheckExternalOutcome {
			result := rest_model.PostureCheckExternalOutcome(value)
			return &result
		}
		ret = &rest_model.PostureCheckExternalDetail{
			PostureCheckExternalProperties: rest_model.PostureCheckExternalProperties{
				ProviderID:     &subType.ProviderId,
				Rule:           ruleValue,
				MaxAgeSeconds:  &subType.MaxAgeSeconds,
				OnUnmapped:     outcome(subType.OnUnmapped),
				OnNoRecord:     outcome(subType.OnNoRecord),
				OnStale:        outcome(subType.OnStale),
				OnNoValue:      outcome(subType.OnNoValue),
				OnTypeMismatch: outcome(subType.OnTypeMismatch),
			},
		}
		setBaseEntityDetailsOnPostureCheck(ret, i)
	}

	return ret, nil
}

func setBaseEntityDetailsOnPostureCheck(check rest_model.PostureCheckDetail, i *model.PostureCheck) {
	if i.RoleAttributes == nil {
		i.RoleAttributes = []string{}
	}
	roleAttributes := rest_model.Attributes(i.RoleAttributes)

	createdAt := strfmt.DateTime(i.CreatedAt)
	updatedAt := strfmt.DateTime(i.UpdatedAt)
	check.SetCreatedAt(&createdAt)
	check.SetUpdatedAt(&updatedAt)
	check.SetTags(&rest_model.Tags{SubTags: i.Tags})
	check.SetID(&i.Id)
	check.SetLinks(PostureCheckLinkFactory.Links(i))
	check.SetName(&i.Name)
	check.SetTypeID(i.TypeId)
	check.SetVersion(&i.Version)
	check.SetRoleAttributes(&roleAttributes)
}

func GetNamedPostureCheckRoles(postureCheckHandler *model.PostureCheckManager, roles []string) rest_model.NamedRoles {
	result := rest_model.NamedRoles{}
	for _, role := range roles {
		if strings.HasPrefix(role, "@") {

			postureCheck, err := postureCheckHandler.Read(role[1:])
			if err != nil {
				pfxlog.Logger().Errorf("error converting posture check role [%s] to a named role: %v", role, err)
				continue
			}

			result = append(result, &rest_model.NamedRole{
				Role: role,
				Name: "@" + postureCheck.Name,
			})
		} else {
			result = append(result, &rest_model.NamedRole{
				Role: role,
				Name: role,
			})
		}
	}

	return result
}
