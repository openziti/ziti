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

package database

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/openziti/ziti/v2/controller/command"
	"github.com/openziti/ziti/v2/controller/db"
	"github.com/stretchr/testify/require"
)

// TestReadEdgeDbVersion verifies that reading a datastore's version and applied migrations leaves the
// file as it was, and that a missing file is an error rather than a new datastore.
func TestReadEdgeDbVersion(t *testing.T) {
	t.Run("leaves the datastore unchanged", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "ctrl.db")
		boltDb, err := db.Open(path)
		require.NoError(t, err)
		_, err = db.InitStores(boltDb, command.NoOpRateLimiter{}, nil)
		require.NoError(t, err)
		require.NoError(t, boltDb.Close())
		before, err := os.ReadFile(path)
		require.NoError(t, err)

		version, applied, err := readEdgeDbVersion(path)

		require.NoError(t, err)
		require.Equal(t, db.NamedMigrationsDbVersion, version)
		require.NotEmpty(t, applied, "an initialized datastore records its migrations")
		after, err := os.ReadFile(path)
		require.NoError(t, err)
		require.Equal(t, before, after, "reading the version should not write to the datastore")
	})

	t.Run("fails on a missing file without creating it", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "missing.db")

		_, _, err := readEdgeDbVersion(path)

		require.Error(t, err)
		_, statErr := os.Stat(path)
		require.ErrorIs(t, statErr, os.ErrNotExist, "a missing datastore should not be created")
	})
}

// The settable range is the numbered versions a controller with named migrations converts from without
// re-running a numbered migration.
func TestCheckSettableDbVersion(t *testing.T) {
	tests := []struct {
		version int
		valid   bool
	}{
		{version: 0, valid: false},
		{version: db.LegacyDbVersion - 1, valid: false},
		{version: db.LegacyDbVersion, valid: true},
		{version: db.MaxLegacyDbVersion, valid: true},
		{version: db.MaxLegacyDbVersion + 1, valid: false},
		{version: db.NamedMigrationsDbVersion, valid: false},
	}

	for _, tc := range tests {
		t.Run(fmt.Sprintf("version %d", tc.version), func(t *testing.T) {
			err := checkSettableDbVersion(tc.version)

			if tc.valid {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, "outside the settable range")
			}
		})
	}
}
