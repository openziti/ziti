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

package models

import (
	"errors"
	"testing"

	"github.com/openziti/foundation/v2/errorz"
	"github.com/openziti/ziti/v2/controller/apierror"
	"github.com/openziti/ziti/v2/controller/storage/boltz"
	"github.com/stretchr/testify/require"
)

func TestToApiError_ChangeSetError(t *testing.T) {
	t.Run("prefixes the cause's api error with the change and label", func(t *testing.T) {
		req := require.New(t)
		cause := errorz.NewFieldApiError(&errorz.FieldError{Reason: "bad", FieldName: "name", FieldValue: "x"})
		err := &apierror.ChangeSetError{Index: 2, Label: "svc", Cause: cause}

		apiErr := ToApiError(err)
		req.Equal("change 2 (svc): "+cause.Message, apiErr.Message)
		req.Equal(cause.Status, apiErr.Status)
		req.Equal(cause.AppCode, apiErr.AppCode)
		req.Same(cause.Cause, apiErr.Cause)
		req.Equal(errorz.InvalidFieldMessage, cause.Message, "the cause is not modified")
	})

	t.Run("maps a raw cause and omits the label when there is none", func(t *testing.T) {
		req := require.New(t)
		err := &apierror.ChangeSetError{Index: 0, Cause: boltz.NewNotFoundError("service", "id", "abc")}

		apiErr := ToApiError(err)
		req.Equal("change 0: "+errorz.NotFoundMessage, apiErr.Message)
		req.Equal(errorz.NotFoundStatus, apiErr.Status)
		var notFound *boltz.RecordNotFoundError
		req.True(errors.As(apiErr.Cause, &notFound))
	})

	t.Run("is found through wrapping", func(t *testing.T) {
		req := require.New(t)
		err := &apierror.ChangeSetError{Index: 1, Label: "a", Cause: errors.New("plain")}

		apiErr := ToApiError(errors.Join(err))
		req.Equal("change 1 (a): "+errorz.UnhandledMessage, apiErr.Message)
		req.Equal(errorz.UnhandledStatus, apiErr.Status)
	})
}
