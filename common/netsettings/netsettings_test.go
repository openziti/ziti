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

package netsettings

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

type testMode string

func newTestPath() string {
	return "test." + uuid.NewString()
}

func Test_Register_HandleLoadsDefault(t *testing.T) {
	path := newTestPath()

	values := NewValues()

	handle, err := register(Setting[time.Duration]{Path: path, Type: TypeDuration, Default: 30 * time.Minute})

	require.NoError(t, err)
	require.Equal(t, 30*time.Minute, handle.Load(values))
	value, source, _ := values.State(Lookup(path))
	require.Equal(t, Value{Type: TypeDuration, Duration: 30 * time.Minute}, value)
	require.Equal(t, SourceDefault, source)
}

func Test_Register_RejectsDuplicatePath(t *testing.T) {
	path := newTestPath()
	_, err := register(Setting[bool]{Path: path, Type: TypeBool})
	require.NoError(t, err)

	_, err = register(Setting[bool]{Path: path, Type: TypeBool})

	require.Error(t, err)
}

func Test_Register_RejectsTypeThatDoesNotHoldT(t *testing.T) {
	_, err := register(Setting[bool]{Path: newTestPath(), Type: TypeString})

	require.Error(t, err)
}

func Test_Register_RejectsPublishedSecret(t *testing.T) {
	_, err := register(Setting[string]{
		Path:                     newTestPath(),
		Type:                     TypeString,
		Secret:                   true,
		PublishToVersionEndpoint: PublishToAnonymous,
	})

	require.Error(t, err)
}

func Test_Values_Store_NotifiesSubscriber(t *testing.T) {
	path := newTestPath()
	handle, err := register(Setting[[]testMode]{Path: path, Type: TypeEnumList, Default: []testMode{"a", "b"}})
	require.NoError(t, err)
	values := NewValues()
	var changes []Change[[]testMode]
	initial, _ := handle.Subscribe(values, func(change Change[[]testMode]) {
		changes = append(changes, change)
	})
	changedAt := time.Now().UTC()

	err = values.Store(Lookup(path), Value{Type: TypeStringList, StringList: []string{"b"}}, SourceStored, changedAt)

	require.NoError(t, err)
	require.Equal(t, []testMode{"a", "b"}, initial)
	require.Equal(t, []testMode{"b"}, handle.Load(values))
	require.Len(t, changes, 1)
	require.Equal(t, Change[[]testMode]{
		Path:      path,
		Old:       []testMode{"a", "b"},
		New:       []testMode{"b"},
		ChangedAt: changedAt,
		Source:    SourceStored,
	}, changes[0])
}

func Test_Values_Store_EqualValueNotifiesNobodyAndUpdatesSource(t *testing.T) {
	path := newTestPath()
	handle, err := register(Setting[bool]{Path: path, Type: TypeBool, Default: true})
	require.NoError(t, err)
	values := NewValues()
	notified := 0
	handle.Subscribe(values, func(Change[bool]) {
		notified++
	})
	changedAt := time.Now().UTC()

	err = values.Store(Lookup(path), Value{Type: TypeBool, Bool: true}, SourceStored, changedAt)

	require.NoError(t, err)
	require.Equal(t, 0, notified)
	_, source, storedAt := values.State(Lookup(path))
	require.Equal(t, SourceStored, source)
	require.Equal(t, changedAt, storedAt)
}

func Test_Values_StoreDefault_ReturnsPathToDefault(t *testing.T) {
	path := newTestPath()
	handle, err := register(Setting[int64]{Path: path, Type: TypeInt, Default: 5})
	require.NoError(t, err)
	values := NewValues()
	require.NoError(t, values.Store(Lookup(path), Value{Type: TypeInt, Int: 9}, SourceStored, time.Now()))

	values.StoreDefault(Lookup(path), time.Now())

	require.Equal(t, int64(5), handle.Load(values))
	_, source, _ := values.State(Lookup(path))
	require.Equal(t, SourceDefault, source)
}

func Test_Values_Store_LeavesOtherValuesAtDefault(t *testing.T) {
	path := newTestPath()
	handle, err := register(Setting[int64]{Path: path, Type: TypeInt, Default: 5})
	require.NoError(t, err)
	stored := NewValues()
	other := NewValues()
	notified := 0
	handle.Subscribe(other, func(Change[int64]) {
		notified++
	})

	err = stored.Store(Lookup(path), Value{Type: TypeInt, Int: 9}, SourceStored, time.Now())

	require.NoError(t, err)
	require.Equal(t, int64(9), handle.Load(stored))
	require.Equal(t, int64(5), handle.Load(other), "a store into one Values must not change another")
	require.Equal(t, 0, notified, "a subscriber of one Values must not hear a store into another")
}

