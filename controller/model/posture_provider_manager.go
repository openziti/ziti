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
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/michaelquigley/pfxlog"
	"github.com/openziti/foundation/v2/errorz"
	"github.com/openziti/ziti/v2/common/pb/cmd_pb"
	"github.com/openziti/ziti/v2/common/pb/edge_cmd_pb"
	"github.com/openziti/ziti/v2/controller/apierror"
	"github.com/openziti/ziti/v2/controller/change"
	"github.com/openziti/ziti/v2/controller/command"
	"github.com/openziti/ziti/v2/controller/db"
	"github.com/openziti/ziti/v2/controller/fields"
	"github.com/openziti/ziti/v2/controller/models"
	"github.com/openziti/ziti/v2/controller/storage/boltz"
	"go.etcd.io/bbolt"
	"google.golang.org/protobuf/proto"
)

// PostureProviderMaxMappingsPerCommand bounds the entries in one identity mapping change, since each
// change is one raft entry applied under the write lock.
const PostureProviderMaxMappingsPerCommand = 10000

// PostureProviderAdapter validates the adapter-specific parts of a posture provider.
type PostureProviderAdapter interface {
	// ValidateConfig checks the provider's adapter config.
	ValidateConfig(config map[string]interface{}) error
	// ValidatePaths checks JSON pointers into the adapter's canonical record. Each path has already
	// been parsed as a JSON pointer.
	ValidatePaths(paths []string) error
}

// declaredPostureProviderAdapter accepts any config and any path. It stands in for an adapter id
// that is declared but not yet implemented.
type declaredPostureProviderAdapter struct{}

func (declaredPostureProviderAdapter) ValidateConfig(map[string]interface{}) error { return nil }
func (declaredPostureProviderAdapter) ValidatePaths([]string) error                { return nil }

var postureProviderSystemFieldChecker = NewFieldChecker(db.PostureProviderSystemFields...)

func newPostureProviderApiFieldChecker() NotFieldChecker {
	result := NotFieldChecker{}
	for _, field := range db.PostureProviderSystemFields {
		result[field] = struct{}{}
	}
	return result
}

var postureProviderApiFieldChecker = newPostureProviderApiFieldChecker()

func NewPostureProviderManager(env Env) *PostureProviderManager {
	manager := &PostureProviderManager{
		baseEntityManager: newBaseEntityManager[*PostureProvider, *db.PostureProvider](env, env.GetStores().PostureProvider),
		adapters: map[string]PostureProviderAdapter{
			"crowdstrike": declaredPostureProviderAdapter{},
		},
	}
	manager.impl = manager

	RegisterManagerDecoder[*PostureProvider](env, manager)
	RegisterCommand(env, &PostureProviderAssignmentCmd{}, &edge_cmd_pb.PostureProviderAssignmentCmd{})
	RegisterCommand(env, &PostureProviderPollerStartCmd{}, &edge_cmd_pb.PostureProviderPollerStartCmd{})
	RegisterCommand(env, &PostureProviderMappingCmd{}, &edge_cmd_pb.PostureProviderMappingCmd{})

	return manager
}

type PostureProviderManager struct {
	baseEntityManager[*PostureProvider, *db.PostureProvider]
	adapters map[string]PostureProviderAdapter
}

func (self *PostureProviderManager) NewModelEntity() *PostureProvider {
	return &PostureProvider{}
}

// GetAdapter returns the adapter registered for the given adapter id.
func (self *PostureProviderManager) GetAdapter(adapterId string) (PostureProviderAdapter, bool) {
	adapter, ok := self.adapters[adapterId]
	return adapter, ok
}

func (self *PostureProviderManager) Create(entity *PostureProvider, ctx *change.Context) error {
	if err := self.validateAdapterFields(entity.Type, entity.Config, entity.KeepPaths); err != nil {
		return err
	}
	return DispatchCreate[*PostureProvider](self, entity, ctx)
}

// ApplyCreate creates the provider with its system fields reset. It refuses a command with no timestamp.
func (self *PostureProviderManager) ApplyCreate(cmd *command.CreateEntityCommand[*PostureProvider], ctx boltz.MutateContext) error {
	if _, err := commandTimestamp(ctx); err != nil {
		return err
	}

	entity := cmd.Entity
	entity.Assignee = ""
	entity.Generation = 0
	entity.AssignedAt = nil
	entity.GenerationFloor = 0
	entity.GenerationEnds = nil
	_, err := self.createEntity(entity, ctx)
	return err
}

