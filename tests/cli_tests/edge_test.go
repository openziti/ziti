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
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func (s *cliTestState) edgeTests(t *testing.T) {
	test(t, "edge create, update and delete", s.edgeCreateUpdateDelete)
	test(t, "network settings list", s.networkSettingsList)
	test(t, "network settings update, show and delete", s.networkSettingsUpdateShowDelete)
	test(t, "network settings batch update", s.networkSettingsBatchUpdate)
	test(t, "network settings rejections", s.networkSettingsRejections)
	test(t, "e2ee modes list", s.e2eeModesList)
	test(t, "e2ee modes create, update and delete", s.e2eeModesCreateUpdateDelete)
	test(t, "e2ee modes delete of an allowed mode", s.e2eeModesDeleteAllowed)
	test(t, "e2ee modes rejections", s.e2eeModesRejections)
}

// e2eeModesList lists the E2EE modes as a table and as JSON, under each name the command accepts.
func (s *cliTestState) e2eeModesList(t *testing.T) {
	out, err := s.runCLI("list e2ee-modes")
	require.NoError(t, err, out)
	require.Contains(t, out, "tls13")
	require.Contains(t, out, "libsodium")

	out, err = s.runCLI("list e2ee-mode -j")
	require.NoError(t, err, out)
	require.Contains(t, out, `"builtIn": true`)
	require.Contains(t, out, "libsodium")
}

// e2eeModesCreateUpdateDelete creates a custom E2EE mode, changes its description by name, reads
// it back, and deletes it.
func (s *cliTestState) e2eeModesCreateUpdateDelete(t *testing.T) {
	name := "cli-mode-" + uuid.NewString()[:8]
	filter := `name="` + name + `"`

	out, err := s.runCLI("create e2ee-mode " + name + " --description first --tags owner=cli")
	require.NoError(t, err, out)

	out, err = s.runCLI("list e2ee-modes " + filter + " -j")
	require.NoError(t, err, out)
	require.Contains(t, out, `"description": "first"`)
	require.Contains(t, out, `"builtIn": false`)
	require.Contains(t, out, `"owner": "cli"`)

	out, err = s.runCLI("update e2ee-mode " + name + " -d second")
	require.NoError(t, err, out)

	out, err = s.runCLI("list e2ee-modes " + filter + " -j")
	require.NoError(t, err, out)
	require.Contains(t, out, `"description": "second"`)
	require.Contains(t, out, `"owner": "cli"`, "an update that names no tags keeps the stored tags")

	out, err = s.runCLI("update e2ee-mode " + name + " --tags owner=other")
	require.NoError(t, err, out)

	out, err = s.runCLI("list e2ee-modes " + filter + " -j")
	require.NoError(t, err, out)
	require.Contains(t, out, `"owner": "other"`)
	require.Contains(t, out, `"description": "second"`, "an update that names no description keeps the stored description")

	out, err = s.runCLI("delete e2ee-mode " + name)
	require.NoError(t, err, out)
	require.Contains(t, out, "OK")

	out, err = s.runCLI("list e2ee-modes " + filter + " -j")
	require.NoError(t, err, out)
	require.NotContains(t, out, name, "a deleted mode is not listed")
}

