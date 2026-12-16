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
	"os"
	"strings"

	"github.com/openziti/edge-api/rest_management_api_client/posture_checks"
	"github.com/openziti/edge-api/rest_model"
	"github.com/openziti/ziti/v2/ziti/cmd/api"
	"github.com/openziti/ziti/v2/ziti/util"
	"github.com/spf13/cobra"
)

// postureCheckExternalFlags holds the flags shared by the create and update commands for EXTERNAL
// posture checks.
type postureCheckExternalFlags struct {
	provider       string
	rule           string
	maxAgeSeconds  int64
	failClosed     bool
	failOpen       bool
	roleAttributes []string
	outcomes       map[string]*string
}

var postureCheckExternalOutcomeFlags = []string{"on-unmapped", "on-no-record", "on-stale", "on-no-value", "on-type-mismatch"}

func newPostureCheckExternalFlags() *postureCheckExternalFlags {
	result := &postureCheckExternalFlags{outcomes: map[string]*string{}}
	for _, name := range postureCheckExternalOutcomeFlags {
		result.outcomes[name] = new(string)
	}
	return result
}

func (self *postureCheckExternalFlags) addFlags(cmd *cobra.Command) {
	cmd.Flags().StringVar(&self.provider, "provider", "", "The name or id of the posture provider whose data the rule reads")
	cmd.Flags().StringVar(&self.rule, "rule", "", "The rule as JSON, or @<file> to read it from a file")
	cmd.Flags().Int64Var(&self.maxAgeSeconds, "max-age-seconds", 0, "How old the provider's data may be before the check takes on-stale, from 1 to 86400 seconds")
	cmd.Flags().BoolVar(&self.failClosed, "fail-closed", false, "Set every outcome the rule doesn't decide to fail; an --on-* flag overrides it")
	cmd.Flags().BoolVar(&self.failOpen, "fail-open", false, "Set every outcome the rule doesn't decide to pass; an --on-* flag overrides it")
	cmd.Flags().StringSliceVarP(&self.roleAttributes, "role-attributes", "a", nil, "comma-separated role attributes for the posture check")
	descriptions := map[string]string{
		"on-unmapped":      "The outcome when the identity has no mapping in the provider",
		"on-no-record":     "The outcome when the provider has no record for the identity",
		"on-stale":         "The outcome when the provider's data is older than --max-age-seconds",
		"on-no-value":      "The outcome when a path selects nothing, null or the empty string",
		"on-type-mismatch": "The outcome when a path selects a value its op can't compare",
	}
	for _, name := range postureCheckExternalOutcomeFlags {
		cmd.Flags().StringVar(self.outcomes[name], name, "", descriptions[name]+": fail or pass")
	}
}

// resolvedOutcomes returns each outcome flag's value: the flag if it was given, otherwise fail or pass
// from --fail-closed or --fail-open, otherwise "" for a flag left unset. A given flag must be fail or
// pass; an empty value is refused, not treated as unset.
func (self *postureCheckExternalFlags) resolvedOutcomes(cmd *cobra.Command) (map[string]string, error) {
	if self.failClosed && self.failOpen {
		return nil, errors.New("only one of --fail-closed and --fail-open may be given")
	}
	defaultOutcome := ""
	if self.failClosed {
		defaultOutcome = "fail"
	} else if self.failOpen {
		defaultOutcome = "pass"
	}

	result := map[string]string{}
	for _, name := range postureCheckExternalOutcomeFlags {
		result[name] = defaultOutcome
		if cmd.Flag(name).Changed {
			value := *self.outcomes[name]
			if outcome := rest_model.PostureCheckExternalOutcome(value); outcome != rest_model.PostureCheckExternalOutcomeFail &&
				outcome != rest_model.PostureCheckExternalOutcomePass {
				return nil, fmt.Errorf("--%s must be fail or pass, not %q", name, value)
			}
			result[name] = value
		}
	}
	return result, nil
}

// ruleValue decodes --rule, reading @<file> when given, keeping numbers as written. A null rule is
// refused.
func (self *postureCheckExternalFlags) ruleValue() (any, error) {
	data := []byte(self.rule)
	if path, isFile := strings.CutPrefix(self.rule, "@"); isFile {
		var err error
		if data, err = os.ReadFile(path); err != nil {
			return nil, fmt.Errorf("unable to read rule file %s: %w", path, err)
		}
	}

	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var result any
	if err := decoder.Decode(&result); err != nil {
		return nil, fmt.Errorf("the rule must be JSON: %w", err)
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, errors.New("the rule must be a single JSON value")
	}
	if result == nil {
		return nil, errors.New("the rule must be a JSON object, not null")
	}
	return result, nil
}

func (self *postureCheckExternalFlags) providerId(options *api.Options) (string, error) {
	return api.MapEdgeNameToID("posture-providers", options, self.provider)
}

func printPostureCheckWarnings(out io.Writer, meta *rest_model.Meta) {
	if meta == nil {
		return
	}
	for _, warning := range meta.Warnings {
		_, _ = fmt.Fprintf(out, "warning: %s\n", warning)
	}
}

func newCreatePostureCheckExternalCmd(out io.Writer, errOut io.Writer) *cobra.Command {
	options := api.NewEntityOptions(out, errOut)
	flags := newPostureCheckExternalFlags()

	cmd := &cobra.Command{
		Use:   "external <name> --provider <name|id> --rule <json|@file> --max-age-seconds <seconds> (--fail-closed | --fail-open | --on-* ...)",
		Short: "creates an external posture check, a rule over a posture provider's data",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			options.Cmd = cmd
			options.Args = args
			return runCreatePostureCheckExternal(&options, flags)
		},
	}

	cmd.Flags().SetInterspersed(true)
	flags.addFlags(cmd)
	options.AddCommonFlags(cmd)
	return cmd
}

