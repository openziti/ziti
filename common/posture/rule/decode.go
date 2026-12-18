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
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
)

// Parse decodes a rule from its JSON text, keeping numbers as written, then reads it with Decode.
func Parse(data []byte) (*Node, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var raw any
	if err := decoder.Decode(&raw); err != nil {
		return nil, errorf(nil, "is not valid JSON: %v", err)
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, errorf(nil, "has content after the rule")
	}
	return Decode(raw)
}

// Decode reads a rule from JSON decoded into maps, slices and scalars, refusing anything outside the
// grammar: unknown or miscased keys, a node with no kind or more than one, a field of the wrong type,
// an unknown op, a null value, and a value on an op that takes none or none on one that does. Numbers
// must be json.Number (decode with UseNumber) or Go integers; a float64 is refused, since it may
// already have lost precision. Errors are *Error, located by a JSON Pointer into the rule.
func Decode(raw any) (*Node, error) {
	return decodeNode(raw, nil)
}

func decodeNode(raw any, loc *location) (*Node, error) {
	m, ok := raw.(map[string]any)
	if !ok {
		return nil, errorf(loc, "must be an object, not %s", jsonType(raw))
	}

	var kinds []string
	for _, key := range sortedKeys(m) {
		switch key {
		case "path", "op", "value":
		case "allOf", "anyOf", "not":
			kinds = append(kinds, key)
		default:
			return nil, errorf(loc, "unknown key %q", key)
		}
	}
	_, hasPath := m["path"]
	_, hasOp := m["op"]
	_, hasValue := m["value"]
	if hasPath || hasOp || hasValue {
		kinds = append([]string{"a leaf"}, kinds...)
	}

	switch len(kinds) {
	case 0:
		return nil, errorf(loc, "is empty; expected a leaf (path, op, value) or one of allOf, anyOf, not")
	case 1:
	default:
		return nil, errorf(loc, "has more than one kind: %s", strings.Join(kinds, ", "))
	}

	switch kinds[0] {
	case "allOf", "anyOf":
		children, err := decodeChildren(m[kinds[0]], loc.child(kinds[0]))
		if err != nil {
			return nil, err
		}
		if kinds[0] == "allOf" {
			return &Node{AllOf: children}, nil
		}
		return &Node{AnyOf: children}, nil
	case "not":
		child, err := decodeNode(m["not"], loc.child("not"))
		if err != nil {
			return nil, err
		}
		return &Node{Not: child}, nil
	}

	leaf, err := decodeLeaf(m, loc)
	if err != nil {
		return nil, err
	}
	return &Node{Leaf: leaf}, nil
}

func decodeChildren(raw any, loc *location) ([]*Node, error) {
	list, ok := raw.([]any)
	if !ok {
		return nil, errorf(loc, "must be an array of nodes, not %s", jsonType(raw))
	}
	if len(list) == 0 {
		return nil, errorf(loc, "must have at least one node")
	}
	children := make([]*Node, 0, len(list))
	for i, item := range list {
		child, err := decodeNode(item, loc.index(i))
		if err != nil {
			return nil, err
		}
		children = append(children, child)
	}
	return children, nil
}

func decodeLeaf(m map[string]any, loc *location) (*Leaf, error) {
	path, ok := m["path"].(string)
	if !ok {
		if _, present := m["path"]; !present {
			return nil, errorf(loc, "has no path")
		}
		return nil, errorf(loc.child("path"), "must be a string, not %s", jsonType(m["path"]))
	}

	opText, ok := m["op"].(string)
	if !ok {
		if _, present := m["op"]; !present {
			return nil, errorf(loc, "has no op")
		}
		return nil, errorf(loc.child("op"), "must be a string, not %s", jsonType(m["op"]))
	}
	op := Op(opText)
	if _, known := authoredOps[op]; !known {
		return nil, errorf(loc.child("op"), "unknown op %q", opText)
	}

	leaf := &Leaf{Path: path, Op: op}
	raw, hasValue := m["value"]
	if !op.TakesValue() {
		if hasValue {
			return nil, errorf(loc.child("value"), "%s takes no value", op)
		}
		return leaf, nil
	}
	if !hasValue {
		return nil, errorf(loc, "%s needs a value", op)
	}

	value, err := decodeValue(raw, loc.child("value"))
	if err != nil {
		return nil, err
	}
	leaf.Value = value
	return leaf, nil
}

