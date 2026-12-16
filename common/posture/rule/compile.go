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
	"bytes"
	"strings"
	"unicode"

	openapipointer "github.com/go-openapi/jsonpointer"
)

// Compiled is a rule prepared for evaluation: negation pushed to the leaves, pointers parsed, and
// each leaf's value typed for its op. It holds no not nodes.
type Compiled struct {
	root node
}

// String renders the compiled rule, after negation push-down, as nested allOf(...) and anyOf(...)
// over leaves written as op, path and value, such as anyOf(notExists /a, ne /b "x"). It is for logs
// and diagnostics; the stored form of a rule is Node.Encode.
func (c *Compiled) String() string {
	var buf bytes.Buffer
	c.root.describe(&buf)
	return buf.String()
}

// node is a node of a compiled rule: allOfNode, anyOfNode or a leafNode.
type node interface {
	describe(buf *bytes.Buffer)
}

// leafNode is a compiled leaf of any type.
type leafNode interface {
	node
	base() *leaf
}

type allOfNode struct {
	children []node
}

func (n *allOfNode) describe(buf *bytes.Buffer) {
	describeGroup(buf, "allOf", n.children)
}

type anyOfNode struct {
	children []node
}

func (n *anyOfNode) describe(buf *bytes.Buffer) {
	describeGroup(buf, "anyOf", n.children)
}

func describeGroup(buf *bytes.Buffer, name string, children []node) {
	buf.WriteString(name)
	buf.WriteByte('(')
	for i, child := range children {
		if i > 0 {
			buf.WriteString(", ")
		}
		child.describe(buf)
	}
	buf.WriteByte(')')
}

// leaf is what every compiled leaf type shares. location is the authored leaf's location in the rule,
// so a result can be reported in the rule's terms; op is the op after negation push-down.
type leaf struct {
	location string
	path     string
	pointer  openapipointer.Pointer
	op       Op
}

func (l *leaf) base() *leaf {
	return l
}

// describe writes the op and the path, quoting a path with anything other than letters, digits and
// the punctuation common in pointers.
func (l *leaf) describe(buf *bytes.Buffer) {
	buf.WriteString(string(l.op))
	buf.WriteByte(' ')
	if strings.ContainsFunc(l.path, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("/_.-~", r)
	}) {
		writeString(buf, l.path)
	} else {
		buf.WriteString(l.path)
	}
}

// equalLeaf is eq or ne: the selected node coerced to the value's type, then compared for equality.
type equalLeaf struct {
	leaf
	value atom
}

func (l *equalLeaf) describe(buf *bytes.Buffer) {
	l.leaf.describe(buf)
	buf.WriteByte(' ')
	l.value.encode(buf)
}

// orderLeaf is lt, lte, gt or gte: the selected node coerced to a number.
type orderLeaf struct {
	leaf
	value *Number
}

func (l *orderLeaf) describe(buf *bytes.Buffer) {
	l.leaf.describe(buf)
	buf.WriteByte(' ')
	buf.WriteString(l.value.String())
}

// versionLeaf is versionLt, versionLte, versionGt or versionGte: the selected node coerced to a
// version.
type versionLeaf struct {
	leaf
	value Version
}

func (l *versionLeaf) describe(buf *bytes.Buffer) {
	l.leaf.describe(buf)
	buf.WriteByte(' ')
	writeString(buf, l.value.String())
}

// membershipLeaf is in or notIn: the selected node coerced to the type of values, which share one
// kind.
type membershipLeaf struct {
	leaf
	values []atom
}

func (l *membershipLeaf) describe(buf *bytes.Buffer) {
	l.leaf.describe(buf)
	buf.WriteString(" [")
	for i, value := range l.values {
		if i > 0 {
			buf.WriteString(", ")
		}
		value.encode(buf)
	}
	buf.WriteByte(']')
}

// containsLeaf is contains or its complement, notContains: the selected node must be an array, with
// every element coerced to the value's type.
type containsLeaf struct {
	leaf
	value atom
}

func (l *containsLeaf) describe(buf *bytes.Buffer) {
	l.leaf.describe(buf)
	buf.WriteByte(' ')
	l.value.encode(buf)
}

// existsLeaf is exists or notExists, the only leaves that decide on a path that selects nothing.
type existsLeaf struct {
	leaf
}

// ageLeaf is newerThan or olderThan: the selected node coerced to a timestamp and measured against
// when the provider's data was fetched.
type ageLeaf struct {
	leaf
	seconds *Number
}

func (l *ageLeaf) describe(buf *bytes.Buffer) {
	l.leaf.describe(buf)
	buf.WriteByte(' ')
	buf.WriteString(l.seconds.String())
}

// atom is an authored atom with its number parsed.
type atom struct {
	Atom
	parsed *Number // set when Kind is AtomNumber
}

// Compile prepares a decoded rule for evaluation. It refuses a value of the wrong type for its op, a
// number or version that doesn't parse, an in or notIn list that is empty or mixes types, and a path
// that isn't a JSON Pointer. It applies none of Validate's other limits, so a router compiles any rule
// the controller accepted. Errors are *Error.
func Compile(n *Node) (*Compiled, error) {
	root, err := compileNode(n, nil, false)
	if err != nil {
		return nil, err
	}
	return &Compiled{root: root}, nil
}

