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

package db

import (
	"time"

	"github.com/openziti/ziti/v2/controller/storage/boltz"
)

// addExternalPostureCheckType adds the EXTERNAL posture check type, with no operating systems: a check
// type's operating systems are the platforms whose SDKs report what it needs, and no SDK reports
// anything for an EXTERNAL check. It leaves a datastore that already has the type as it is.
func (m *Migrations) addExternalPostureCheckType(step *boltz.MigrationStep) {
	if m.stores.PostureCheckType.IsEntityPresent(step.Ctx.Tx(), PostureCheckTypeExternal) {
		return
	}

	checkType := &PostureCheckType{
		BaseExtEntity: boltz.BaseExtEntity{
			Id:        PostureCheckTypeExternal,
			CreatedAt: time.Now(),
			UpdatedAt: time.Now(),
			Tags:      map[string]interface{}{},
		},
		Name:             "External Posture Check",
		OperatingSystems: []OperatingSystem{},
	}

	if err := m.stores.PostureCheckType.Create(step.Ctx, checkType); err != nil {
		step.SetError(err)
	}
}
