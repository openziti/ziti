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

package rule

import (
	"fmt"
	"math/big"
	"regexp"
	"strconv"
	"strings"
)

var numberGrammar = regexp.MustCompile(`^-?(0|[1-9][0-9]*)(\.[0-9]+)?([eE][+-]?([0-9]+))?$`)

// Number is an exact decimal number, compared by value: 1, 1.0 and 1e0 are equal.
type Number struct {
	text  string
	value *big.Rat
}

// ParseNumber parses text written in RFC 8259's number grammar, at most MaxNumberBytes long and with
// an exponent of at most MaxExponentDigits digits. Anything else, including NaN, Inf, hex, a leading
// '+' or zero, and surrounding whitespace, is an error.
func ParseNumber(text string) (*Number, error) {
	if len(text) > MaxNumberBytes {
		return nil, fmt.Errorf("is %d bytes; a number is at most %d", len(text), MaxNumberBytes)
	}
	match := numberGrammar.FindStringSubmatch(text)
	if match == nil {
		return nil, fmt.Errorf("%q is not a JSON number", text)
	}
	if len(match[4]) > MaxExponentDigits {
		return nil, fmt.Errorf("%q has an exponent of more than %d digits", text, MaxExponentDigits)
	}
	value, ok := new(big.Rat).SetString(text)
	if !ok {
		return nil, fmt.Errorf("%q is not a JSON number", text)
	}
	return &Number{text: text, value: value}, nil
}

// String returns the number as it was written.
func (n *Number) String() string {
	return n.text
}

// Cmp compares n and other by value, returning -1, 0 or +1.
func (n *Number) Cmp(other *Number) int {
	return n.value.Cmp(other.value)
}

// Sign returns -1, 0 or +1 as n is negative, zero or positive.
func (n *Number) Sign() int {
	return n.value.Sign()
}

// Version is a dotted sequence of numeric components, compared component by component with missing
// trailing components as 0. It is deliberately not semver: OS builds such as 10.0.19045.4046 have
// four components.
type Version []uint64

// ParseVersion parses a version: one or more components of decimal digits, separated by '.'.
func ParseVersion(text string) (Version, error) {
	if text == "" {
		return nil, fmt.Errorf("is empty; a version is digits separated by '.'")
	}
	parts := strings.Split(text, ".")
	version := make(Version, 0, len(parts))
	for _, part := range parts {
		if part == "" || strings.TrimLeft(part, "0123456789") != "" {
			return nil, fmt.Errorf("%q is not a version: digits separated by '.'", text)
		}
		component, err := strconv.ParseUint(part, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("%q has a component too large for a version", text)
		}
		version = append(version, component)
	}
	return version, nil
}

// String returns the version's components separated by '.', without leading zeros.
func (v Version) String() string {
	parts := make([]string, len(v))
	for i, component := range v {
		parts[i] = strconv.FormatUint(component, 10)
	}
	return strings.Join(parts, ".")
}

// Cmp compares v and other component by component, returning -1, 0 or +1.
func (v Version) Cmp(other Version) int {
	for i := 0; i < len(v) || i < len(other); i++ {
		var a, b uint64
		if i < len(v) {
			a = v[i]
		}
		if i < len(other) {
			b = other[i]
		}
		if a < b {
			return -1
		}
		if a > b {
			return 1
		}
	}
	return 0
}
