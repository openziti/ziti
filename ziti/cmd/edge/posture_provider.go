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
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/jedib0t/go-pretty/v6/table"
	"github.com/openziti/edge-api/rest_management_api_client/posture_provider"
	"github.com/openziti/edge-api/rest_model"
	"github.com/openziti/ziti/v2/ziti/cmd/api"
	"github.com/openziti/ziti/v2/ziti/cmd/common"
	"github.com/openziti/ziti/v2/ziti/util"
	"github.com/spf13/cobra"
)

// postureProviderMaxMappingsPerRequest matches the controller's per-request mapping limit.
const postureProviderMaxMappingsPerRequest = 10000

type postureProviderFlags struct {
	providerType        string
	enforcement         string
	endpoint            string
	credentialRef       string
	pollIntervalSeconds int64
	pollMode            string
	source              string
	keepPaths           []string
	configJson          string
	configFile          string
	disabled            bool
}

func (self *postureProviderFlags) addFlags(cmd *cobra.Command) {
	cmd.Flags().StringVarP(&self.providerType, "type", "t", "", "The adapter type, for example crowdstrike")
	cmd.Flags().StringVar(&self.enforcement, "enforcement", "", "observe or enforce. observe evaluates and reports, but always passes")
	cmd.Flags().StringVar(&self.endpoint, "endpoint", "", "The provider's https base URL")
	cmd.Flags().StringVar(&self.credentialRef, "credential-ref", "", "The name of a credentials entry under edge.postureProviders.credentials in controller configuration")
	cmd.Flags().Int64Var(&self.pollIntervalSeconds, "poll-interval-seconds", 0, "How often the provider is polled, between 60 and 86400 seconds")
	cmd.Flags().StringVar(&self.pollMode, "poll-mode", "perIdentity", "How the provider is polled; perIdentity is the only supported value")
	cmd.Flags().StringVar(&self.source, "source", "manual-mapping", "How identities are keyed to provider records; manual-mapping is the only supported value")
	cmd.Flags().StringSliceVar(&self.keepPaths, "keep-path", nil, "A JSON pointer kept in every record regardless of checks. May be repeated")
	cmd.Flags().StringVar(&self.configJson, "config-json", "", "Adapter config as a JSON object")
	cmd.Flags().StringVar(&self.configFile, "config-file", "", "A file containing adapter config as a JSON object")
	cmd.Flags().BoolVar(&self.disabled, "disabled", false, "Create or set the provider disabled")
	cmd.MarkFlagsMutuallyExclusive("config-json", "config-file")
}

func (self *postureProviderFlags) config() (map[string]interface{}, error) {
	if self.configJson != "" && self.configFile != "" {
		return nil, errors.New("only one of --config-json and --config-file may be given")
	}

	data := []byte(self.configJson)
	if self.configFile != "" {
		var err error
		if data, err = os.ReadFile(self.configFile); err != nil {
			return nil, fmt.Errorf("unable to read config file %s: %w", self.configFile, err)
		}
	}

	if len(data) == 0 {
		return nil, nil
	}

	// UseNumber keeps each number's digits as written, so large integers reach the controller exactly
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()

	var result map[string]interface{}
	if err := decoder.Decode(&result); err != nil {
		return nil, fmt.Errorf("adapter config must be a JSON object: %w", err)
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, errors.New("adapter config must be a single JSON object")
	}
	return result, nil
}

func newCreatePostureProviderCmd(out io.Writer, errOut io.Writer) *cobra.Command {
	options := api.NewEntityOptions(out, errOut)
	flags := &postureProviderFlags{}

	cmd := &cobra.Command{
		Use:   "posture-provider <name> --type <type> --enforcement observe|enforce --endpoint <url> --credential-ref <ref> --poll-interval-seconds <seconds>",
		Short: "creates a posture provider, an external system such as an EDR that posture checks can consult",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			options.Cmd = cmd
			options.Args = args
			return runCreatePostureProvider(&options, flags)
		},
	}

	cmd.Flags().SetInterspersed(true)
	flags.addFlags(cmd)
	options.AddCommonFlags(cmd)

	return cmd
}

