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

package config

import (
	"errors"
	"fmt"
	"os"
	"strings"
)

const (
	secretRefFilePrefix = "file:"
	secretRefEnvPrefix  = "env:"
)

type SecretRefKind int

const (
	SecretRefLiteral SecretRefKind = iota
	SecretRefFile
	SecretRefEnv
)

// SecretRef names where a secret comes from: file:<path>, env:<name>, or a literal value. It is
// resolved at use time, so a rotated file or variable is picked up. String never includes a
// literal's value.
type SecretRef struct {
	kind   SecretRefKind
	target string
}

// ParseSecretRef parses a reference. A value with neither prefix is a literal.
func ParseSecretRef(value string) (SecretRef, error) {
	if path, ok := strings.CutPrefix(value, secretRefFilePrefix); ok {
		if path == "" {
			return SecretRef{}, errors.New("file: reference has no path")
		}
		return SecretRef{kind: SecretRefFile, target: path}, nil
	}

	if name, ok := strings.CutPrefix(value, secretRefEnvPrefix); ok {
		if name == "" {
			return SecretRef{}, errors.New("env: reference has no variable name")
		}
		return SecretRef{kind: SecretRefEnv, target: name}, nil
	}

	if value == "" {
		return SecretRef{}, errors.New("value is empty")
	}
	return SecretRef{kind: SecretRefLiteral, target: value}, nil
}

func (self SecretRef) Kind() SecretRefKind {
	return self.kind
}

// Resolve returns the secret. A file's trailing line endings are removed. A missing or empty
// file or variable is an error; errors name the reference, never a value.
func (self SecretRef) Resolve() (string, error) {
	switch self.kind {
	case SecretRefFile:
		data, err := os.ReadFile(self.target)
		if err != nil {
			return "", fmt.Errorf("unable to read %s: %w", self, err)
		}
		value := strings.TrimRight(string(data), "\r\n")
		if value == "" {
			return "", fmt.Errorf("%s is empty", self)
		}
		return value, nil
	case SecretRefEnv:
		value, found := os.LookupEnv(self.target)
		if !found {
			return "", fmt.Errorf("%s is not set", self)
		}
		if value == "" {
			return "", fmt.Errorf("%s is empty", self)
		}
		return value, nil
	default:
		return self.target, nil
	}
}

// GoString and MarshalText render the reference as String does, so neither %#v nor a config dump
// exposes a literal's value.
func (self SecretRef) GoString() string {
	return self.String()
}

func (self SecretRef) MarshalText() ([]byte, error) {
	return []byte(self.String()), nil
}

func (self SecretRef) String() string {
	switch self.kind {
	case SecretRefFile:
		return secretRefFilePrefix + self.target
	case SecretRefEnv:
		return secretRefEnvPrefix + self.target
	default:
		return "<literal>"
	}
}
