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

package config

import (
	"testing"
	"time"

	"github.com/openziti/ziti/v2/controller/api"
	"github.com/openziti/ziti/v2/controller/command"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v2"
)

func parseChangeSetsBlock(t *testing.T, yamlText string) (command.ChangeSetConfig, error) {
	t.Helper()
	cfgmap := map[interface{}]interface{}{}
	require.NoError(t, yaml.Unmarshal([]byte(yamlText), &cfgmap))

	cfg := command.ChangeSetConfig{
		MaxBodySize:  api.MaxRequestBodySize,
		ApplyTimeout: DefaultChangeSetApplyTimeout,
		IdleTimeout:  DefaultChangeSetIdleTimeout,
	}
	err := loadChangeSetsConfig(&cfg, cfgmap["changeSets"])
	return cfg, err
}

func Test_loadChangeSetsConfig(t *testing.T) {
	t.Run("an empty block keeps the defaults", func(t *testing.T) {
		req := require.New(t)
		cfg, err := parseChangeSetsBlock(t, "changeSets: {}\n")
		req.NoError(err)
		req.Equal(uint32(0), cfg.MaxChanges)
		req.Equal(int64(api.MaxRequestBodySize), cfg.MaxBodySize)
		req.Equal(DefaultChangeSetApplyTimeout, cfg.ApplyTimeout)
		req.Equal(DefaultChangeSetIdleTimeout, cfg.IdleTimeout)
	})

	t.Run("each key sets its field", func(t *testing.T) {
		req := require.New(t)
		cfg, err := parseChangeSetsBlock(t, "changeSets:\n  maxChanges: 50\n  maxBodySize: 2048\n  applyTimeout: 30s\n  idleTimeout: 2m\n")
		req.NoError(err)
		req.Equal(uint32(50), cfg.MaxChanges)
		req.Equal(int64(2048), cfg.MaxBodySize)
		req.Equal(30*time.Second, cfg.ApplyTimeout)
		req.Equal(2*time.Minute, cfg.IdleTimeout)
	})

	t.Run("invalid values are rejected", func(t *testing.T) {
		req := require.New(t)
		for _, text := range []string{
			"changeSets: 5\n",
			"changeSets:\n  maxChanges: -1\n",
			"changeSets:\n  maxChanges: many\n",
			"changeSets:\n  maxBodySize: 0\n",
			"changeSets:\n  applyTimeout: soon\n",
			"changeSets:\n  applyTimeout: 0s\n",
			"changeSets:\n  idleTimeout: soon\n",
			"changeSets:\n  idleTimeout: -1s\n",
		} {
			_, err := parseChangeSetsBlock(t, text)
			req.Error(err, "expected %q to be rejected", text)
		}
	})
}
