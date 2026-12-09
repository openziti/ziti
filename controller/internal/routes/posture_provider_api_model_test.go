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

package routes

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestConfigFromRestNarrowsNumbers(t *testing.T) {
	req := require.New(t)

	config, err := configFromRest(map[string]interface{}{
		"pageSize": json.Number("100"),
		"ratio":    json.Number("1.5"),
		"nested":   []interface{}{map[string]interface{}{"id": json.Number("7")}},
	})
	req.NoError(err)
	req.Equal(int64(100), config["pageSize"])
	req.Equal(1.5, config["ratio"])
	req.Equal(int64(7), config["nested"].([]interface{})[0].(map[string]interface{})["id"])
}
