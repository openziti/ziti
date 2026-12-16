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
	"errors"
	"fmt"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func mustParse(t *testing.T, text string) *Node {
	t.Helper()
	node, err := Parse([]byte(text))
	require.NoError(t, err, text)
	return node
}

func requireRuleError(t *testing.T, err error, location, reason string) {
	t.Helper()
	var ruleErr *Error
	require.True(t, errors.As(err, &ruleErr), "expected *Error, got %v", err)
	require.Equal(t, location, ruleErr.Location, err.Error())
	require.Contains(t, ruleErr.Reason, reason)
}

func TestParseRefusesWhatTheGrammarDoesNot(t *testing.T) {
	cases := []struct {
		rule, location, reason string
	}{
		{`[]`, "", "must be an object"},
		{`{}`, "", "is empty"},
		{`{"allof":[{"path":"/a","op":"exists"}]}`, "", `unknown key "allof"`},
		{`{"Path":"/a","op":"exists"}`, "", `unknown key "Path"`},
		{`{"path":"/a","op":"exists","allOf":[{"path":"/b","op":"exists"}]}`, "", "more than one kind: a leaf, allOf"},
		{`{"allOf":[{"path":"/a","op":"exists"}],"not":{"path":"/b","op":"exists"}}`, "", "more than one kind: allOf, not"},
		{`{"allOf":[]}`, "/allOf", "at least one node"},
		{`{"anyOf":{"path":"/a","op":"exists"}}`, "/anyOf", "must be an array of nodes"},
		{`{"not":[]}`, "/not", "must be an object"},
		{`{"allOf":[{"path":"/a","op":"exists"},{"op":"exists"}]}`, "/allOf/1", "has no path"},
		{`{"path":"/a"}`, "", "has no op"},
		{`{"path":1,"op":"exists"}`, "/path", "must be a string"},
		{`{"path":"/a","op":"EQ","value":1}`, "/op", `unknown op "EQ"`},
		{`{"path":"/a","op":"notContains","value":1}`, "/op", `unknown op "notContains"`},
		{`{"path":"/a","op":"exists","value":null}`, "/value", "exists takes no value"},
		{`{"path":"/a","op":"eq"}`, "", "eq needs a value"},
		{`{"path":"/a","op":"eq","value":null}`, "/value", "must not be null"},
		{`{"path":"/a","op":"in","value":["x",null]}`, "/value/1", "must not be null"},
		{`{"path":"/a","op":"in","value":[["x"]]}`, "/value/0", "must be a string, number or bool"},
		{`{"path":"/a","op":"eq","value":{"x":1}}`, "/value", "must be a string, number or bool"},
		{`{"not":{"anyOf":[{"path":"/a","op":"eq","value":1},{"path":"/b","op":"bogus","value":1}]}}`, "/not/anyOf/1/op", "unknown op"},
		{`{"path":"/a","op":"exists"} {}`, "", "content after the rule"},
		{`{"path":"/a","op":"exists"}}`, "", "content after the rule"},
		{`{"path":"/a","op":"exists"}] junk`, "", "content after the rule"},
		{`{"path":"/a",`, "", "not valid JSON"},
	}
	for _, c := range cases {
		_, err := Parse([]byte(c.rule))
		require.Error(t, err, c.rule)
		requireRuleError(t, err, c.location, c.reason)
	}

	_, err := Parse([]byte(" {\"path\":\"/a\",\"op\":\"exists\"} \n"))
	require.NoError(t, err, "whitespace around the rule is not content")
}

func TestDecodeRefusesFloatsAndAcceptsIntegers(t *testing.T) {
	_, err := Decode(map[string]any{"path": "/a", "op": "eq", "value": 1.5})
	requireRuleError(t, err, "/value", "without UseNumber")

	node, err := Decode(map[string]any{"path": "/a", "op": "eq", "value": int64(9007199254740993)})
	require.NoError(t, err)
	require.Equal(t, "9007199254740993", node.Leaf.Value.Atom().Number)
}

