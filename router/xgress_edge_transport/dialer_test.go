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

package xgress_edge_transport

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func Test_CircuitServiceId(t *testing.T) {
	t.Run("returns the serviceId tag", func(t *testing.T) {
		req := require.New(t)
		tags := map[string]string{"serviceId": "service-1", "clientId": "client-1"}

		serviceId := circuitServiceId(tags)

		req.Equal("service-1", serviceId)
	})

	t.Run("returns the service id of a serviceId tag with a terminator instance id", func(t *testing.T) {
		req := require.New(t)
		tags := map[string]string{"serviceId": "instance-1@service-1"}

		serviceId := circuitServiceId(tags)

		req.Equal("service-1", serviceId)
	})

	t.Run("returns an empty service id when the circuit does not have the serviceId tag", func(t *testing.T) {
		req := require.New(t)
		tags := map[string]string{"clientId": "client-1"}

		serviceId := circuitServiceId(tags)

		req.Empty(serviceId)
	})
}