func runCreatePostureProvider(options *api.EntityOptions, flags *postureProviderFlags) error {
	config, err := flags.config()
	if err != nil {
		return err
	}

	providerType := rest_model.PostureProviderType(flags.providerType)
	enforcement := rest_model.PostureProviderEnforcement(flags.enforcement)
	pollMode := rest_model.PostureProviderPollMode(flags.pollMode)
	source := rest_model.PostureProviderSource(flags.source)
	provider := &rest_model.PostureProviderCreate{
		Name:                &options.Args[0],
		Type:                &providerType,
		Enabled:             Ptr(!flags.disabled),
		Enforcement:         &enforcement,
		Endpoint:            &flags.endpoint,
		CredentialRef:       &flags.credentialRef,
		PollIntervalSeconds: &flags.pollIntervalSeconds,
		PollMode:            &pollMode,
		Source:              &source,
		KeepPaths:           flags.keepPaths,
		Tags:                &rest_model.Tags{SubTags: options.GetTags()},
	}
	if config != nil {
		provider.Config = config
	}

	client, err := util.NewEdgeManagementClient(options)
	if err != nil {
		return err
	}

	params := posture_provider.NewCreatePostureProviderParams()
	params.PostureProvider = provider

	resp, err := client.PostureProvider.CreatePostureProvider(params, nil)
	if err != nil {
		return util.WrapIfApiError(err)
	}

	if !options.OutputJSONResponse {
		_, err = fmt.Fprintf(options.Out, "New posture provider %s created with id: %s\n", options.Args[0], resp.Payload.Data.ID)
	}
	return err
}

func newUpdatePostureProviderCmd(out io.Writer, errOut io.Writer) *cobra.Command {
	options := api.NewEntityOptions(out, errOut)
	flags := &postureProviderFlags{}
	var newName string
	var enabled bool

	cmd := &cobra.Command{
		Use:   "posture-provider <id|name>",
		Short: "updates the given fields of a posture provider",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			options.Cmd = cmd
			options.Args = args
			return runUpdatePostureProvider(&options, flags, newName, enabled)
		},
	}

	cmd.Flags().SetInterspersed(true)
	flags.addFlags(cmd)
	cmd.Flags().StringVarP(&newName, "name", "n", "", "Set the name")
	cmd.Flags().BoolVar(&enabled, "enabled", true, "Set whether the provider is enabled")
	options.AddCommonFlags(cmd)

	return cmd
}

