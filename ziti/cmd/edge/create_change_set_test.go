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
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-openapi/strfmt"
	"github.com/openziti/edge-api/rest_model"
	"github.com/openziti/ziti/v2/ziti/util"
	"github.com/stretchr/testify/require"
)

func TestCreateChangeSet(t *testing.T) {
	t.Setenv("ZITI_CONFIG_DIR", t.TempDir())

	t.Run("the change set capability is found in the controller's version", func(t *testing.T) {
		req := require.New(t)
		o := &createChangeSetOptions{}
		req.True(o.supportsChangeSets(&rest_model.Version{Capabilities: []string{"OIDC_AUTH", string(rest_model.CapabilitiesCHANGESETS)}}))
		req.False(o.supportsChangeSets(&rest_model.Version{Capabilities: []string{"OIDC_AUTH"}}))
		req.False(o.supportsChangeSets(&rest_model.Version{}), "an older controller lists no capabilities")
		req.False(o.supportsChangeSets(nil))
	})

	t.Run("the request carries each change, body values as written", func(t *testing.T) {
		req := require.New(t)
		body := `{"name":"cfg","data":{"port":12345678901234567890,"ratio":1.50}}`
		changeSet, err := parseChangeSetFile("share.json", []byte(`{"changes":[
			{"entityType":"config","action":"create","referenceId":"config-cfg","body":`+body+`,"note":"hand edited"},
			{"entityType":"service","action":"delete","id":"${svc}","ifExists":true}]}`))
		req.NoError(err)

		request := changeSet.request()

		req.NoError(request.Validate(strfmt.Default))
		data, err := json.Marshal(request)
		req.NoError(err)
		sent := struct {
			Changes []struct {
				Body json.RawMessage `json:"body"`
			} `json:"changes"`
		}{}
		req.NoError(json.Unmarshal(data, &sent))
		req.Equal(body, string(sent.Changes[0].Body), "a body's values, numbers included, should go out as written")
		req.Nil(sent.Changes[1].Body)
		req.Equal("${svc}", request.Changes[1].ID)
		req.True(request.Changes[1].IfExists)
		req.NotContains(string(data), "hand edited", "fields the request doesn't define aren't sent")
	})

	t.Run("the report says what each change did", func(t *testing.T) {
		req := require.New(t)
		changeSet, err := parseChangeSetFile("share.json", []byte(`{"changes":[
			{"entityType":"config","action":"create","referenceId":"config-cfg","body":{"name":"cfg"}},
			{"entityType":"service","action":"patch","id":"${svc}","body":{}},
			{"entityType":"edge-router","action":"update","id":"er1","body":{}},
			{"entityType":"service-policy","action":"delete","id":"sp1","ifExists":true}]}`))
		req.NoError(err)
		results := []*rest_model.ChangeSetResult{
			{ReferenceID: "config-cfg", ID: Ptr("c1")}, {ID: Ptr("s1")}, {ID: Ptr("er1")}, {ID: Ptr("sp1")},
		}
		out := &bytes.Buffer{}
		o := &createChangeSetOptions{}
		o.Out = out

		req.NoError(o.report(changeSet, results))

		req.Equal("applied 4 changes from share.json\n"+
			"  0: created config cfg (${config-cfg}) with id c1\n"+
			"  1: patched service with id s1\n"+
			"  2: updated edge-router with id er1\n"+
			"  3: deleted service-policy with id sp1, or skipped it if it was already gone\n", out.String())
	})

	t.Run("a file that can't be applied is refused before the controller is asked", func(t *testing.T) {
		for content, message := range map[string]string{
			`{"changes":[]}`: "has no changes",
			`{"change":[]}`:  "is not a change set request",
		} {
			path := writeTestChangeSetContent(t, content)
			_, err := runTestCommand(newCreateChangeSetCmd, "-f", path)
			require.ErrorContains(t, err, message)
		}
	})

	t.Run("a file is read from standard input with -f -", func(t *testing.T) {
		out := &bytes.Buffer{}
		cmd := newCreateChangeSetCmd(out, io.Discard)
		cmd.SetArgs([]string{"-f", "-"})
		cmd.SetIn(strings.NewReader(`{"changes":[]}`))
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)

		err := cmd.Execute()

		require.ErrorContains(t, err, "standard input has no changes")
	})
}

func writeTestChangeSetContent(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "changes.json")
	require.NoError(t, os.WriteFile(path, []byte(content), 0600))
	return path
}

