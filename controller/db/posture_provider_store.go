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
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/michaelquigley/pfxlog"
	"github.com/openziti/foundation/v2/errorz"
	"github.com/openziti/ziti/v2/common/jsonpointer"
	"github.com/openziti/ziti/v2/common/pb/edge_ctrl_pb"
	"github.com/openziti/ziti/v2/controller/storage/ast"
	"github.com/openziti/ziti/v2/controller/storage/boltz"
	"go.etcd.io/bbolt"
	bolterrors "go.etcd.io/bbolt/errors"
)

const (
	FieldPostureProviderType                = "type"
	FieldPostureProviderEnabled             = "enabled"
	FieldPostureProviderEnforcement         = "enforcement"
	FieldPostureProviderEndpoint            = "endpoint"
	FieldPostureProviderCredentialRef       = "credentialRef"
	FieldPostureProviderPollIntervalSeconds = "pollIntervalSeconds"
	FieldPostureProviderPollMode            = "pollMode"
	FieldPostureProviderSource              = "source"
	FieldPostureProviderKeepPaths           = "keepPaths"
	FieldPostureProviderConfig              = "config"

	FieldPostureProviderAssignee        = "assignee"
	FieldPostureProviderGeneration      = "generation"
	FieldPostureProviderAssignedAt      = "assignedAt"
	FieldPostureProviderGenerationFloor = "generationFloor"
	FieldPostureProviderGenerationEnds  = "generationEnds"

	postureProviderIdentityMappingsBucket   = "identityMappings"
	postureProviderExternalIdMappingsBucket = "externalIdMappings"

	PostureProviderEnforcementObserve = "observe"
	PostureProviderEnforcementEnforce = "enforce"

	PostureProviderPollModePerIdentity = "perIdentity"

	PostureProviderSourceManualMapping = "manual-mapping"

	PostureProviderMinPollIntervalSeconds = 60
	PostureProviderMaxPollIntervalSeconds = int64(PostureTombstoneTTL / time.Second)
	PostureProviderMaxKeepPaths           = 32
	PostureProviderMaxExternalIdBytes     = 256

	// PostureTombstoneTTL bounds how long posture provider state about an ended generation is kept,
	// and is the upper bound for a check's maxAgeSeconds. Controllers and routers apply the same value.
	PostureTombstoneTTL = 24 * time.Hour
)

// PostureProviderSystemFields are the fields written only by system commands, never by the API.
var PostureProviderSystemFields = []string{
	FieldPostureProviderAssignee,
	FieldPostureProviderGeneration,
	FieldPostureProviderAssignedAt,
	FieldPostureProviderGenerationFloor,
	FieldPostureProviderGenerationEnds,
}

// PostureProvider is an external system, such as an EDR or MDM, that posture checks can consult.
// The fields from Assignee on are system-managed. AssignedAt is when the current assignee's
// generation started, and is set exactly when Assignee is.
type PostureProvider struct {
	boltz.BaseExtEntity
	Name                string                         `json:"name"`
	Type                string                         `json:"type"`
	Enabled             bool                           `json:"enabled"`
	Enforcement         string                         `json:"enforcement"`
	Endpoint            string                         `json:"endpoint"`
	CredentialRef       string                         `json:"credentialRef"`
	PollIntervalSeconds int64                          `json:"pollIntervalSeconds"`
	PollMode            string                         `json:"pollMode"`
	Source              string                         `json:"source"`
	KeepPaths           []string                       `json:"keepPaths"`
	Config              map[string]interface{}         `json:"config"`
	Assignee            string                         `json:"assignee"`
	Generation          uint32                         `json:"generation"`
	AssignedAt          *time.Time                     `json:"assignedAt"`
	GenerationFloor     uint32                         `json:"generationFloor"`
	GenerationEnds      []PostureProviderGenerationEnd `json:"generationEnds"`
}

// PostureProviderGenerationEnd records when a generation of a provider's polling assignment ended.
type PostureProviderGenerationEnd struct {
	Generation uint32    `json:"generation"`
	EndedAt    time.Time `json:"endedAt"`
}

func (entity *PostureProvider) GetName() string {
	return entity.Name
}

func (entity *PostureProvider) GetEntityType() string {
	return EntityTypePostureProviders
}

var _ PostureProviderStore = (*postureProviderStoreImpl)(nil)