func runUpdatePostureProvider(options *api.EntityOptions, flags *postureProviderFlags, newName string, enabled bool) error {
	changed := func(name string) bool {
		return options.Cmd.Flag(name).Changed
	}

	// The patch omits these fields when empty, so the update would otherwise succeed without the change.
	for _, flag := range []struct{ name, value string }{
		{"type", flags.providerType},
		{"enforcement", flags.enforcement},
		{"poll-mode", flags.pollMode},
		{"source", flags.source},
	} {
		if changed(flag.name) && flag.value == "" {
			return fmt.Errorf("--%s must not be empty", flag.name)
		}
	}

	patch := &rest_model.PostureProviderPatch{}
	anyChanged := false
	setIf := func(flag string, apply func()) {
		if changed(flag) {
			apply()
			anyChanged = true
		}
	}

	setIf("name", func() { patch.Name = &newName })
	setIf("type", func() { patch.Type = rest_model.PostureProviderType(flags.providerType) })
	setIf("enforcement", func() { patch.Enforcement = rest_model.PostureProviderEnforcement(flags.enforcement) })
	setIf("endpoint", func() { patch.Endpoint = &flags.endpoint })
	setIf("credential-ref", func() { patch.CredentialRef = &flags.credentialRef })
	setIf("poll-interval-seconds", func() { patch.PollIntervalSeconds = &flags.pollIntervalSeconds })
	setIf("poll-mode", func() { patch.PollMode = rest_model.PostureProviderPollMode(flags.pollMode) })
	setIf("source", func() { patch.Source = rest_model.PostureProviderSource(flags.source) })
	setIf("keep-path", func() { patch.KeepPaths = flags.keepPaths })
	setIf("enabled", func() { patch.Enabled = &enabled })
	setIf("disabled", func() { patch.Enabled = Ptr(!flags.disabled) })

	if changed("config-json") || changed("config-file") {
		config, err := flags.config()
		if err != nil {
			return err
		}
		if config == nil {
			return errors.New("adapter config must be a JSON object, not empty or null")
		}
		patch.Config = config
		anyChanged = true
	}

	if changed("tags") || changed("tags-json") {
		patch.Tags = &rest_model.Tags{SubTags: options.GetTags()}
		anyChanged = true
	}

	if !anyChanged {
		return errors.New("no change specified, must specify at least one change")
	}

	id, err := api.MapEdgeNameToID("posture-providers", &options.Options, options.Args[0])
	if err != nil {
		return err
	}

	client, err := util.NewEdgeManagementClient(options)
	if err != nil {
		return err
	}

	params := posture_provider.NewPatchPostureProviderParams()
	params.ID = id
	params.PostureProvider = patch

	if _, err = client.PostureProvider.PatchPostureProvider(params, nil); err != nil {
		return util.WrapIfApiError(err)
	}
	return nil
}

func runListPostureProviders(options *api.Options) error {
	client, err := util.NewEdgeManagementClient(options)
	if err != nil {
		return err
	}

	params := posture_provider.NewListPostureProvidersParams()
	if len(options.Args) > 0 {
		params.Filter = &options.Args[0]
	}

	result, err := client.PostureProvider.ListPostureProviders(params, nil)
	if err != nil {
		return util.WrapIfApiError(err)
	}

	if options.OutputJSONResponse {
		return nil
	}

	t := table.NewWriter()
	t.SetStyle(table.StyleRounded)
	t.AppendHeader(table.Row{"ID", "Name", "Type", "Enabled", "Enforcement", "Endpoint", "Assignee", "Generation"})
	for _, p := range result.Payload.Data {
		t.AppendRow(table.Row{*p.ID, deref(p.Name), deref(p.Type), derefBool(p.Enabled), deref(p.Enforcement),
			deref(p.Endpoint), deref(p.Assignee), derefInt64(p.Generation)})
	}
	api.RenderTable(options, t, newPagingInfo(result.Payload.Meta))
	return nil
}

func deref[T ~string](s *T) string {
	if s == nil {
		return ""
	}
	return string(*s)
}

func derefBool(b *bool) bool {
	return b != nil && *b
}

func derefInt64(i *int64) int64 {
	if i == nil {
		return 0
	}
	return *i
}

type postureProviderMappingsOptions struct {
	api.Options
	file   string
	set    bool
	add    bool
	remove bool
}

