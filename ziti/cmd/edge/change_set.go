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
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/openziti/edge-api/rest_model"
	"github.com/openziti/ziti/v2/ziti/cmd/api"
)

// changeSetTypes maps the REST collection of each type a change set accepts to its change set entity
// type.
type changeSetTypes map[string]rest_model.ChangeSetEntityType

// supports reports whether a change set accepts the collection's type. The CLI offers --change-set
// only on the commands of the types it accepts.
func (self changeSetTypes) supports(collection string) bool {
	_, ok := self[collection]
	return ok
}

// of returns the change set entity type of the collection's type, or an error if a change set
// doesn't accept it.
func (self changeSetTypes) of(collection string) (rest_model.ChangeSetEntityType, error) {
	entityType, ok := self[collection]
	if !ok {
		return "", fmt.Errorf("%s can't be added to a change set", collection)
	}
	return entityType, nil
}

var changeSetEntityTypes = changeSetTypes{
	"configs":                      rest_model.ChangeSetEntityTypeConfig,
	"services":                     rest_model.ChangeSetEntityTypeService,
	"service-policies":             rest_model.ChangeSetEntityTypeServiceDashPolicy,
	"edge-router-policies":         rest_model.ChangeSetEntityTypeEdgeDashRouterDashPolicy,
	"service-edge-router-policies": rest_model.ChangeSetEntityTypeServiceDashEdgeDashRouterDashPolicy,
	"identities":                   rest_model.ChangeSetEntityTypeIdentity,
	"edge-routers":                 rest_model.ChangeSetEntityTypeEdgeDashRouter,
}

const changeSetMaxLabelLen = 64

var changeSetLabelPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,63}$`)

// changeSetChange is one change in a change set request, as the change set endpoint accepts it.
type changeSetChange struct {
	EntityType  rest_model.ChangeSetEntityType `json:"entityType"`
	Action      rest_model.ChangeSetAction     `json:"action"`
	ReferenceId string                         `json:"referenceId,omitempty"`
	Id          string                         `json:"id,omitempty"`
	IfExists    bool                           `json:"ifExists,omitempty"`
	Body        json.RawMessage                `json:"body,omitempty"`
}

// name returns the name in the change's body, or "" if it has none.
func (self *changeSetChange) name() string {
	body := struct {
		Name string `json:"name"`
	}{}
	if err := json.Unmarshal(self.Body, &body); err != nil {
		return ""
	}
	return body.Name
}

// changeSetFile is a change set request being built in a file, one CLI command at a time. Changes
// already in the file are written back exactly as they were read, so hand edits survive an append.
type changeSetFile struct {
	path    string
	mode    fs.FileMode
	raw     []json.RawMessage
	changes []*changeSetChange
}

// loadChangeSetFile reads the change set request at path. A missing file is an empty change set; a
// file that isn't a change set request is an error.
func loadChangeSetFile(path string) (*changeSetFile, error) {
	result := &changeSetFile{path: path, mode: 0600}

	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return result, nil
	}
	if err != nil {
		return nil, err
	}
	if result, err = parseChangeSetFile(path, data); err != nil {
		return nil, err
	}
	result.mode = 0600
	if info, err := os.Stat(path); err == nil {
		result.mode = info.Mode().Perm()
	}
	return result, nil
}

// parseChangeSetFile parses data as the change set request named by path, which only labels errors.
func parseChangeSetFile(path string, data []byte) (*changeSetFile, error) {
	request := struct {
		Changes []json.RawMessage `json:"changes"`
	}{}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		return nil, fmt.Errorf("%s is not a change set request: %w", path, err)
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%s is not a change set request: content after the request", path)
	}

	result := &changeSetFile{path: path}
	for i, raw := range request.Changes {
		change := &changeSetChange{}
		if err := json.Unmarshal(raw, change); err != nil {
			return nil, fmt.Errorf("%s is not a change set request: change %d: %w", path, i, err)
		}
		result.raw = append(result.raw, raw)
		result.changes = append(result.changes, change)
	}
	return result, nil
}

// request returns the change set as the change set endpoint's request. Each body is sent as raw JSON,
// so its values, numbers included, go out as written; whitespace isn't kept, and fields the request
// doesn't define are dropped.
func (self *changeSetFile) request() *rest_model.ChangeSetCreate {
	result := &rest_model.ChangeSetCreate{}
	for _, change := range self.changes {
		requestChange := &rest_model.ChangeSetChange{
			EntityType:  change.EntityType.Pointer(),
			Action:      change.Action.Pointer(),
			ReferenceID: change.ReferenceId,
			ID:          change.Id,
			IfExists:    change.IfExists,
		}
		if len(change.Body) > 0 {
			requestChange.Body = change.Body
		}
		result.Changes = append(result.Changes, requestChange)
	}
	return result
}

// labelFor returns the label of the file's latest create of entityType named name, and whether the
// file has such a create. The latest is the one a later change means when the file deletes a create
// and makes another of the same name. A latest create without a label can't be referred to, which is
// an error rather than a reason to use an earlier create.
func (self *changeSetFile) labelFor(entityType rest_model.ChangeSetEntityType, name string) (string, bool, error) {
	for i := len(self.changes) - 1; i >= 0; i-- {
		change := self.changes[i]
		if change.Action != rest_model.ChangeSetActionCreate || change.EntityType != entityType || change.name() != name {
			continue
		}
		if change.ReferenceId == "" {
			return "", true, fmt.Errorf("the latest create of %s %s in %s has no referenceId; add one to refer to it", entityType, name, self.path)
		}
		return change.ReferenceId, true, nil
	}
	return "", false, nil
}

// newLabel returns a label for a create of entityType named name. A non-empty ref is used as given,
// and must be a valid label no change in the file uses. Otherwise the label is generated from the
// type and name, made unique with a numeric suffix.
func (self *changeSetFile) newLabel(entityType rest_model.ChangeSetEntityType, name, ref string) (string, error) {
	if ref != "" {
		if !changeSetLabelPattern.MatchString(ref) {
			return "", fmt.Errorf("invalid change set label %q: it must start with a letter and contain only letters, digits, '-' and '_', up to %d characters", ref, changeSetMaxLabelLen)
		}
		if self.hasLabel(ref) {
			return "", fmt.Errorf("change set label %q is already used in %s", ref, self.path)
		}
		return ref, nil
	}

	base := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			return r
		}
		return '-'
	}, string(entityType)+"-"+name)
	label := base[:min(len(base), changeSetMaxLabelLen)]
	for n := 2; self.hasLabel(label); n++ {
		suffix := "-" + strconv.Itoa(n)
		label = base[:min(len(base), changeSetMaxLabelLen-len(suffix))] + suffix
	}
	return label, nil
}

func (self *changeSetFile) hasLabel(label string) bool {
	for _, change := range self.changes {
		if change.ReferenceId == label {
			return true
		}
	}
	return false
}

// add appends change to the change set. The file isn't written until save.
func (self *changeSetFile) add(change *changeSetChange) error {
	raw, err := json.Marshal(change)
	if err != nil {
		return err
	}
	self.raw = append(self.raw, raw)
	self.changes = append(self.changes, change)
	return nil
}

// save writes the change set to its file, replacing it atomically.
func (self *changeSetFile) save() error {
	changes := self.raw
	if changes == nil {
		changes = []json.RawMessage{}
	}
	data, err := json.MarshalIndent(struct {
		Changes []json.RawMessage `json:"changes"`
	}{Changes: changes}, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')

	tmp, err := os.CreateTemp(filepath.Dir(self.path), "."+filepath.Base(self.path)+".*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()

	if _, err = tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err = tmp.Chmod(self.mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), self.path)
}

// changeSetOf loads the change set file o's command adds its change to, or returns nil if the
// command sends its change to the controller.
func changeSetOf(o *api.Options) (*changeSetFile, error) {
	if o.ChangeSet == "" {
		return nil, nil
	}
	return loadChangeSetFile(o.ChangeSet)
}

// reference returns the label token of the file's latest create of the collection's type named name,
// and whether the file has such a create; see labelFor. A nil change set finds nothing.
func (self *changeSetFile) reference(collection, name string) (string, bool, error) {
	if self == nil {
		return "", false, nil
	}
	entityType, ok := changeSetEntityTypes[collection]
	if !ok {
		return "", false, nil
	}
	label, found, err := self.labelFor(entityType, name)
	if err != nil || !found {
		return "", found, err
	}
	return "${" + label + "}", true, nil
}

// mapNameToID is mapNamesToIDs for one value, failing if it matches none.
func mapNameToID(entityType string, o *api.Options, idOrName string) (string, error) {
	ids, err := mapNamesToIDs(entityType, o, false, idOrName)
	if err != nil {
		return "", err
	}
	return ids[0], nil
}

// mapNamesToIDs is api.MapEdgeNamesToIDs for the commands that take --change-set. With a change set,
// a value without an "id:" prefix whose name, less any "name:" prefix, an earlier create in the file
// declares resolves to that create's label token, ahead of any existing entity, even one whose id is
// that string. Other values are resolved by api.MapEdgeNamesToIDs.
func mapNamesToIDs(entityType string, o *api.Options, skipNotFound bool, list ...string) ([]string, error) {
	changeSet, err := changeSetOf(o)
	if err != nil {
		return nil, err
	}
	var result []string
	for _, val := range list {
		if !strings.HasPrefix(val, "id:") {
			token, found, err := changeSet.reference(entityType, strings.TrimPrefix(val, "name:"))
			if err != nil {
				return nil, err
			}
			if found {
				result = append(result, token)
				continue
			}
		}
		ids, err := api.MapEdgeNamesToIDs(entityType, o, skipNotFound, val)
		if err != nil {
			return nil, err
		}
		result = append(result, ids...)
	}
	return result, nil
}

// addCreate adds a create of the collection's type with body, which a create command would have
// posted to the collection, and saves the file.
func (self *changeSetFile) addCreate(o *api.Options, collection, body string) error {
	entityType, err := changeSetEntityTypes.of(collection)
	if err != nil {
		return err
	}
	change := &changeSetChange{EntityType: entityType, Action: rest_model.ChangeSetActionCreate, Body: json.RawMessage(body)}
	if change.ReferenceId, err = self.newLabel(entityType, change.name(), o.ChangeSetRef); err != nil {
		return err
	}
	return self.addAndSave(o, change)
}

// addUpdate adds an update or patch with body of the entity at path, a collection and an id such as
// services/<id>, and saves the file.
func (self *changeSetFile) addUpdate(o *api.Options, path string, action rest_model.ChangeSetAction, body string) error {
	collection, id, _ := strings.Cut(path, "/")
	if id == "" || strings.Contains(id, "/") {
		return fmt.Errorf("%s can't be added to a change set", path)
	}
	entityType, err := changeSetEntityTypes.of(collection)
	if err != nil {
		return err
	}
	return self.addAndSave(o, &changeSetChange{EntityType: entityType, Action: action, Id: id, Body: json.RawMessage(body)})
}

// addDelete adds a delete of the collection's entity id and saves the file. With ifExists the change
// set skips the delete if the entity is gone when it's applied.
func (self *changeSetFile) addDelete(o *api.Options, collection, id string, ifExists bool) error {
	entityType, err := changeSetEntityTypes.of(collection)
	if err != nil {
		return err
	}
	return self.addAndSave(o, &changeSetChange{EntityType: entityType, Action: rest_model.ChangeSetActionDelete, Id: id, IfExists: ifExists})
}

func (self *changeSetFile) addAndSave(o *api.Options, change *changeSetChange) error {
	if err := self.add(change); err != nil {
		return err
	}
	if err := self.save(); err != nil {
		return err
	}

	if o.OutputJSONResponse || o.OutputJSONRequest {
		data, err := json.MarshalIndent(change, "", "  ")
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(o.Out, string(data))
		return err
	}

	var err error
	switch change.Action {
	case rest_model.ChangeSetActionCreate:
		_, err = fmt.Fprintf(o.Out, "added create of %s %s to %s as ${%s}\n", change.EntityType, change.name(), self.path, change.ReferenceId)
	case rest_model.ChangeSetActionDelete:
		skip := ""
		if change.IfExists {
			skip = ", skipped if it's gone when the change set is applied"
		}
		_, err = fmt.Fprintf(o.Out, "added delete of %s %s to %s%s\n", change.EntityType, change.Id, self.path, skip)
	default:
		_, err = fmt.Fprintf(o.Out, "added %s of %s %s to %s\n", change.Action, change.EntityType, change.Id, self.path)
	}
	return err
}