// PostureProviderStore stores posture providers and their identity mappings. Each provider maps an
// identity to at most one external id, and an external id to at most one identity. Mapping methods
// keep both directions and the identity -> providers index consistent; they do not check that the
// identity exists, and they do not notify routers, which callers do with NotifyPostureProviderChange.
type PostureProviderStore interface {
	NameIndexed
	Store[*PostureProvider]

	// GetMappedExternalId returns the external id the identity is mapped to under the provider.
	GetMappedExternalId(tx *bbolt.Tx, providerId, identityId string) (string, bool)
	// GetMappedIdentityId returns the identity the external id is mapped to under the provider.
	GetMappedIdentityId(tx *bbolt.Tx, providerId, externalId string) (string, bool)
	// IterateMappings calls f for each mapping of the provider in identity id order, starting at the
	// first identity id at or after from, until f returns false.
	IterateMappings(tx *bbolt.Tx, providerId string, from string, f func(identityId, externalId string) bool)
	// CountMappings returns the number of identities the provider maps.
	CountMappings(tx *bbolt.Tx, providerId string) int64
	// GetProviderIdsForIdentity returns the ids of the providers that map the identity.
	GetProviderIdsForIdentity(tx *bbolt.Tx, identityId string) []string
	// SetMapping maps the identity to externalId under the provider, replacing any previous external
	// id for the identity. It fails if externalId is mapped to a different identity.
	SetMapping(ctx boltz.MutateContext, providerId, identityId, externalId string) error
	// RemoveMapping removes the identity's mapping under the provider, reporting whether one existed.
	RemoveMapping(ctx boltz.MutateContext, providerId, identityId string) (bool, error)
}

func newPostureProviderStore(stores *stores) *postureProviderStoreImpl {
	store := &postureProviderStoreImpl{}
	store.baseStore = newBaseStore[*PostureProvider](stores, store)
	store.InitImpl(store)
	return store
}

type postureProviderStoreImpl struct {
	*baseStore[*PostureProvider]
	indexName           boltz.ReadIndex
	symbolPostureChecks boltz.EntitySetSymbol
}

func (store *postureProviderStoreImpl) GetNameIndex() boltz.ReadIndex {
	return store.indexName
}

func (store *postureProviderStoreImpl) initializeLocal() {
	store.AddExtEntitySymbols()
	store.indexName = store.addUniqueNameField()

	store.AddSymbol(FieldPostureProviderType, ast.NodeTypeString)
	store.AddSymbol(FieldPostureProviderEnabled, ast.NodeTypeBool)
	store.AddSymbol(FieldPostureProviderEnforcement, ast.NodeTypeString)
	store.AddSymbol(FieldPostureProviderEndpoint, ast.NodeTypeString)
	store.AddSymbol(FieldPostureProviderCredentialRef, ast.NodeTypeString)
	store.AddSymbol(FieldPostureProviderPollIntervalSeconds, ast.NodeTypeInt64)
	store.AddSymbol(FieldPostureProviderPollMode, ast.NodeTypeString)
	store.AddSymbol(FieldPostureProviderSource, ast.NodeTypeString)
	store.AddSetSymbol(FieldPostureProviderKeepPaths, ast.NodeTypeString)
	store.AddMapSymbol(FieldPostureProviderConfig, ast.NodeTypeAnyType, FieldPostureProviderConfig)
	store.AddSymbol(FieldPostureProviderAssignee, ast.NodeTypeString)
	store.AddSymbol(FieldPostureProviderGeneration, ast.NodeTypeInt64)
	store.AddSymbol(FieldPostureProviderAssignedAt, ast.NodeTypeDatetime)
	store.AddSymbol(FieldPostureProviderGenerationFloor, ast.NodeTypeInt64)
	store.symbolPostureChecks = store.AddFkSetSymbol(EntityTypePostureChecks, store.stores.postureCheck)
}

func (store *postureProviderStoreImpl) initializeLinked() {
}

func (store *postureProviderStoreImpl) NewEntity() *PostureProvider {
	return &PostureProvider{}
}

