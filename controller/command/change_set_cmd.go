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

package command

import (
	"fmt"
	"strings"
	"time"

	"github.com/openziti/foundation/v2/errorz"
	"github.com/openziti/ziti/v2/common/pb/cmd_pb"
	"github.com/openziti/ziti/v2/controller/apierror"
	"github.com/openziti/ziti/v2/controller/change"
	"github.com/openziti/ziti/v2/controller/models"
	"github.com/openziti/ziti/v2/controller/storage/boltz"
	"google.golang.org/protobuf/proto"
)

// ChangeSetConfig is the changeSets configuration block. It is local to each controller and is
// never encoded into a command.
type ChangeSetConfig struct {
	// MaxChanges is the most changes one change set may hold. Zero means no limit.
	MaxChanges uint32
	// MaxBodySize is the largest change set document, in bytes, a front end accepts.
	MaxBodySize int64
	// ApplyTimeout bounds how long the serving controller waits for a change set to apply.
	ApplyTimeout time.Duration
	// IdleTimeout is how long a change set streamed over the management channel may go without a
	// message before it is discarded.
	IdleTimeout time.Duration
}

// ChangeSetEntry is one change of a ChangeSetCommand: the command the change produced, the
// referenceId the request gave the change and the entity id the change was assigned, each empty
// when there was none.
type ChangeSetEntry struct {
	Command     Command
	ReferenceId string
	EntityId    string
}

// ChangeSetEnv is what a ChangeSetCommand reads from the controller it runs on: the database
// Apply runs its transaction in and the limits Validate enforces.
type ChangeSetEnv interface {
	GetDb() boltz.Db
	GetChangeSetConfig() ChangeSetConfig
}

// ChangeSetCommand applies its entries' commands in order inside one transaction, so either every
// change is written or none is. A failure from Validate or Apply is an apierror.ChangeSetError
// naming the failing change, with entity ids this change set assigned rewritten to their
// ${referenceId} tokens. Env is set by NewChangeSetCommand and by the decoder and is never
// encoded; Validate reads its limits, Apply reads only the entries and its database.
type ChangeSetCommand struct {
	Context *change.Context
	Entries []*ChangeSetEntry
	Env     ChangeSetEnv
}

// NewChangeSetCommand builds a change set over ctx. The command carries ctx without its collector,
// so dispatching it applies it instead of collecting it into the change set it completes.
func NewChangeSetCommand(ctx *change.Context, entries []*ChangeSetEntry, env ChangeSetEnv) *ChangeSetCommand {
	return &ChangeSetCommand{
		Context: ctx.WithoutCollector(),
		Entries: entries,
		Env:     env,
	}
}

func (self *ChangeSetCommand) GetChangeContext() *change.Context {
	return self.Context
}

// DispatchTimeout implements DispatchTimeoutProvider from the configured apply timeout.
func (self *ChangeSetCommand) DispatchTimeout() time.Duration {
	return self.Env.GetChangeSetConfig().ApplyTimeout
}

// Validate implements Validatable. It enforces the configured change limit and validates each
// entry that is itself Validatable, attributing a failure to its change.
func (self *ChangeSetCommand) Validate() error {
	if maxChanges := self.Env.GetChangeSetConfig().MaxChanges; maxChanges > 0 && len(self.Entries) > int(maxChanges) {
		return errorz.NewFieldApiError(&errorz.FieldError{
			Reason:     fmt.Sprintf("change set has %d changes, the configured maximum is %d", len(self.Entries), maxChanges),
			FieldName:  "changes",
			FieldValue: len(self.Entries),
		})
	}

	for idx, entry := range self.Entries {
		if validatable, ok := entry.Command.(Validatable); ok {
			if err := validatable.Validate(); err != nil {
				return self.attribute(idx, err)
			}
		}
	}
	return nil
}

// Apply runs every entry's Apply, in order, inside one transaction on ctx. The first failure rolls
// back everything and is returned attributed to its change.
func (self *ChangeSetCommand) Apply(ctx boltz.MutateContext) error {
	return self.Env.GetDb().Update(ctx, func(ctx boltz.MutateContext) error {
		for idx, entry := range self.Entries {
			if err := entry.Command.Apply(ctx); err != nil {
				return self.attribute(idx, err)
			}
		}
		return nil
	})
}

func (self *ChangeSetCommand) Encode() ([]byte, error) {
	msg := &cmd_pb.ChangeSetCommand{
		Ctx: self.Context.ToProtoBuf(),
	}
	for idx, entry := range self.Entries {
		encoded, err := entry.Command.Encode()
		if err != nil {
			return nil, fmt.Errorf("error encoding change %d (%T): %w", idx, entry.Command, err)
		}
		msg.Changes = append(msg.Changes, &cmd_pb.ChangeSetEntry{
			Command:     encoded,
			ReferenceId: entry.ReferenceId,
			EntityId:    entry.EntityId,
		})
	}
	return cmd_pb.EncodeProtobuf(msg)
}

// attribute wraps err as the failure of the change at idx.
func (self *ChangeSetCommand) attribute(idx int, err error) error {
	return NewChangeSetError(idx, self.Entries[idx].ReferenceId, err, self.labels())
}