func (self *PostureProviderManager) Update(entity *PostureProvider, checker fields.UpdatedFields, ctx *change.Context) error {
	adapterType, config, keepPaths := entity.Type, entity.Config, entity.KeepPaths

	if checker != nil {
		typeUpdated := checker.IsUpdated(db.FieldPostureProviderType)
		configUpdated := checker.IsUpdated(db.FieldPostureProviderConfig)
		keepPathsUpdated := checker.IsUpdated(db.FieldPostureProviderKeepPaths)
		if !typeUpdated && !configUpdated && !keepPathsUpdated {
			return DispatchUpdate[*PostureProvider](self, entity, checker, ctx)
		}

		current, err := self.Read(entity.Id)
		if err != nil {
			return err
		}
		if !typeUpdated {
			adapterType = current.Type
		}
		if !configUpdated {
			config = current.Config
		}
		if !keepPathsUpdated {
			keepPaths = current.KeepPaths
		}
	}

	if err := self.validateAdapterFields(adapterType, config, keepPaths); err != nil {
		return err
	}

	return DispatchUpdate[*PostureProvider](self, entity, checker, ctx)
}

func (self *PostureProviderManager) validateAdapterFields(adapterType string, config map[string]interface{}, keepPaths []string) error {
	adapter, ok := self.GetAdapter(adapterType)
	if !ok {
		return apierror.NewBadRequestFieldError(*errorz.NewFieldError(
			fmt.Sprintf("unknown posture provider type %q", adapterType), db.FieldPostureProviderType, adapterType))
	}
	if err := adapter.ValidateConfig(config); err != nil {
		return apierror.NewBadRequestFieldError(*errorz.NewFieldError(err.Error(), db.FieldPostureProviderConfig, config))
	}
	if err := adapter.ValidatePaths(keepPaths); err != nil {
		return apierror.NewBadRequestFieldError(*errorz.NewFieldError(err.Error(), db.FieldPostureProviderKeepPaths, keepPaths))
	}
	return nil
}

// ApplyUpdate writes the API fields the command names. System-managed fields are never taken from
// the command; a change to enabled bumps the generation in the same transaction.
// ApplyUpdate updates the provider's API fields, keeping its system fields, and starts a new generation
// when enabled changes. It refuses a command with no timestamp.
func (self *PostureProviderManager) ApplyUpdate(cmd *command.UpdateEntityCommand[*PostureProvider], ctx boltz.MutateContext) error {
	t, err := commandTimestamp(ctx)
	if err != nil {
		return err
	}

	var checker boltz.FieldChecker = postureProviderApiFieldChecker
	if cmd.UpdatedFields != nil {
		checker = &AndFieldChecker{first: checker, second: cmd.UpdatedFields}
	}

	return self.GetDb().Update(ctx, func(ctx boltz.MutateContext) error {
		store := self.env.GetStores().PostureProvider
		existing, found, err := store.FindById(ctx.Tx(), cmd.Entity.Id)
		if err != nil {
			return err
		}
		if !found {
			return boltz.NewNotFoundError(store.GetSingularEntityType(), "id", cmd.Entity.Id)
		}

		boltEntity := cmd.Entity.toBoltEntity()
		copyPostureProviderSystemFields(existing, boltEntity)

		if err = self.ValidateNameOnUpdate(ctx, boltEntity, existing, checker); err != nil {
			return err
		}

		if checker.IsUpdated(db.FieldPostureProviderEnabled) && boltEntity.Enabled != existing.Enabled {
			if err = bumpPostureProviderGeneration(boltEntity, t); err != nil {
				return err
			}
			boltEntity.Assignee = ""
			boltEntity.AssignedAt = nil
			if !boltEntity.Enabled {
				boltEntity.GenerationFloor = boltEntity.Generation
			}
			checker = &OrFieldChecker{first: postureProviderSystemFieldChecker, second: checker}
		}

		return store.Update(ctx, boltEntity, checker)
	})
}

