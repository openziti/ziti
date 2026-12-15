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

package edge

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/openziti/edge-api/rest_model"
	"github.com/openziti/ziti/v2/ziti/cmd/api"
	"github.com/openziti/ziti/v2/ziti/cmd/common"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

// These tests run the commands with every reference pointing at a create in the change set file,
// and an empty CLI config, so any call to a controller fails them.
func TestChangeSetCommands(t *testing.T) {
	t.Setenv("ZITI_CONFIG_DIR", t.TempDir())

	t.Run("a create names an earlier create's entity by its label", func(t *testing.T) {
		req := require.New(t)
		path := writeTestChangeSet(t, `{"entityType":"config","action":"create","referenceId":"config-cfg","body":{"name":"cfg"}}`)

		out, err := runTestCommand(newCreateServiceCmd, "web", "--configs", "cfg", "--change-set", path)

		req.NoError(err)
		req.Equal("added create of service web to "+path+" as ${service-web}\n", out)
		change := readTestChangeSet(t, path)[1]
		req.Equal(rest_model.ChangeSetEntityTypeService, change.EntityType)
		req.Equal(rest_model.ChangeSetActionCreate, change.Action)
		req.Equal("service-web", change.ReferenceId)
		req.Equal([]any{"${config-cfg}"}, testChangeBody(t, change)["configs"])
	})

	t.Run("a name the file doesn't create is resolved by the controller", func(t *testing.T) {
		req := require.New(t)
		path := writeTestChangeSet(t, `{"entityType":"config","action":"create","referenceId":"config-cfg","body":{"name":"cfg"}}`)
		before, err := os.ReadFile(path)
		req.NoError(err)

		_, err = runTestCommand(newCreateServiceCmd, "web", "--configs", "other", "--change-set", path)

		req.Error(err, "with no controller to ask, the name can't resolve")
		after, err := os.ReadFile(path)
		req.NoError(err)
		req.Equal(string(before), string(after))
	})

	t.Run("a name the file creates wins over an identical id, and id: names the existing entity", func(t *testing.T) {
		req := require.New(t)
		path := writeTestChangeSet(t, `{"entityType":"service","action":"create","referenceId":"service-abc","body":{"name":"abc"}}`)

		_, err := runTestCommand(newUpdateServiceCmd, "abc", "--role-attributes", "a", "--change-set", path)
		req.NoError(err)
		_, err = runTestCommand(newUpdateServiceCmd, "id:abc", "--role-attributes", "a", "--change-set", path)
		req.NoError(err)
		_, err = runTestCommand(newCreateServicePolicyCmd, "dial", "Dial", "--service-roles", "@id:abc", "--change-set", path)
		req.NoError(err)
		_, err = runTestCommand(newCreateServiceCmd, "other", "--configs", "id:abc", "--change-set", path)
		req.NoError(err)

		changes := readTestChangeSet(t, path)
		req.Equal("${service-abc}", changes[1].Id, "a bare name refers to the file's create")
		req.Equal("abc", changes[2].Id, "id: refers to the existing entity, without asking the controller")
		req.Equal([]any{"@abc"}, testChangeBody(t, changes[3])["serviceRoles"])
		req.Equal([]any{"abc"}, testChangeBody(t, changes[4])["configs"])
	})

	t.Run("a name re-created after a delete refers to the latest create", func(t *testing.T) {
		req := require.New(t)
		path := writeTestChangeSet(t,
			`{"entityType":"service","action":"create","referenceId":"service-web","body":{"name":"web"}}`,
			`{"entityType":"service","action":"delete","id":"${service-web}"}`,
			`{"entityType":"service","action":"create","referenceId":"service-web-2","body":{"name":"web"}}`)

		_, err := runTestCommand(newUpdateServiceCmd, "web", "--role-attributes", "a", "--change-set", path)

		req.NoError(err)
		req.Equal("${service-web-2}", readTestChangeSet(t, path)[3].Id, "the first create was deleted earlier in the file")
	})

	t.Run("hosting costs and precedences name earlier creates by label", func(t *testing.T) {
		req := require.New(t)
		// Enough services that resolving the map in place would come back round to a key it rewrote.
		changes := []string{`{"entityType":"identity","action":"create","referenceId":"identity-host","body":{"name":"host"}}`}
		var costs, precedences []string
		for i := range 32 {
			name := fmt.Sprintf("svc%d", i)
			changes = append(changes, fmt.Sprintf(`{"entityType":"service","action":"create","referenceId":"service-%s","body":{"name":"%s"}}`, name, name))
			costs = append(costs, name+"=10")
			precedences = append(precedences, name+"=required")
		}
		path := writeTestChangeSet(t, changes...)

		_, err := runTestCommand(newUpdateIdentityCmd, "host",
			"--service-costs", strings.Join(costs, ","), "--service-precedences", strings.Join(precedences, ","), "--change-set", path)

		req.NoError(err)
		body := testChangeBody(t, readTestChangeSet(t, path)[33])
		sentCosts, sentPrecedences := body["serviceHostingCosts"].(map[string]any), body["serviceHostingPrecedences"].(map[string]any)
		req.Len(sentCosts, 32)
		req.Len(sentPrecedences, 32)
		for i := range 32 {
			token := fmt.Sprintf("${service-svc%d}", i)
			req.EqualValues(10, sentCosts[token], token)
			req.Equal("required", sentPrecedences[token], token)
		}
	})

	t.Run("create identity resolves hosting costs and precedences without coming back to a token", func(t *testing.T) {
		var changes, costs, precedences []string
		for i := range 32 {
			name := fmt.Sprintf("svc%d", i)
			changes = append(changes, fmt.Sprintf(`{"entityType":"service","action":"create","referenceId":"service-%s","body":{"name":"%s"}}`, name, name))
			costs = append(costs, name+"=10")
			precedences = append(precedences, name+"=required")
		}
		path := writeTestChangeSet(t, changes...)

		_, err := runTestCommand(newCreateIdentityCmd, "host",
			"--service-costs", strings.Join(costs, ","), "--service-precedences", strings.Join(precedences, ","), "--change-set", path)

		// The auth policy lookup always asks the controller, and there isn't one, so getting that far
		// means every hosting map key resolved from the file.
		require.ErrorContains(t, err, "could not fetch auth policy")
	})

	t.Run("a name whose latest create has no label is refused", func(t *testing.T) {
		req := require.New(t)
		path := writeTestChangeSet(t,
			`{"entityType":"service","action":"create","referenceId":"old-web","body":{"name":"web"}}`,
			`{"entityType":"service","action":"delete","id":"${old-web}"}`,
			`{"entityType":"service","action":"create","body":{"name":"web"}}`)
		before, err := os.ReadFile(path)
		req.NoError(err)

		_, err = runTestCommand(newUpdateServiceCmd, "web", "--role-attributes", "a", "--change-set", path)

		req.ErrorContains(err, "has no referenceId", "the deleted create shouldn't be used in its place")
		after, err := os.ReadFile(path)
		req.NoError(err)
		req.Equal(string(before), string(after))
	})

	t.Run("an empty id: is refused", func(t *testing.T) {
		path := writeTestChangeSet(t, `{"entityType":"service","action":"create","referenceId":"service-web","body":{"name":"web"}}`)

		_, err := runTestCommand(newUpdateServiceCmd, "id:", "--role-attributes", "a", "--change-set", path)

		require.ErrorContains(t, err, "id: needs an id")
	})

	t.Run("an empty id: in a list is refused, with or without a change set", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "changes.json")

		_, err := runTestCommand(newCreateServiceCmd, "web", "--configs", "id:", "--change-set", path)
		require.ErrorContains(t, err, "id: needs an id")
		require.NoFileExists(t, path)

		_, err = runTestCommand(newCreateServiceCmd, "web", "--configs", "id:")
		require.ErrorContains(t, err, "id: needs an id", "an empty id should be refused before anything is sent")
	})

	t.Run("a role list names an earlier create's entity by its label", func(t *testing.T) {
		req := require.New(t)
		path := writeTestChangeSet(t, `{"entityType":"service","action":"create","referenceId":"svc","body":{"name":"web"}}`)

		_, err := runTestCommand(newCreateServicePolicyCmd, "web-dial", "Dial", "--service-roles", "@web", "--identity-roles", "#clients", "--change-set", path)

		req.NoError(err)
		body := testChangeBody(t, readTestChangeSet(t, path)[1])
		req.Equal([]any{"@${svc}"}, body["serviceRoles"])
		req.Equal([]any{"#clients"}, body["identityRoles"], "an attribute isn't a name")
	})

	t.Run("an update and a delete of an earlier create target its label", func(t *testing.T) {
		req := require.New(t)
		path := writeTestChangeSet(t, `{"entityType":"service","action":"create","referenceId":"service-web","body":{"name":"web"}}`)

		_, err := runTestCommand(newUpdateServiceCmd, "web", "--role-attributes", "public", "--change-set", path)
		req.NoError(err)
		out, err := runTestCommand(newTestDeleteServiceCmd, "web", "--ignore-missing", "--change-set", path)
		req.NoError(err)

		changes := readTestChangeSet(t, path)
		req.Len(changes, 3)
		req.Equal(rest_model.ChangeSetActionPatch, changes[1].Action)
		req.Equal("${service-web}", changes[1].Id)
		req.Equal([]any{"public"}, testChangeBody(t, changes[1])["roleAttributes"])
		req.Equal(rest_model.ChangeSetActionDelete, changes[2].Action)
		req.Equal("${service-web}", changes[2].Id)
		req.True(changes[2].IfExists, "--ignore-missing should skip a delete whose target is gone")
		req.Contains(out, "skipped if it's gone when the change set is applied")
	})

	t.Run("an update with --use-put is a full update", func(t *testing.T) {
		req := require.New(t)
		path := writeTestChangeSet(t, `{"entityType":"edge-router","action":"create","referenceId":"edge-router-er","body":{"name":"er"}}`)

		_, err := runTestCommand(newUpdateEdgeRouterCmd, "er", "--use-put", "--name", "er", "--role-attributes", "edge", "--change-set", path)

		req.NoError(err)
		change := readTestChangeSet(t, path)[1]
		req.Equal(rest_model.ChangeSetActionUpdate, change.Action)
		req.Equal("${edge-router-er}", change.Id)
	})

	t.Run("--ref sets the label, and an invalid one leaves the file alone", func(t *testing.T) {
		req := require.New(t)
		path := filepath.Join(t.TempDir(), "changes.json")

		_, err := runTestCommand(newCreateServiceCmd, "web", "--ref", "svc", "--change-set", path)
		req.NoError(err)
		before, err := os.ReadFile(path)
		req.NoError(err)
		_, err = runTestCommand(newCreateServiceCmd, "other", "--ref", "1svc", "--change-set", path)
		req.ErrorContains(err, "invalid change set label")

		req.Equal("svc", readTestChangeSet(t, path)[0].ReferenceId)
		after, err := os.ReadFile(path)
		req.NoError(err)
		req.Equal(string(before), string(after))
	})

	t.Run("an empty --change-set is refused rather than sending the change", func(t *testing.T) {
		for name, args := range map[string][]string{
			"create":         {"web", "--change-set", ""},
			"create, = form": {"web", "--change-set="},
			"delete by id":   {"id:x", "--change-set", ""},
		} {
			t.Run(name, func(t *testing.T) {
				newCmd := newCreateServiceCmd
				if strings.HasPrefix(name, "delete") {
					newCmd = newTestDeleteServiceCmd
				}
				_, err := runTestCommand(newCmd, args...)
				require.ErrorContains(t, err, "--change-set needs a file path")
			})
		}
	})

	t.Run("--ref without --change-set is refused", func(t *testing.T) {
		_, err := runTestCommand(newCreateServiceCmd, "web", "--ref", "svc")
		require.ErrorContains(t, err, "--ref applies only with --change-set")
	})

	t.Run("--output-json prints the change added", func(t *testing.T) {
		req := require.New(t)
		path := filepath.Join(t.TempDir(), "changes.json")

		out, err := runTestCommand(newCreateServiceCmd, "web", "-j", "--change-set", path)

		req.NoError(err)
		printed := &changeSetChange{}
		req.NoError(json.Unmarshal([]byte(out), printed))
		req.Equal("service-web", printed.ReferenceId)
	})

	t.Run("an enrollment JWT can't be written for a create in a change set", func(t *testing.T) {
		for name, newCmd := range map[string]func(io.Writer, io.Writer) *cobra.Command{
			"identity":    newCreateIdentityCmd,
			"edge router": NewCreateEdgeRouterCmd,
		} {
			t.Run(name, func(t *testing.T) {
				req := require.New(t)
				path := filepath.Join(t.TempDir(), "changes.json")
				jwtPath := filepath.Join(t.TempDir(), "x.jwt")

				_, err := runTestCommand(newCmd, "x", "--jwt-output-file", jwtPath, "--change-set", path)

				req.ErrorContains(err, "--jwt-output-file can't be used with --change-set")
				req.NoFileExists(path)
			})
		}
	})
}

