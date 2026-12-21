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

package edge_ctrl_pb

import (
	"fmt"
	"time"

	"github.com/openziti/ziti/v2/common/netsettings"
)

func (x *DataState_Identity) GetServiceConfigsAsMap() map[string]map[string]string {
	if x.ServiceConfigs == nil {
		return nil
	}

	result := map[string]map[string]string{}
	for k, v := range x.ServiceConfigs {
		m := map[string]string{}
		for configType, configId := range v.Configs {
			m[configType] = configId
		}
		result[k] = m
	}

	return result
}

func (request *RouterDataModelValidateRequest) GetContentType() int32 {
	return int32(ContentType_ValidateDataStateRequestType)
}

func (request *RouterDataModelValidateResponse) GetContentType() int32 {
	return int32(ContentType_ValidateDataStateResponseType)
}

func (diff *RouterDataModelDiff) ToDetail() string {
	return fmt.Sprintf("%s id: %s %s: %s", diff.EntityType, diff.EntityId, diff.DiffType, diff.Detail)
}

func (x *DataState_Event) Summarize() string {
	switch v := x.Model.(type) {
	case *DataState_Event_Config:
		return fmt.Sprintf("%s config %s", x.Action.String(), v.Config.Id)
	case *DataState_Event_ConfigType:
		return fmt.Sprintf("%s config-type %s", x.Action.String(), v.ConfigType.Id)
	case *DataState_Event_Identity:
		return fmt.Sprintf("%s identity %s", x.Action.String(), v.Identity.Id)
	case *DataState_Event_Service:
		return fmt.Sprintf("%s service %s", x.Action.String(), v.Service.Id)
	case *DataState_Event_ServicePolicy:
		return fmt.Sprintf("%s service-policy %s", x.Action.String(), v.ServicePolicy.Id)
	case *DataState_Event_PostureCheck:
		return fmt.Sprintf("%s posture-check %s", x.Action.String(), v.PostureCheck.Id)
	case *DataState_Event_PublicKey:
		return fmt.Sprintf("%s public-key %s", x.Action.String(), v.PublicKey.Kid)
	case *DataState_Event_Revocation:
		return fmt.Sprintf("%s revocation %s", x.Action.String(), v.Revocation.Id)
	case *DataState_Event_ServicePolicyChange:
		return fmt.Sprintf("%s service-policy-change %s add: %v, type: %s",
			x.Action.String(), v.ServicePolicyChange.PolicyId, v.ServicePolicyChange.Add, v.ServicePolicyChange.RelatedEntityType.String())
	case *DataState_Event_NetworkSetting:
		return fmt.Sprintf("%s network-setting %s", x.Action.String(), v.NetworkSetting.Path)

	default:
		return fmt.Sprintf("%s %T", x.Action.String(), x.Model)
	}
}

// EncodeNetworkSettingValue converts a Network Setting value to its Router Data Model form.
func EncodeNetworkSettingValue(value netsettings.Value) *DataState_NetworkSettingValue {
	result := &DataState_NetworkSettingValue{}
	switch value.Type {
	case netsettings.TypeString:
		result.Value = &DataState_NetworkSettingValue_StringValue{StringValue: value.String}
	case netsettings.TypeInt:
		result.Value = &DataState_NetworkSettingValue_IntValue{IntValue: value.Int}
	case netsettings.TypeBool:
		result.Value = &DataState_NetworkSettingValue_BoolValue{BoolValue: value.Bool}
	case netsettings.TypeDuration:
		result.Value = &DataState_NetworkSettingValue_DurationValue{DurationValue: int64(value.Duration)}
	case netsettings.TypeStringList:
		result.Value = &DataState_NetworkSettingValue_StringListValue{
			StringListValue: &DataState_NetworkSettingValue_StringList{Values: value.StringList},
		}
	case netsettings.TypeIntList:
		result.Value = &DataState_NetworkSettingValue_IntListValue{
			IntListValue: &DataState_NetworkSettingValue_IntList{Values: value.IntList},
		}
	case netsettings.TypeBoolList:
		result.Value = &DataState_NetworkSettingValue_BoolListValue{
			BoolListValue: &DataState_NetworkSettingValue_BoolList{Values: value.BoolList},
		}
	case netsettings.TypeDurationList:
		values := make([]int64, 0, len(value.DurationList))
		for _, item := range value.DurationList {
			values = append(values, int64(item))
		}
		result.Value = &DataState_NetworkSettingValue_DurationListValue{
			DurationListValue: &DataState_NetworkSettingValue_DurationList{Values: values},
		}
	}
	return result
}

// DecodeNetworkSettingValue converts the Router Data Model form of a Network Setting value. It
// returns false if the message holds no value.
func DecodeNetworkSettingValue(msg *DataState_NetworkSettingValue) (netsettings.Value, bool) {
	switch v := msg.GetValue().(type) {
	case *DataState_NetworkSettingValue_StringValue:
		return netsettings.Value{Type: netsettings.TypeString, String: v.StringValue}, true
	case *DataState_NetworkSettingValue_IntValue:
		return netsettings.Value{Type: netsettings.TypeInt, Int: v.IntValue}, true
	case *DataState_NetworkSettingValue_BoolValue:
		return netsettings.Value{Type: netsettings.TypeBool, Bool: v.BoolValue}, true
	case *DataState_NetworkSettingValue_DurationValue:
		return netsettings.Value{Type: netsettings.TypeDuration, Duration: time.Duration(v.DurationValue)}, true
	case *DataState_NetworkSettingValue_StringListValue:
		return netsettings.Value{Type: netsettings.TypeStringList, StringList: v.StringListValue.GetValues()}, true
	case *DataState_NetworkSettingValue_IntListValue:
		return netsettings.Value{Type: netsettings.TypeIntList, IntList: v.IntListValue.GetValues()}, true
	case *DataState_NetworkSettingValue_BoolListValue:
		return netsettings.Value{Type: netsettings.TypeBoolList, BoolList: v.BoolListValue.GetValues()}, true
	case *DataState_NetworkSettingValue_DurationListValue:
		values := make([]time.Duration, 0, len(v.DurationListValue.GetValues()))
		for _, item := range v.DurationListValue.GetValues() {
			values = append(values, time.Duration(item))
		}
		return netsettings.Value{Type: netsettings.TypeDurationList, DurationList: values}, true
	}
	return netsettings.Value{}, false
}

// EncodeNetworkSettingSource converts a Network Setting source to its Router Data Model form.
func EncodeNetworkSettingSource(source netsettings.Source) DataState_NetworkSettingSource {
	if source == netsettings.SourceStored {
		return DataState_NetworkSettingStored
	}
	return DataState_NetworkSettingDefault
}

// DecodeNetworkSettingSource converts the Router Data Model form of a Network Setting source.
func DecodeNetworkSettingSource(source DataState_NetworkSettingSource) netsettings.Source {
	if source == DataState_NetworkSettingStored {
		return netsettings.SourceStored
	}
	return netsettings.SourceDefault
}
