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
	"slices"
	"strings"

	"github.com/openziti/edge-api/rest_management_api_client"
	"github.com/openziti/edge-api/rest_management_api_client/network_setting"
	"github.com/openziti/edge-api/rest_model"
	"github.com/openziti/ziti/v2/common/netsettings"
	"github.com/openziti/ziti/v2/ziti/cmd/api"
	"github.com/openziti/ziti/v2/ziti/cmd/common"
	"github.com/openziti/ziti/v2/ziti/util"
	"github.com/spf13/cobra"
)

const networkSettingsExample = "  # set one network setting\n" +
	"  ziti update ns e2ee.allowLegacy false\n\n" +
	"  # a list is comma-separated\n" +
	"  ziti update ns e2ee.allowedModes tls13,libsodium\n\n" +
	"  # set several network settings in one atomic change\n" +
	"  ziti update ns --set e2ee.allowLegacy=false --set e2ee.allowedModes=tls13\n\n" +
	"  # set network settings from a JSON map of path to value\n" +
	"  ziti update ns --file settings.json"

type updateNetworkSettingOptions struct {
	api.EntityOptions
	set  []string
	file string
}

// newUpdateNetworkSettingCmd creates the 'update network-setting' command.
func newUpdateNetworkSettingCmd(out io.Writer, errOut io.Writer) *cobra.Command {
	options := &updateNetworkSettingOptions{
		EntityOptions: api.NewEntityOptions(out, errOut),
	}

	cmd := &cobra.Command{
		Use:               "network-setting <path> <value>",
		Aliases:           []string{"network-settings", "ns"},
		Short:             "updates network settings managed by the Ziti Edge Controller",
		Long:              "Updates network settings managed by the Ziti Edge Controller. A value is plain text. A list is comma-separated.",
		Example:           networkSettingsExample,
		Args:              cobra.MaximumNArgs(2),
		ValidArgsFunction: completeNetworkSettingPathAndValue,
		RunE: func(cmd *cobra.Command, args []string) error {
			options.Cmd = cmd
			options.Args = args
			return runUpdateNetworkSetting(options)
		},
		SuggestFor: []string{},
	}

	cmd.Flags().SetInterspersed(true)
	cmd.Flags().StringArrayVar(&options.set, "set", nil, "A path=value pair. May be given more than once")
	cmd.Flags().StringVar(&options.file, "file", "", "A JSON file holding a map of path to value")
	options.AddCommonFlags(cmd)
	_ = cmd.RegisterFlagCompletionFunc("set", completeNetworkSettingPathEqualsValue)

	return cmd
}

func runUpdateNetworkSetting(options *updateNetworkSettingOptions) error {
	batch := len(options.set) > 0 || options.file != ""

	if !batch {
		if len(options.Args) != 2 {
			return errors.New("a path and a value are required, or one of --set and --file")
		}
		return runUpdateNetworkSettingValue(options, options.Args[0], options.Args[1])
	}

	if len(options.Args) != 0 {
		return errors.New("a path and a value cannot be combined with --set or --file")
	}
	if options.TagsProvided() {
		return errors.New("tags cannot be combined with --set or --file")
	}
	return runUpdateNetworkSettingBatch(options)
}

func runUpdateNetworkSettingValue(options *updateNetworkSettingOptions, path string, text string) error {
	value, err := networkSettingValueFromText(path, text)
	if err != nil {
		return err
	}

	client, err := util.NewEdgeManagementClient(options)
	if err != nil {
		return err
	}

	params := network_setting.NewUpdateNetworkSettingParams()
	params.Path = path
	params.NetworkSetting = &rest_model.NetworkSettingUpdate{Value: value}
	if options.TagsProvided() {
		params.NetworkSetting.Tags = &rest_model.Tags{SubTags: options.GetTags()}
	}

	_, err = client.NetworkSetting.UpdateNetworkSetting(params, nil)
	return util.WrapIfApiError(err)
}

func runUpdateNetworkSettingBatch(options *updateNetworkSettingOptions) error {
	values := rest_model.NetworkSettingValues{}

	if options.file != "" {
		contents, err := os.ReadFile(options.file)
		if err != nil {
			return err
		}
		if err = json.Unmarshal(contents, &values); err != nil {
			return fmt.Errorf("%s is not a JSON map of path to value: %w", options.file, err)
		}
	}

	for _, pair := range options.set {
		path, text, found := strings.Cut(pair, "=")
		if !found || path == "" {
			return fmt.Errorf("'%s' is not a path=value pair", pair)
		}
		value, err := networkSettingValueFromText(path, text)
		if err != nil {
			return err
		}
		values[path] = value
	}

	client, err := util.NewEdgeManagementClient(options)
	if err != nil {
		return err
	}

	params := network_setting.NewPatchNetworkSettingsParams()
	params.NetworkSettings = values

	_, err = client.NetworkSetting.PatchNetworkSettings(params, nil)
	return util.WrapIfApiError(err)
}

// newNetworkSettingLookupClient returns a management client that writes nothing to the terminal.
func newNetworkSettingLookupClient() (*rest_management_api_client.ZitiEdgeManagement, error) {
	return util.NewEdgeManagementClient(&api.Options{
		CommonOptions: common.CommonOptions{Out: io.Discard, Err: io.Discard},
	})
}