func Test_Values_HoldsSettingRegisteredAfterItWasCreated(t *testing.T) {
	values := NewValues()
	path := newTestPath()

	handle, err := register(Setting[bool]{Path: path, Type: TypeBool, Default: true})

	require.NoError(t, err)
	require.True(t, handle.Load(values))
	require.NoError(t, values.Store(Lookup(path), Value{Type: TypeBool}, SourceStored, time.Now()))
	require.False(t, handle.Load(values))
}

func Test_Handle_Subscribe_RemovedListenerIsNotNotified(t *testing.T) {
	path := newTestPath()
	handle, err := register(Setting[bool]{Path: path, Type: TypeBool})
	require.NoError(t, err)
	values := NewValues()
	notified := 0
	_, remove := handle.Subscribe(values, func(Change[bool]) {
		notified++
	})
	remove()

	err = values.Store(Lookup(path), Value{Type: TypeBool, Bool: true}, SourceStored, time.Now())

	require.NoError(t, err)
	require.Equal(t, 0, notified)
}

func Test_Handle_Load_ReturnsCopyOfList(t *testing.T) {
	handle, err := register(Setting[[]string]{Path: newTestPath(), Type: TypeStringList, Default: []string{"a", "b"}})
	require.NoError(t, err)
	values := NewValues()
	first := handle.Load(values)

	first[0] = "changed"

	require.Equal(t, []string{"a", "b"}, handle.Load(values))
}

func Test_Validate_RejectsUnregisteredPath(t *testing.T) {
	path := newTestPath()

	err := NewValues().Validate(map[string]Value{path: {Type: TypeBool}})

	var validationErr *ValidationError
	require.ErrorAs(t, err, &validationErr)
	require.Equal(t, path, validationErr.Path)
}

func Test_Validate_RejectsWrongType(t *testing.T) {
	path := newTestPath()
	_, err := register(Setting[bool]{Path: path, Type: TypeBool})
	require.NoError(t, err)

	err = NewValues().Validate(map[string]Value{path: {Type: TypeString, String: "true"}})

	require.Error(t, err)
}

func Test_Validate_RejectsValueOutsideAllowed(t *testing.T) {
	path := newTestPath()
	_, err := register(Setting[testMode]{Path: path, Type: TypeEnum, Allowed: []string{"a", "b"}, Default: "a"})
	require.NoError(t, err)

	err = NewValues().Validate(map[string]Value{path: {Type: TypeString, String: "c"}})

	require.Error(t, err)
}

func Test_Validate_RejectsDuplicateListItem(t *testing.T) {
	path := newTestPath()
	_, err := register(Setting[[]string]{Path: path, Type: TypeStringList})
	require.NoError(t, err)

	err = NewValues().Validate(map[string]Value{path: {Type: TypeStringList, StringList: []string{"a", "a"}}})

	require.Error(t, err)
}

func Test_Validate_RunsSettingValidate(t *testing.T) {
	path := newTestPath()
	_, err := register(Setting[int64]{Path: path, Type: TypeInt, Validate: rejectNegative})
	require.NoError(t, err)

	err = NewValues().Validate(map[string]Value{path: {Type: TypeInt, Int: -1}})

	var validationErr *ValidationError
	require.ErrorAs(t, err, &validationErr)
	require.Equal(t, "must not be negative", validationErr.Reason)
}

func rejectNegative(value int64) error {
	if value < 0 {
		return errors.New("must not be negative")
	}
	return nil
}

func Test_Validate_E2EEAllowedModes(t *testing.T) {
	t.Run("accepts the built-in modes in either order", func(t *testing.T) {
		value := Value{Type: TypeStringList, StringList: []string{"libsodium", "tls13"}}

		err := NewValues().Validate(map[string]Value{E2EEAllowedModes.Path(): value})

		require.NoError(t, err)
	})

	t.Run("rejects an empty list", func(t *testing.T) {
		value := Value{Type: TypeStringList}

		err := NewValues().Validate(map[string]Value{E2EEAllowedModes.Path(): value})

		require.Error(t, err)
	})

	t.Run("accepts a name that is not built in", func(t *testing.T) {
		value := Value{Type: TypeStringList, StringList: []string{"tls13", "rot13"}}

		err := NewValues().Validate(map[string]Value{E2EEAllowedModes.Path(): value})

		require.NoError(t, err, "the controller decides whether a well-formed name belongs to a mode")
	})

	t.Run("rejects the reserved name legacy", func(t *testing.T) {
		value := Value{Type: TypeStringList, StringList: []string{"tls13", "legacy"}}

		err := NewValues().Validate(map[string]Value{E2EEAllowedModes.Path(): value})

		require.Error(t, err)
	})

	t.Run("rejects a name that is not well formed", func(t *testing.T) {
		value := Value{Type: TypeStringList, StringList: []string{"tls13", "Not_A_Mode"}}

		err := NewValues().Validate(map[string]Value{E2EEAllowedModes.Path(): value})

		require.Error(t, err)
	})

	t.Run("rejects a duplicate", func(t *testing.T) {
		value := Value{Type: TypeStringList, StringList: []string{"tls13", "tls13"}}

		err := NewValues().Validate(map[string]Value{E2EEAllowedModes.Path(): value})

		require.Error(t, err)
	})
}

