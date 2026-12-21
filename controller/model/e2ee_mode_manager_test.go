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
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/openziti/ziti/v2/common/eid"
	"github.com/openziti/ziti/v2/common/netsettings"
	"github.com/openziti/ziti/v2/controller/change"
	"github.com/openziti/ziti/v2/controller/db"
	"github.com/openziti/ziti/v2/controller/fields"
	"github.com/openziti/ziti/v2/controller/models"
)

func newTestE2EEMode() *E2EEMode {
	return &E2EEMode{
		BaseEntity:  models.BaseEntity{Id: eid.New()},
		Name:        "custom-" + uuid.NewString(),
		Description: "a custom mode",
	}
}

func Test_E2EEModeManager_BuiltInModes(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Cleanup()

	for _, name := range []netsettings.E2EEMode{netsettings.E2EEModeTLS13, netsettings.E2EEModeLibsodium} {
		t.Run(string(name), func(t *testing.T) {
			ctx.NextTest(t)

			mode, err := ctx.managers.E2EEMode.ReadByName(string(name))

			ctx.NoError(err)
			ctx.Equal(string(name), mode.Name)
			ctx.Equal(string(name), mode.Id, "a built-in mode's id is its name on every controller")
			ctx.True(mode.IsSystem, "a built-in mode is a system entity")
			ctx.NotEmpty(mode.Description)

			t.Run("rejects update", func(t *testing.T) {
				ctx.NextTest(t)
				changed := &E2EEMode{BaseEntity: models.BaseEntity{Id: mode.Id}, Name: mode.Name, Description: "changed"}

				err := ctx.managers.E2EEMode.Update(changed, nil, change.New())

				ctx.Error(err)
				after, readErr := ctx.managers.E2EEMode.Read(mode.Id)
				ctx.NoError(readErr)
				ctx.Equal(mode.Description, after.Description, "a rejected update should leave the description as it was")
			})

			t.Run("rejects delete", func(t *testing.T) {
				ctx.NextTest(t)

				err := ctx.managers.E2EEMode.Delete(mode.Id, change.New())

				ctx.Error(err)
				_, readErr := ctx.managers.E2EEMode.Read(mode.Id)
				ctx.NoError(readErr, "a rejected delete should leave the mode in place")
			})
		})
	}
}

func Test_E2EEModeManager_CustomMode(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Cleanup()
	mode := newTestE2EEMode()
	mode.Tags = map[string]interface{}{"owner": "test"}

	err := ctx.managers.E2EEMode.Create(mode, change.New())

	ctx.NoError(err)
	created, err := ctx.managers.E2EEMode.ReadByName(mode.Name)
	ctx.NoError(err)
	ctx.Equal(mode.Id, created.Id)
	ctx.Equal(mode.Name, created.Name)
	ctx.Equal("a custom mode", created.Description, "the description should survive the command round trip")
	ctx.Equal("test", created.Tags["owner"], "the tags should survive the command round trip")
	ctx.False(created.IsSystem, "a mode created through the manager is not built in")

	t.Run("rejects a second mode with the same name", func(t *testing.T) {
		ctx.NextTest(t)
		duplicate := newTestE2EEMode()
		duplicate.Name = mode.Name

		err := ctx.managers.E2EEMode.Create(duplicate, change.New())

		ctx.Error(err)
	})

	t.Run("replace changes the description and keeps the name", func(t *testing.T) {
		ctx.NextTest(t)
		replacement := &E2EEMode{
			BaseEntity:  models.BaseEntity{Id: mode.Id},
			Name:        "renamed-" + uuid.NewString(),
			Description: "replaced",
		}

		err := ctx.managers.E2EEMode.Update(replacement, nil, change.New())

		ctx.NoError(err)
		after, err := ctx.managers.E2EEMode.Read(mode.Id)
		ctx.NoError(err)
		ctx.Equal("replaced", after.Description)
		ctx.Equal(mode.Name, after.Name, "a mode's name is immutable")
	})

	t.Run("patch of the name changes nothing", func(t *testing.T) {
		ctx.NextTest(t)
		before, err := ctx.managers.E2EEMode.Read(mode.Id)
		ctx.NoError(err)
		patch := &E2EEMode{
			BaseEntity:  models.BaseEntity{Id: mode.Id},
			Name:        "renamed-" + uuid.NewString(),
			Description: "not named in the patch",
		}
		checker := fields.UpdatedFieldsMap{db.FieldName: struct{}{}}

		err = ctx.managers.E2EEMode.Update(patch, checker, change.New())

		ctx.NoError(err)
		after, err := ctx.managers.E2EEMode.Read(mode.Id)
		ctx.NoError(err)
		ctx.Equal(mode.Name, after.Name, "a mode's name is immutable")
		ctx.Equal(before.Description, after.Description, "a patch writes only the fields it names")
	})

	t.Run("delete removes it", func(t *testing.T) {
		ctx.NextTest(t)
		doomed := newTestE2EEMode()
		ctx.NoError(ctx.managers.E2EEMode.Create(doomed, change.New()))

		err := ctx.managers.E2EEMode.Delete(doomed.Id, change.New())

		ctx.NoError(err)
		_, err = ctx.managers.E2EEMode.Read(doomed.Id)
		ctx.Error(err, "a deleted mode should not be readable")
	})
}