// labels maps each entity id assigned under a referenceId to its ${referenceId} token.
func (self *ChangeSetCommand) labels() map[string]string {
	result := map[string]string{}
	for _, entry := range self.Entries {
		if entry.ReferenceId != "" && entry.EntityId != "" {
			result[entry.EntityId] = "${" + entry.ReferenceId + "}"
		}
	}
	return result
}

// NewChangeSetError attributes err to the change at index with the given label: the error is
// mapped to its API error and the entity ids in labels, keyed by id, are rewritten to their
// tokens. The same shape is produced whether the failure happened before dispatch or in Apply.
func NewChangeSetError(index int, label string, err error, labels map[string]string) *apierror.ChangeSetError {
	// copied because ToApiError returns an error already in the chain when there is one
	apiErr := *models.ToApiError(err)
	rewriteEntityIds(&apiErr, labels)
	return &apierror.ChangeSetError{
		Index: index,
		Label: label,
		Cause: &apiErr,
	}
}

// ChangeSetDecoder decodes ChangeSetType commands. Each entry is decoded through Decoders, the
// registry the dispatcher owns, and every command it produces is linked to Env.
type ChangeSetDecoder struct {
	Decoders Decoders
	Env      ChangeSetEnv
}

func (self *ChangeSetDecoder) Decode(_ int32, data []byte) (Command, error) {
	msg := &cmd_pb.ChangeSetCommand{}
	if err := proto.Unmarshal(data, msg); err != nil {
		return nil, err
	}

	result := &ChangeSetCommand{
		Context: change.FromProtoBuf(msg.Ctx),
		Env:     self.Env,
	}
	for idx, entry := range msg.Changes {
		cmd, err := self.Decoders.Decode(entry.Command)
		if err != nil {
			return nil, fmt.Errorf("error decoding change %d: %w", idx, err)
		}
		result.Entries = append(result.Entries, &ChangeSetEntry{
			Command:     cmd,
			ReferenceId: entry.ReferenceId,
			EntityId:    entry.EntityId,
		})
	}
	return result, nil
}

// rewriteEntityIds replaces entity ids found in apiErr with the tokens in labels: exactly in the
// structured causes the API returns, and as whole tokens in message text. Causes of other types
// are left as they are.
func rewriteEntityIds(apiErr *errorz.ApiError, labels map[string]string) {
	if len(labels) == 0 {
		return
	}

	apiErr.Message = replaceIdTokens(apiErr.Message, labels)

	switch cause := apiErr.Cause.(type) {
	case *errorz.FieldError:
		c := *cause
		c.Reason = replaceIdTokens(c.Reason, labels)
		c.FieldValue = rewriteValue(c.FieldValue, labels)
		apiErr.Cause = &c
	case *boltz.RecordNotFoundError:
		c := *cause
		c.Id = rewriteId(c.Id, labels)
		apiErr.Cause = &c
	case *boltz.UniqueIndexDuplicateError:
		c := *cause
		c.Value = rewriteId(c.Value, labels)
		apiErr.Cause = &c
	case *boltz.ReferenceExistsError:
		c := *cause
		c.LocalId = rewriteId(c.LocalId, labels)
		c.RemoteIds = rewriteIds(c.RemoteIds, labels)
		apiErr.Cause = &c
	case *apierror.ValidationErrors:
		c := &apierror.ValidationErrors{}
		for _, ve := range cause.Errors {
			rewritten := *ve
			rewritten.Message = replaceIdTokens(rewritten.Message, labels)
			rewritten.Value = rewriteValue(rewritten.Value, labels)
			c.Errors = append(c.Errors, &rewritten)
		}
		apiErr.Cause = c
	}
}

func rewriteId(id string, labels map[string]string) string {
	if label, found := labels[id]; found {
		return label
	}
	return id
}

func rewriteIds(ids []string, labels map[string]string) []string {
	if ids == nil {
		return nil
	}
	result := make([]string, len(ids))
	for i, id := range ids {
		result[i] = rewriteId(id, labels)
	}
	return result
}

func rewriteValue(value any, labels map[string]string) any {
	switch v := value.(type) {
	case string:
		return rewriteId(v, labels)
	case []string:
		return rewriteIds(v, labels)
	case []any:
		result := make([]any, len(v))
		for i, elem := range v {
			result[i] = rewriteValue(elem, labels)
		}
		return result
	}
	return value
}

// replaceIdTokens replaces each maximal run of entity id characters in s that equals a key of
// labels with its token. Ids are made of letters, digits, '.' and '-', so a run is bounded by
// anything else; a trailing '.' is treated as punctuation when the run does not match with it.
func replaceIdTokens(s string, labels map[string]string) string {
	var result strings.Builder
	start := -1
	flush := func(end int) {
		if start < 0 {
			return
		}
		token := s[start:end]
		if label, found := labels[token]; found {
			result.WriteString(label)
		} else if trimmed := strings.TrimRight(token, "."); trimmed != token && labels[trimmed] != "" {
			result.WriteString(labels[trimmed])
			result.WriteString(token[len(trimmed):])
		} else {
			result.WriteString(token)
		}
		start = -1
	}

	for i := 0; i < len(s); i++ {
		if isIdChar(s[i]) {
			if start < 0 {
				start = i
			}
			continue
		}
		flush(i)
		result.WriteByte(s[i])
	}
	flush(len(s))
	return result.String()
}

func isIdChar(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '.' || c == '-'
}
