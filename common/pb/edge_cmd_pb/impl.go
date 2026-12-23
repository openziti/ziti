package edge_cmd_pb

import (
	"time"

	"github.com/openziti/ziti/v2/common/netsettings"
)

func (x *CreateEdgeTerminatorCommand) GetCommandType() int32 {
	return int32(CommandType_CreateEdgeTerminatorType)
}

func (x *ReplaceEnrollmentWithAuthenticatorCmd) GetCommandType() int32 {
	return int32(CommandType_ReplaceEnrollmentWithAuthenticatorType)
}

func (x *CreateEdgeRouterCmd) GetCommandType() int32 {
	return int32(CommandType_CreateEdgeRouterType)
}

func (x *CreateTransitRouterCmd) GetCommandType() int32 {
	return int32(CommandType_CreateTransitRouterType)
}

func (x *CreateIdentityWithEnrollmentsCmd) GetCommandType() int32 {
	return int32(CommandType_CreateIdentityWithEnrollmentsType)
}

func (x *CreateIdentityWithAuthenticatorsCmd) GetCommandType() int32 {
	return int32(CommandType_CreateIdentityWithAuthenticatorsType)
}

func (x *ReEnrollEdgeRouterCmd) GetCommandType() int32 {
	return int32(CommandType_ReEnrollEdgeRouterType)
}

func (x *UpdateServiceConfigsCmd) GetCommandType() int32 {
	return int32(CommandType_UpdateServiceConfigsType)
}

func (x *DeleteRevocationsBatchCommand) GetCommandType() int32 {
	return int32(CommandType_DeleteRevocationsBatchType)
}

func (x *CreateRevocationsBatchCommand) GetCommandType() int32 {
	return int32(CommandType_CreateRevocationsBatchType)
}

func (x *RemoveMfaForIdentityCmd) GetCommandType() int32 {
	return int32(CommandType_RemoveMfaForIdentityType)
}

func (x *UpdateNetworkSettingsBatchCommand) GetCommandType() int32 {
	return int32(CommandType_UpdateNetworkSettingsBatchType)
}

// EncodeNetworkSettingValue converts a Network Setting value to its command form.
func EncodeNetworkSettingValue(value netsettings.Value) *NetworkSettingValue {
	result := &NetworkSettingValue{}
	switch value.Type {
	case netsettings.TypeString:
		result.Value = &NetworkSettingValue_StringValue{StringValue: value.String}
	case netsettings.TypeInt:
		result.Value = &NetworkSettingValue_IntValue{IntValue: value.Int}
	case netsettings.TypeBool:
		result.Value = &NetworkSettingValue_BoolValue{BoolValue: value.Bool}
	case netsettings.TypeDuration:
		result.Value = &NetworkSettingValue_DurationValue{DurationValue: int64(value.Duration)}
	case netsettings.TypeStringList:
		result.Value = &NetworkSettingValue_StringListValue{
			StringListValue: &NetworkSettingValue_StringList{Values: value.StringList},
		}
	case netsettings.TypeIntList:
		result.Value = &NetworkSettingValue_IntListValue{
			IntListValue: &NetworkSettingValue_IntList{Values: value.IntList},
		}
	case netsettings.TypeBoolList:
		result.Value = &NetworkSettingValue_BoolListValue{
			BoolListValue: &NetworkSettingValue_BoolList{Values: value.BoolList},
		}
	case netsettings.TypeDurationList:
		values := make([]int64, 0, len(value.DurationList))
		for _, item := range value.DurationList {
			values = append(values, int64(item))
		}
		result.Value = &NetworkSettingValue_DurationListValue{
			DurationListValue: &NetworkSettingValue_DurationList{Values: values},
		}
	}
	return result
}

// DecodeNetworkSettingValue converts the command form of a Network Setting value. It returns
// false if the message holds no value.
func DecodeNetworkSettingValue(msg *NetworkSettingValue) (netsettings.Value, bool) {
	switch v := msg.GetValue().(type) {
	case *NetworkSettingValue_StringValue:
		return netsettings.Value{Type: netsettings.TypeString, String: v.StringValue}, true
	case *NetworkSettingValue_IntValue:
		return netsettings.Value{Type: netsettings.TypeInt, Int: v.IntValue}, true
	case *NetworkSettingValue_BoolValue:
		return netsettings.Value{Type: netsettings.TypeBool, Bool: v.BoolValue}, true
	case *NetworkSettingValue_DurationValue:
		return netsettings.Value{Type: netsettings.TypeDuration, Duration: time.Duration(v.DurationValue)}, true
	case *NetworkSettingValue_StringListValue:
		return netsettings.Value{Type: netsettings.TypeStringList, StringList: v.StringListValue.GetValues()}, true
	case *NetworkSettingValue_IntListValue:
		return netsettings.Value{Type: netsettings.TypeIntList, IntList: v.IntListValue.GetValues()}, true
	case *NetworkSettingValue_BoolListValue:
		return netsettings.Value{Type: netsettings.TypeBoolList, BoolList: v.BoolListValue.GetValues()}, true
	case *NetworkSettingValue_DurationListValue:
		values := make([]time.Duration, 0, len(v.DurationListValue.GetValues()))
		for _, item := range v.DurationListValue.GetValues() {
			values = append(values, time.Duration(item))
		}
		return netsettings.Value{Type: netsettings.TypeDurationList, DurationList: values}, true
	}
	return netsettings.Value{}, false
}

func EncodeTags(tags map[string]interface{}) (map[string]*TagValue, error) {
	if len(tags) == 0 {
		return nil, nil
	}
	result := map[string]*TagValue{}

	for k, v := range tags {
		if v == nil {
			result[k] = &TagValue{
				Value: &TagValue_NilValue{
					NilValue: true,
				},
			}
		} else {
			switch val := v.(type) {
			case string:
				result[k] = &TagValue{
					Value: &TagValue_StringValue{
						StringValue: val,
					},
				}
			case bool:
				result[k] = &TagValue{
					Value: &TagValue_BoolValue{
						BoolValue: val,
					},
				}
			case float64:
				result[k] = &TagValue{
					Value: &TagValue_FpValue{
						FpValue: val,
					},
				}
			}
		}
	}
	return result, nil
}

func DecodeTags(tags map[string]*TagValue) map[string]interface{} {
	if len(tags) == 0 {
		return nil
	}
	result := map[string]interface{}{}

	for k, v := range tags {
		switch v.Value.(type) {
		case *TagValue_NilValue:
			result[k] = nil
		case *TagValue_BoolValue:
			result[k] = v.GetBoolValue()
		case *TagValue_StringValue:
			result[k] = v.GetStringValue()
		case *TagValue_FpValue:
			result[k] = v.GetFpValue()
		}
	}

	return result
}

func EncodeCtrlChanListeners(listeners map[string][]string) map[string]*CtrlChanListenerDetail {
	if len(listeners) == 0 {
		return nil
	}
	result := make(map[string]*CtrlChanListenerDetail, len(listeners))
	for addr, groups := range listeners {
		result[addr] = &CtrlChanListenerDetail{Groups: groups}
	}
	return result
}

func DecodeCtrlChanListeners(listeners map[string]*CtrlChanListenerDetail) map[string][]string {
	if len(listeners) == 0 {
		return nil
	}
	result := make(map[string][]string, len(listeners))
	for addr, detail := range listeners {
		result[addr] = detail.GetGroups()
	}
	return result
}