func copyPostureProviderSystemFields(from, to *db.PostureProvider) {
	to.Assignee = from.Assignee
	to.Generation = from.Generation
	to.AssignedAt = from.AssignedAt
	to.GenerationFloor = from.GenerationFloor
	to.GenerationEnds = from.GenerationEnds
}

// commandTimestamp returns the timestamp the command was encoded with. It is the same on every
// replica, so it is the only time an apply may write.
func commandTimestamp(ctx boltz.MutateContext) (time.Time, error) {
	changeCtx := change.FromContext(ctx.Context())
	if changeCtx == nil || changeCtx.Timestamp.IsZero() {
		return time.Time{}, errorz.NewUnhandled(fmt.Errorf("command has no timestamp"))
	}
	return changeCtx.Timestamp, nil
}

// bumpPostureProviderGeneration ends the provider's current generation at t and starts the next.
// Generation ends older than PostureTombstoneTTL before t are dropped.
func bumpPostureProviderGeneration(entity *db.PostureProvider, t time.Time) error {
	if entity.Generation == math.MaxUint32 {
		return errorz.NewUnhandled(fmt.Errorf("posture provider %s has exhausted its generations", entity.Id))
	}

	cutoff := t.Add(-db.PostureTombstoneTTL)
	var ends []db.PostureProviderGenerationEnd
	for _, end := range entity.GenerationEnds {
		if !end.EndedAt.Before(cutoff) {
			ends = append(ends, end)
		}
	}
	entity.GenerationEnds = append(ends, db.PostureProviderGenerationEnd{
		Generation: entity.Generation,
		EndedAt:    t,
	})
	entity.Generation++
	return nil
}

func (self *PostureProviderManager) Marshall(entity *PostureProvider) ([]byte, error) {
	tags, err := edge_cmd_pb.EncodeTags(entity.Tags)
	if err != nil {
		return nil, err
	}

	config, err := MarshalJsonMap(entity.Config)
	if err != nil {
		return nil, err
	}

	msg := &edge_cmd_pb.PostureProvider{
		Id:                  entity.Id,
		Name:                entity.Name,
		Tags:                tags,
		Type:                entity.Type,
		Enabled:             entity.Enabled,
		Enforcement:         entity.Enforcement,
		Endpoint:            entity.Endpoint,
		CredentialRef:       entity.CredentialRef,
		PollIntervalSeconds: entity.PollIntervalSeconds,
		PollMode:            entity.PollMode,
		Source:              entity.Source,
		KeepPaths:           entity.KeepPaths,
		Config:              config,
	}

	return proto.Marshal(msg)
}

func (self *PostureProviderManager) Unmarshall(bytes []byte) (*PostureProvider, error) {
	msg := &edge_cmd_pb.PostureProvider{}
	if err := proto.Unmarshal(bytes, msg); err != nil {
		return nil, err
	}

	var config map[string]interface{}
	if len(msg.Config) > 0 {
		var err error
		if config, err = UnmarshalJsonMap(msg.Config); err != nil {
			return nil, err
		}
	}

	return &PostureProvider{
		BaseEntity: models.BaseEntity{
			Id:   msg.Id,
			Tags: edge_cmd_pb.DecodeTags(msg.Tags),
		},
		Name:                msg.Name,
		Type:                msg.Type,
		Enabled:             msg.Enabled,
		Enforcement:         msg.Enforcement,
		Endpoint:            msg.Endpoint,
		CredentialRef:       msg.CredentialRef,
		PollIntervalSeconds: msg.PollIntervalSeconds,
		PollMode:            msg.PollMode,
		Source:              msg.Source,
		KeepPaths:           msg.KeepPaths,
		Config:              config,
	}, nil
}

// Assign sets the controller assigned to poll each provider. An empty controller id unassigns.
func (self *PostureProviderManager) Assign(assignments map[string]string, ctx *change.Context) error {
	return self.Dispatch(&PostureProviderAssignmentCmd{
		manager:     self,
		Assignments: assignments,
		Context:     ctx,
	})
}