func compileNode(n *Node, loc *location, negate bool) (node, error) {
	switch {
	case n.Leaf != nil:
		return compileLeaf(n.Leaf, loc, negate)
	case n.AllOf != nil:
		children, err := compileChildren(n.AllOf, loc.child("allOf"), negate)
		if err != nil {
			return nil, err
		}
		if negate {
			return &anyOfNode{children: children}, nil
		}
		return &allOfNode{children: children}, nil
	case n.AnyOf != nil:
		children, err := compileChildren(n.AnyOf, loc.child("anyOf"), negate)
		if err != nil {
			return nil, err
		}
		if negate {
			return &allOfNode{children: children}, nil
		}
		return &anyOfNode{children: children}, nil
	case n.Not != nil:
		return compileNode(n.Not, loc.child("not"), !negate)
	}
	return nil, errorf(loc, "is empty")
}

func compileChildren(nodes []*Node, loc *location, negate bool) ([]node, error) {
	children := make([]node, 0, len(nodes))
	for i, child := range nodes {
		compiled, err := compileNode(child, loc.index(i), negate)
		if err != nil {
			return nil, err
		}
		children = append(children, compiled)
	}
	return children, nil
}

func compileLeaf(authored *Leaf, loc *location, negate bool) (node, error) {
	pointer, err := openapipointer.New(authored.Path)
	if err != nil {
		return nil, errorf(loc.child("path"), "is not a JSON Pointer: %v", err)
	}

	base := leaf{location: loc.String(), path: authored.Path, pointer: pointer, op: authored.Op}
	if negate {
		base.op = complements[authored.Op]
	}

	valueLocation := loc.child("value")
	switch authored.Op {
	case OpExists, OpNotExists:
		return &existsLeaf{leaf: base}, nil
	case OpVersionLt, OpVersionLte, OpVersionGt, OpVersionGte:
		value, err := singleAtom(authored, valueLocation, AtomString)
		if err != nil {
			return nil, err
		}
		version, err := ParseVersion(value.String)
		if err != nil {
			return nil, errorf(valueLocation, "%v", err)
		}
		return &versionLeaf{leaf: base, value: version}, nil
	case OpLt, OpLte, OpGt, OpGte, OpNewerThan, OpOlderThan:
		value, err := singleAtom(authored, valueLocation, AtomNumber)
		if err != nil {
			return nil, err
		}
		compiled, err := compileAtom(value, valueLocation)
		if err != nil {
			return nil, err
		}
		if authored.Op == OpNewerThan || authored.Op == OpOlderThan {
			return &ageLeaf{leaf: base, seconds: compiled.parsed}, nil
		}
		return &orderLeaf{leaf: base, value: compiled.parsed}, nil
	case OpEq, OpNe, OpContains:
		value, err := singleAtom(authored, valueLocation, 0)
		if err != nil {
			return nil, err
		}
		compiled, err := compileAtom(value, valueLocation)
		if err != nil {
			return nil, err
		}
		if authored.Op == OpContains {
			return &containsLeaf{leaf: base, value: compiled}, nil
		}
		return &equalLeaf{leaf: base, value: compiled}, nil
	case OpIn, OpNotIn:
		if !authored.Value.List {
			return nil, errorf(valueLocation, "%s needs a list", authored.Op)
		}
		if len(authored.Value.Atoms) == 0 {
			return nil, errorf(valueLocation, "%s needs at least one value", authored.Op)
		}
		kind := authored.Value.Atoms[0].Kind
		values := make([]atom, 0, len(authored.Value.Atoms))
		for i, value := range authored.Value.Atoms {
			elementLocation := valueLocation.index(i)
			if value.Kind != kind {
				return nil, errorf(elementLocation, "is a %s; every value in the list must be a %s, as the first is", value.Kind, kind)
			}
			compiled, err := compileAtom(value, elementLocation)
			if err != nil {
				return nil, err
			}
			values = append(values, compiled)
		}
		return &membershipLeaf{leaf: base, values: values}, nil
	}
	return nil, errorf(loc.child("op"), "unknown op %q", authored.Op)
}

// singleAtom returns the leaf's atom, refusing a list and, when kind is non-zero, an atom of another
// kind.
func singleAtom(leaf *Leaf, loc *location, kind AtomKind) (Atom, error) {
	if leaf.Value == nil {
		return Atom{}, errorf(loc, "%s needs a value", leaf.Op)
	}
	if leaf.Value.List {
		return Atom{}, errorf(loc, "%s takes a single value, not a list", leaf.Op)
	}
	value := leaf.Value.Atom()
	if kind != 0 && value.Kind != kind {
		return Atom{}, errorf(loc, "%s takes a %s, not a %s", leaf.Op, kind, value.Kind)
	}
	return value, nil
}

func compileAtom(authored Atom, loc *location) (atom, error) {
	result := atom{Atom: authored}
	if authored.Kind == AtomNumber {
		number, err := ParseNumber(authored.Number)
		if err != nil {
			return atom{}, errorf(loc, "%v", err)
		}
		result.parsed = number
	}
	return result, nil
}
