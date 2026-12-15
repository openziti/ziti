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
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/openziti/edge-api/rest_management_api_client/change_set"
	"github.com/openziti/edge-api/rest_management_api_client/informational"
	"github.com/openziti/edge-api/rest_model"
	"github.com/openziti/ziti/v2/ziti/cmd/api"
	"github.com/openziti/ziti/v2/ziti/cmd/common"
	"github.com/openziti/ziti/v2/ziti/util"
	"github.com/spf13/cobra"
)

// createChangeSetOptions applies a change set file to the controller.
type createChangeSetOptions struct {
	api.Options
	file string
}

func newCreateChangeSetCmd(out io.Writer, errOut io.Writer) *cobra.Command {
	options := &createChangeSetOptions{
		Options: api.Options{CommonOptions: common.CommonOptions{Out: out, Err: errOut}},
	}

	cmd := &cobra.Command{
		Use:   "change-set -f <file>",
		Short: "applies a change set to the Ziti Edge Controller as one unit",
		Long: "Applies the changes in a change set file to the Ziti Edge Controller as one unit: all of them, or none.\n\n" +
			"The file holds a change set request, {\"changes\": [...]}. Build one by passing --change-set <file> to the\n" +
			"create, update and delete commands for configs, services, service policies, edge router policies, service\n" +
			"edge router policies, identities and edge routers, or write it by hand.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			options.Cmd = cmd
			options.Args = args
			return options.run()
		},
		SuggestFor: []string{},
	}

	cmd.Flags().SetInterspersed(true)
	options.AddCommonFlags(cmd)
	// The controller's management API answers after 10 seconds whatever the request, and a change set
	// can take longer than the shared 5 second default while still applying.
	if timeout := cmd.Flags().Lookup("timeout"); timeout != nil {
		_ = timeout.Value.Set("10")
		timeout.DefValue = "10"
		timeout.Usage = "Timeout for each request to the controller, in seconds"
	}
	cmd.Flags().StringVarP(&options.file, "file", "f", "", "The change set file to apply, or - to read it from standard input")
	_ = cmd.MarkFlagRequired("file")

	return cmd
}

func (o *createChangeSetOptions) run() error {
	changeSet, err := o.read()
	if err != nil {
		return err
	}
	if len(changeSet.changes) == 0 {
		return fmt.Errorf("%s has no changes", changeSet.path)
	}

	// The command prints request and response JSON itself, so -j shows only the change set exchange.
	quiet := o.Options
	quiet.OutputJSONRequest = false
	quiet.OutputJSONResponse = false
	client, err := util.NewEdgeManagementClient(&quiet)
	if err != nil {
		return err
	}

	timeout := time.Duration(o.Timeout) * time.Second
	version, err := client.Informational.ListVersion(informational.NewListVersionParams().WithTimeout(timeout))
	if err != nil {
		return util.WrapIfApiError(err)
	}
	if !o.supportsChangeSets(version.GetPayload().Data) {
		return errors.New("the controller doesn't support change sets: its version doesn't list the " + string(rest_model.CapabilitiesCHANGESETS) + " capability")
	}

	params := change_set.NewCreateChangeSetParams().WithTimeout(timeout)
	params.ChangeSet = changeSet.request()
	if o.OutputJSONRequest {
		if err = o.printJson(params.ChangeSet); err != nil {
			return err
		}
	}
	resp, err := client.ChangeSet.CreateChangeSet(params, nil)
	if err != nil {
		return util.WrapIfApiError(err)
	}
	if o.OutputJSONResponse {
		return o.printJson(resp.GetPayload())
	}
	return o.report(changeSet, resp.GetPayload().Data)
}

// read returns the change set request named by o.file.
func (o *createChangeSetOptions) read() (*changeSetFile, error) {
	var data []byte
	var err error
	path := o.file
	if path == "-" {
		path = "standard input"
		data, err = io.ReadAll(o.Cmd.InOrStdin())
	} else {
		data, err = os.ReadFile(path)
	}
	if err != nil {
		return nil, err
	}
	return parseChangeSetFile(path, data)
}

// supportsChangeSets reports whether version, the controller's, lists the change set capability.
func (o *createChangeSetOptions) supportsChangeSets(version *rest_model.Version) bool {
	if version == nil {
		return false
	}
	for _, capability := range version.Capabilities {
		if capability == string(rest_model.CapabilitiesCHANGESETS) {
			return true
		}
	}
	return false
}

func (o *createChangeSetOptions) printJson(value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(o.Out, string(data))
	return err
}

// report prints what each change did, from results, the controller's result for each change in
// changeSet.
func (o *createChangeSetOptions) report(changeSet *changeSetFile, results []*rest_model.ChangeSetResult) error {
	if _, err := fmt.Fprintf(o.Out, "applied %d changes from %s\n", len(changeSet.changes), changeSet.path); err != nil {
		return err
	}

	for i, change := range changeSet.changes {
		id := ""
		if i < len(results) && results[i] != nil && results[i].ID != nil {
			id = *results[i].ID
		}

		var err error
		switch change.Action {
		case rest_model.ChangeSetActionCreate:
			label := ""
			if change.ReferenceId != "" {
				label = " (${" + change.ReferenceId + "})"
			}
			_, err = fmt.Fprintf(o.Out, "  %d: created %s %s%s with id %s\n", i, change.EntityType, change.name(), label, id)
		case rest_model.ChangeSetActionDelete:
			skip := ""
			if change.IfExists {
				skip = ", or skipped it if it was already gone"
			}
			_, err = fmt.Fprintf(o.Out, "  %d: deleted %s with id %s%s\n", i, change.EntityType, id, skip)
		case rest_model.ChangeSetActionUpdate:
			_, err = fmt.Fprintf(o.Out, "  %d: updated %s with id %s\n", i, change.EntityType, id)
		default:
			_, err = fmt.Fprintf(o.Out, "  %d: patched %s with id %s\n", i, change.EntityType, id)
		}
		if err != nil {
			return err
		}
	}
	return nil
}
