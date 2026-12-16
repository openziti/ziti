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
	"testing"
	"time"

	"github.com/openziti/edge-api/rest_model"
	"github.com/openziti/ziti/v2/controller/model"
	"github.com/stretchr/testify/require"
)

func TestMapPostureDataFailedSessionRequestLeavesOutExternalChecks(t *testing.T) {
	req := require.New(t)

	failures := []*model.PostureSessionRequestFailure{{
		When:        time.Now(),
		ServiceId:   "service1",
		ServiceName: "service one",
		SessionType: "Dial",
		PolicyFailures: []*model.PosturePolicyFailure{{
			PolicyId:   "policy1",
			PolicyName: "policy one",
			Checks: []*model.PostureCheckFailure{
				{
					PostureCheckId:   "external1",
					PostureCheckName: "not jailbroken",
					PostureCheckType: string(rest_model.PostureCheckTypeEXTERNAL),
				},
				{
					PostureCheckId:   "os1",
					PostureCheckName: "windows",
					PostureCheckType: string(rest_model.PostureCheckTypeOS),
					PostureCheckFailureValues: &model.PostureCheckFailureValuesOperatingSystem{
						ActualValue: model.PostureResponseOs{Type: "linux", Version: "6.1"},
					},
				},
			},
		}},
		ApiSessionId: "apiSession1",
	}}

	mapped := MapPostureDataFailedSessionRequestToRestModel(failures)

	req.Len(mapped, 1)
	req.Len(mapped[0].PolicyFailures, 1)
	checks := mapped[0].PolicyFailures[0].Checks()
	req.Len(checks, 1, "the EXTERNAL failure is left out and the OS failure after it is kept")
	req.Equal("os1", *checks[0].PostureCheckID())
}
