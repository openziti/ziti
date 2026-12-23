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

package netsettings

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Type names the kind of value a Network Setting holds.
type Type string

const (
	TypeString       Type = "string"
	TypeInt          Type = "int"
	TypeBool         Type = "bool"
	TypeDuration     Type = "duration"
	TypeEnum         Type = "enum"
	TypeStringList   Type = "stringList"
	TypeIntList      Type = "intList"
	TypeBoolList     Type = "boolList"
	TypeDurationList Type = "durationList"
	TypeEnumList     Type = "enumList"
)

// Storage returns the type a value of this Type is stored and sent as. An enum is stored as a
// string and a list of enum as a list of string.
func (self Type) Storage() Type {
	switch self {
	case TypeEnum:
		return TypeString
	case TypeEnumList:
		return TypeStringList
	}
	return self
}

// IsList returns true if a value of this Type is a list.
func (self Type) IsList() bool {
	switch self {
	case TypeStringList, TypeIntList, TypeBoolList, TypeDurationList, TypeEnumList:
		return true
	}
	return false
}

// IsValid returns true if the Type is one this package defines.
func (self Type) IsValid() bool {
	switch self {
	case TypeString, TypeInt, TypeBool, TypeDuration, TypeEnum,
		TypeStringList, TypeIntList, TypeBoolList, TypeDurationList, TypeEnumList:
		return true
	}
	return false
}

// Source says whether a Network Setting's value is stored or is the registered default.
type Source string

const (
	SourceStored  Source = "stored"
	SourceDefault Source = "default"
)

// PublishToVersionEndpoint says which callers of the version endpoint receive a Network Setting.
type PublishToVersionEndpoint string

const (
	DoNotPublish           PublishToVersionEndpoint = "DO_NOT_PUBLISH"
	PublishToAuthenticated PublishToVersionEndpoint = "PUBLISH_TO_AUTHENTICATED"
	PublishToAnonymous     PublishToVersionEndpoint = "PUBLISH_TO_ANONYMOUS"
)

// Value is a Network Setting value in the form the store, the Raft command, and the Router Data
// Model carry it. Type is a storage type and selects the one field that holds the value.
type Value struct {
	Type         Type
	String       string
	Int          int64
	Bool         bool
	Duration     time.Duration
	StringList   []string
	IntList      []int64
	BoolList     []bool
	DurationList []time.Duration
}

// Equal returns true if both values have the same type and hold the same value. An empty list
// equals a nil list.
func (self Value) Equal(other Value) bool {
	if self.Type != other.Type {
		return false
	}
	switch self.Type {
	case TypeString:
		return self.String == other.String
	case TypeInt:
		return self.Int == other.Int
	case TypeBool:
		return self.Bool == other.Bool
	case TypeDuration:
		return self.Duration == other.Duration
	case TypeStringList:
		return slices.Equal(self.StringList, other.StringList)
	case TypeIntList:
		return slices.Equal(self.IntList, other.IntList)
	case TypeBoolList:
		return slices.Equal(self.BoolList, other.BoolList)
	case TypeDurationList:
		return slices.Equal(self.DurationList, other.DurationList)
	}
	return false
}

// Dedupe returns the value with repeated list items removed, keeping the first of each. A value
// that is not a list is returned as it is.
func (self Value) Dedupe() Value {
	switch self.Type {
	case TypeStringList:
		self.StringList = dedupe(self.StringList)
	case TypeIntList:
		self.IntList = dedupe(self.IntList)
	case TypeBoolList:
		self.BoolList = dedupe(self.BoolList)
	case TypeDurationList:
		self.DurationList = dedupe(self.DurationList)
	}
	return self
}

// HasDuplicates returns true if the value is a list that holds the same item more than once.
func (self Value) HasDuplicates() bool {
	switch self.Type {
	case TypeStringList:
		return len(dedupe(self.StringList)) != len(self.StringList)
	case TypeIntList:
		return len(dedupe(self.IntList)) != len(self.IntList)
	case TypeBoolList:
		return len(dedupe(self.BoolList)) != len(self.BoolList)
	case TypeDurationList:
		return len(dedupe(self.DurationList)) != len(self.DurationList)
	}
	return false
}

func dedupe[E comparable](list []E) []E {
	result := make([]E, 0, len(list))
	seen := make(map[E]struct{}, len(list))
	for _, item := range list {
		if _, found := seen[item]; !found {
			seen[item] = struct{}{}
			result = append(result, item)
		}
	}
	return result
}

// ToJSON returns the value in the form the REST APIs carry it: a JSON string, number, or boolean,
// or an array of one of those. A duration is a string such as "30m0s".
func (self Value) ToJSON() any {
	switch self.Type {
	case TypeString:
		return self.String
	case TypeInt:
		return self.Int
	case TypeBool:
		return self.Bool
	case TypeDuration:
		return self.Duration.String()
	case TypeStringList:
		return append([]string{}, self.StringList...)
	case TypeIntList:
		return append([]int64{}, self.IntList...)
	case TypeBoolList:
		return append([]bool{}, self.BoolList...)
	case TypeDurationList:
		result := make([]string, 0, len(self.DurationList))
		for _, item := range self.DurationList {
			result = append(result, item.String())
		}
		return result
	}
	return nil
}

