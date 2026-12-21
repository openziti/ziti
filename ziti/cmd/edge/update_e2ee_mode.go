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
	"errors"
	"fmt"
	"io"

	"github.com/Jeffail/gabs"
	"github.com/openziti/ziti/v2/ziti/cmd/api"
	"github.com/spf13/cobra"
)

type updateE2EEModeAction struct {
	api.EntityOptions
	description string
}

// newUpdateE2EEModeCmd creates the command that changes the description or tags of a custom E2EE mode.
func newUpdateE2EEModeCmd(out io.Writer, errOut io.Writer) *cobra.Command {
	action := &updateE2EEModeAction{
		EntityOptions: api.NewEntityOptions(out, errOut),
	}

	cmd := &cobra.Command{
		Use:   "e2ee-mode <idOrName>",
		Short: "updates a custom E2EE mode managed by the Ziti Edge Controller",
		Long:  "updates the description or tags of a custom E2EE mode managed by the Ziti Edge Controller. A built-in mode can't be updated.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			action.Cmd = cmd
			action.Args = args
			return action.run()
		},
		SuggestFor: []string{},
	}

	cmd.Flags().SetInterspersed(true)
	cmd.Flags().StringVarP(&action.description, "description", "d", "", "Set the description of the E2EE mode")
	action.AddCommonFlags(cmd)

	return cmd
}

func (self *updateE2EEModeAction) run() error {
	id, err := api.MapEdgeNameToID("e2ee-modes", &self.Options, self.Args[0])
	if err != nil {
		return err
	}

	entityData := gabs.New()
	change := false

	if self.Cmd.Flags().Changed("description") {
		api.SetJSONValue(entityData, self.description, "description")
		change = true
	}

	if self.TagsProvided() {
		self.SetTags(entityData)
		change = true
	}

	if !change {
		return errors.New("no change specified. must specify at least one attribute to change")
	}

	_, err = patchEntityOfType(fmt.Sprintf("e2ee-modes/%v", id), entityData.String(), &self.Options)
	return err
}
