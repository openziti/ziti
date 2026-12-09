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
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/openziti/foundation/v2/errorz"
)

// ParsedNumber is a number decoded without a fixed Go type, such as a json.Number.
type ParsedNumber interface {
	String() string
	Float64() (float64, error)
	Int64() (int64, error)
}

// JsonNumberError reports a number that can't be narrowed. Path locates it within the narrowed value:
// dotted keys, with [n] for list indexes.
type JsonNumberError struct {
	Path   string
	Value  string
	Reason string
}

func (e *JsonNumberError) Error() string {
	return fmt.Sprintf("%s: %s %s", e.Path, e.Value, e.Reason)
}

// JsonNumberFieldError converts err to a field error for the given field, with the number's path
// appended to the field name, if err is a *JsonNumberError. It returns nil for any other error.
func JsonNumberFieldError(field string, err error) *errorz.FieldError {
	var numberErr *JsonNumberError
	if !errors.As(err, &numberErr) {
		return nil
	}
	return errorz.NewFieldError(numberErr.Value+" "+numberErr.Reason, field+"."+numberErr.Path, numberErr.Value)
}

// NarrowJsonTypesMap replaces each ParsedNumber in m, recursively through nested maps and lists: an
// integer literal, with no '.', 'e' or 'E', that fits int64 becomes an int64, and any other number a
// float64, so an integer literal beyond int64 is rounded. It returns a *JsonNumberError for a number
// outside float64's range; m is then left partly narrowed. m is modified in place.
func NarrowJsonTypesMap(m map[string]interface{}) error {
	return narrowJsonMap("", m)
}

func narrowJsonMap(prefix string, m map[string]interface{}) error {
	for k, v := range m {
		path := k
		if prefix != "" {
			path = prefix + "." + k
		}
		narrowed, err := narrowJsonValue(path, v)
		if err != nil {
			return err
		}
		m[k] = narrowed
	}
	return nil
}

func narrowJsonList(prefix string, l []interface{}) error {
	for i, v := range l {
		narrowed, err := narrowJsonValue(fmt.Sprintf("%s[%d]", prefix, i), v)
		if err != nil {
			return err
		}
		l[i] = narrowed
	}
	return nil
}

func narrowJsonValue(path string, v interface{}) (interface{}, error) {
	switch val := v.(type) {
	case ParsedNumber:
		s := val.String()
		if !strings.ContainsAny(s, ".eE") {
			if intVal, err := val.Int64(); err == nil {
				return intVal, nil
			}
		}
		floatVal, err := val.Float64()
		if err != nil {
			reason := "is not a valid number"
			if errors.Is(err, strconv.ErrRange) {
				reason = "is outside the range of a 64-bit float"
			}
			return nil, &JsonNumberError{Path: path, Value: s, Reason: reason}
		}
		return floatVal, nil
	case []interface{}:
		return val, narrowJsonList(path, val)
	case map[string]interface{}:
		return val, narrowJsonMap(path, val)
	}
	return v, nil
}

// UnmarshalJsonMap decodes a JSON object, as written by MarshalJsonMap, with numbers narrowed as
// NarrowJsonTypesMap does, so integers keep their exact value and type. A number outside float64 is a
// *JsonNumberError.
func UnmarshalJsonMap(data []byte) (map[string]interface{}, error) {
	var result map[string]interface{}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&result); err != nil {
		return nil, err
	}
	if err := NarrowJsonTypesMap(result); err != nil {
		return nil, err
	}
	return result, nil
}

// MarshalJsonMap encodes m as JSON with every float written in float form, with a '.' or an
// exponent, so UnmarshalJsonMap reads it back as a float64 rather than an int64. Integers are written
// as integer literals. NaN and infinities are an error, as with json.Marshal.
func MarshalJsonMap(m map[string]interface{}) ([]byte, error) {
	return json.Marshal(floatsAsJsonNumbers(m))
}

func floatsAsJsonNumbers(v interface{}) interface{} {
	switch val := v.(type) {
	case map[string]interface{}:
		if val == nil {
			return val
		}
		result := make(map[string]interface{}, len(val))
		for k, item := range val {
			result[k] = floatsAsJsonNumbers(item)
		}
		return result
	case []interface{}:
		if val == nil {
			return val
		}
		result := make([]interface{}, len(val))
		for i, item := range val {
			result[i] = floatsAsJsonNumbers(item)
		}
		return result
	case float64:
		return floatJsonNumber(val, 64)
	case float32:
		return floatJsonNumber(float64(val), 32)
	}
	return v
}

func floatJsonNumber(f float64, bitSize int) interface{} {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return f
	}
	s := strconv.FormatFloat(f, 'g', -1, bitSize)
	if !strings.ContainsAny(s, ".eE") {
		s += ".0"
	}
	return json.Number(s)
}