// Text returns the value as plain text. List items are separated by commas.
func (self Value) Text() string {
	switch self.Type {
	case TypeString:
		return self.String
	case TypeInt:
		return strconv.FormatInt(self.Int, 10)
	case TypeBool:
		return strconv.FormatBool(self.Bool)
	case TypeDuration:
		return self.Duration.String()
	case TypeStringList:
		return strings.Join(self.StringList, ",")
	case TypeIntList:
		return joinText(self.IntList, func(v int64) string { return strconv.FormatInt(v, 10) })
	case TypeBoolList:
		return joinText(self.BoolList, strconv.FormatBool)
	case TypeDurationList:
		return joinText(self.DurationList, time.Duration.String)
	}
	return ""
}

func joinText[E any](list []E, toText func(E) string) string {
	items := make([]string, 0, len(list))
	for _, item := range list {
		items = append(items, toText(item))
	}
	return strings.Join(items, ",")
}

// ValueFromJSON converts a decoded JSON value to a Value of the given type. It returns an error
// if the JSON value is not of that type.
func ValueFromJSON(t Type, raw any) (Value, error) {
	result := Value{Type: t.Storage()}
	var err error
	switch result.Type {
	case TypeString:
		result.String, err = jsonToString(raw)
	case TypeInt:
		result.Int, err = jsonToInt(raw)
	case TypeBool:
		result.Bool, err = jsonToBool(raw)
	case TypeDuration:
		result.Duration, err = jsonToDuration(raw)
	case TypeStringList:
		result.StringList, err = jsonToList(raw, jsonToString)
	case TypeIntList:
		result.IntList, err = jsonToList(raw, jsonToInt)
	case TypeBoolList:
		result.BoolList, err = jsonToList(raw, jsonToBool)
	case TypeDurationList:
		result.DurationList, err = jsonToList(raw, jsonToDuration)
	default:
		err = fmt.Errorf("unknown type '%s'", t)
	}
	return result, err
}

// ValueFromText converts plain text to a Value of the given type. List items are separated by
// commas, and empty text is an empty list.
func ValueFromText(t Type, text string) (Value, error) {
	result := Value{Type: t.Storage()}
	var err error
	switch result.Type {
	case TypeString:
		result.String = text
	case TypeInt:
		result.Int, err = textToInt(text)
	case TypeBool:
		result.Bool, err = textToBool(text)
	case TypeDuration:
		result.Duration, err = textToDuration(text)
	case TypeStringList:
		result.StringList, err = textToList(text, func(item string) (string, error) { return item, nil })
	case TypeIntList:
		result.IntList, err = textToList(text, textToInt)
	case TypeBoolList:
		result.BoolList, err = textToList(text, textToBool)
	case TypeDurationList:
		result.DurationList, err = textToList(text, textToDuration)
	default:
		err = fmt.Errorf("unknown type '%s'", t)
	}
	return result, err
}

func jsonToString(raw any) (string, error) {
	if val, ok := raw.(string); ok {
		return val, nil
	}
	return "", fmt.Errorf("expected a string, got %T", raw)
}

func jsonToInt(raw any) (int64, error) {
	switch val := raw.(type) {
	case json.Number:
		result, err := val.Int64()
		if err != nil {
			return 0, fmt.Errorf("expected an integer, got %s", val.String())
		}
		return result, nil
	case float64:
		if val != math.Trunc(val) || val < math.MinInt64 || val > math.MaxInt64 {
			return 0, fmt.Errorf("expected an integer, got %v", val)
		}
		return int64(val), nil
	case int:
		return int64(val), nil
	case int32:
		return int64(val), nil
	case int64:
		return val, nil
	}
	return 0, fmt.Errorf("expected an integer, got %T", raw)
}

func jsonToBool(raw any) (bool, error) {
	if val, ok := raw.(bool); ok {
		return val, nil
	}
	return false, fmt.Errorf("expected a boolean, got %T", raw)
}

func jsonToDuration(raw any) (time.Duration, error) {
	val, ok := raw.(string)
	if !ok {
		return 0, fmt.Errorf("expected a duration string, got %T", raw)
	}
	return textToDuration(val)
}

func jsonToList[E any](raw any, toItem func(any) (E, error)) ([]E, error) {
	result := []E{}
	switch list := raw.(type) {
	case []any:
		for _, rawItem := range list {
			item, err := toItem(rawItem)
			if err != nil {
				return nil, err
			}
			result = append(result, item)
		}
	case []string:
		for _, rawItem := range list {
			item, err := toItem(rawItem)
			if err != nil {
				return nil, err
			}
			result = append(result, item)
		}
	default:
		return nil, fmt.Errorf("expected an array, got %T", raw)
	}
	return result, nil
}

func textToInt(text string) (int64, error) {
	result, err := strconv.ParseInt(strings.TrimSpace(text), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("expected an integer, got '%s'", text)
	}
	return result, nil
}

func textToBool(text string) (bool, error) {
	switch strings.TrimSpace(text) {
	case "true":
		return true, nil
	case "false":
		return false, nil
	}
	return false, fmt.Errorf("expected true or false, got '%s'", text)
}

func textToDuration(text string) (time.Duration, error) {
	result, err := time.ParseDuration(strings.TrimSpace(text))
	if err != nil {
		return 0, fmt.Errorf("expected a duration such as 30m, got '%s'", text)
	}
	return result, nil
}

func textToList[E any](text string, toItem func(string) (E, error)) ([]E, error) {
	result := []E{}
	if strings.TrimSpace(text) == "" {
		return result, nil
	}
	for _, rawItem := range strings.Split(text, ",") {
		item, err := toItem(strings.TrimSpace(rawItem))
		if err != nil {
			return nil, err
		}
		result = append(result, item)
	}
	return result, nil
}