func TestEncodeIsCompactOrderedAndKeepsNumberText(t *testing.T) {
	node := mustParse(t, `{ "anyOf": [ {"value": 1.50, "op": "eq", "path": "/a"}, {"not": {"op": "exists", "path": "/b"}},
		{"path": "/c", "op": "in", "value": [9007199254740993, 1e2]} ] }`)
	encoded := string(node.Encode())
	require.Equal(t, `{"anyOf":[{"path":"/a","op":"eq","value":1.50},{"not":{"path":"/b","op":"exists"}},{"path":"/c","op":"in","value":[9007199254740993,1e2]}]}`, encoded)
	require.Equal(t, encoded, string(mustParse(t, encoded).Encode()), "decode then encode is stable")
}

func TestPathsAreDistinctAndSorted(t *testing.T) {
	node := mustParse(t, `{"allOf":[{"path":"/b","op":"exists"},{"not":{"path":"/a","op":"exists"}},{"path":"/b","op":"eq","value":1}]}`)
	require.Equal(t, []string{"/a", "/b"}, node.Paths())
}

func nest(depth int) string {
	rule := `{"path":"/a","op":"exists"}`
	for i := 1; i < depth; i++ {
		rule = `{"not":` + rule + `}`
	}
	return rule
}

func leaves(count int) string {
	items := make([]string, count)
	for i := range items {
		items[i] = fmt.Sprintf(`{"path":"/f%d","op":"exists"}`, i)
	}
	return `{"allOf":[` + strings.Join(items, ",") + `]}`
}

func TestValidateLimits(t *testing.T) {
	require.NoError(t, Validate(mustParse(t, nest(MaxDepth))))
	requireRuleError(t, Validate(mustParse(t, nest(MaxDepth+1))), "", "5 levels deep")

	require.NoError(t, Validate(mustParse(t, leaves(MaxLeaves))))
	requireRuleError(t, Validate(mustParse(t, leaves(MaxLeaves+1))), "", "33 leaves")

	sized := func(size int) *Node {
		fixed := len(mustParse(t, `{"path":"/a","op":"eq","value":""}`).Encode())
		return mustParse(t, fmt.Sprintf(`{"path":"/a","op":"eq","value":"%s"}`, strings.Repeat("x", size-fixed)))
	}
	require.Len(t, sized(MaxEncodedBytes).Encode(), MaxEncodedBytes)
	require.NoError(t, Validate(sized(MaxEncodedBytes)))
	requireRuleError(t, Validate(sized(MaxEncodedBytes+1)), "", "4097 bytes")
}

func TestValidateLeaves(t *testing.T) {
	cases := []struct {
		rule, location, reason string
	}{
		{`{"path":"complianceState","op":"exists"}`, "/path", `did you mean "/complianceState"?`},
		{`{"path":"","op":"exists"}`, "/path", "root pointer"},
		{`{"path":"/a//b","op":"exists"}`, "/path", "segment 2 is empty"},
		{`{"path":"/a~2","op":"exists"}`, "/path", "invalid escape"},
		{`{"path":"/` + strings.Repeat("a", 256) + `","op":"exists"}`, "/path", "257 bytes"},
		{`{"path":"/a","op":"eq","value":""}`, "/value", "empty string"},
		{`{"allOf":[{"path":"/a","op":"in","value":["x",""]}]}`, "/allOf/0/value/1", "empty string"},
		{`{"path":"/a","op":"contains","value":""}`, "/value", "empty string"},
		{`{"path":"/a","op":"newerThan","value":0}`, "/value", "positive number of seconds"},
		{`{"not":{"path":"/a","op":"olderThan","value":-1}}`, "/not/value", "positive number of seconds"},
		{`{"path":"/a","op":"lt","value":"5"}`, "/value", "lt takes a number, not a string"},
		{`{"path":"/a","op":"newerThan","value":"1h"}`, "/value", "newerThan takes a number"},
		{`{"path":"/a","op":"versionGte","value":"10.x"}`, "/value", "not a version"},
		{`{"path":"/a","op":"versionGte","value":10}`, "/value", "takes a string"},
		{`{"path":"/a","op":"eq","value":[1]}`, "/value", "single value, not a list"},
		{`{"path":"/a","op":"in","value":1}`, "/value", "needs a list"},
		{`{"path":"/a","op":"in","value":[]}`, "/value", "at least one value"},
		{`{"path":"/a","op":"notIn","value":["x",1]}`, "/value/1", "every value in the list must be a string"},
		{`{"path":"/a","op":"eq","value":1e1000}`, "/value", "exponent of more than 3 digits"},
		{`{"path":"/a","op":"eq","value":1` + strings.Repeat("0", 64) + `}`, "/value", "a number is at most 64"},
	}
	for _, c := range cases {
		requireRuleError(t, Validate(mustParse(t, c.rule)), c.location, c.reason)
	}

	for _, valid := range []string{
		`{"path":"/a","op":"newerThan","value":0.5}`,
		`{"path":"/a","op":"eq","value":1e999}`,
		`{"path":"/a","op":"versionGte","value":"10.0.19045.4046"}`,
		`{"path":"/tags","op":"contains","value":"vip"}`,
		`{"path":"/a","op":"in","value":[true,false]}`,
	} {
		require.NoError(t, Validate(mustParse(t, valid)), valid)
	}
}