func TestCreateChangeSetAgainstController(t *testing.T) {
	t.Run("an older controller is refused before anything is sent", func(t *testing.T) {
		req := require.New(t)
		controller := newFakeChangeSetController(t, []string{"OIDC_AUTH"}, 0, 0)

		_, err := runTestCommand(newCreateChangeSetCmd, "-f", writeTestChangeSetContent(t, testTwoChangeSet))

		req.ErrorContains(err, "doesn't support change sets")
		req.Zero(controller.posts.Load(), "nothing should be sent to a controller without the capability")
	})

	t.Run("--timeout bounds the version request", func(t *testing.T) {
		req := require.New(t)
		controller := newFakeChangeSetController(t, []string{string(rest_model.CapabilitiesCHANGESETS)}, 3*time.Second, 0)
		start := time.Now()

		_, err := runTestCommand(newCreateChangeSetCmd, "-f", writeTestChangeSetContent(t, testTwoChangeSet), "--timeout", "1")

		req.Error(err)
		req.Less(time.Since(start), 2500*time.Millisecond, "the command should give up after its timeout")
		req.Zero(controller.posts.Load())
	})

	t.Run("--timeout bounds the change set request", func(t *testing.T) {
		req := require.New(t)
		newFakeChangeSetController(t, []string{string(rest_model.CapabilitiesCHANGESETS)}, 0, 3*time.Second)
		start := time.Now()

		_, err := runTestCommand(newCreateChangeSetCmd, "-f", writeTestChangeSetContent(t, testTwoChangeSet), "--timeout", "1")

		req.Error(err)
		req.Less(time.Since(start), 2500*time.Millisecond, "the command should give up after its timeout")
	})

	t.Run("an applied change set is reported", func(t *testing.T) {
		req := require.New(t)
		controller := newFakeChangeSetController(t, []string{string(rest_model.CapabilitiesCHANGESETS)}, 0, 0)

		out, err := runTestCommand(newCreateChangeSetCmd, "-f", writeTestChangeSetContent(t, testTwoChangeSet))

		req.NoError(err)
		req.EqualValues(1, controller.posts.Load())
		req.Contains(out, "applied 2 changes")
		req.Contains(out, "0: created service web (${service-web}) with id id-0")
		req.Contains(out, "1: deleted service with id id-1")
	})
}

const testTwoChangeSet = `{"changes":[
	{"entityType":"service","action":"create","referenceId":"service-web","body":{"name":"web"}},
	{"entityType":"service","action":"delete","id":"old"}]}`

// fakeChangeSetController stands in for a controller's management API, over TLS, with a CLI config
// logged in to it. It answers the version endpoint with its capabilities after versionDelay, and a
// change set with an id per change after postDelay.
type fakeChangeSetController struct {
	capabilities []string
	versionDelay time.Duration
	postDelay    time.Duration
	posts        atomic.Int32
}

func newFakeChangeSetController(t *testing.T, capabilities []string, versionDelay, postDelay time.Duration) *fakeChangeSetController {
	t.Helper()
	controller := &fakeChangeSetController{capabilities: capabilities, versionDelay: versionDelay, postDelay: postDelay}
	server := httptest.NewTLSServer(controller)
	t.Cleanup(server.Close)

	dir := t.TempDir()
	caFile := filepath.Join(dir, "ca.pem")
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	require.NoError(t, os.WriteFile(caFile, ca, 0600))
	config, err := json.Marshal(map[string]any{
		"default": "default",
		"edgeIdentities": map[string]any{
			"default": map[string]any{"url": server.URL + "/edge/management/v1", "token": "test", "caCert": caFile},
		},
	})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "ziti-cli.json"), config, 0600))

	t.Setenv("ZITI_CONFIG_DIR", dir)
	util.ReloadConfig()
	t.Cleanup(util.ReloadConfig)
	return controller
}

func (self *fakeChangeSetController) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/edge/management/v1/version":
		select {
		case <-time.After(self.versionDelay):
		case <-r.Context().Done():
			return
		}
		data, _ := json.Marshal(map[string]any{"data": map[string]any{"version": "v2.1.0", "capabilities": self.capabilities}, "meta": map[string]any{}})
		_, _ = w.Write(data)
	case r.Method == http.MethodPost && r.URL.Path == "/edge/management/v1/change-sets":
		self.posts.Add(1)
		request := &rest_model.ChangeSetCreate{}
		_ = json.NewDecoder(r.Body).Decode(request)
		select {
		case <-time.After(self.postDelay):
		case <-r.Context().Done():
			return
		}
		results := []map[string]any{}
		for i := range request.Changes {
			results = append(results, map[string]any{"id": fmt.Sprintf("id-%d", i)})
		}
		data, _ := json.Marshal(map[string]any{"data": results, "meta": map[string]any{}})
		_, _ = w.Write(data)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}
