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
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

func writeMappingsFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "mappings")
	require.NoError(t, os.WriteFile(path, []byte(content), 0600))
	return path
}

func TestPostureProviderFlags_config(t *testing.T) {
	const configJson = `{"pageSize": 9007199254740993, "ratio": 1.5, "nested": {"ids": [9007199254740995]}}`

	inputs := map[string]*postureProviderFlags{
		"config-json": {configJson: configJson},
		"config-file": {configFile: writeMappingsFile(t, configJson)},
	}
	for name, flags := range inputs {
		t.Run(name+" keeps numbers exact", func(t *testing.T) {
			req := require.New(t)
			config, err := flags.config()
			req.NoError(err)

			body, err := json.Marshal(config)
			req.NoError(err)
			req.JSONEq(configJson, string(body))
			req.Contains(string(body), "9007199254740993")
			req.Contains(string(body), "9007199254740995")
		})
	}

	t.Run("no config given", func(t *testing.T) {
		config, err := (&postureProviderFlags{}).config()
		require.NoError(t, err)
		require.Nil(t, config)
	})

	t.Run("invalid input is refused", func(t *testing.T) {
		for _, input := range []string{`[1, 2]`, `"text"`, `{"a": 1} junk`, `{"a": 1} {"b": 2}`, `{"a":`} {
			_, err := (&postureProviderFlags{configJson: input}).config()
			require.Error(t, err, input)
		}

		_, err := (&postureProviderFlags{configJson: `{}`, configFile: "f"}).config()
		require.ErrorContains(t, err, "only one of")
	})
}

func TestUpdatePostureProviderRefusesEmptyValues(t *testing.T) {
	// An empty config dir keeps a regression from reaching the controller in a developer's CLI login.
	t.Setenv("ZITI_CONFIG_DIR", t.TempDir())

	cases := map[string]string{
		"--type=":            "--type must not be empty",
		"--enforcement=":     "--enforcement must not be empty",
		"--poll-mode=":       "--poll-mode must not be empty",
		"--source=":          "--source must not be empty",
		"--config-json=":     "adapter config must be a JSON object, not empty or null",
		"--config-json=null": "adapter config must be a JSON object, not empty or null",
	}
	for arg, expected := range cases {
		t.Run(arg, func(t *testing.T) {
			var out, errOut bytes.Buffer
			cmd := newUpdatePostureProviderCmd(&out, &errOut)
			cmd.SetArgs([]string{"provider1", arg})
			cmd.SetOut(&out)
			cmd.SetErr(&errOut)
			require.ErrorContains(t, cmd.Execute(), expected, "an empty value would be dropped from the patch")
		})
	}

	t.Run("a value that isn't empty gets past the check", func(t *testing.T) {
		var out, errOut bytes.Buffer
		cmd := newUpdatePostureProviderCmd(&out, &errOut)
		cmd.SetArgs([]string{"provider1", "--enforcement=enforce", `--config-json={}`})
		cmd.SetOut(&out)
		cmd.SetErr(&errOut)
		err := cmd.Execute()
		require.Error(t, err, "the empty CLI config has no login to send the update with")
		require.NotContains(t, err.Error(), "must not be empty")
		require.NotContains(t, err.Error(), "not empty or null")
	})
}

func TestPostureProviderConfigFlagsAreExclusive(t *testing.T) {
	// An empty config dir keeps a regression from reaching the controller in a developer's CLI login.
	t.Setenv("ZITI_CONFIG_DIR", t.TempDir())
	configFile := writeMappingsFile(t, `{"pageSize": 100}`)

	commands := map[string]func(io.Writer, io.Writer) *cobra.Command{
		"create": newCreatePostureProviderCmd,
		"update": newUpdatePostureProviderCmd,
	}
	for name, newCmd := range commands {
		t.Run(name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			cmd := newCmd(&out, &errOut)
			cmd.SetArgs([]string{"provider1", "--config-json=", "--config-file=" + configFile})
			cmd.SetOut(&out)
			cmd.SetErr(&errOut)
			err := cmd.Execute()
			require.ErrorContains(t, err, "config-json", "an empty --config-json given beside --config-file is refused, not ignored")
			require.ErrorContains(t, err, "config-file")
		})
	}
}

func TestReadPostureProviderMappings(t *testing.T) {
	req := require.New(t)

	mappings, err := readPostureProviderMappings(writeMappingsFile(t, "identityId,externalId\nid1,agent-1\n id2 ,agent-2\n\n"), false)
	req.NoError(err)
	req.Len(mappings, 2)
	req.Equal("id1", *mappings[0].IdentityID)
	req.Equal("agent-1", *mappings[0].ExternalID)
	req.Equal("id2", *mappings[1].IdentityID)

	mappings, err = readPostureProviderMappings(writeMappingsFile(t, `[{"identityId":"id1","externalId":"agent-1"}]`), false)
	req.NoError(err)
	req.Len(mappings, 1)
	req.Equal("agent-1", *mappings[0].ExternalID)

	mappings, err = readPostureProviderMappings(writeMappingsFile(t, "id1\nid2\n"), true)
	req.NoError(err)
	req.Len(mappings, 2)

	_, err = readPostureProviderMappings(writeMappingsFile(t, "id1\n"), false)
	req.ErrorContains(err, "wrong number of fields")

	_, err = readPostureProviderMappings(writeMappingsFile(t, ",agent-1\n"), false)
	req.ErrorContains(err, "has no identity id")

	// a comma inside a quoted external id is part of the value
	mappings, err = readPostureProviderMappings(writeMappingsFile(t, "id1,\"ACME, Inc\"\n"), false)
	req.NoError(err)
	req.Equal("ACME, Inc", *mappings[0].ExternalID)

	// an extra column is refused rather than dropped, naming the line
	_, err = readPostureProviderMappings(writeMappingsFile(t, "identityId,externalId\nid1,device-a\nid2,ACME,Inc\n"), false)
	req.ErrorContains(err, "line 3")
	req.ErrorContains(err, "wrong number of fields")

	// remove takes an id-only file or a set file, but nothing wider
	mappings, err = readPostureProviderMappings(writeMappingsFile(t, "identityId,externalId\nid1,device-a\n"), true)
	req.NoError(err)
	req.Equal("id1", *mappings[0].IdentityID)

	_, err = readPostureProviderMappings(writeMappingsFile(t, "id1,device-a,device-b\n"), true)
	req.ErrorContains(err, "has 3 columns")

	// a header-only file is an empty set, which --set sends as [] to clear the mappings
	mappings, err = readPostureProviderMappings(writeMappingsFile(t, "identityId,externalId\n"), false)
	req.NoError(err)
	req.NotNil(mappings)
	req.Empty(mappings)

	_, err = readPostureProviderMappings(writeMappingsFile(t, ""), false)
	req.ErrorContains(err, "is empty")

	_, err = readPostureProviderMappings(writeMappingsFile(t, " \n\t\n"), true)
	req.ErrorContains(err, "is empty")

	_, err = readPostureProviderMappings(writeMappingsFile(t, "id1\nid2,device-b\n"), true)
	req.ErrorContains(err, "line 2")

	_, err = readPostureProviderMappings(writeMappingsFile(t, `[null]`), false)
	req.ErrorContains(err, "entry 1 in")
	req.ErrorContains(err, "is null")

	_, err = readPostureProviderMappings(writeMappingsFile(t, `[{"identityId":"id1","externalId":"agent-1"}, null]`), true)
	req.ErrorContains(err, "entry 2 in")
	req.ErrorContains(err, "is null")
}