// ApplyAssignment bumps the generation of each provider whose assignee changes. Entries for a
// provider that is missing or disabled are skipped.
func (self *PostureProviderManager) ApplyAssignment(cmd *PostureProviderAssignmentCmd, ctx boltz.MutateContext) error {
	t, err := commandTimestamp(ctx)
	if err != nil {
		return err
	}

	providerIds := make([]string, 0, len(cmd.Assignments))
	for providerId := range cmd.Assignments {
		providerIds = append(providerIds, providerId)
	}
	sort.Strings(providerIds)

	return self.GetDb().Update(ctx, func(ctx boltz.MutateContext) error {
		store := self.env.GetStores().PostureProvider
		for _, providerId := range providerIds {
			controllerId := cmd.Assignments[providerId]
			provider, found, err := store.FindById(ctx.Tx(), providerId)
			if err != nil {
				return err
			}
			if !found || !provider.Enabled {
				pfxlog.Logger().WithField("providerId", providerId).WithField("controllerId", controllerId).
					Info("skipping assignment of posture provider that is missing or disabled")
				continue
			}
			if provider.Assignee == controllerId {
				continue
			}
			if err = bumpPostureProviderGeneration(provider, t); err != nil {
				return err
			}
			provider.Assignee = controllerId
			if controllerId == "" {
				provider.AssignedAt = nil
			} else {
				provider.AssignedAt = &t
			}
			if err = store.Update(ctx, provider, postureProviderSystemFieldChecker); err != nil {
				return err
			}
		}
		return nil
	})
}

// StartPoller starts a new generation for a provider whose assignee can no longer prove which
// versions it has published. It is refused unless the provider is enabled and assigned, and
// controllerId is its assignee.
func (self *PostureProviderManager) StartPoller(providerId, controllerId string, ctx *change.Context) error {
	return self.Dispatch(&PostureProviderPollerStartCmd{
		manager:      self,
		ProviderId:   providerId,
		ControllerId: controllerId,
		Context:      ctx,
	})
}

func (self *PostureProviderManager) ApplyPollerStart(cmd *PostureProviderPollerStartCmd, ctx boltz.MutateContext) error {
	t, err := commandTimestamp(ctx)
	if err != nil {
		return err
	}

	return self.GetDb().Update(ctx, func(ctx boltz.MutateContext) error {
		store := self.env.GetStores().PostureProvider
		provider, found, err := store.FindById(ctx.Tx(), cmd.ProviderId)
		if err != nil {
			return err
		}
		if !found {
			return boltz.NewNotFoundError(store.GetSingularEntityType(), "id", cmd.ProviderId)
		}
		if !provider.Enabled || provider.Assignee == "" || provider.Assignee != cmd.ControllerId {
			return apierror.NewBadRequestFieldError(*errorz.NewFieldError(
				fmt.Sprintf("controller %s is not the assignee of posture provider %s", cmd.ControllerId, cmd.ProviderId),
				"controllerId", cmd.ControllerId))
		}
		if err = bumpPostureProviderGeneration(provider, t); err != nil {
			return err
		}
		provider.AssignedAt = &t
		return store.Update(ctx, provider, postureProviderSystemFieldChecker)
	})
}

// SetMappings replaces the provider's identity mappings with the given set.
func (self *PostureProviderManager) SetMappings(providerId string, mappings []PostureProviderMapping, ctx *change.Context) error {
	return self.dispatchMapping(providerId, edge_cmd_pb.PostureProviderMappingCmd_Set, mappings, ctx)
}

// AddMappings adds the given mappings, replacing the external id of any identity already mapped.
func (self *PostureProviderManager) AddMappings(providerId string, mappings []PostureProviderMapping, ctx *change.Context) error {
	return self.dispatchMapping(providerId, edge_cmd_pb.PostureProviderMappingCmd_Add, mappings, ctx)
}

// RemoveMappings removes the mappings of the given identities. Identities that aren't mapped are ignored.
func (self *PostureProviderManager) RemoveMappings(providerId string, identityIds []string, ctx *change.Context) error {
	mappings := make([]PostureProviderMapping, 0, len(identityIds))
	for _, identityId := range identityIds {
		mappings = append(mappings, PostureProviderMapping{IdentityId: identityId})
	}
	return self.dispatchMapping(providerId, edge_cmd_pb.PostureProviderMappingCmd_Remove, mappings, ctx)
}

