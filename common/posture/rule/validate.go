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
	"github.com/openziti/ziti/v2/common/jsonpointer"
)

// Validate applies the limits the controller enforces when a check is written, then compiles the
// rule, returning the first problem found as an *Error. The limits: depth at most MaxDepth and at most
// MaxLeaves leaves, counted on the authored rule; at most MaxEncodedBytes as Encode writes it; each
// path a field pointer (jsonpointer.ValidateField); no value or list element that is the empty string;
// and a positive value for newerThan and olderThan.
func Validate(n *Node) error {
	if depth := n.depth(); depth > MaxDepth {
		return errorf(nil, "is %d levels deep; at most %d are allowed", depth, MaxDepth)
	}
	leaves := 0
	var leafErr *Error
	n.walkLeaves(nil, func(loc *location, leaf *Leaf) {
		leaves++
		if leafErr == nil {
			leafErr = validateLeaf(leaf, loc)
		}
	})
	if leaves > MaxLeaves {
		return errorf(nil, "has %d leaves; at most %d are allowed", leaves, MaxLeaves)
	}
	if size := len(n.Encode()); size > MaxEncodedBytes {
		return errorf(nil, "is %d bytes as compact JSON; at most %d are allowed", size, MaxEncodedBytes)
	}
	if leafErr != nil {
		return leafErr
	}
	if _, err := Compile(n); err != nil {
		return err
	}

	// Compile has checked that each newerThan and olderThan value is a single number that parses.
	var durationErr *Error
	n.walkLeaves(nil, func(loc *location, leaf *Leaf) {
		if durationErr == nil && (leaf.Op == OpNewerThan || leaf.Op == OpOlderThan) {
			if seconds, err := ParseNumber(leaf.Value.Atom().Number); err == nil && seconds.Sign() <= 0 {
				durationErr = errorf(loc.child("value"), "must be a positive number of seconds")
			}
		}
	})
	if durationErr != nil {
		return durationErr
	}
	return nil
}

func validateLeaf(leaf *Leaf, loc *location) *Error {
	if err := jsonpointer.ValidateField(leaf.Path); err != nil {
		return errorf(loc.child("path"), "%v", err)
	}
	if leaf.Value == nil {
		return nil
	}
	for i, atom := range leaf.Value.Atoms {
		if atom.Kind == AtomString && atom.String == "" {
			valueLocation := loc.child("value")
			if leaf.Value.List {
				valueLocation = valueLocation.index(i)
			}
			return errorf(valueLocation, "must not be the empty string, which a path's node never matches")
		}
	}
	return nil
}

func (n *Node) depth() int {
	switch {
	case n.AllOf != nil:
		return 1 + maxDepth(n.AllOf)
	case n.AnyOf != nil:
		return 1 + maxDepth(n.AnyOf)
	case n.Not != nil:
		return 1 + n.Not.depth()
	}
	return 1
}

func maxDepth(nodes []*Node) int {
	result := 0
	for _, node := range nodes {
		result = max(result, node.depth())
	}
	return result
}