func (store *postureProviderStoreImpl) FillEntity(entity *PostureProvider, bucket *boltz.TypedBucket) {
	entity.LoadBaseValues(bucket)
	entity.Name = bucket.GetStringOrError(FieldName)
	entity.Type = bucket.GetStringWithDefault(FieldPostureProviderType, "")
	entity.Enabled = bucket.GetBoolWithDefault(FieldPostureProviderEnabled, false)
	entity.Enforcement = bucket.GetStringWithDefault(FieldPostureProviderEnforcement, "")
	entity.Endpoint = bucket.GetStringWithDefault(FieldPostureProviderEndpoint, "")
	entity.CredentialRef = bucket.GetStringWithDefault(FieldPostureProviderCredentialRef, "")
	entity.PollIntervalSeconds = bucket.GetInt64WithDefault(FieldPostureProviderPollIntervalSeconds, 0)
	entity.PollMode = bucket.GetStringWithDefault(FieldPostureProviderPollMode, "")
	entity.Source = bucket.GetStringWithDefault(FieldPostureProviderSource, "")
	entity.KeepPaths = bucket.GetStringList(FieldPostureProviderKeepPaths)
	entity.Config = bucket.GetMap(FieldPostureProviderConfig)

	entity.Assignee = bucket.GetStringWithDefault(FieldPostureProviderAssignee, "")
	entity.Generation = uint32(bucket.GetInt64WithDefault(FieldPostureProviderGeneration, 0))
	entity.AssignedAt = bucket.GetTime(FieldPostureProviderAssignedAt)
	entity.GenerationFloor = uint32(bucket.GetInt64WithDefault(FieldPostureProviderGenerationFloor, 0))
	entity.GenerationEnds = generationEndsFromMap(bucket.GetMap(FieldPostureProviderGenerationEnds))
}

func (store *postureProviderStoreImpl) PersistEntity(entity *PostureProvider, ctx *boltz.PersistContext) {
	entity.SetBaseValues(ctx)
	ctx.SetString(FieldName, entity.Name)
	ctx.SetString(FieldPostureProviderType, entity.Type)
	ctx.SetBool(FieldPostureProviderEnabled, entity.Enabled)
	ctx.SetString(FieldPostureProviderEnforcement, entity.Enforcement)
	ctx.SetString(FieldPostureProviderEndpoint, entity.Endpoint)
	ctx.SetString(FieldPostureProviderCredentialRef, entity.CredentialRef)
	ctx.SetInt64(FieldPostureProviderPollIntervalSeconds, entity.PollIntervalSeconds)
	ctx.SetString(FieldPostureProviderPollMode, entity.PollMode)
	ctx.SetString(FieldPostureProviderSource, entity.Source)
	ctx.SetStringList(FieldPostureProviderKeepPaths, entity.KeepPaths)
	ctx.SetMap(FieldPostureProviderConfig, entity.Config)

	ctx.SetString(FieldPostureProviderAssignee, entity.Assignee)
	ctx.SetInt64(FieldPostureProviderGeneration, int64(entity.Generation))
	ctx.SetTimeP(FieldPostureProviderAssignedAt, entity.AssignedAt)
	ctx.SetInt64(FieldPostureProviderGenerationFloor, int64(entity.GenerationFloor))
	ctx.SetMap(FieldPostureProviderGenerationEnds, generationEndsToMap(entity.GenerationEnds))

	store.validate(entity, ctx)
}