func Test_E2EEModeManager_AllowedModes(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Cleanup()
	path := netsettings.E2EEAllowedModes.Path()

	t.Run("a custom mode can be allowed", func(t *testing.T) {
		ctx.NextTest(t)
		mode := newTestE2EEMode()
		ctx.NoError(ctx.managers.E2EEMode.Create(mode, change.New()))
		value := netsettings.Value{Type: netsettings.TypeStringList, StringList: []string{mode.Name, "tls13"}}

		err := ctx.managers.NetworkSetting.Set(path, value, nil, change.New())

		ctx.NoError(err)
		ctx.Equal([]netsettings.E2EEMode{netsettings.E2EEMode(mode.Name), netsettings.E2EEModeTLS13}, netsettings.E2EEAllowedModes.Load(ctx.GetNetworkSettings()))

		t.Run("deleting it removes its name from the allowed modes", func(t *testing.T) {
			ctx.NextTest(t)

			err := ctx.managers.E2EEMode.Delete(mode.Id, change.New())

			ctx.NoError(err)
			stored, err := ctx.managers.NetworkSetting.Read(path)
			ctx.NoError(err)
			ctx.Equal([]string{"tls13"}, stored.Value.StringList, "the stored list keeps the other names in order")
			ctx.Equal([]netsettings.E2EEMode{netsettings.E2EEModeTLS13}, netsettings.E2EEAllowedModes.Load(ctx.GetNetworkSettings()), "the value in effect follows the stored list")

			t.Run("its name can no longer be allowed", func(t *testing.T) {
				ctx.NextTest(t)

				err := ctx.managers.NetworkSetting.Set(path, value, nil, change.New())

				ctx.Error(err)
			})
		})
	})

	t.Run("a name no mode has is refused", func(t *testing.T) {
		ctx.NextTest(t)
		before := netsettings.E2EEAllowedModes.Load(ctx.GetNetworkSettings())
		value := netsettings.Value{Type: netsettings.TypeStringList, StringList: []string{"tls13", "custom-" + uuid.NewString()}}

		err := ctx.managers.NetworkSetting.Set(path, value, nil, change.New())

		ctx.Error(err)
		ctx.Equal(before, netsettings.E2EEAllowedModes.Load(ctx.GetNetworkSettings()), "a refused value stores nothing")
	})

	t.Run("a batch holding a name no mode has is refused", func(t *testing.T) {
		ctx.NextTest(t)
		before := netsettings.E2EEAllowedModes.Load(ctx.GetNetworkSettings())
		values := map[string]netsettings.Value{
			path: {Type: netsettings.TypeStringList, StringList: []string{"custom-" + uuid.NewString()}},
		}

		err := ctx.managers.NetworkSetting.SetBatch(values, change.New())

		ctx.Error(err)
		ctx.Equal(before, netsettings.E2EEAllowedModes.Load(ctx.GetNetworkSettings()), "a refused batch stores nothing")
	})

	t.Run("the reserved name legacy is refused", func(t *testing.T) {
		ctx.NextTest(t)
		value := netsettings.Value{Type: netsettings.TypeStringList, StringList: []string{"tls13", "legacy"}}

		err := ctx.managers.NetworkSetting.Set(path, value, nil, change.New())

		ctx.Error(err)
	})

	t.Run("deleting the only allowed mode is refused", func(t *testing.T) {
		ctx.NextTest(t)
		mode := newTestE2EEMode()
		ctx.NoError(ctx.managers.E2EEMode.Create(mode, change.New()))
		value := netsettings.Value{Type: netsettings.TypeStringList, StringList: []string{mode.Name}}
		ctx.NoError(ctx.managers.NetworkSetting.Set(path, value, nil, change.New()))

		err := ctx.managers.E2EEMode.Delete(mode.Id, change.New())

		ctx.Error(err)
		_, readErr := ctx.managers.E2EEMode.Read(mode.Id)
		ctx.NoError(readErr, "a refused delete leaves the mode in place")
		stored, readErr := ctx.managers.NetworkSetting.Read(path)
		ctx.NoError(readErr)
		ctx.Equal([]string{mode.Name}, stored.Value.StringList, "a refused delete leaves the allowed modes as they were")
	})

	t.Run("deleting a mode that is not allowed leaves the allowed modes as they were", func(t *testing.T) {
		ctx.NextTest(t)
		mode := newTestE2EEMode()
		ctx.NoError(ctx.managers.E2EEMode.Create(mode, change.New()))
		value := netsettings.Value{Type: netsettings.TypeStringList, StringList: []string{"libsodium", "tls13"}}
		ctx.NoError(ctx.managers.NetworkSetting.Set(path, value, nil, change.New()))
		before, err := ctx.managers.NetworkSetting.Read(path)
		ctx.NoError(err)

		err = ctx.managers.E2EEMode.Delete(mode.Id, change.New())

		ctx.NoError(err)
		after, err := ctx.managers.NetworkSetting.Read(path)
		ctx.NoError(err)
		ctx.Equal([]string{"libsodium", "tls13"}, after.Value.StringList)
		ctx.True(before.UpdatedAt.Equal(after.UpdatedAt), "a delete that changes nothing leaves the stored change time")
	})

	t.Run("deleting a mode while the allowed modes are at their default leaves nothing stored", func(t *testing.T) {
		ctx.NextTest(t)
		mode := newTestE2EEMode()
		ctx.NoError(ctx.managers.E2EEMode.Create(mode, change.New()))
		ctx.NoError(ctx.managers.NetworkSetting.Delete(path, change.New()))

		err := ctx.managers.E2EEMode.Delete(mode.Id, change.New())

		ctx.NoError(err)
		_, err = ctx.managers.NetworkSetting.Read(path)
		ctx.Error(err, "the default holds no custom mode, so the delete stores no value")
	})
}

func Test_E2EEModeManager_CreateRejectsInvalidName(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Cleanup()

	names := map[string]string{
		"reserved name":   string(netsettings.E2EEModeLegacy),
		"empty":           "",
		"upper case":      "Custom",
		"comma":           "custom,mode",
		"over the length": strings.Repeat("a", netsettings.E2EEModeNameMaxLength+1),
	}

	for label, name := range names {
		t.Run(label, func(t *testing.T) {
			ctx.NextTest(t)
			mode := newTestE2EEMode()
			mode.Name = name

			err := ctx.managers.E2EEMode.Create(mode, change.New())

			ctx.Error(err)
			_, readErr := ctx.managers.E2EEMode.Read(mode.Id)
			ctx.Error(readErr, "a rejected create should store nothing")
		})
	}
}
