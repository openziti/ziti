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

package changeset

import (
	"testing"

	"github.com/openziti/edge-api/rest_model"
	"github.com/openziti/ziti/v2/controller/change"
	"github.com/openziti/ziti/v2/controller/fields"
	"github.com/stretchr/testify/require"
)

type noopDeleter struct{}

func (noopDeleter) Delete(string, *change.Context) error         { return nil }
func (noopDeleter) DeleteIfExists(string, *change.Context) error { return nil }

func TestRegistry(t *testing.T) {
	widget := EntityType{Name: "widget", Permission: "widget"}
	create := func(Actor, *rest_model.ConfigTypeCreate) (string, error) { return "id", nil }

	t.Run("one type holds its actions and is listed once", func(t *testing.T) {
		req := require.New(t)
		r := NewRegistry()
		r.RegisterCreate(widget, nil, create)
		r.RegisterPatch(widget, nil, func(Actor, string, *rest_model.ConfigTypePatch, fields.UpdatedFields) error { return nil })
		r.RegisterDelete(widget, noopDeleter{})

		req.Equal([]string{"widget"}, r.EntityTypes())
		entry := r.lookup("widget")
		req.True(entry.supports(ActionCreate))
		req.False(entry.supports(ActionUpdate))
		req.True(entry.supports(ActionPatch))
		req.True(entry.supports(ActionDelete))
		req.Nil(r.lookup("gadget"))
	})

	t.Run("an action registered twice panics", func(t *testing.T) {
		r := NewRegistry()
		r.RegisterCreate(widget, nil, create)
		require.PanicsWithValue(t, "change set create of widget registered twice", func() {
			r.RegisterCreate(widget, nil, create)
		})
	})

	t.Run("a type registered under two permission names panics", func(t *testing.T) {
		r := NewRegistry()
		r.RegisterCreate(widget, nil, create)
		require.Panics(t, func() {
			r.RegisterDelete(EntityType{Name: "widget", Permission: "gadget"}, noopDeleter{})
		})
	})
}