// runTestCommand runs the command newCmd builds with args, returning what it wrote to its output.
func runTestCommand(newCmd func(io.Writer, io.Writer) *cobra.Command, args ...string) (string, error) {
	out := &bytes.Buffer{}
	cmd := newCmd(out, io.Discard)
	cmd.SetArgs(args)
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	err := cmd.Execute()
	return out.String(), err
}

func newTestDeleteServiceCmd(out io.Writer, errOut io.Writer) *cobra.Command {
	return newDeleteCmdForEntityType("service", &deleteOptions{
		Options: &api.Options{CommonOptions: common.CommonOptions{Out: out, Err: errOut}},
	})
}

// writeTestChangeSet writes a change set file holding changes, each a change's JSON, and returns its
// path.
func writeTestChangeSet(t *testing.T, changes ...string) string {
	t.Helper()
	raw := make([]json.RawMessage, len(changes))
	for i, change := range changes {
		raw[i] = json.RawMessage(change)
	}
	data, err := json.Marshal(map[string]any{"changes": raw})
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "changes.json")
	require.NoError(t, os.WriteFile(path, data, 0600))
	return path
}

func readTestChangeSet(t *testing.T, path string) []*changeSetChange {
	t.Helper()
	file, err := loadChangeSetFile(path)
	require.NoError(t, err)
	return file.changes
}

func testChangeBody(t *testing.T, change *changeSetChange) map[string]any {
	t.Helper()
	body := map[string]any{}
	require.NoError(t, json.Unmarshal(change.Body, &body))
	return body
}
