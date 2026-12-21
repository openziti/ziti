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
	"io"

	"github.com/Jeffail/gabs"
	"github.com/openziti/ziti/v2/ziti/cmd/api"
	"github.com/spf13/cobra"
)

type createE2EEModeOptions struct {
	api.EntityOptions
	description string
}

// newCreateE2EEModeCmd creates the command that adds a custom E2EE mode.
func newCreateE2EEModeCmd(out io.Writer, errOut io.Writer) *cobra.Command {
	options := &createE2EEModeOptions{
		EntityOptions: api.NewEntityOptions(out, errOut),
	}

	cmd := &cobra.Command{
		Use:   "e2ee-mode <name>",
		Short: "creates a custom E2EE mode managed by the Ziti Edge Controller",
		Long:  "creates a custom E2EE mode managed by the Ziti Edge Controller. The name holds 1 to 64 characters from a-z, 0-9, and '-'. It can't be changed afterward. The name legacy is reserved.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			options.Cmd = cmd
			options.Args = args
			return runCreateE2EEMode(options)
		},
		SuggestFor: []string{},
	}

	cmd.Flags().SetInterspersed(true)
	cmd.Flags().StringVarP(&options.description, "description", "d", "", "Set the description of the E2EE mode")
	options.AddCommonFlags(cmd)

	return cmd
}

func runCreateE2EEMode(o *createE2EEModeOptions) error {
	entityData := gabs.New()
	api.SetJSONValue(entityData, o.Args[0], "name")
	if o.description != "" {
		api.SetJSONValue(entityData, o.description, "description")
	}
	o.SetTags(entityData)

	result, err := CreateEntityOfType("e2ee-modes", entityData.String(), &o.Options)
	return o.LogCreateResult("E2EE mode", result, err)
}