func newUpdatePostureProviderMappingsCmd(out io.Writer, errOut io.Writer) *cobra.Command {
	options := &postureProviderMappingsOptions{
		Options: api.Options{CommonOptions: common.CommonOptions{Out: out, Err: errOut}},
	}

	cmd := &cobra.Command{
		Use:   "posture-provider-mappings <provider id|name> (--set|--add|--remove) -f <file>",
		Short: "changes which identities a posture provider maps, and to which external ids",
		Long: `Changes a posture provider's identity mappings from a file of identityId,externalId pairs, as CSV or
as a JSON array of {"identityId": ..., "externalId": ...} objects. --remove needs only identity ids.

--add and --remove are sent in requests of at most 10000 entries. --set replaces every mapping in one
request, so it is refused for larger files; use --add and --remove for those.

An identity is judged by the posture of the device its external id names, so whoever can change
mappings can give an identity another device's posture. Grant posture-provider update accordingly.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			options.Cmd = cmd
			options.Args = args
			return runUpdatePostureProviderMappings(options)
		},
	}

	cmd.Flags().StringVarP(&options.file, "file", "f", "", "The mappings file (CSV or JSON)")
	cmd.Flags().BoolVar(&options.set, "set", false, "Replace all mappings with the file's")
	cmd.Flags().BoolVar(&options.add, "add", false, "Add the file's mappings, replacing the external id of identities already mapped")
	cmd.Flags().BoolVar(&options.remove, "remove", false, "Remove the mappings of the file's identities")
	options.AddCommonFlags(cmd)

	return cmd
}

func runUpdatePostureProviderMappings(options *postureProviderMappingsOptions) error {
	modes := 0
	for _, m := range []bool{options.set, options.add, options.remove} {
		if m {
			modes++
		}
	}
	if modes != 1 {
		return errors.New("exactly one of --set, --add or --remove is required")
	}
	if options.file == "" {
		return errors.New("--file is required")
	}

	mappings, err := readPostureProviderMappings(options.file, options.remove)
	if err != nil {
		return err
	}

	if options.set && len(mappings) > postureProviderMaxMappingsPerRequest {
		return fmt.Errorf("--set accepts at most %d mappings, the file has %d; use --add and --remove instead",
			postureProviderMaxMappingsPerRequest, len(mappings))
	}

	id, err := api.MapEdgeNameToID("posture-providers", &options.Options, options.Args[0])
	if err != nil {
		return err
	}

	client, err := util.NewEdgeManagementClient(options)
	if err != nil {
		return err
	}

	if options.set {
		params := posture_provider.NewSetPostureProviderIdentityMappingsParams()
		params.ID = id
		params.IdentityMappings = mappings
		_, err = client.PostureProvider.SetPostureProviderIdentityMappings(params, nil)
		return util.WrapIfApiError(err)
	}

	for start := 0; start < len(mappings); start += postureProviderMaxMappingsPerRequest {
		chunk := mappings[start:min(start+postureProviderMaxMappingsPerRequest, len(mappings))]
		if options.add {
			params := posture_provider.NewAddPostureProviderIdentityMappingsParams()
			params.ID = id
			params.IdentityMappings = chunk
			_, err = client.PostureProvider.AddPostureProviderIdentityMappings(params, nil)
		} else {
			params := posture_provider.NewRemovePostureProviderIdentityMappingsParams()
			params.ID = id
			params.IdentityMappings = &rest_model.PostureProviderIdentityMappingRemove{}
			for _, m := range chunk {
				params.IdentityMappings.IdentityIds = append(params.IdentityMappings.IdentityIds, *m.IdentityID)
			}
			_, err = client.PostureProvider.RemovePostureProviderIdentityMappings(params, nil)
		}
		if err != nil {
			return fmt.Errorf("failed on entries %d to %d, earlier entries were applied: %w",
				start+1, start+len(chunk), util.WrapIfApiError(err))
		}
	}
	return nil
}

// readPostureProviderMappings reads identityId,externalId pairs from a CSV or JSON file. An optional
// CSV header row starting with identityId is skipped. When identityOnly is set the external id may be
// omitted. An empty or blank file is refused; a header-only CSV or a JSON [] yields an empty, non-nil list.
func readPostureProviderMappings(path string, identityOnly bool) (rest_model.PostureProviderIdentityMappingList, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("unable to read mappings file %s: %w", path, err)
	}

	if strings.TrimSpace(string(data)) == "" {
		return nil, fmt.Errorf("mappings file %s is empty", path)
	}

	result := rest_model.PostureProviderIdentityMappingList{}

	if strings.HasPrefix(strings.TrimSpace(string(data)), "[") {
		if err = json.Unmarshal(data, &result); err != nil {
			return nil, fmt.Errorf("unable to parse mappings file %s as JSON: %w", path, err)
		}
	} else {
		// set and add rows are exactly identityId,externalId; remove rows all match the first row's
		// width, so an id-only file and a set file both work
		reader := csv.NewReader(strings.NewReader(string(data)))
		if identityOnly {
			reader.FieldsPerRecord = 0
		} else {
			reader.FieldsPerRecord = 2
		}
		records, err := reader.ReadAll()
		if err != nil {
			return nil, fmt.Errorf("unable to parse mappings file %s as CSV of identityId,externalId rows (quote an external id that contains a comma): %w", path, err)
		}
		if identityOnly && len(records) > 0 && len(records[0]) > 2 {
			return nil, fmt.Errorf("mappings file %s has %d columns; expected identityId, optionally followed by externalId", path, len(records[0]))
		}
		for i, record := range records {
			if i == 0 && strings.EqualFold(strings.TrimSpace(record[0]), "identityId") {
				continue
			}
			m := &rest_model.PostureProviderIdentityMapping{IdentityID: Ptr(strings.TrimSpace(record[0]))}
			if len(record) > 1 {
				m.ExternalID = Ptr(record[1])
			}
			result = append(result, m)
		}
	}

	for i, m := range result {
		if m == nil {
			return nil, fmt.Errorf("entry %d in %s is null", i+1, path)
		}
		if m.IdentityID == nil || *m.IdentityID == "" {
			return nil, fmt.Errorf("entry %d in %s has no identity id", i+1, path)
		}
		if !identityOnly && (m.ExternalID == nil || *m.ExternalID == "") {
			return nil, fmt.Errorf("entry %d in %s has no external id", i+1, path)
		}
	}

	return result, nil
}

func newListPostureProviderMappingsCmd(out io.Writer, errOut io.Writer) *cobra.Command {
	options := &api.Options{CommonOptions: common.CommonOptions{Out: out, Err: errOut}}
	var identityId, externalId string
	var limit, offset int64

	cmd := &cobra.Command{
		Use:   "posture-provider-mappings <provider id|name>",
		Short: "lists a posture provider's identity mappings",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			options.Cmd = cmd
			options.Args = args

			id, err := api.MapEdgeNameToID("posture-providers", options, args[0])
			if err != nil {
				return err
			}

			client, err := util.NewEdgeManagementClient(options)
			if err != nil {
				return err
			}

			params := posture_provider.NewListPostureProviderIdentityMappingsParams()
			params.ID = id
			params.Limit = &limit
			params.Offset = &offset
			if identityId != "" {
				params.IdentityID = &identityId
			}
			if externalId != "" {
				params.ExternalID = &externalId
			}

			result, err := client.PostureProvider.ListPostureProviderIdentityMappings(params, nil)
			if err != nil {
				return util.WrapIfApiError(err)
			}

			if options.OutputJSONResponse {
				return nil
			}

			t := table.NewWriter()
			t.SetStyle(table.StyleRounded)
			t.AppendHeader(table.Row{"Identity ID", "External ID"})
			for _, m := range result.Payload.Data {
				t.AppendRow(table.Row{deref(m.IdentityID), deref(m.ExternalID)})
			}
			api.RenderTable(options, t, newPagingInfo(result.Payload.Meta))
			return nil
		},
	}

	cmd.Flags().StringVar(&identityId, "identity-id", "", "Show only this identity's mapping")
	cmd.Flags().StringVar(&externalId, "external-id", "", "Show only the mapping for this external id")
	cmd.Flags().Int64Var(&limit, "limit", 100, "The maximum number of mappings to show")
	cmd.Flags().Int64Var(&offset, "offset", 0, "The number of mappings to skip")
	options.AddCommonFlags(cmd)

	return cmd
}