func runCreatePostureCheckExternal(options *api.EntityOptions, flags *postureCheckExternalFlags) error {
	outcomes, err := flags.resolvedOutcomes(options.Cmd)
	if err != nil {
		return err
	}
	for _, name := range postureCheckExternalOutcomeFlags {
		if outcomes[name] == "" {
			return fmt.Errorf("--%s is required, or --fail-closed or --fail-open to set every outcome", name)
		}
	}

	ruleValue, err := flags.ruleValue()
	if err != nil {
		return err
	}

	providerId, err := flags.providerId(&options.Options)
	if err != nil {
		return err
	}

	outcome := func(name string) *rest_model.PostureCheckExternalOutcome {
		result := rest_model.PostureCheckExternalOutcome(outcomes[name])
		return &result
	}
	check := &rest_model.PostureCheckExternalCreate{
		PostureCheckExternalProperties: rest_model.PostureCheckExternalProperties{
			ProviderID:     &providerId,
			Rule:           ruleValue,
			MaxAgeSeconds:  &flags.maxAgeSeconds,
			OnUnmapped:     outcome("on-unmapped"),
			OnNoRecord:     outcome("on-no-record"),
			OnStale:        outcome("on-stale"),
			OnNoValue:      outcome("on-no-value"),
			OnTypeMismatch: outcome("on-type-mismatch"),
		},
	}
	check.SetName(&options.Args[0])
	roleAttributes := rest_model.Attributes(flags.roleAttributes)
	check.SetRoleAttributes(&roleAttributes)
	check.SetTags(&rest_model.Tags{SubTags: options.GetTags()})

	client, err := util.NewEdgeManagementClient(options)
	if err != nil {
		return err
	}

	params := posture_checks.NewCreatePostureCheckParams()
	params.PostureCheck = check
	resp, err := client.PostureChecks.CreatePostureCheck(params, nil)
	if err != nil {
		return util.WrapIfApiError(err)
	}

	printPostureCheckWarnings(options.Err, resp.Payload.Meta)
	if !options.OutputJSONResponse {
		_, err = fmt.Fprintf(options.Out, "New external posture check %s created with id: %s\n", options.Args[0], resp.Payload.Data.ID)
	}
	return err
}

func newUpdatePostureCheckExternalCmd(out io.Writer, errOut io.Writer) *cobra.Command {
	options := api.NewEntityOptions(out, errOut)
	flags := newPostureCheckExternalFlags()
	var newName string

	cmd := &cobra.Command{
		Use:   "external <idOrName>",
		Short: "updates an external posture check",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			options.Cmd = cmd
			options.Args = args
			return runUpdatePostureCheckExternal(&options, flags, newName)
		},
	}

	cmd.Flags().SetInterspersed(true)
	cmd.Flags().StringVarP(&newName, "name", "n", "", "Set the name of the posture check")
	flags.addFlags(cmd)
	options.AddCommonFlags(cmd)
	return cmd
}

func runUpdatePostureCheckExternal(options *api.EntityOptions, flags *postureCheckExternalFlags, newName string) error {
	// The typed patch omits an empty name, so the update would otherwise succeed without renaming.
	if options.Cmd.Flag("name").Changed && newName == "" {
		return errors.New("--name must not be empty")
	}

	id, err := api.MapEdgeNameToID("posture-checks", &options.Options, options.Args[0])
	if err != nil {
		return err
	}

	outcomes, err := flags.resolvedOutcomes(options.Cmd)
	if err != nil {
		return err
	}

	changed := func(name string) bool {
		return options.Cmd.Flag(name).Changed
	}

	patch := &rest_model.PostureCheckExternalPatch{}
	anyChanged := false

	if changed("name") {
		patch.SetName(newName)
		anyChanged = true
	}
	if changed("provider") {
		providerId, err := flags.providerId(&options.Options)
		if err != nil {
			return err
		}
		patch.ProviderID = &providerId
		anyChanged = true
	}
	if changed("rule") {
		if patch.Rule, err = flags.ruleValue(); err != nil {
			return err
		}
		anyChanged = true
	}
	if changed("max-age-seconds") {
		patch.MaxAgeSeconds = &flags.maxAgeSeconds
		anyChanged = true
	}
	setOutcome := func(name string, target *rest_model.PostureCheckExternalOutcome) {
		if outcomes[name] != "" {
			*target = rest_model.PostureCheckExternalOutcome(outcomes[name])
			anyChanged = true
		}
	}
	setOutcome("on-unmapped", &patch.OnUnmapped)
	setOutcome("on-no-record", &patch.OnNoRecord)
	setOutcome("on-stale", &patch.OnStale)
	setOutcome("on-no-value", &patch.OnNoValue)
	setOutcome("on-type-mismatch", &patch.OnTypeMismatch)
	if changed("role-attributes") {
		roleAttributes := rest_model.Attributes(flags.roleAttributes)
		patch.SetRoleAttributes(&roleAttributes)
		anyChanged = true
	}
	if changed("tags") || changed("tags-json") {
		patch.SetTags(&rest_model.Tags{SubTags: options.GetTags()})
		anyChanged = true
	}

	if !anyChanged {
		return errors.New("no change specified, must specify at least one change")
	}

	client, err := util.NewEdgeManagementClient(options)
	if err != nil {
		return err
	}

	params := posture_checks.NewPatchPostureCheckParams()
	params.ID = id
	params.PostureCheck = patch
	resp, err := client.PostureChecks.PatchPostureCheck(params, nil)
	if err != nil {
		return util.WrapIfApiError(err)
	}
	printPostureCheckWarnings(options.Err, resp.Payload.Meta)
	return nil
}
