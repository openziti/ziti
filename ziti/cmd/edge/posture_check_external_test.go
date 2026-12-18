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
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

func TestPostureCheckExternalFlags_resolvedOutcomes(t *testing.T) {
	parse := func(args ...string) (map[string]string, error) {
		flags := newPostureCheckExternalFlags()
		cmd := &cobra.Command{}
		flags.addFlags(cmd)
		require.NoError(t, cmd.ParseFlags(args))
		return flags.resolvedOutcomes(cmd)
	}

	outcomes, err := parse("--fail-closed", "--on-no-value", "pass")
	require.NoError(t, err)
	require.Equal(t, map[string]string{
		"on-unmapped": "fail", "on-no-record": "fail", "on-stale": "fail", "on-no-value": "pass", "on-type-mismatch": "fail",
	}, outcomes, "an explicit outcome overrides --fail-closed")

	outcomes, err = parse("--on-stale", "pass")
	require.NoError(t, err)
	require.Equal(t, "pass", outcomes["on-stale"])
	require.Equal(t, "", outcomes["on-unmapped"], "an outcome with no flag and no shorthand is unset")

	_, err = parse("--fail-closed", "--fail-open")
	require.Error(t, err)

	_, err = parse("--fail-closed", "--on-stale=")
	require.ErrorContains(t, err, `--on-stale must be fail or pass, not ""`, "an explicitly empty outcome is refused, not left unset")

	_, err = parse("--on-stale", "Fail")
	require.ErrorContains(t, err, `--on-stale must be fail or pass, not "Fail"`)
}

func TestPostureCheckExternalFlags_ruleValue(t *testing.T) {
	flags := newPostureCheckExternalFlags()
	flags.rule = `{"path":"/id","op":"eq","value":9007199254740993}`
	value, err := flags.ruleValue()
	require.NoError(t, err)
	require.Equal(t, json.Number("9007199254740993"), value.(map[string]any)["value"], "numbers keep their digits")

	path := filepath.Join(t.TempDir(), "rule.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"path":"/a","op":"exists"}`), 0600))
	flags.rule = "@" + path
	value, err = flags.ruleValue()
	require.NoError(t, err)
	require.Equal(t, "exists", value.(map[string]any)["op"])

	flags.rule = `{"path":"/a","op":"exists"} {}`
	_, err = flags.ruleValue()
	require.Error(t, err)

	flags.rule = `null`
	_, err = flags.ruleValue()
	require.ErrorContains(t, err, "the rule must be a JSON object, not null", "a null rule would be dropped from a patch")
}

func TestUpdatePostureCheckExternalRefusesAnEmptyName(t *testing.T) {
	// An empty config dir keeps a regression from reaching the controller in a developer's CLI login.
	t.Setenv("ZITI_CONFIG_DIR", t.TempDir())
	var out, errOut bytes.Buffer
	cmd := newUpdatePostureCheckExternalCmd(&out, &errOut)
	cmd.SetArgs([]string{"check1", "--name", ""})
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	require.ErrorContains(t, cmd.Execute(), "--name must not be empty", "an empty name would be dropped from the patch")
}
