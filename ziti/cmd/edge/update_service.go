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
	"fmt"
	"io"
	"time"

	"github.com/openziti/ziti/v2/ziti/cmd/api"

	"github.com/pkg/errors"

	"github.com/Jeffail/gabs"
	"github.com/spf13/cobra"
)

type updateServiceOptions struct {
	api.EntityOptions
	name               string
	maxIdleTime        time.Duration
	terminatorStrategy string
	roleAttributes     []string
	encryption         encryptionVar
	configs            []string
	disabled           bool
}

func newUpdateServiceCmd(out io.Writer, errOut io.Writer) *cobra.Command {
	options := &updateServiceOptions{
		EntityOptions: api.NewEntityOptions(out, errOut),
	}

	cmd := &cobra.Command{
		Use:   "service <idOrName>",
		Short: "updates a service managed by the Ziti Edge Controller",
		Long:  "updates a service managed by the Ziti Edge Controller",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			options.Cmd = cmd
			options.Args = args
			return runUpdateService(options)
		},
		SuggestFor: []string{},
	}

	// allow interspersing positional args and flags
	cmd.Flags().SetInterspersed(true)
	cmd.Flags().StringVarP(&options.name, "name", "n", "", "Set the name of the service")
	cmd.Flags().StringVar(&options.terminatorStrategy, "terminator-strategy", "", "Specifies the terminator strategy for the service")
	cmd.Flags().StringSliceVarP(&options.roleAttributes, "role-attributes", "a", nil,
		"comma-separated role attributes for the service. Use '' to unset.")
	cmd.Flags().DurationVar(&options.maxIdleTime, "max-idle-time", 0, "Time after which idle circuit will be terminated. Defaults to 0, which indicates no limit on idle circuits")
	if err := options.encryption.Set("ON"); err != nil {
		panic(err)
	}
	cmd.Flags().VarP(&options.encryption, "encryption", "e", "Controls end-to-end encryption for the service")
	cmd.Flags().StringSliceVarP(&options.configs, "configs", "c", nil, "Configuration id or names to be associated with the new service")
	cmd.Flags().BoolVar(&options.disabled, "disabled", false, "Disabled services are hidden from identities and can't be dialed or hosted. Use --disabled=false to re-enable")

	options.AddCommonFlags(cmd)

	return cmd
}

// runUpdateService update a new service on the Ziti Edge Controller
func runUpdateService(o *updateServiceOptions) error {
	id, err := api.MapEdgeNameToID("services", &o.Options, o.Args[0])
	if err != nil {
		return err
	}
	entityData := gabs.New()
	change := false

	if o.Cmd.Flags().Changed("name") {
		api.SetJSONValue(entityData, o.name, "name")
		change = true
	}

	if o.Cmd.Flags().Changed("role-attributes") {
		api.SetJSONValue(entityData, o.roleAttributes, "roleAttributes")
		change = true
	}

	if o.Cmd.Flags().Changed("terminator-strategy") {
		api.SetJSONValue(entityData, o.terminatorStrategy, "terminatorStrategy")
		change = true
	}

	if o.Cmd.Flags().Changed("encryption") {
		api.SetJSONValue(entityData, o.encryption.Get(), "encryptionRequired")
		change = true
	}

	if o.Cmd.Flags().Changed("configs") {
		configs, err := api.MapEdgeNamesToIDs("configs", &o.Options, false, o.configs...)
		if err != nil {
			return err
		}
		api.SetJSONValue(entityData, configs, "configs")
		change = true
	}

	if o.Cmd.Flags().Changed("max-idle-time") {
		api.SetJSONValue(entityData, o.maxIdleTime.Milliseconds(), "maxIdleTimeMillis")
		change = true
	}

	if o.Cmd.Flags().Changed("disabled") {
		api.SetJSONValue(entityData, o.disabled, "disabled")
		change = true
	}

	if o.TagsProvided() {
		o.SetTags(entityData)
		change = true
	}

	if !change {
		return errors.New("no change specified. must specify at least one attribute to change")
	}

	_, err = patchEntityOfType(fmt.Sprintf("services/%v", id), entityData.String(), &o.Options)
	return err
}
