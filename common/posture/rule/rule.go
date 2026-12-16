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

// Package rule holds the rule language of EXTERNAL posture checks: a tree of comparisons over a
// posture provider's data. Decode reads a rule strictly, Validate applies the limits the controller
// enforces when a check is written, and Compile prepares a rule for evaluation. Controllers and routers
// share it; it holds no evaluation code.
package rule

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// Limits the controller enforces when a check is written. Decode and Compile don't apply the
// structure and size limits, so a router can compile a rule a newer controller allowed.
const (
	MaxDepth          = 4
	MaxLeaves         = 32
	MaxEncodedBytes   = 4096
	MaxNumberBytes    = 64
	MaxExponentDigits = 3
)

// Op is a leaf's comparison.
type Op string

const (
	OpEq          Op = "eq"
	OpNe          Op = "ne"
	OpLt          Op = "lt"
	OpLte         Op = "lte"
	OpGt          Op = "gt"
	OpGte         Op = "gte"
	OpVersionLt   Op = "versionLt"
	OpVersionLte  Op = "versionLte"
	OpVersionGt   Op = "versionGt"
	OpVersionGte  Op = "versionGte"
	OpIn          Op = "in"
	OpNotIn       Op = "notIn"
	OpContains    Op = "contains"
	OpExists      Op = "exists"
	OpNotExists   Op = "notExists"
	OpNewerThan   Op = "newerThan"
	OpOlderThan   Op = "olderThan"
	OpNotContains Op = "notContains" // compiled only: the complement of contains, never authored
)

var authoredOps = map[Op]struct{}{
	OpEq: {}, OpNe: {}, OpLt: {}, OpLte: {}, OpGt: {}, OpGte: {},
	OpVersionLt: {}, OpVersionLte: {}, OpVersionGt: {}, OpVersionGte: {},
	OpIn: {}, OpNotIn: {}, OpContains: {}, OpExists: {}, OpNotExists: {},
	OpNewerThan: {}, OpOlderThan: {},
}

var complements = map[Op]Op{
	OpEq: OpNe, OpNe: OpEq,
	OpLt: OpGte, OpGte: OpLt, OpLte: OpGt, OpGt: OpLte,
	OpVersionLt: OpVersionGte, OpVersionGte: OpVersionLt, OpVersionLte: OpVersionGt, OpVersionGt: OpVersionLte,
	OpIn: OpNotIn, OpNotIn: OpIn,
	OpContains: OpNotContains, OpNotContains: OpContains,
	OpExists: OpNotExists, OpNotExists: OpExists,
	OpNewerThan: OpOlderThan, OpOlderThan: OpNewerThan,
}

// TakesValue reports whether an authored leaf with op carries a value.
func (op Op) TakesValue() bool {
	return op != OpExists && op != OpNotExists
}

// Node is a node of an authored rule. Exactly one of Leaf, AllOf, AnyOf and Not is set.
type Node struct {
	Leaf  *Leaf
	AllOf []*Node
	AnyOf []*Node
	Not   *Node
}

// Leaf compares the node Path selects in a provider's data. Value is nil when Op takes none.
type Leaf struct {
	Path  string
	Op    Op
	Value *Value
}

// AtomKind is the JSON type of an atom.
type AtomKind int

const (
	AtomString AtomKind = iota + 1
	AtomNumber
	AtomBool
)

func (k AtomKind) String() string {
	switch k {
	case AtomString:
		return "string"
	case AtomNumber:
		return "number"
	case AtomBool:
		return "bool"
	}
	return fmt.Sprintf("AtomKind(%d)", int(k))
}

// Atom is a string, number or bool. A number is kept as the text it was written as.
type Atom struct {
	Kind   AtomKind
	String string
	Number string
	Bool   bool
}

// Value is a leaf's value: an atom, or a list of atoms when List is true.
type Value struct {
	List  bool
	Atoms []Atom
}

// Atom returns the value's atom. It is only meaningful when List is false.
func (v *Value) Atom() Atom {
	return v.Atoms[0]
}

// Error is a problem with a rule. Location is a JSON Pointer into the rule, "" for its root.
type Error struct {
	Location string
	Reason   string
}

func (e *Error) Error() string {
	if e.Location == "" {
		return e.Reason
	}
	return e.Location + ": " + e.Reason
}

func errorf(loc *location, format string, args ...any) *Error {
	return &Error{Location: loc.String(), Reason: fmt.Sprintf(format, args...)}
}

// location is a node's position in a rule, as a chain of segments up to the root (nil), so that
// walking a deep rule allocates in proportion to the rule; String formats it as a JSON Pointer only
// when one is needed.
type location struct {
	parent  *location
	segment string
}

func (l *location) child(segment string) *location {
	return &location{parent: l, segment: segment}
}

func (l *location) index(i int) *location {
	return l.child(strconv.Itoa(i))
}

// String returns the location as a JSON Pointer into the rule, "" for the root.
func (l *location) String() string {
	var segments []string
	for current := l; current != nil; current = current.parent {
		segments = append(segments, current.segment)
	}
	var builder strings.Builder
	for i := len(segments) - 1; i >= 0; i-- {
		builder.WriteByte('/')
		builder.WriteString(segments[i])
	}
	return builder.String()
}

// Paths returns the distinct paths of the rule's leaves, sorted.
func (n *Node) Paths() []string {
	set := map[string]struct{}{}
	n.walkLeaves(nil, func(_ *location, leaf *Leaf) {
		set[leaf.Path] = struct{}{}
	})
	result := make([]string, 0, len(set))
	for path := range set {
		result = append(result, path)
	}
	sort.Strings(result)
	return result
}

// walkLeaves calls f with each leaf and its location, in authored order.
func (n *Node) walkLeaves(loc *location, f func(loc *location, leaf *Leaf)) {
	switch {
	case n.Leaf != nil:
		f(loc, n.Leaf)
	case n.AllOf != nil:
		for i, child := range n.AllOf {
			child.walkLeaves(loc.child("allOf").index(i), f)
		}
	case n.AnyOf != nil:
		for i, child := range n.AnyOf {
			child.walkLeaves(loc.child("anyOf").index(i), f)
		}
	case n.Not != nil:
		n.Not.walkLeaves(loc.child("not"), f)
	}
}