func compiledLeaf(t *testing.T, rule string) *leaf {
	t.Helper()
	compiled, err := Compile(mustParse(t, rule))
	require.NoError(t, err)
	root, ok := compiled.root.(leafNode)
	require.True(t, ok, "%s compiles to a leaf, not %T", rule, compiled.root)
	return root.base()
}

func TestCompilePushesNegationToTheLeaves(t *testing.T) {
	for op, complement := range map[Op]Op{
		OpEq: OpNe, OpLt: OpGte, OpLte: OpGt, OpGt: OpLte, OpGte: OpLt,
		OpVersionLt: OpVersionGte, OpVersionLte: OpVersionGt, OpIn: OpNotIn, OpNotIn: OpIn,
		OpContains: OpNotContains, OpExists: OpNotExists, OpNotExists: OpExists,
		OpNewerThan: OpOlderThan, OpOlderThan: OpNewerThan,
	} {
		value := map[Op]string{OpExists: "", OpNotExists: "", OpIn: `,"value":[1]`, OpNotIn: `,"value":[1]`,
			OpVersionLt: `,"value":"1"`, OpVersionLte: `,"value":"1"`}[op]
		if value == "" && op.TakesValue() {
			value = `,"value":1`
		}
		leaf := fmt.Sprintf(`{"path":"/a","op":"%s"%s}`, op, value)
		require.Equal(t, op, compiledLeaf(t, leaf).op, leaf)
		require.Equal(t, complement, compiledLeaf(t, `{"not":`+leaf+`}`).op, leaf)
		require.Equal(t, op, compiledLeaf(t, `{"not":{"not":`+leaf+`}}`).op, leaf)
	}

	ne := compiledLeaf(t, `{"path":"/a","op":"ne","value":1}`)
	notEq := compiledLeaf(t, `{"not":{"path":"/a","op":"eq","value":1}}`)
	require.Equal(t, ne.op, notEq.op, "ne and not(eq) compile to the same op")
	require.Equal(t, "/not", notEq.location, "a compiled leaf keeps its authored location")

	compiled, err := Compile(mustParse(t, `{"not":{"allOf":[{"path":"/a","op":"exists"},{"anyOf":[{"path":"/b","op":"eq","value":"x"}]}]}}`))
	require.NoError(t, err)
	require.Equal(t, `anyOf(notExists /a, allOf(ne /b "x"))`, compiled.String(), "not(allOf) becomes anyOf, and a negated anyOf becomes allOf")
	root := compiled.root.(*anyOfNode)
	require.Equal(t, "/not/allOf/0", root.children[0].(leafNode).base().location)
	require.Equal(t, "/not/allOf/1/anyOf/0", root.children[1].(*allOfNode).children[0].(leafNode).base().location)
}