// validate checks the API fields being written. Fields outside the field checker keep their stored,
// already validated, values.
func (store *postureProviderStoreImpl) validate(entity *PostureProvider, ctx *boltz.PersistContext) {
	fieldErr := func(field string, value any, msg string, args ...any) {
		ctx.Bucket.SetError(errorz.NewFieldError(fmt.Sprintf(msg, args...), field, value))
	}

	if ctx.ProceedWithSet(FieldPostureProviderType) && entity.Type == "" {
		fieldErr(FieldPostureProviderType, entity.Type, "type is required")
	}

	if ctx.ProceedWithSet(FieldPostureProviderEnforcement) &&
		entity.Enforcement != PostureProviderEnforcementObserve && entity.Enforcement != PostureProviderEnforcementEnforce {
		fieldErr(FieldPostureProviderEnforcement, entity.Enforcement, "enforcement must be %s or %s",
			PostureProviderEnforcementObserve, PostureProviderEnforcementEnforce)
	}

	if ctx.ProceedWithSet(FieldPostureProviderEndpoint) {
		if err := ValidatePostureProviderEndpoint(entity.Endpoint); err != nil {
			fieldErr(FieldPostureProviderEndpoint, entity.Endpoint, "%s", err.Error())
		}
	}

	if ctx.ProceedWithSet(FieldPostureProviderCredentialRef) {
		if err := ValidatePostureProviderCredentialRef(entity.CredentialRef); err != nil {
			fieldErr(FieldPostureProviderCredentialRef, entity.CredentialRef, "%s", err.Error())
		}
	}

	if ctx.ProceedWithSet(FieldPostureProviderPollIntervalSeconds) &&
		(entity.PollIntervalSeconds < PostureProviderMinPollIntervalSeconds || entity.PollIntervalSeconds > PostureProviderMaxPollIntervalSeconds) {
		fieldErr(FieldPostureProviderPollIntervalSeconds, entity.PollIntervalSeconds, "pollIntervalSeconds must be between %d and %d",
			PostureProviderMinPollIntervalSeconds, PostureProviderMaxPollIntervalSeconds)
	}

	if ctx.ProceedWithSet(FieldPostureProviderPollMode) && entity.PollMode != PostureProviderPollModePerIdentity {
		fieldErr(FieldPostureProviderPollMode, entity.PollMode, "pollMode must be %s", PostureProviderPollModePerIdentity)
	}

	if ctx.ProceedWithSet(FieldPostureProviderSource) && entity.Source != PostureProviderSourceManualMapping {
		fieldErr(FieldPostureProviderSource, entity.Source, "source must be %s", PostureProviderSourceManualMapping)
	}

	if ctx.ProceedWithSet(FieldPostureProviderKeepPaths) {
		if len(entity.KeepPaths) > PostureProviderMaxKeepPaths {
			fieldErr(FieldPostureProviderKeepPaths, len(entity.KeepPaths), "at most %d keepPaths are allowed", PostureProviderMaxKeepPaths)
		}
		for _, path := range entity.KeepPaths {
			if err := jsonpointer.ValidateField(path); err != nil {
				fieldErr(FieldPostureProviderKeepPaths, path, "invalid keep path: %s", err.Error())
			}
		}
	}
}

// ValidatePostureProviderCredentialRef checks that ref is non-blank and contains no ':', which is
// reserved for scheme-prefixed refs.
func ValidatePostureProviderCredentialRef(ref string) error {
	if strings.TrimSpace(ref) == "" {
		return errors.New("credentialRef is required")
	}
	if strings.Contains(ref, ":") {
		return errors.New("credentialRef must not contain ':'")
	}
	return nil
}

// ValidatePostureProviderEndpoint checks that endpoint is an absolute https URL with a host.
func ValidatePostureProviderEndpoint(endpoint string) error {
	u, err := url.Parse(endpoint)
	if err != nil {
		return fmt.Errorf("endpoint is not a valid URL: %w", err)
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return fmt.Errorf("endpoint must be an https URL")
	}
	if u.Host == "" {
		return fmt.Errorf("endpoint must include a host")
	}
	return nil
}

// ValidatePostureProviderExternalId checks the form of an external id: non-empty, at most
// PostureProviderMaxExternalIdBytes, no leading or trailing whitespace, and no control characters.
func ValidatePostureProviderExternalId(externalId string) error {
	if externalId == "" {
		return fmt.Errorf("external id is required")
	}
	if len(externalId) > PostureProviderMaxExternalIdBytes {
		return fmt.Errorf("external id is longer than %d bytes", PostureProviderMaxExternalIdBytes)
	}
	if strings.TrimSpace(externalId) != externalId {
		return fmt.Errorf("external id has leading or trailing whitespace")
	}
	for _, r := range externalId {
		if unicode.IsControl(r) {
			return fmt.Errorf("external id contains a control character")
		}
	}
	return nil
}

func generationEndsToMap(ends []PostureProviderGenerationEnd) map[string]interface{} {
	result := make(map[string]interface{}, len(ends))
	for _, end := range ends {
		result[strconv.FormatUint(uint64(end.Generation), 10)] = end.EndedAt
	}
	return result
}

func generationEndsFromMap(m map[string]interface{}) []PostureProviderGenerationEnd {
	var result []PostureProviderGenerationEnd
	for k, v := range m {
		generation, err := strconv.ParseUint(k, 10, 32)
		if err != nil {
			continue
		}
		if endedAt, ok := v.(time.Time); ok {
			result = append(result, PostureProviderGenerationEnd{Generation: uint32(generation), EndedAt: endedAt})
		}
	}
	sort.Slice(result, func(i, j int) bool {
		return result[i].Generation < result[j].Generation
	})
	return result
}