// e2eeModesDeleteAllowed allows a custom E2EE mode, then deletes it. A delete of the only allowed
// mode is refused. A delete of one of several removes its name from e2ee.allowedModes.
func (s *cliTestState) e2eeModesDeleteAllowed(t *testing.T) {
	name := "cli-mode-" + uuid.NewString()[:8]

	out, err := s.runCLI("create e2ee-mode " + name)
	require.NoError(t, err, out)
	out, err = s.runCLI("update ns e2ee.allowedModes " + name)
	require.NoError(t, err, out)

	out, err = s.runCLI("delete e2ee-mode " + name)
	require.Error(t, err, "a delete of the only allowed mode is refused: %s", out)

	out, err = s.runCLI("edge show ns e2ee.allowedModes")
	require.NoError(t, err, out)
	require.JSONEq(t, `["`+name+`"]`, out, "a refused delete leaves the allowed modes as they were")

	out, err = s.runCLI("update ns e2ee.allowedModes libsodium," + name + ",tls13")
	require.NoError(t, err, out)

	out, err = s.runCLI("delete e2ee-mode " + name)
	require.NoError(t, err, out)
	require.Contains(t, out, "OK")

	out, err = s.runCLI("edge show ns e2ee.allowedModes")
	require.NoError(t, err, out)
	require.JSONEq(t, `["libsodium","tls13"]`, out, "the other names keep their order")

	out, err = s.runCLI("update ns e2ee.allowedModes " + name + ",tls13")
	require.Error(t, err, "the name of a deleted mode is refused: %s", out)

	out, err = s.runCLI("delete ns e2ee.allowedModes")
	require.NoError(t, err, out)
}

// e2eeModesRejections runs the E2EE mode commands the CLI or the controller refuses.
func (s *cliTestState) e2eeModesRejections(t *testing.T) {
	name := "cli-mode-" + uuid.NewString()[:8]

	out, err := s.runCLI("create e2ee-mode legacy")
	require.Error(t, err, "the reserved name legacy is refused: %s", out)

	out, err = s.runCLI("create e2ee-mode Not_A_Mode")
	require.Error(t, err, "a name outside a-z, 0-9, and '-' is refused: %s", out)

	out, err = s.runCLI("create e2ee-mode tls13")
	require.Error(t, err, "the name of a built-in mode is refused: %s", out)

	out, err = s.runCLI("create e2ee-mode")
	require.Error(t, err, "a create with no name is refused: %s", out)

	out, err = s.runCLI("update e2ee-mode tls13 -d changed")
	require.Error(t, err, "an update of a built-in mode is refused: %s", out)

	out, err = s.runCLI("delete e2ee-mode libsodium")
	require.Error(t, err, "a delete of a built-in mode is refused: %s", out)

	out, err = s.runCLI("list e2ee-modes")
	require.NoError(t, err, out)
	require.Contains(t, out, "libsodium", "a refused delete leaves the built-in mode in place")

	out, err = s.runCLI("create e2ee-mode " + name)
	require.NoError(t, err, out)

	out, err = s.runCLI("update e2ee-mode " + name)
	require.Error(t, err, "an update that names no change is refused: %s", out)

	out, err = s.runCLI("delete e2ee-mode " + name)
	require.NoError(t, err, out)
}

// networkSettingsList lists the Network Settings as a table and as JSON.
func (s *cliTestState) networkSettingsList(t *testing.T) {
	out, err := s.runCLI("list network-settings")
	require.NoError(t, err, out)
	require.Contains(t, out, "e2ee.allowedModes")
	require.Contains(t, out, "e2ee.allowLegacy")

	out, err = s.runCLI("list ns -j")
	require.NoError(t, err, out)
	require.Contains(t, out, "e2ee.allowedModes")
	require.Contains(t, out, "supported")
}

// networkSettingsUpdateShowDelete stores a value for each Network Setting, reads each back, then
// deletes both and reads the defaults.
func (s *cliTestState) networkSettingsUpdateShowDelete(t *testing.T) {
	out, err := s.runCLI("update ns e2ee.allowLegacy false")
	require.NoError(t, err, out)
	out, err = s.runCLI("update network-setting e2ee.allowedModes libsodium,tls13")
	require.NoError(t, err, out)

	out, err = s.runCLI("edge show ns e2ee.allowLegacy")
	require.NoError(t, err, out)
	require.JSONEq(t, `false`, out)
	out, err = s.runCLI("edge show network-setting e2ee.allowedModes")
	require.NoError(t, err, out)
	require.JSONEq(t, `["libsodium","tls13"]`, out, "a list keeps the order it was given in")

	out, err = s.runCLI("delete ns e2ee.allowLegacy e2ee.allowedModes")
	require.NoError(t, err, out)

	out, err = s.runCLI("edge show ns e2ee.allowLegacy")
	require.NoError(t, err, out)
	require.JSONEq(t, `true`, out, "a deleted path returns to its default")
	out, err = s.runCLI("edge show ns e2ee.allowedModes")
	require.NoError(t, err, out)
	require.JSONEq(t, `["tls13","libsodium"]`, out, "a deleted path returns to its default")
}

