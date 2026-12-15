//go:build cli_tests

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

package cli_tests

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func (s *cliTestState) changeSetTests(t *testing.T) {
	test(t, "a change set built with the CLI applies as one unit", s.changeSetBuiltAndApplied)
	test(t, "a change set with a failing change writes nothing", s.changeSetFailureWritesNothing)
	test(t, "an ignore-missing delete of an entity removed before applying succeeds", s.changeSetIgnoreMissingDelete)
	test(t, "a delete where resolves its filter when the file is built", s.changeSetDeleteWhere)
}

func (s *cliTestState) changeSetBuiltAndApplied(t *testing.T) {
	file := filepath.Join(t.TempDir(), "share.json")
	n := s.newChangeSetNames(t)
	s.requireCLI(t, "edge", "create", "identity", n.entity("host", "identity"))

	s.requireCLI(t, "edge", "create", "config", n.entity("intercept", "config"), "intercept.v1",
		`{"protocols":["tcp"],"addresses":["cs.ziti"],"portRanges":[{"low":80,"high":80}]}`, "--change-set", file)
	s.requireCLI(t, "edge", "create", "service", n.entity("web", "service"), "--configs", n.of("intercept"), "--change-set", file)
	s.requireCLI(t, "edge", "create", "edge-router", n.entity("er", "edge-router"), "--change-set", file)
	s.requireCLI(t, "edge", "create", "service-policy", n.entity("dial", "service-policy"), "Dial",
		"--service-roles", "@"+n.of("web"), "--identity-roles", "#cs-clients", "--change-set", file)
	s.requireCLI(t, "edge", "create", "service-policy", n.entity("bind", "service-policy"), "Bind",
		"--service-roles", "@"+n.of("web"), "--identity-roles", "@"+n.of("host"), "--change-set", file)
	s.requireCLI(t, "edge", "create", "service-edge-router-policy", n.entity("serp", "service-edge-router-policy"),
		"--service-roles", "@"+n.of("web"), "--edge-router-roles", "@"+n.of("er"), "--change-set", file)
	require.Empty(t, s.listJSON(t, "services", `name="`+n.of("web")+`"`), "building the file shouldn't create anything")

	out := s.requireCLI(t, "edge", "create", "change-set", "-f", file)

	require.Contains(t, out, "applied 6 changes")
	config := s.requireOne(t, "configs", `name="`+n.of("intercept")+`"`)
	service := s.requireOne(t, "services", `name="`+n.of("web")+`"`)
	router := s.requireOne(t, "edge-routers", `name="`+n.of("er")+`"`)
	host := s.requireOne(t, "identities", `name="`+n.of("host")+`"`)
	require.Equal(t, []any{config["id"]}, service["configs"])
	bind := s.requireOne(t, "service-policies", `name="`+n.of("bind")+`"`)
	require.Equal(t, []any{"@" + service["id"].(string)}, bind["serviceRoles"])
	require.Equal(t, []any{"@" + host["id"].(string)}, bind["identityRoles"], "a name the file doesn't create resolves to the existing entity")
	serp := s.requireOne(t, "service-edge-router-policies", `name="`+n.of("serp")+`"`)
	require.Equal(t, []any{"@" + router["id"].(string)}, serp["edgeRouterRoles"])
}

func (s *cliTestState) changeSetFailureWritesNothing(t *testing.T) {
	file := filepath.Join(t.TempDir(), "failing.json")
	n := s.newChangeSetNames(t)
	s.requireCLI(t, "edge", "create", "service", n.entity("dup", "service"))
	s.requireCLI(t, "edge", "create", "config", n.entity("cfg", "config"), "intercept.v1",
		`{"protocols":["tcp"],"addresses":["csf.ziti"],"portRanges":[{"low":80,"high":80}]}`, "--change-set", file)
	s.requireCLI(t, "edge", "create", "service", n.entity("svc", "service"), "--configs", n.of("cfg"), "--change-set", file)
	s.requireCLI(t, "edge", "create", "service", n.of("dup"), "--change-set", file)

	out, err := s.runCLIArgs("edge", "create", "change-set", "-f", file)

	require.Error(t, err, out)
	require.Contains(t, err.Error(), "change 2 (service-"+n.of("dup")+")", "the error should name the failing change")
	require.Empty(t, s.listJSON(t, "configs", `name="`+n.of("cfg")+`"`), "nothing in a failed change set is written")
	require.Empty(t, s.listJSON(t, "services", `name="`+n.of("svc")+`"`), "nothing in a failed change set is written")
}