func (store *postureProviderStoreImpl) DeleteById(ctx boltz.MutateContext, id string) error {
	if checkIds := store.GetRelatedEntitiesIdList(ctx.Tx(), id, EntityTypePostureChecks); len(checkIds) > 0 {
		return boltz.NewReferenceByIdsError(EntityTypePostureProviders, id, EntityTypePostureChecks, checkIds,
			FieldPostureCheckExternalProviderId)
	}

	var identityIds []string
	store.IterateMappings(ctx.Tx(), id, "", func(identityId, _ string) bool {
		identityIds = append(identityIds, identityId)
		return true
	})

	for _, identityId := range identityIds {
		if indexBucket := store.identityIndexBucket(ctx.Tx(), identityId); indexBucket != nil {
			if err := indexBucket.DeleteValue([]byte(id)).GetError(); err != nil {
				return err
			}
		}
	}

	return store.baseStore.DeleteById(ctx, id)
}

func (store *postureProviderStoreImpl) mappingBucket(tx *bbolt.Tx, providerId, name string) *boltz.TypedBucket {
	entityBucket := store.GetEntityBucket(tx, []byte(providerId))
	if entityBucket == nil {
		return nil
	}
	return entityBucket.GetBucket(name)
}

func (store *postureProviderStoreImpl) createMappingBucket(tx *bbolt.Tx, providerId, name string) (*boltz.TypedBucket, error) {
	entityBucket := store.GetEntityBucket(tx, []byte(providerId))
	if entityBucket == nil {
		return nil, boltz.NewNotFoundError(store.GetSingularEntityType(), "id", providerId)
	}
	bucket := entityBucket.GetOrCreateBucket(name)
	return bucket, bucket.GetError()
}

func (store *postureProviderStoreImpl) identityIndexBucket(tx *bbolt.Tx, identityId string) *boltz.TypedBucket {
	return boltz.Path(tx, RootBucket, boltz.IndexesBucket, EntityTypeIdentities, EntityTypePostureProviders, identityId)
}

func getMappingValue(bucket *boltz.TypedBucket, key string) (string, bool) {
	if bucket == nil {
		return "", false
	}
	if val := bucket.GetString(key); val != nil {
		return *val, true
	}
	return "", false
}

func (store *postureProviderStoreImpl) GetMappedExternalId(tx *bbolt.Tx, providerId, identityId string) (string, bool) {
	return getMappingValue(store.mappingBucket(tx, providerId, postureProviderIdentityMappingsBucket), identityId)
}

func (store *postureProviderStoreImpl) GetMappedIdentityId(tx *bbolt.Tx, providerId, externalId string) (string, bool) {
	return getMappingValue(store.mappingBucket(tx, providerId, postureProviderExternalIdMappingsBucket), externalId)
}

func (store *postureProviderStoreImpl) IterateMappings(tx *bbolt.Tx, providerId string, from string, f func(identityId, externalId string) bool) {
	bucket := store.mappingBucket(tx, providerId, postureProviderIdentityMappingsBucket)
	if bucket == nil {
		return
	}
	cursor := bucket.Cursor()
	var k, v []byte
	if from == "" {
		k, v = cursor.First()
	} else {
		k, v = cursor.Seek([]byte(from))
	}
	for ; k != nil; k, v = cursor.Next() {
		fieldType, val := boltz.GetTypeAndValue(v)
		if fieldType != boltz.TypeString {
			pfxlog.Logger().WithField("providerId", providerId).WithField("identityId", string(k)).
				Error("posture provider identity mapping has a non-string value, skipping")
			continue
		}
		if !f(string(k), string(val)) {
			return
		}
	}
}

func (store *postureProviderStoreImpl) CountMappings(tx *bbolt.Tx, providerId string) int64 {
	bucket := store.mappingBucket(tx, providerId, postureProviderIdentityMappingsBucket)
	if bucket == nil {
		return 0
	}
	return int64(bucket.Stats().KeyN)
}

func (store *postureProviderStoreImpl) GetProviderIdsForIdentity(tx *bbolt.Tx, identityId string) []string {
	bucket := store.identityIndexBucket(tx, identityId)
	if bucket == nil {
		return nil
	}
	var result []string
	cursor := bucket.Cursor()
	for k, _ := cursor.First(); k != nil; k, _ = cursor.Next() {
		result = append(result, string(k))
	}
	return result
}