func detailNetworkSetting(client *rest_management_api_client.ZitiEdgeManagement, path string) (*rest_model.NetworkSettingDetail, error) {
	params := network_setting.NewDetailNetworkSettingParams()
	params.Path = path

	result, err := client.NetworkSetting.DetailNetworkSetting(params, nil)
	if err != nil {
		return nil, util.WrapIfApiError(err)
	}
	if result.GetPayload() == nil || result.GetPayload().Data == nil || result.GetPayload().Data.Type == nil {
		return nil, errors.New("unexpected empty response payload")
	}
	return result.GetPayload().Data, nil
}

// networkSettingValueFromText converts text to the typed JSON value of the path's Network Setting type.
func networkSettingValueFromText(path string, text string) (any, error) {
	client, err := newNetworkSettingLookupClient()
	if err != nil {
		return nil, err
	}

	detail, err := detailNetworkSetting(client, path)
	if err != nil {
		return nil, err
	}

	value, err := netsettings.ValueFromText(netsettings.Type(*detail.Type), text)
	if err != nil {
		return nil, fmt.Errorf("invalid value for %s: %w", path, err)
	}
	return value.ToJSON(), nil
}

// networkSettingValueText renders a typed JSON value as text, comma-separated for a list.
func networkSettingValueText(value any) string {
	if value == nil {
		return ""
	}
	if list, ok := value.([]any); ok {
		items := make([]string, 0, len(list))
		for _, item := range list {
			items = append(items, fmt.Sprint(item))
		}
		return strings.Join(items, ",")
	}
	return fmt.Sprint(value)
}

// completeNetworkSettingPath completes the first argument to a Network Setting path.
func completeNetworkSettingPath(_ *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	if len(args) != 0 {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	return networkSettingPathCompletions(toComplete), cobra.ShellCompDirectiveNoFileComp
}

// completeNetworkSettingPaths completes every argument to a Network Setting path not already given.
func completeNetworkSettingPaths(_ *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	var result []string
	for _, path := range networkSettingPathCompletions(toComplete) {
		if !slices.Contains(args, path) {
			result = append(result, path)
		}
	}
	return result, cobra.ShellCompDirectiveNoFileComp
}

// completeNetworkSettingPathAndValue completes the first argument to a Network Setting path and the
// second to a value of that path.
func completeNetworkSettingPathAndValue(_ *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	switch len(args) {
	case 0:
		return networkSettingPathCompletions(toComplete), cobra.ShellCompDirectiveNoFileComp
	case 1:
		return networkSettingValueCompletions(args[0], toComplete)
	}
	return nil, cobra.ShellCompDirectiveNoFileComp
}

// completeNetworkSettingPathEqualsValue completes a path=value pair.
func completeNetworkSettingPathEqualsValue(_ *cobra.Command, _ []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	path, text, found := strings.Cut(toComplete, "=")
	if !found {
		var result []string
		for _, candidate := range networkSettingPathCompletions(toComplete) {
			result = append(result, candidate+"=")
		}
		return result, cobra.ShellCompDirectiveNoFileComp | cobra.ShellCompDirectiveNoSpace
	}

	values, directive := networkSettingValueCompletions(path, text)
	for i, value := range values {
		values[i] = path + "=" + value
	}
	return values, directive
}

func networkSettingPathCompletions(toComplete string) []string {
	client, err := newNetworkSettingLookupClient()
	if err != nil {
		return nil
	}

	filter := "true limit none"
	params := network_setting.NewListNetworkSettingsParams()
	params.Filter = &filter

	result, err := client.NetworkSetting.ListNetworkSettings(params, nil)
	if err != nil || result.GetPayload() == nil {
		return nil
	}

	var paths []string
	for _, detail := range result.GetPayload().Data {
		if detail.Path != nil && strings.HasPrefix(*detail.Path, toComplete) {
			paths = append(paths, *detail.Path)
		}
	}
	return paths
}

func networkSettingValueCompletions(path string, toComplete string) ([]string, cobra.ShellCompDirective) {
	client, err := newNetworkSettingLookupClient()
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}

	detail, err := detailNetworkSetting(client, path)
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}

	settingType := netsettings.Type(*detail.Type)

	var items []string
	switch settingType.Storage() {
	case netsettings.TypeBool, netsettings.TypeBoolList:
		items = []string{"true", "false"}
	default:
		items = detail.AllowedValues
	}

	if !settingType.IsList() {
		var result []string
		for _, item := range items {
			if strings.HasPrefix(item, toComplete) {
				result = append(result, item)
			}
		}
		return result, cobra.ShellCompDirectiveNoFileComp
	}

	given := ""
	current := toComplete
	if idx := strings.LastIndex(toComplete, ","); idx >= 0 {
		given = toComplete[:idx+1]
		current = toComplete[idx+1:]
	}
	used := strings.Split(given, ",")

	var result []string
	for _, item := range items {
		if strings.HasPrefix(item, current) && !slices.Contains(used, item) {
			result = append(result, given+item)
		}
	}
	return result, cobra.ShellCompDirectiveNoFileComp | cobra.ShellCompDirectiveNoSpace
}