func Test_ValueFromText(t *testing.T) {
	t.Run("splits a list on commas and keeps its order", func(t *testing.T) {
		value, err := ValueFromText(TypeEnumList, "tls13,libsodium")

		require.NoError(t, err)
		require.Equal(t, Value{Type: TypeStringList, StringList: []string{"tls13", "libsodium"}}, value)
	})

	t.Run("parses a duration", func(t *testing.T) {
		value, err := ValueFromText(TypeDuration, "30m")

		require.NoError(t, err)
		require.Equal(t, Value{Type: TypeDuration, Duration: 30 * time.Minute}, value)
	})

	t.Run("rejects text that is not a bool", func(t *testing.T) {
		_, err := ValueFromText(TypeBool, "maybe")

		require.Error(t, err)
	})
}

func Test_Value_JSONRoundTrip(t *testing.T) {
	t.Run("a duration is a string in JSON", func(t *testing.T) {
		value := Value{Type: TypeDuration, Duration: 90 * time.Second}

		result, err := ValueFromJSON(TypeDuration, value.ToJSON())

		require.NoError(t, err)
		require.Equal(t, "1m30s", value.ToJSON())
		require.Equal(t, value, result)
	})

	t.Run("a list read from JSON keeps its order", func(t *testing.T) {
		result, err := ValueFromJSON(TypeEnumList, []any{"tls13", "libsodium"})

		require.NoError(t, err)
		require.Equal(t, Value{Type: TypeStringList, StringList: []string{"tls13", "libsodium"}}, result)
	})

	t.Run("a string is not a bool", func(t *testing.T) {
		_, err := ValueFromJSON(TypeBool, "true")

		require.Error(t, err)
	})
}

func Test_ParseE2EESupportedModes(t *testing.T) {
	valid := map[string][]E2EEMode{
		"tls13":                   {"tls13"},
		"tls13,libsodium":         {"tls13", "libsodium"},
		"libsodium,my-mode,tls13": {"libsodium", "my-mode", "tls13"},
	}
	for header, expected := range valid {
		t.Run("parses "+header, func(t *testing.T) {
			modes, err := ParseE2EESupportedModes([]byte(header))

			require.NoError(t, err)
			require.Equal(t, expected, modes)
		})
	}

	invalid := map[string][]byte{
		"an empty header":   {},
		"a nil header":      nil,
		"a space":           []byte("tls13, libsodium"),
		"a trailing comma":  []byte("tls13,"),
		"a leading comma":   []byte(",tls13"),
		"an empty name":     []byte("tls13,,libsodium"),
		"the reserved name": []byte("tls13,legacy"),
		"an upper case":     []byte("TLS13"),
		"bytes not UTF-8":   {0xff, 0xfe},
		"a NUL":             {'t', 'l', 's', '1', '3', 0},
		"a name too long":   []byte(strings.Repeat("a", E2EEModeNameMaxLength+1)),
	}
	for name, header := range invalid {
		t.Run("rejects "+name, func(t *testing.T) {
			modes, err := ParseE2EESupportedModes(header)

			require.Error(t, err)
			require.Nil(t, modes)
		})
	}
}

func Test_ValidateE2EEModeName(t *testing.T) {
	valid := []string{"tls13", "libsodium", "a", "my-mode-2", strings.Repeat("a", E2EEModeNameMaxLength)}
	for _, name := range valid {
		t.Run("accepts "+name, func(t *testing.T) {
			err := ValidateE2EEModeName(name)

			require.NoError(t, err)
		})
	}

	invalid := map[string]string{
		"empty":           "",
		"reserved name":   string(E2EEModeLegacy),
		"upper case":      "TLS13",
		"comma":           "tls13,libsodium",
		"space":           "my mode",
		"underscore":      "my_mode",
		"non ASCII":       "m\u00f6de",
		"over the length": strings.Repeat("a", E2EEModeNameMaxLength+1),
	}
	for label, name := range invalid {
		t.Run("rejects "+label, func(t *testing.T) {
			err := ValidateE2EEModeName(name)

			require.Error(t, err)
		})
	}
}