func TestCompileTypesEachLeafForItsOp(t *testing.T) {
	for rule, expected := range map[string]struct {
		leaf node
		text string
	}{
		`{"path":"/a","op":"eq","value":"x"}`:                        {&equalLeaf{}, `eq /a "x"`},
		`{"path":"/a","op":"ne","value":true}`:                       {&equalLeaf{}, `ne /a true`},
		`{"path":"/a","op":"gte","value":1.0}`:                       {&orderLeaf{}, `gte /a 1.0`},
		`{"path":"/os","op":"versionGte","value":"10.0.19045"}`:      {&versionLeaf{}, `versionGte /os "10.0.19045"`},
		`{"path":"/a","op":"in","value":[1,2]}`:                      {&membershipLeaf{}, `in /a [1, 2]`},
		`{"path":"/tags","op":"contains","value":"prod"}`:            {&containsLeaf{}, `contains /tags "prod"`},
		`{"not":{"path":"/tags","op":"contains","value":"prod"}}`:    {&containsLeaf{}, `notContains /tags "prod"`},
		`{"path":"/a","op":"exists"}`:                                {&existsLeaf{}, `exists /a`},
		`{"path":"/lastSeen","op":"newerThan","value":3600}`:         {&ageLeaf{}, `newerThan /lastSeen 3600`},
		`{"not":{"path":"/lastSeen","op":"newerThan","value":3600}}`: {&ageLeaf{}, `olderThan /lastSeen 3600`},
		`{"path":"/device name","op":"exists"}`:                      {&existsLeaf{}, `exists "/device name"`},
	} {
		compiled, err := Compile(mustParse(t, rule))
		require.NoError(t, err, rule)
		require.IsType(t, expected.leaf, compiled.root, rule)
		require.Equal(t, expected.text, compiled.String(), rule)
	}
}

func TestNumbersCompareExactly(t *testing.T) {
	parse := func(text string) *Number {
		n, err := ParseNumber(text)
		require.NoError(t, err, text)
		return n
	}
	require.Zero(t, parse("1").Cmp(parse("1.0")))
	require.Zero(t, parse("1").Cmp(parse("1e0")))
	require.Zero(t, parse("1").Cmp(parse("10e-1")))
	require.Equal(t, 1, parse("9007199254740993").Cmp(parse("9007199254740992")))
	require.Equal(t, -1, parse("-0.5").Cmp(parse("0")))
	require.Equal(t, "1.0", parse("1.0").String(), "a number keeps its text")

	for _, invalid := range []string{"NaN", "Inf", "-Inf", "0x1p0", "+1", "01", " 1", "1 ", "1.", ".5", "1e", "1e1000", "1" + strings.Repeat("0", 64)} {
		_, err := ParseNumber(invalid)
		require.Error(t, err, invalid)
	}
}

func TestVersions(t *testing.T) {
	parse := func(text string) Version {
		v, err := ParseVersion(text)
		require.NoError(t, err, text)
		return v
	}
	require.Zero(t, parse("10.0").Cmp(parse("10.0.0.0")), "missing trailing components are 0")
	require.Equal(t, -1, parse("10.0.19044").Cmp(parse("10.0.19045")))
	require.Equal(t, 1, parse("10.0.19045.4046").Cmp(parse("10.0.19045")))
	require.Equal(t, 1, parse("10.10").Cmp(parse("10.9")), "components compare as numbers")

	for _, invalid := range []string{"", "10.x", "10..0", ".1", "1.", "1.-2", "v1", "18446744073709551616"} {
		_, err := ParseVersion(invalid)
		require.Error(t, err, invalid)
	}
}

// TestParseAllocatesInProportionToTheRule checks that parsing a deeply nested rule allocates in
// proportion to its size, not its depth.
func TestParseAllocatesInProportionToTheRule(t *testing.T) {
	depth := 9000
	text := strings.Repeat(`{"not":`, depth) + `{"path":"/a","op":"exists"}` + strings.Repeat(`}`, depth)

	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	_, err := Parse([]byte(text))
	runtime.ReadMemStats(&after)

	require.NoError(t, err)
	allocated := after.TotalAlloc - before.TotalAlloc
	require.Less(t, allocated, uint64(20e6), "decoding a %d byte rule allocated %d bytes", len(text), allocated)
}
