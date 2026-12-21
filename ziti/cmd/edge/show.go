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
	"fmt"
	"io"

	"github.com/openziti/ziti/v2/ziti/cmd/api"
	"github.com/openziti/ziti/v2/ziti/cmd/common"
	"github.com/openziti/ziti/v2/ziti/util"
	"github.com/spf13/cobra"
)

// NewShowCmd creates a command object for the "show" command
func NewShowCmd(out io.Writer, errOut io.Writer) *cobra.Command {
	showCmd := &cobra.Command{
		Use:   "show",
		Short: "displays various entities managed by the Ziti Edge Controller",
	}

	showCmd.AddCommand(newShowConfigTypeAction(out, errOut))
	showCmd.AddCommand(newShowConfigAction(out, errOut))
	showCmd.AddCommand(newShowNetworkSettingAction(out, errOut))
	return showCmd
}

func newShowNetworkSettingAction(out io.Writer, errOut io.Writer) *cobra.Command {
	action := &showNetworkSettingAction{
		Options: api.Options{
			CommonOptions: common.CommonOptions{
				Out: out,
				Err: errOut,
			},
		},
	}

	showNetworkSettingCmd := &cobra.Command{
		Use:               "network-setting <path>",
		Aliases:           []string{"network-settings", "ns"},
		Short:             "displays the value in effect of a given network setting as JSON",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: completeNetworkSettingPath,
		RunE: func(cmd *cobra.Command, args []string) error {
			action.Cmd = cmd
			action.Args = args
			return action.run(cmd, args)
		},
	}

	action.AddCommonFlags(showNetworkSettingCmd)

	return showNetworkSettingCmd
}

type showNetworkSettingAction struct {
	api.Options
}

func (self *showNetworkSettingAction) run(_ *cobra.Command, args []string) error {
	client, err := util.NewEdgeManagementClient(&self.Options)
	if err != nil {
		return err
	}

	detail, err := detailNetworkSetting(client, args[0])
	if err != nil {
		return err
	}

	if self.OutputJSONResponse {
		return nil
	}

	formattedData, err := json.MarshalIndent(detail.Value, "", "    ")
	if err != nil {
		return err
	}

	_, err = fmt.Fprintln(self.Out, string(formattedData))
	return err
}

func newShowConfigAction(out io.Writer, errOut io.Writer) *cobra.Command {
	action := &showConfigAction{
		Options: api.Options{
			CommonOptions: common.CommonOptions{
				Out: out,
				Err: errOut,
			},
		},
	}

	showConfigDefCmd := &cobra.Command{
		Use:   "config <id or name>",
		Short: "displays the JSON config definition for a given config",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			action.Cmd = cmd
			action.Args = args
			return action.run(cmd, args)
		},
	}

	action.AddCommonFlags(showConfigDefCmd)

	return showConfigDefCmd
}

type showConfigAction struct {
	api.Options
}

func (self *showConfigAction) run(_ *cobra.Command, args []string) error {
	id, err := api.MapEdgeNameToID("configs", &self.Options, args[0])
	if err != nil {
		return err
	}

	jsonVal, err := util.ControllerDetailEntity(util.EdgeAPI, "configs", id, self.OutputJSONResponse, self.Out, self.Timeout, self.Verbose)
	if err != nil {
		return err
	}

	if self.OutputJSONResponse {
		return nil
	}

	schema := jsonVal.Path("data.data")
	formattedData, err := json.MarshalIndent(schema.Data(), "", "    ")
	if err != nil {
		return err
	}

	fmt.Println(string(formattedData))

	return nil
}

func newShowConfigTypeAction(out io.Writer, errOut io.Writer) *cobra.Command {
	action := &showConfigTypeAction{
		Options: api.Options{
			CommonOptions: common.CommonOptions{
				Out: out,
				Err: errOut,
			},
		},
	}

	showConfigTypeSchemaCmd := &cobra.Command{
		Use:   "config-type <id or name>",
		Short: "displays the JSON schema for a given config type",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			action.Cmd = cmd
			action.Args = args
			return action.run(cmd, args)
		},
	}

	action.AddCommonFlags(showConfigTypeSchemaCmd)

	return showConfigTypeSchemaCmd
}

type showConfigTypeAction struct {
	api.Options
}

func (self *showConfigTypeAction) run(_ *cobra.Command, args []string) error {
	id, err := api.MapEdgeNameToID("config-types", &self.Options, args[0])
	if err != nil {
		return err
	}

	jsonVal, err := util.ControllerDetailEntity(util.EdgeAPI, "config-types", id, self.OutputJSONResponse, self.Out, self.Timeout, self.Verbose)
	if err != nil {
		return err
	}

	if self.OutputJSONResponse {
		return nil
	}

	schema := jsonVal.Path("data.schema")
	formattedData, err := json.MarshalIndent(schema.Data(), "", "    ")
	if err != nil {
		return err
	}

	fmt.Println(string(formattedData))

	return nil
}