func (s *cliTestState) changeSetIgnoreMissingDelete(t *testing.T) {
	file := filepath.Join(t.TempDir(), "cleanup.json")
	n := s.newChangeSetNames(t)
	s.requireCLI(t, "edge", "create", "service", n.entity("gone", "service"))
	s.requireCLI(t, "edge", "delete", "service", n.of("gone"), "--ignore-missing", "--change-set", file)
	s.requireCLI(t, "edge", "delete", "service", n.of("gone"))

	out := s.requireCLI(t, "edge", "create", "change-set", "-f", file)

	require.Contains(t, out, "or skipped it if it was already gone")
}

func (s *cliTestState) changeSetDeleteWhere(t *testing.T) {
	file := filepath.Join(t.TempDir(), "where.json")
	n := s.newChangeSetNames(t)
	s.requireCLI(t, "edge", "create", "service-policy", n.entity("old-a", "service-policy"), "Dial")
	s.requireCLI(t, "edge", "create", "service-policy", n.entity("old-b", "service-policy"), "Dial")
	filter := `name contains "` + n.of("old-") + `"`

	out := s.requireCLI(t, "edge", "delete", "service-policy", "where", filter, "--change-set", file)
	require.Contains(t, out, "the filter was evaluated against the controller now")
	s.requireCLI(t, "edge", "create", "service-policy", n.entity("old-c", "service-policy"), "Dial")
	s.requireCLI(t, "edge", "create", "change-set", "-f", file)

	remaining := s.listJSON(t, "service-policies", filter)
	require.Len(t, remaining, 1, "only the policy created after the file was built should remain")
	require.Equal(t, n.of("old-c"), remaining[0]["name"])
}

// changeSetNames makes entity names unique to one test, since the suite runs against one controller
// more than once, and deletes the entities it names when the test ends.
type changeSetNames struct {
	s      *cliTestState
	t      *testing.T
	prefix string
}

func (s *cliTestState) newChangeSetNames(t *testing.T) *changeSetNames {
	t.Helper()
	return &changeSetNames{s: s, t: t, prefix: "cs-" + uuid.NewString()[:8] + "-"}
}

// of returns the unique name for name.
func (self *changeSetNames) of(name string) string {
	return self.prefix + name
}

// entity returns the unique name for name, and deletes the entityType entity of that name when the
// test ends.
func (self *changeSetNames) entity(name, entityType string) string {
	unique := self.of(name)
	self.t.Cleanup(func() {
		_, _ = self.s.runCLIArgs("edge", "delete", entityType, unique, "--ignore-missing")
	})
	return unique
}

// requireCLI runs the CLI with args, requires it to succeed, and returns its output.
func (s *cliTestState) requireCLI(t *testing.T, args ...string) string {
	t.Helper()
	out, err := s.runCLIArgs(args...)
	require.NoError(t, err, "ziti %s: %s", strings.Join(args, " "), out)
	return out
}

// listJSON lists the entities of entityType matching filter, as the controller returns them.
func (s *cliTestState) listJSON(t *testing.T, entityType, filter string) []map[string]any {
	t.Helper()
	out := s.requireCLI(t, "edge", "list", entityType, filter, "-j")
	start := strings.Index(out, "{")
	require.GreaterOrEqual(t, start, 0, "no JSON in: %s", out)
	response := struct {
		Data []map[string]any `json:"data"`
	}{}
	require.NoError(t, json.NewDecoder(strings.NewReader(out[start:])).Decode(&response), out)
	return response.Data
}

// requireOne returns the single entity of entityType matching filter.
func (s *cliTestState) requireOne(t *testing.T, entityType, filter string) map[string]any {
	t.Helper()
	entities := s.listJSON(t, entityType, filter)
	require.Len(t, entities, 1, "%s matching %s", entityType, filter)
	return entities[0]
}
