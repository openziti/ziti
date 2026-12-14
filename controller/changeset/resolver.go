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

package changeset

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/openziti/foundation/v2/errorz"
)

// labelPattern is the grammar of a referenceId.
var labelPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,63}$`)

// IsValidLabel reports whether s may be declared as a referenceId.
func IsValidLabel(s string) bool {
	return labelPattern.MatchString(s)
}

// ParseToken returns the label a reference token names. A token is exactly ${label} with a valid
// label; anything else is not a token and reports false.
func ParseToken(s string) (string, bool) {
	if !strings.HasPrefix(s, "${") || !strings.HasSuffix(s, "}") {
		return "", false
	}
	label := s[2 : len(s)-1]
	return label, IsValidLabel(label)
}

// Token returns the reference token for label.
func Token(label string) string {
	return "${" + label + "}"
}

// label is a referenceId declared by an earlier create, with the id and type that create produced.
type label struct {
	name       string
	entityType string
	id         string
	index      int
}

// Resolver resolves the reference tokens in one change's model against the labels declared by
// earlier changes. Each helper names the model field it covers and the entity type that field
// holds, replaces tokens in place, and records the first failure, which the builder reports
// against the change and field. A reference field no helper names passes tokens through as
// literal ids.
type Resolver struct {
	labels map[string]*label
	err    error
}

func newResolver(labels map[string]*label) *Resolver {
	return &Resolver{labels: labels}
}

// Err returns the first failure a helper recorded, or nil.
func (r *Resolver) Err() error {
	return r.err
}

func (r *Resolver) fail(field string, value string, reason string) {
	if r.err == nil {
		r.err = errorz.NewFieldApiError(&errorz.FieldError{
			Reason:     reason,
			FieldName:  field,
			FieldValue: value,
		})
	}
}

// resolve returns the id for value when it is a token, or value itself. ok is false when a token
// could not be resolved, in which case the failure is recorded.
func (r *Resolver) resolve(field string, value string, targetType string) (string, bool) {
	name, isToken := ParseToken(value)
	if !isToken {
		return value, true
	}
	declared := r.labels[name]
	if declared == nil {
		r.fail(field, value, fmt.Sprintf("no earlier create declares referenceId %q", name))
		return value, false
	}
	if declared.entityType != targetType {
		r.fail(field, value, fmt.Sprintf("referenceId %q names a %s, not a %s", name, declared.entityType, targetType))
		return value, false
	}
	return declared.id, true
}

// Id resolves a single id field. value may be nil.
func (r *Resolver) Id(field string, value *string, targetType string) {
	if value == nil {
		return
	}
	if resolved, ok := r.resolve(field, *value, targetType); ok {
		*value = resolved
	}
}

// Ids resolves a list of ids in place.
func (r *Resolver) Ids(field string, values []string, targetType string) {
	for i, value := range values {
		if resolved, ok := r.resolve(field, value, targetType); ok {
			values[i] = resolved
		}
	}
}

// Roles resolves the @id entries of a role list in place. #attribute entries, #all and any entry
// that is not @ followed by a token are left as they are.
func (r *Resolver) Roles(field string, roles []string, targetType string) {
	for i, role := range roles {
		if !strings.HasPrefix(role, "@") {
			continue
		}
		if _, isToken := ParseToken(role[1:]); !isToken {
			continue
		}
		if resolved, ok := r.resolve(field, role[1:], targetType); ok {
			roles[i] = "@" + resolved
		}
	}
}

// ResolveMapKeys resolves the keys of a map keyed by id in place. A function rather than a method
// so it can take the map's value type.
func ResolveMapKeys[V any](r *Resolver, field string, m map[string]V, targetType string) {
	type rename struct {
		from, to string
	}
	var renames []rename
	for key := range m {
		if resolved, ok := r.resolve(field, key, targetType); ok && resolved != key {
			renames = append(renames, rename{from: key, to: resolved})
		}
	}
	for _, ren := range renames {
		m[ren.to] = m[ren.from]
		delete(m, ren.from)
	}
}
