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

package apierror

import "fmt"

// ChangeSetError attributes an error to one change of a change set. Index is the change's
// position in the submitted change set, counting from zero, and Label is its referenceId, empty
// when it declared none. Cause is what the change would have failed with on its own.
type ChangeSetError struct {
	Index int
	Label string
	Cause error
}

func (e *ChangeSetError) Error() string {
	return e.Prefix() + ": " + e.Cause.Error()
}

func (e *ChangeSetError) Unwrap() error {
	return e.Cause
}

// Prefix names the failing change the way API messages do: "change 2 (svc)", or "change 2" with
// no label.
func (e *ChangeSetError) Prefix() string {
	if e.Label == "" {
		return fmt.Sprintf("change %d", e.Index)
	}
	return fmt.Sprintf("change %d (%s)", e.Index, e.Label)
}
