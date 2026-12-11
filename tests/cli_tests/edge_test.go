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
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func (s *cliTestState) edgeTests(t *testing.T) {
	test(t, "edge create, update and delete", s.edgeCreateUpdateDelete)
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