func (store *postureProviderStoreImpl) SetMapping(ctx boltz.MutateContext, providerId, identityId, externalId string) error {
	tx := ctx.Tx()
	if existing, found := store.GetMappedIdentityId(tx, providerId, externalId); found && existing != identityId {
		return errorz.NewFieldError(fmt.Sprintf("external id is already mapped to identity %s", existing), "externalId", externalId)
	}

	identities, err := store.createMappingBucket(tx, providerId, postureProviderIdentityMappingsBucket)
	if err != nil {
		return err
	}
	externalIds, err := store.createMappingBucket(tx, providerId, postureProviderExternalIdMappingsBucket)
	if err != nil {
		return err
	}

	if previous, found := getMappingValue(identities, identityId); found && previous != externalId {
		if err = externalIds.DeleteValue([]byte(previous)).GetError(); err != nil {
			return err
		}
	}

	identities.SetString(identityId, externalId, nil)
	externalIds.SetString(externalId, identityId, nil)
	index := boltz.GetOrCreatePath(tx, RootBucket, boltz.IndexesBucket, EntityTypeIdentities, EntityTypePostureProviders, identityId)
	index.SetString(providerId, "", nil)

	if err = identities.GetError(); err != nil {
		return err
	}
	if err = externalIds.GetError(); err != nil {
		return err
	}
	return index.GetError()
}

func (store *postureProviderStoreImpl) RemoveMapping(ctx boltz.MutateContext, providerId, identityId string) (bool, error) {
	tx := ctx.Tx()
	identities := store.mappingBucket(tx, providerId, postureProviderIdentityMappingsBucket)
	externalId, found := getMappingValue(identities, identityId)
	if !found {
		return false, nil
	}

	if err := identities.DeleteValue([]byte(identityId)).GetError(); err != nil {
		return false, err
	}

	if externalIds := store.mappingBucket(tx, providerId, postureProviderExternalIdMappingsBucket); externalIds != nil {
		if err := externalIds.DeleteValue([]byte(externalId)).GetError(); err != nil {
			return false, err
		}
	}

	if index := store.identityIndexBucket(tx, identityId); index != nil {
		if err := index.DeleteValue([]byte(providerId)).GetError(); err != nil {
			return false, err
		}
	}

	return true, nil
}

// removeIdentity clears the identity from every provider that maps it, and notifies routers.
func (store *postureProviderStoreImpl) removeIdentity(ctx boltz.MutateContext, identityId string) error {
	providerIds := store.GetProviderIdsForIdentity(ctx.Tx(), identityId)
	for _, providerId := range providerIds {
		removed, err := store.RemoveMapping(ctx, providerId, identityId)
		if err != nil {
			return err
		}
		if removed {
			NotifyPostureProviderChange(ctx, providerId, []string{identityId}, false)
		}
	}

	if len(providerIds) > 0 {
		if parent := boltz.Path(ctx.Tx(), RootBucket, boltz.IndexesBucket, EntityTypeIdentities, EntityTypePostureProviders); parent != nil {
			if err := parent.DeleteBucket([]byte(identityId)); err != nil && !errors.Is(err, bolterrors.ErrBucketNotFound) {
				return err
			}
		}
	}
	return nil
}

// PostureProviderChangeHandler receives posture provider mapping changes for the router data model.
type PostureProviderChangeHandler interface {
	HandlePostureProviderChange(ctx boltz.MutateContext, change *edge_ctrl_pb.DataState_PostureProviderChange)
}

// NotifyPostureProviderChange queues a mapping change for the router data model, delivered when
// the transaction commits. Empty changes are dropped.
func NotifyPostureProviderChange(ctx boltz.MutateContext, providerId string, identityIds []string, add bool) {
	if len(identityIds) == 0 {
		return
	}

	handler, ok := ctx.Context().Value(AppEnvKey).(PostureProviderChangeHandler)
	if !ok {
		pfxlog.Logger().Error("app env not available while making posture provider mapping changes")
		return
	}

	change := &edge_ctrl_pb.DataState_PostureProviderChange{
		ProviderId:  providerId,
		IdentityIds: identityIds,
		Add:         add,
	}

	ctx.Tx().OnCommit(func() {
		handler.HandlePostureProviderChange(ctx, change)
	})
}