func decodeValue(raw any, loc *location) (*Value, error) {
	if list, ok := raw.([]any); ok {
		value := &Value{List: true, Atoms: make([]Atom, 0, len(list))}
		for i, item := range list {
			atom, err := decodeAtom(item, loc.index(i))
			if err != nil {
				return nil, err
			}
			value.Atoms = append(value.Atoms, atom)
		}
		return value, nil
	}
	atom, err := decodeAtom(raw, loc)
	if err != nil {
		return nil, err
	}
	return &Value{Atoms: []Atom{atom}}, nil
}

func decodeAtom(raw any, loc *location) (Atom, error) {
	switch v := raw.(type) {
	case string:
		return Atom{Kind: AtomString, String: v}, nil
	case bool:
		return Atom{Kind: AtomBool, Bool: v}, nil
	case json.Number:
		return Atom{Kind: AtomNumber, Number: v.String()}, nil
	case int:
		return Atom{Kind: AtomNumber, Number: strconv.FormatInt(int64(v), 10)}, nil
	case int64:
		return Atom{Kind: AtomNumber, Number: strconv.FormatInt(v, 10)}, nil
	case uint64:
		return Atom{Kind: AtomNumber, Number: strconv.FormatUint(v, 10)}, nil
	case float64:
		return Atom{}, errorf(loc, "is a number that was decoded without UseNumber")
	case nil:
		return Atom{}, errorf(loc, "must not be null")
	}
	return Atom{}, errorf(loc, "must be a string, number or bool, not %s", jsonType(raw))
}

// Encode returns the rule's compact JSON: keys in a fixed order, numbers as written. It is the form a
// rule is stored and sent in.
func (n *Node) Encode() []byte {
	var buf bytes.Buffer
	n.encode(&buf)
	return buf.Bytes()
}

func (n *Node) encode(buf *bytes.Buffer) {
	switch {
	case n.Leaf != nil:
		buf.WriteString(`{"path":`)
		writeString(buf, n.Leaf.Path)
		buf.WriteString(`,"op":`)
		writeString(buf, string(n.Leaf.Op))
		if n.Leaf.Value != nil {
			buf.WriteString(`,"value":`)
			n.Leaf.Value.encode(buf)
		}
		buf.WriteByte('}')
	case n.AllOf != nil:
		encodeChildren(buf, "allOf", n.AllOf)
	case n.AnyOf != nil:
		encodeChildren(buf, "anyOf", n.AnyOf)
	case n.Not != nil:
		buf.WriteString(`{"not":`)
		n.Not.encode(buf)
		buf.WriteByte('}')
	}
}

func encodeChildren(buf *bytes.Buffer, key string, children []*Node) {
	buf.WriteString(`{"` + key + `":[`)
	for i, child := range children {
		if i > 0 {
			buf.WriteByte(',')
		}
		child.encode(buf)
	}
	buf.WriteString(`]}`)
}

func (v *Value) encode(buf *bytes.Buffer) {
	if !v.List {
		v.Atoms[0].encode(buf)
		return
	}
	buf.WriteByte('[')
	for i, atom := range v.Atoms {
		if i > 0 {
			buf.WriteByte(',')
		}
		atom.encode(buf)
	}
	buf.WriteByte(']')
}

func (a Atom) encode(buf *bytes.Buffer) {
	switch a.Kind {
	case AtomString:
		writeString(buf, a.String)
	case AtomNumber:
		buf.WriteString(a.Number)
	case AtomBool:
		buf.WriteString(strconv.FormatBool(a.Bool))
	}
}

func writeString(buf *bytes.Buffer, s string) {
	encoded, _ := json.Marshal(s)
	buf.Write(encoded)
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func jsonType(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case string:
		return "a string"
	case bool:
		return "a bool"
	case json.Number, float64, int, int64, uint64:
		return "a number"
	case []any:
		return "an array"
	case map[string]any:
		return "an object"
	}
	return fmt.Sprintf("%T", v)
}
