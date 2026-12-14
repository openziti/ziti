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

package edge

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/go-openapi/strfmt"
	"github.com/openziti/edge-api/rest_model"
	"github.com/stretchr/testify/require"
)

func TestChangeSetFile(t *testing.T) {
	t.Run("a missing file is an empty change set, created on save", func(t *testing.T) {
		req := require.New(t)
		path := filepath.Join(t.TempDir(), "changes.json")

		file, err := loadChangeSetFile(path)
		req.NoError(err)
		req.Empty(file.changes)
		req.NoError(file.add(&changeSetChange{
			EntityType:  rest_model.ChangeSetEntityTypeService,
			Action:      rest_model.ChangeSetActionCreate,
			ReferenceId: "service-web",
			Body:        json.RawMessage(`{"name":"web"}`),
		}))
		req.NoError(file.save())

		reloaded, err := loadChangeSetFile(path)
		req.NoError(err)
		req.Len(reloaded.changes, 1)
		req.Equal("service-web", reloaded.changes[0].ReferenceId)
		req.Equal("web", reloaded.changes[0].name())
		if runtime.GOOS != "windows" {
			info, err := os.Stat(path)
			req.NoError(err)
			req.Equal(os.FileMode(0600), info.Mode().Perm(), "a new file may hold config data, so only its owner reads it")
		}
	})

	t.Run("changes already in the file are written back exactly", func(t *testing.T) {
		req := require.New(t)
		path := filepath.Join(t.TempDir(), "changes.json")
		existing := `{"entityType":"config","action":"create","referenceId":"cfg","body":{"name":"cfg","data":{"port":12345678901234567890,"ratio":1.50}},"note":"hand edited"}`
		req.NoError(os.WriteFile(path, []byte(`{"changes":[`+existing+`]}`), 0640))

		file, err := loadChangeSetFile(path)
		req.NoError(err)
		req.NoError(file.add(&changeSetChange{EntityType: rest_model.ChangeSetEntityTypeService, Action: rest_model.ChangeSetActionDelete, Id: "abc"}))
		req.NoError(file.save())

		data, err := os.ReadFile(path)
		req.NoError(err)
		written := struct {
			Changes []json.RawMessage `json:"changes"`
		}{}
		req.NoError(json.Unmarshal(data, &written))
		req.Len(written.Changes, 2)
		compacted := &bytes.Buffer{}
		req.NoError(json.Compact(compacted, written.Changes[0]))
		req.Equal(existing, compacted.String(), "numbers and fields the CLI doesn't know should survive an append")
		if runtime.GOOS != "windows" {
			info, err := os.Stat(path)
			req.NoError(err)
			req.Equal(os.FileMode(0640), info.Mode().Perm(), "an existing file should keep its mode")
		}
	})

	t.Run("whitespace after the request is fine", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "changes.json")
		require.NoError(t, os.WriteFile(path, []byte(`{"changes":[{"entityType":"service","action":"delete","id":"x"}]}`+"\n\n  \n"), 0600))

		file, err := loadChangeSetFile(path)

		require.NoError(t, err)
		require.Len(t, file.changes, 1)
	})

	t.Run("a file that isn't a change set request is refused and left alone", func(t *testing.T) {
		for name, content := range map[string]string{
			"not JSON":            `changes:`,
			"an unknown field":    `{"changes":[],"other":1}`,
			"not an object":       `[1,2]`,
			"a change of strings": `{"changes":["abc"]}`,
			"two requests":        `{"changes":[]}` + "\n" + `{"changes":[{"entityType":"service","action":"delete","id":"x"}]}`,
			"text after":          `{"changes":[]} trailing`,
		} {
			t.Run(name, func(t *testing.T) {
				req := require.New(t)
				path := filepath.Join(t.TempDir(), "changes.json")
				req.NoError(os.WriteFile(path, []byte(content), 0600))

				_, err := loadChangeSetFile(path)

				req.Error(err)
				req.Contains(err.Error(), "is not a change set request")
				data, err := os.ReadFile(path)
				req.NoError(err)
				req.Equal(content, string(data))
			})
		}
	})
}

// newTestChangeSetFile returns an empty change set backed by a file in a temp dir.
func newTestChangeSetFile(t *testing.T) *changeSetFile {
	t.Helper()
	file, err := loadChangeSetFile(filepath.Join(t.TempDir(), "changes.json"))
	require.NoError(t, err)
	return file
}

// addTestCreate adds a create of entityType named name, with a generated label, and returns the label.
func addTestCreate(t *testing.T, file *changeSetFile, entityType rest_model.ChangeSetEntityType, name string) string {
	t.Helper()
	label, err := file.newLabel(entityType, name, "")
	require.NoError(t, err)
	body, err := json.Marshal(map[string]string{"name": name})
	require.NoError(t, err)
	require.NoError(t, file.add(&changeSetChange{EntityType: entityType, Action: rest_model.ChangeSetActionCreate, ReferenceId: label, Body: body}))
	return label
}