func (self *PostureProviderManager) dispatchMapping(providerId string, mode edge_cmd_pb.PostureProviderMappingCmd_Mode,
	mappings []PostureProviderMapping, ctx *change.Context) error {

	cmd := &PostureProviderMappingCmd{
		manager:    self,
		ProviderId: providerId,
		Mode:       mode,
		Mappings:   mappings,
		Context:    ctx,
	}
	return self.Dispatch(cmd)
}

// ApplyMapping applies a mapping change in one transaction. Set computes its diff against the stored
// mappings here, so it is correct however stale the dispatching controller's view was. Identity
// existence and external id uniqueness are checked against the state the command produces, so one
// command may swap two identities' external ids.
func (self *PostureProviderManager) ApplyMapping(cmd *PostureProviderMappingCmd, ctx boltz.MutateContext) error {
	if err := cmd.Validate(); err != nil {
		return err
	}

	return self.GetDb().Update(ctx, func(ctx boltz.MutateContext) error {
		tx := ctx.Tx()
		store := self.env.GetStores().PostureProvider
		if !store.IsEntityPresent(tx, cmd.ProviderId) {
			return boltz.NewNotFoundError(store.GetSingularEntityType(), "id", cmd.ProviderId)
		}

		puts := map[string]string{}
		removes := map[string]struct{}{}

		switch cmd.Mode {
		case edge_cmd_pb.PostureProviderMappingCmd_Set:
			for _, m := range cmd.Mappings {
				puts[m.IdentityId] = m.ExternalId
			}
			store.IterateMappings(tx, cmd.ProviderId, "", func(identityId, externalId string) bool {
				if desired, ok := puts[identityId]; !ok {
					removes[identityId] = struct{}{}
				} else if desired == externalId {
					delete(puts, identityId)
				}
				return true
			})
		case edge_cmd_pb.PostureProviderMappingCmd_Add:
			for _, m := range cmd.Mappings {
				if current, found := store.GetMappedExternalId(tx, cmd.ProviderId, m.IdentityId); !found || current != m.ExternalId {
					puts[m.IdentityId] = m.ExternalId
				}
			}
		case edge_cmd_pb.PostureProviderMappingCmd_Remove:
			for _, m := range cmd.Mappings {
				if _, found := store.GetMappedExternalId(tx, cmd.ProviderId, m.IdentityId); found {
					removes[m.IdentityId] = struct{}{}
				}
			}
		}

		if err := self.validateMappingResult(tx, cmd.ProviderId, puts, removes); err != nil {
			return err
		}

		var added, removed []string
		for identityId := range removes {
			if _, err := store.RemoveMapping(ctx, cmd.ProviderId, identityId); err != nil {
				return err
			}
			removed = append(removed, identityId)
		}

		// clear re-keyed identities first, so an external id moving between identities is free
		// when its new owner is written
		for identityId := range puts {
			wasMapped, err := store.RemoveMapping(ctx, cmd.ProviderId, identityId)
			if err != nil {
				return err
			}
			if !wasMapped {
				added = append(added, identityId)
			}
		}
		for identityId, externalId := range puts {
			if err := store.SetMapping(ctx, cmd.ProviderId, identityId, externalId); err != nil {
				return err
			}
		}

		sort.Strings(added)
		sort.Strings(removed)
		db.NotifyPostureProviderChange(ctx, cmd.ProviderId, added, true)
		db.NotifyPostureProviderChange(ctx, cmd.ProviderId, removed, false)
		return nil
	})
}

