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

package model

import (
	"time"

	"github.com/openziti/ziti/v2/controller/db"
	"github.com/openziti/ziti/v2/controller/models"
	"github.com/openziti/ziti/v2/controller/storage/boltz"
	"go.etcd.io/bbolt"
)

// PostureProvider is an external system, such as an EDR or MDM, that posture checks can consult.
// Assignee and the fields after it are system-managed: create and update leave them alone, and
// only the posture provider commands and enable/disable change them.
type PostureProvider struct {
	models.BaseEntity
	Name                string
	Type                string
	Enabled             bool
	Enforcement         string
	Endpoint            string
	CredentialRef       string
	PollIntervalSeconds int64
	PollMode            string
	Source              string
	KeepPaths           []string
	Config              map[string]interface{}

	Assignee        string
	Generation      uint32
	AssignedAt      *time.Time
	GenerationFloor uint32
	GenerationEnds  []db.PostureProviderGenerationEnd
}

// PostureProviderMapping maps an identity to its device key at a posture provider.
type PostureProviderMapping struct {
	IdentityId string
	ExternalId string
}

func (entity *PostureProvider) toBoltEntity() *db.PostureProvider {
	return &db.PostureProvider{
		BaseExtEntity:       *boltz.NewExtEntity(entity.Id, entity.Tags),
		Name:                entity.Name,
		Type:                entity.Type,
		Enabled:             entity.Enabled,
		Enforcement:         entity.Enforcement,
		Endpoint:            entity.Endpoint,
		CredentialRef:       entity.CredentialRef,
		PollIntervalSeconds: entity.PollIntervalSeconds,
		PollMode:            entity.PollMode,
		Source:              entity.Source,
		KeepPaths:           entity.KeepPaths,
		Config:              entity.Config,
		Assignee:            entity.Assignee,
		Generation:          entity.Generation,
		AssignedAt:          entity.AssignedAt,
		GenerationFloor:     entity.GenerationFloor,
		GenerationEnds:      entity.GenerationEnds,
	}
}

func (entity *PostureProvider) toBoltEntityForCreate(*bbolt.Tx, Env) (*db.PostureProvider, error) {
	return entity.toBoltEntity(), nil
}

func (entity *PostureProvider) toBoltEntityForUpdate(*bbolt.Tx, Env, boltz.FieldChecker) (*db.PostureProvider, error) {
	return entity.toBoltEntity(), nil
}

func (entity *PostureProvider) fillFrom(_ Env, _ *bbolt.Tx, boltEntity *db.PostureProvider) error {
	entity.FillCommon(boltEntity)
	entity.Name = boltEntity.Name
	entity.Type = boltEntity.Type
	entity.Enabled = boltEntity.Enabled
	entity.Enforcement = boltEntity.Enforcement
	entity.Endpoint = boltEntity.Endpoint
	entity.CredentialRef = boltEntity.CredentialRef
	entity.PollIntervalSeconds = boltEntity.PollIntervalSeconds
	entity.PollMode = boltEntity.PollMode
	entity.Source = boltEntity.Source
	entity.KeepPaths = boltEntity.KeepPaths
	entity.Config = boltEntity.Config
	entity.Assignee = boltEntity.Assignee
	entity.Generation = boltEntity.Generation
	entity.AssignedAt = boltEntity.AssignedAt
	entity.GenerationFloor = boltEntity.GenerationFloor
	entity.GenerationEnds = boltEntity.GenerationEnds
	return nil
}