// networkSettingsBatchUpdate stores several Network Settings in one change, first from --set
// pairs and then from a JSON file.
func (s *cliTestState) networkSettingsBatchUpdate(t *testing.T) {
	settingsFile := filepath.Join(t.TempDir(), "settings.json")
	require.NoError(t, os.WriteFile(settingsFile, []byte(`{"e2ee.allowLegacy":true,"e2ee.allowedModes":["libsodium"]}`), 0600))

	out, err := s.runCLI("update ns --set e2ee.allowLegacy=false --set e2ee.allowedModes=tls13")
	require.NoError(t, err, out)

	out, err = s.runCLI("edge show ns e2ee.allowLegacy")
	require.NoError(t, err, out)
	require.JSONEq(t, `false`, out)
	out, err = s.runCLI("edge show ns e2ee.allowedModes")
	require.NoError(t, err, out)
	require.JSONEq(t, `["tls13"]`, out)

	out, err = s.runCLI("update ns --file " + settingsFile)
	require.NoError(t, err, out)

	out, err = s.runCLI("edge show ns e2ee.allowLegacy")
	require.NoError(t, err, out)
	require.JSONEq(t, `true`, out)
	out, err = s.runCLI("edge show ns e2ee.allowedModes")
	require.NoError(t, err, out)
	require.JSONEq(t, `["libsodium"]`, out)

	out, err = s.runCLI("delete ns e2ee.allowLegacy e2ee.allowedModes")
	require.NoError(t, err, out)
}

// networkSettingsRejections runs the updates the controller refuses, and checks that a refused
// batch stores none of its values.
func (s *cliTestState) networkSettingsRejections(t *testing.T) {
	out, err := s.runCLI("update ns e2ee.allowedModes bogus")
	require.Error(t, err, "a mode the controller does not know is refused: %s", out)

	out, err = s.runCLI("update ns e2ee.allowedModes tls13,tls13")
	require.Error(t, err, "a list holding a value twice is refused: %s", out)

	out, err = s.runCLI("update ns no.such.path true")
	require.Error(t, err, "a path that is not a Network Setting is refused: %s", out)

	out, err = s.runCLI("edge show ns no.such.path")
	require.Error(t, err, "a path that is not a Network Setting is not found: %s", out)

	out, err = s.runCLI("update ns --set e2ee.allowLegacy=false --set e2ee.allowedModes=bogus")
	require.Error(t, err, "a batch holding one refused value is refused: %s", out)

	out, err = s.runCLI("edge show ns e2ee.allowLegacy")
	require.NoError(t, err, out)
	require.JSONEq(t, `true`, out, "a refused batch stores none of its values")
}

// edgeCreateUpdateDelete runs the REST based edge commands, which each pass of the suite reaches the
// controller through differently. The name is unique because every pass uses the same controller.
func (s *cliTestState) edgeCreateUpdateDelete(t *testing.T) {
	name := "cli-edge-" + uuid.NewString()[:8]
	jwtFile := filepath.Join(t.TempDir(), name+".jwt")

	out, err := s.runCLI("edge create identity " + name + " -o " + jwtFile)
	require.NoError(t, err, out)
	require.FileExists(t, jwtFile, "writing the JWT reads the new identity back")

	out, err = s.runCLI("edge update identity " + name + " --role-attributes cli-edge")
	require.NoError(t, err, out)

	out, err = s.runCLI("edge delete identity " + name)
	require.NoError(t, err, out)
	require.Contains(t, out, "OK")
}
