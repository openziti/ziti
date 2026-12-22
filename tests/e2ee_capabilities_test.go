//go:build apitests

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

package tests

import (
	"testing"

	"github.com/openziti/edge-api/rest_model"
)

func Test_E2EE_ControllerCapability(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Teardown()
	ctx.StartServer()

	t.Run("the client version endpoint lists E2EE for a caller that is not authenticated", func(t *testing.T) {
		ctx.NextTest(t)
		clientApi := ctx.NewEdgeClientApi(nil)

		version, err := clientApi.GetVersion()

		ctx.Req.NoError(err)
		ctx.Req.Contains(version.Capabilities, string(rest_model.CapabilitiesE2EE), "an SDK reads the E2EE capability before it authenticates")
	})

	t.Run("the client version endpoint lists the controller's trust domain first for a caller that is not authenticated", func(t *testing.T) {
		ctx.NextTest(t)
		clientApi := ctx.NewEdgeClientApi(nil)

		version, err := clientApi.GetVersion()

		ctx.Req.NoError(err)
		ctx.Req.NotEmpty(version.TrustDomains, "a controller that lists E2EE publishes at least its own trust domain")
		ctx.Req.Equal(ctx.ControllerConfig.SpiffeIdTrustDomain.Hostname(), version.TrustDomains[0])
	})

	t.Run("the management version endpoint lists the controller's trust domain first", func(t *testing.T) {
		ctx.NextTest(t)
		mgmtClient := ctx.NewEdgeManagementApi(nil)

		version, err := mgmtClient.GetVersion()

		ctx.Req.NoError(err)
		ctx.Req.NotEmpty(version.TrustDomains)
		ctx.Req.Equal(ctx.ControllerConfig.SpiffeIdTrustDomain.Hostname(), version.TrustDomains[0])
	})

	t.Run("the management version endpoint lists E2EE", func(t *testing.T) {
		ctx.NextTest(t)
		mgmtClient := ctx.NewEdgeManagementApi(nil)

		version, err := mgmtClient.GetVersion()

		ctx.Req.NoError(err)
		ctx.Req.Contains(version.Capabilities, string(rest_model.CapabilitiesE2EE))
	})

	t.Run("enumerated-capabilities lists E2EE", func(t *testing.T) {
		ctx.NextTest(t)
		mgmtClient := ctx.NewEdgeManagementApi(nil)

		enumerated, err := mgmtClient.ListEnumeratedCapabilities()

		ctx.Req.NoError(err)
		ctx.Req.Contains(enumerated, rest_model.CapabilitiesE2EE)
	})
}