// validateMappingResult checks that every identity gaining a mapping exists, and that no external id
// would belong to two identities once the change is applied.
func (self *PostureProviderManager) validateMappingResult(tx *bbolt.Tx, providerId string, puts map[string]string, removes map[string]struct{}) error {
	store := self.env.GetStores().PostureProvider
	identityStore := self.env.GetStores().Identity

	var missing []string
	var conflicts []string

	for identityId, externalId := range puts {
		if !identityStore.IsEntityPresent(tx, identityId) {
			missing = append(missing, identityId)
			continue
		}

		owner, found := store.GetMappedIdentityId(tx, providerId, externalId)
		if !found || owner == identityId {
			continue
		}
		if _, ownerRemoved := removes[owner]; ownerRemoved {
			continue
		}
		if ownerNewKey, ownerRekeyed := puts[owner]; ownerRekeyed && ownerNewKey != externalId {
			continue
		}
		conflicts = append(conflicts, fmt.Sprintf("%s -> %s (mapped to %s)", identityId, externalId, owner))
	}

	if len(missing) > 0 {
		sort.Strings(missing)
		return apierror.NewBadRequestFieldError(*errorz.NewFieldError(
			fmt.Sprintf("identities not found: %v", missing), "identityId", missing))
	}

	if len(conflicts) > 0 {
		sort.Strings(conflicts)
		return apierror.NewBadRequestFieldError(*errorz.NewFieldError(
			fmt.Sprintf("external ids already mapped to other identities: %v", conflicts), "externalId", conflicts))
	}

	return nil
}

// ListMappings returns a page of the provider's mappings in identity id order, and the total count.
// A non-empty identityId or externalId narrows the result to that mapping.
func (self *PostureProviderManager) ListMappings(providerId string, offset, limit int64, identityId, externalId string) ([]PostureProviderMapping, int64, error) {
	var result []PostureProviderMapping
	var total int64

	err := self.GetDb().View(func(tx *bbolt.Tx) error {
		store := self.env.GetStores().PostureProvider
		if !store.IsEntityPresent(tx, providerId) {
			return boltz.NewNotFoundError(store.GetSingularEntityType(), "id", providerId)
		}

		if identityId != "" || externalId != "" {
			lookupIdentityId := identityId
			if lookupIdentityId == "" {
				lookupIdentityId, _ = store.GetMappedIdentityId(tx, providerId, externalId)
			}
			if mappedExternalId, found := store.GetMappedExternalId(tx, providerId, lookupIdentityId); found {
				if externalId == "" || externalId == mappedExternalId {
					total = 1
					if offset == 0 && limit > 0 {
						result = append(result, PostureProviderMapping{IdentityId: lookupIdentityId, ExternalId: mappedExternalId})
					}
				}
			}
			return nil
		}

		total = store.CountMappings(tx, providerId)
		if limit <= 0 {
			return nil
		}
		var skipped int64
		store.IterateMappings(tx, providerId, "", func(identityId, externalId string) bool {
			if skipped < offset {
				skipped++
				return true
			}
			result = append(result, PostureProviderMapping{IdentityId: identityId, ExternalId: externalId})
			return int64(len(result)) < limit
		})
		return nil
	})

	return result, total, err
}

type PostureProviderAssignmentCmd struct {
	manager     *PostureProviderManager
	Assignments map[string]string
	Context     *change.Context
}

func (self *PostureProviderAssignmentCmd) Apply(ctx boltz.MutateContext) error {
	return self.manager.ApplyAssignment(self, ctx)
}

func (self *PostureProviderAssignmentCmd) Encode() ([]byte, error) {
	return cmd_pb.EncodeProtobuf(&edge_cmd_pb.PostureProviderAssignmentCmd{
		Assignments: self.Assignments,
		Ctx:         ContextToProtobuf(self.Context),
	})
}

func (self *PostureProviderAssignmentCmd) Decode(env Env, msg *edge_cmd_pb.PostureProviderAssignmentCmd) error {
	self.manager = env.GetManagers().PostureProvider
	self.Assignments = msg.Assignments
	self.Context = ProtobufToContext(msg.Ctx)
	return nil
}

func (self *PostureProviderAssignmentCmd) GetChangeContext() *change.Context {
	return self.Context
}

type PostureProviderPollerStartCmd struct {
	manager      *PostureProviderManager
	ProviderId   string
	ControllerId string
	Context      *change.Context
}

func (self *PostureProviderPollerStartCmd) Apply(ctx boltz.MutateContext) error {
	return self.manager.ApplyPollerStart(self, ctx)
}

func (self *PostureProviderPollerStartCmd) Encode() ([]byte, error) {
	return cmd_pb.EncodeProtobuf(&edge_cmd_pb.PostureProviderPollerStartCmd{
		ProviderId:   self.ProviderId,
		ControllerId: self.ControllerId,
		Ctx:          ContextToProtobuf(self.Context),
	})
}

