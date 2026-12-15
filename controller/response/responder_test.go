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

package response

import (
	"testing"

	openapierrors "github.com/go-openapi/errors"
	"github.com/openziti/foundation/v2/errorz"
	"github.com/stretchr/testify/require"
)

// A change set prefixes an API error's message with the failing change. The mapper substitutes the
// standard message when it presents a field error as could-not-validate and must keep that prefix.
func Test_toRestModel_KeepsMessagePrefix(t *testing.T) {
	mapper := EdgeResponseMapper{}

	t.Run("invalid field with a field error cause", func(t *testing.T) {
		req := require.New(t)
		apiErr := errorz.NewFieldApiError(&errorz.FieldError{Reason: "name must be unique", FieldName: "name", FieldValue: "x"})
		apiErr.Message = "change 2 (dup): " + apiErr.Message

		result := mapper.toRestModel(apiErr, "req")
		req.Equal(errorz.CouldNotValidateCode, result.Code)
		req.Equal("change 2 (dup): "+errorz.CouldNotValidateMessage, result.Message)
		req.Equal("name", result.Cause.APIFieldError.Field)
	})

	t.Run("invalid field without a prefix gets the standard message", func(t *testing.T) {
		req := require.New(t)
		apiErr := errorz.NewFieldApiError(&errorz.FieldError{Reason: "bad", FieldName: "name", FieldValue: "x"})

		result := mapper.toRestModel(apiErr, "req")
		req.Equal(errorz.CouldNotValidateCode, result.Code)
		req.Equal(errorz.CouldNotValidateMessage, result.Message)
	})

	t.Run("open api validation cause", func(t *testing.T) {
		req := require.New(t)
		apiErr := errorz.NewCouldNotValidate(&openapierrors.Validation{Name: "name", In: "body"})
		apiErr.Message = "change 0 (svc): " + apiErr.Message

		result := mapper.toRestModel(apiErr, "req")
		req.Equal(errorz.CouldNotValidateCode, result.Code)
		req.Equal("change 0 (svc): "+errorz.CouldNotValidateMessage, result.Message)
		req.Equal("name", result.Cause.APIFieldError.Field)
	})
}
