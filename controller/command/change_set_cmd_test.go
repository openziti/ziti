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
	"errors"
	"testing"

	"github.com/openziti/foundation/v2/errorz"
	"github.com/openziti/ziti/v2/controller/apierror"
	"github.com/openziti/ziti/v2/controller/change"
	"github.com/openziti/ziti/v2/controller/storage/boltz"
	"github.com/stretchr/testify/require"
)

type validatingEntryCmd struct {
	collectableTestCmd
	validateErr error
}

func (c *validatingEntryCmd) Validate() error { return c.validateErr }

// testChangeSetEnv serves only the limits; its database is never reached by Validate.
type testChangeSetEnv struct {
	config ChangeSetConfig
}

func (e *testChangeSetEnv) GetDb() boltz.Db                     { return nil }
func (e *testChangeSetEnv) GetChangeSetConfig() ChangeSetConfig { return e.config }

func TestChangeSetCommand_Validate(t *testing.T) {
	t.Run("the change limit is enforced", func(t *testing.T) {
		req := require.New(t)
		env := &testChangeSetEnv{config: ChangeSetConfig{MaxChanges: 1}}
		cmd := NewChangeSetCommand(change.New(), []*ChangeSetEntry{
			{Command: &collectableTestCmd{}},
			{Command: &collectableTestCmd{}},
		}, env)

		err := cmd.Validate()
		req.Error(err)
		var apiErr *errorz.ApiError
		req.True(errors.As(err, &apiErr))
		req.Equal(errorz.InvalidFieldStatus, apiErr.Status)
		var fieldErr *errorz.FieldError
		req.True(errors.As(apiErr.Cause, &fieldErr))
		req.Equal("changes", fieldErr.FieldName)

		env.config.MaxChanges = 2
		req.NoError(cmd.Validate(), "the limit is read live from the environment")

		env.config.MaxChanges = 0
		req.NoError(cmd.Validate(), "zero means no limit")
	})

	t.Run("a failing entry is attributed to its change", func(t *testing.T) {
		req := require.New(t)
		cmd := NewChangeSetCommand(change.New(), []*ChangeSetEntry{
			{Command: &validatingEntryCmd{}, ReferenceId: "first"},
			{Command: &validatingEntryCmd{validateErr: errors.New("bad entry")}, ReferenceId: "second"},
		}, &testChangeSetEnv{})

		err := cmd.Validate()
		var changeErr *apierror.ChangeSetError
		req.True(errors.As(err, &changeErr))
		req.Equal(1, changeErr.Index)
		req.Equal("second", changeErr.Label)
		req.Contains(changeErr.Error(), "change 1 (second): ")
		var apiErr *errorz.ApiError
		req.True(errors.As(changeErr.Cause, &apiErr))
		req.EqualError(apiErr.Cause, "bad entry")
	})
}

func TestReplaceIdTokens(t *testing.T) {
	labels := map[string]string{
		"abc.123": "${svc}",
		"x-y":     "${cfg}",
	}
	req := require.New(t)
	req.Equal("no configs found with the given ids: ${cfg}", replaceIdTokens("no configs found with the given ids: x-y", labels))
	req.Equal("service ${svc} not found", replaceIdTokens("service abc.123 not found", labels))
	req.Equal("ids [${svc} ${cfg}]", replaceIdTokens("ids [abc.123 x-y]", labels))
	req.Equal("trailing ${svc}.", replaceIdTokens("trailing abc.123.", labels), "a trailing period is punctuation")
	req.Equal("not abc.1234 here", replaceIdTokens("not abc.1234 here", labels), "only whole tokens are replaced")
	req.Equal("prefixed zabc.123", replaceIdTokens("prefixed zabc.123", labels))
	req.Equal("", replaceIdTokens("", labels))
}

func TestRewriteEntityIds(t *testing.T) {
	labels := map[string]string{"id1": "${a}", "id2": "${b}"}

	t.Run("field error value and reason", func(t *testing.T) {
		req := require.New(t)
		apiErr := errorz.NewFieldApiError(&errorz.FieldError{Reason: "no such config: id1", FieldName: "configs", FieldValue: []string{"id1", "other"}})
		rewriteEntityIds(apiErr, labels)
		fieldErr := apiErr.Cause.(*errorz.FieldError)
		req.Equal("no such config: ${a}", fieldErr.Reason)
		req.Equal([]string{"${a}", "other"}, fieldErr.FieldValue)
	})

	t.Run("not found id", func(t *testing.T) {
		req := require.New(t)
		apiErr := errorz.NewNotFound()
		apiErr.Cause = boltz.NewNotFoundError("service", "id", "id2")
		rewriteEntityIds(apiErr, labels)
		req.Equal("${b}", apiErr.Cause.(*boltz.RecordNotFoundError).Id)
	})

	t.Run("duplicate value and reference ids", func(t *testing.T) {
		req := require.New(t)
		apiErr := errorz.NewUnhandled(&boltz.UniqueIndexDuplicateError{Field: "name", Value: "id1", EntityType: "services"})
		rewriteEntityIds(apiErr, labels)
		req.Equal("${a}", apiErr.Cause.(*boltz.UniqueIndexDuplicateError).Value)

		apiErr = errorz.NewUnhandled(&boltz.ReferenceExistsError{LocalType: "service", LocalId: "id1", RemoteType: "policy", RemoteIds: []string{"id2", "id3"}})
		rewriteEntityIds(apiErr, labels)
		referenced := apiErr.Cause.(*boltz.ReferenceExistsError)
		req.Equal("${a}", referenced.LocalId)
		req.Equal([]string{"${b}", "id3"}, referenced.RemoteIds)
	})

	t.Run("schema validation errors", func(t *testing.T) {
		req := require.New(t)
		apiErr := errorz.NewCouldNotValidate(&apierror.ValidationErrors{Errors: []*apierror.ValidationError{
			{Field: "data.x", Value: "id1", Message: "id1 is not allowed"},
		}})
		rewriteEntityIds(apiErr, labels)
		ve := apiErr.Cause.(*apierror.ValidationErrors).Errors[0]
		req.Equal("${a}", ve.Value)
		req.Equal("${a} is not allowed", ve.Message)
	})

	t.Run("an unknown cause and an empty map are left alone", func(t *testing.T) {
		req := require.New(t)
		cause := errors.New("id1 failed")
		apiErr := errorz.NewUnhandled(cause)
		rewriteEntityIds(apiErr, labels)
		req.Same(cause, apiErr.Cause)

		apiErr = errorz.NewUnhandled(boltz.NewNotFoundError("service", "id", "id1"))
		rewriteEntityIds(apiErr, nil)
		req.Equal("id1", apiErr.Cause.(*boltz.RecordNotFoundError).Id)
	})
}
