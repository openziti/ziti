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
	"time"

	"github.com/Jeffail/gabs"
	"github.com/openziti/ziti/v2/ziti/cmd/api"
	"github.com/spf13/cobra"
)

type createServiceOptions struct {
	api.EntityOptions
	maxIdleTime        time.Duration
	terminatorStrategy string
	roleAttributes     []string
	configs            []string
	encryption         encryptionVar
	disabled           bool
}

// newCreateServiceCmd creates the 'edge controller create service local' command for the given entity type
func newCreateServiceCmd(out io.Writer, errOut io.Writer) *cobra.Command {
	options := &createServiceOptions{
		EntityOptions: api.NewEntityOptions(out, errOut),
	}

	cmd := &cobra.Command{
		Use:   "service <name>",
		Short: "creates a service managed by the Ziti Edge Controller",
		Long:  "creates a service managed by the Ziti Edge Controller",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			options.Cmd = cmd
			options.Args = args
			return runCreateService(options)
		},
		SuggestFor: []string{},
	}

	// allow interspersing positional args and flags
	cmd.Flags().SetInterspersed(true)
	cmd.Flags().StringSliceVarP(&options.roleAttributes, "role-attributes", "a", nil, "comma-separated role attributes for the new service")
	cmd.Flags().StringSliceVarP(&options.configs, "configs", "c", nil, "Configuration id or names to be associated with the new service")
	cmd.Flags().StringVar(&options.terminatorStrategy, "terminator-strategy", "", "Specifies the terminator strategy for the service")
	cmd.Flags().DurationVar(&options.maxIdleTime, "max-idle-time", 0, "Time after which idle circuit will be terminated. Defaults to 0, which indicates no limit on idle circuits")

	if err := options.encryption.Set("ON"); err != nil {
		panic(err)
	}
	cmd.Flags().VarP(&options.encryption, "encryption", "e", "Controls end-to-end encryption for the service")
	cmd.Flags().BoolVar(&options.disabled, "disabled", false, "Disabled services are hidden from identities and can't be dialed or hosted")
	options.AddCommonFlags(cmd)

	return cmd
}

// runCreateService implements the command to create a service
func runCreateService(o *createServiceOptions) (err error) {
	configs, err := api.MapEdgeNamesToIDs("configs", &o.Options, false, o.configs...)
	if err != nil {
		return err
	}

	entityData := gabs.New()
	api.SetJSONValue(entityData, o.Args[0], "name")
	if o.terminatorStrategy != "" {
		api.SetJSONValue(entityData, o.terminatorStrategy, "terminatorStrategy")
	}

	api.SetJSONValue(entityData, o.encryption.Get(), "encryptionRequired")
	api.SetJSONValue(entityData, o.roleAttributes, "roleAttributes")
	api.SetJSONValue(entityData, configs, "configs")
	api.SetJSONValue(entityData, o.maxIdleTime.Milliseconds(), "maxIdleTimeMillis")
	if o.Cmd.Flags().Changed("disabled") {
		api.SetJSONValue(entityData, o.disabled, "disabled")
	}

	o.SetTags(entityData)

	result, err := CreateEntityOfType("services", entityData.String(), &o.Options)
	return o.LogCreateResult("service", result, err)
}