func (self *PostureProviderPollerStartCmd) Decode(env Env, msg *edge_cmd_pb.PostureProviderPollerStartCmd) error {
	self.manager = env.GetManagers().PostureProvider
	self.ProviderId = msg.ProviderId
	self.ControllerId = msg.ControllerId
	self.Context = ProtobufToContext(msg.Ctx)
	return nil
}

func (self *PostureProviderPollerStartCmd) GetChangeContext() *change.Context {
	return self.Context
}

type PostureProviderMappingCmd struct {
	manager    *PostureProviderManager
	ProviderId string
	Mode       edge_cmd_pb.PostureProviderMappingCmd_Mode
	Mappings   []PostureProviderMapping
	Context    *change.Context
}

// Validate checks the command's own fields: the mode, the entry cap, and the form and uniqueness of
// the entries.
func (self *PostureProviderMappingCmd) Validate() error {
	badRequest := func(field string, value any, msg string, args ...any) error {
		return apierror.NewBadRequestFieldError(*errorz.NewFieldError(fmt.Sprintf(msg, args...), field, value))
	}

	switch self.Mode {
	case edge_cmd_pb.PostureProviderMappingCmd_Set, edge_cmd_pb.PostureProviderMappingCmd_Add, edge_cmd_pb.PostureProviderMappingCmd_Remove:
	default:
		return badRequest("mode", self.Mode.String(), "invalid identity mapping mode")
	}

	if len(self.Mappings) > PostureProviderMaxMappingsPerCommand {
		return badRequest("identityMappings", len(self.Mappings),
			"at most %d identity mappings may be changed in one request; use add and remove for larger changes",
			PostureProviderMaxMappingsPerCommand)
	}

	identityIds := map[string]struct{}{}
	externalIds := map[string]struct{}{}
	for _, m := range self.Mappings {
		if m.IdentityId == "" {
			return badRequest("identityId", m.IdentityId, "identity id is required")
		}
		if self.Mode == edge_cmd_pb.PostureProviderMappingCmd_Remove {
			continue
		}
		if _, dup := identityIds[m.IdentityId]; dup {
			return badRequest("identityId", m.IdentityId, "identity %s appears more than once", m.IdentityId)
		}
		identityIds[m.IdentityId] = struct{}{}

		if err := db.ValidatePostureProviderExternalId(m.ExternalId); err != nil {
			return badRequest("externalId", m.ExternalId, "invalid external id for identity %s: %s", m.IdentityId, err.Error())
		}
		if _, dup := externalIds[m.ExternalId]; dup {
			return badRequest("externalId", m.ExternalId, "external id %s appears more than once", m.ExternalId)
		}
		externalIds[m.ExternalId] = struct{}{}
	}
	return nil
}

func (self *PostureProviderMappingCmd) Apply(ctx boltz.MutateContext) error {
	return self.manager.ApplyMapping(self, ctx)
}

func (self *PostureProviderMappingCmd) Encode() ([]byte, error) {
	msg := &edge_cmd_pb.PostureProviderMappingCmd{
		ProviderId: self.ProviderId,
		Mode:       self.Mode,
		Ctx:        ContextToProtobuf(self.Context),
	}
	for _, m := range self.Mappings {
		msg.Mappings = append(msg.Mappings, &edge_cmd_pb.PostureProviderMappingCmd_Mapping{
			IdentityId: m.IdentityId,
			ExternalId: m.ExternalId,
		})
	}
	return cmd_pb.EncodeProtobuf(msg)
}

func (self *PostureProviderMappingCmd) Decode(env Env, msg *edge_cmd_pb.PostureProviderMappingCmd) error {
	self.manager = env.GetManagers().PostureProvider
	self.ProviderId = msg.ProviderId
	self.Mode = msg.Mode
	self.Context = ProtobufToContext(msg.Ctx)
	for _, m := range msg.Mappings {
		self.Mappings = append(self.Mappings, PostureProviderMapping{
			IdentityId: m.IdentityId,
			ExternalId: m.ExternalId,
		})
	}
	return nil
}

func (self *PostureProviderMappingCmd) GetChangeContext() *change.Context {
	return self.Context
}