func TestChangeSetFileLabels(t *testing.T) {
	t.Run("a label is generated from the type and name", func(t *testing.T) {
		file := newTestChangeSetFile(t)
		require.Equal(t, "service-web", addTestCreate(t, file, rest_model.ChangeSetEntityTypeService, "web"))
		require.Equal(t, "config-web", addTestCreate(t, file, rest_model.ChangeSetEntityTypeConfig, "web"), "the type keeps entities that share a name apart")
		require.Equal(t, "service-policy-web_dial-2-", addTestCreate(t, file, rest_model.ChangeSetEntityTypeServiceDashPolicy, "web_dial.2Ü"))
	})

	t.Run("a generated label is made unique", func(t *testing.T) {
		file := newTestChangeSetFile(t)
		require.Equal(t, "service-web-app", addTestCreate(t, file, rest_model.ChangeSetEntityTypeService, "web.app"))
		require.Equal(t, "service-web-app-2", addTestCreate(t, file, rest_model.ChangeSetEntityTypeService, "web app"))
		require.Equal(t, "service-web-app-3", addTestCreate(t, file, rest_model.ChangeSetEntityTypeService, "web/app"))
	})

	t.Run("a long name is cut to the label limit, suffix included", func(t *testing.T) {
		file := newTestChangeSetFile(t)
		name := strings.Repeat("x", 100)
		first := addTestCreate(t, file, rest_model.ChangeSetEntityTypeService, name)
		second := addTestCreate(t, file, rest_model.ChangeSetEntityTypeService, name)
		require.Len(t, first, changeSetMaxLabelLen)
		require.Len(t, second, changeSetMaxLabelLen)
		require.True(t, strings.HasSuffix(second, "-2"))
	})

	t.Run("a given label is used if it is valid and unused", func(t *testing.T) {
		file := newTestChangeSetFile(t)
		addTestCreate(t, file, rest_model.ChangeSetEntityTypeService, "web")

		label, err := file.newLabel(rest_model.ChangeSetEntityTypeService, "other", "svc")
		require.NoError(t, err)
		require.Equal(t, "svc", label)

		_, err = file.newLabel(rest_model.ChangeSetEntityTypeService, "other", "service-web")
		require.ErrorContains(t, err, "already used")
		for _, invalid := range []string{"1svc", "svc.web", "-svc", strings.Repeat("s", changeSetMaxLabelLen+1)} {
			_, err = file.newLabel(rest_model.ChangeSetEntityTypeService, "other", invalid)
			require.ErrorContains(t, err, "invalid change set label", invalid)
		}
	})

	t.Run("lookup finds earlier creates by type and name only", func(t *testing.T) {
		file := newTestChangeSetFile(t)
		label := addTestCreate(t, file, rest_model.ChangeSetEntityTypeService, "web")
		addTestCreate(t, file, rest_model.ChangeSetEntityTypeConfig, "cfg")
		require.NoError(t, file.add(&changeSetChange{
			EntityType: rest_model.ChangeSetEntityTypeService, Action: rest_model.ChangeSetActionPatch, Id: "abc",
			Body: json.RawMessage(`{"name":"renamed"}`),
		}))
		require.NoError(t, file.add(&changeSetChange{
			EntityType: rest_model.ChangeSetEntityTypeService, Action: rest_model.ChangeSetActionCreate,
			Body: json.RawMessage(`{"name":"unlabelled"}`),
		}))

		found, ok, err := file.labelFor(rest_model.ChangeSetEntityTypeService, "web")
		require.NoError(t, err)
		require.True(t, ok)
		require.Equal(t, label, found)

		_, ok, err = file.labelFor(rest_model.ChangeSetEntityTypeService, "cfg")
		require.NoError(t, err)
		require.False(t, ok, "a config's name should not satisfy a service lookup")
		_, ok, err = file.labelFor(rest_model.ChangeSetEntityTypeService, "renamed")
		require.NoError(t, err)
		require.False(t, ok, "a patch doesn't create anything to refer to")
		_, ok, err = file.labelFor(rest_model.ChangeSetEntityTypeService, "unlabelled")
		require.True(t, ok)
		require.ErrorContains(t, err, "has no referenceId", "a create without a label can't be referred to")
	})

	t.Run("a built file is a valid change set request", func(t *testing.T) {
		req := require.New(t)
		file := newTestChangeSetFile(t)
		for collection, entityType := range changeSetEntityTypes {
			addTestCreate(t, file, entityType, collection+" ünïcode/"+strings.Repeat("n", 80))
		}
		req.NoError(file.add(&changeSetChange{EntityType: rest_model.ChangeSetEntityTypeService, Action: rest_model.ChangeSetActionDelete, Id: "${service-web}", IfExists: true}))
		req.NoError(file.save())

		data, err := os.ReadFile(file.path)
		req.NoError(err)
		request := &rest_model.ChangeSetCreate{}
		req.NoError(json.Unmarshal(data, request))
		req.NoError(request.Validate(strfmt.Default))
		req.Len(request.Changes, len(changeSetEntityTypes)+1)
	})
}
