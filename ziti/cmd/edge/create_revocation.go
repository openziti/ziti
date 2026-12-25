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
	"os"
	"time"

	"github.com/go-openapi/strfmt"
	"github.com/openziti/edge-api/rest_management_api_client/revocation"
	"github.com/openziti/edge-api/rest_model"
	"github.com/openziti/ziti/v2/ziti/cmd/api"
	"github.com/openziti/ziti/v2/ziti/util"
	"github.com/spf13/cobra"
)

// newCreateRevocationCmd returns the parent "create revocation" command with
// identity, api-session, jti, and cert sub-commands.
func newCreateRevocationCmd(out io.Writer, errOut io.Writer) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "revocation",
		Short: "creates a revocation entry managed by the Ziti Edge Controller",
		Long:  "Creates a revocation entry managed by the Ziti Edge Controller",
	}

	cmd.AddCommand(newCreateRevocationIdentityCmd(out, errOut))
	cmd.AddCommand(newCreateRevocationApiSessionCmd(out, errOut))
	cmd.AddCommand(newCreateRevocationJtiCmd(out, errOut))
	cmd.AddCommand(newCreateRevocationCertCmd(out, errOut))

	return cmd
}

func newCreateRevocationIdentityCmd(out io.Writer, errOut io.Writer) *cobra.Command {
	options := api.NewEntityOptions(out, errOut)

	cmd := &cobra.Command{
		Use:   "identity <identityId>",
		Short: "revokes all tokens for an identity",
		Long:  "Creates a revocation entry for an identity ID, invalidating all tokens issued to that identity before this point.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			options.Cmd = cmd
			options.Args = args
			revocationType := rest_model.RevocationTypeEnumIDENTITY
			return runCreateRevocation(&options, &rest_model.RevocationCreate{ID: &args[0], Type: &revocationType})
		},
	}

	options.AddCommonFlags(cmd)
	return cmd
}

func newCreateRevocationApiSessionCmd(out io.Writer, errOut io.Writer) *cobra.Command {
	options := api.NewEntityOptions(out, errOut)

	cmd := &cobra.Command{
		Use:   "api-session <apiSessionId>",
		Short: "revokes all tokens for an API session",
		Long:  "Creates a revocation entry for an API session ID (the z_asid claim), invalidating all tokens issued to that session before this point.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			options.Cmd = cmd
			options.Args = args
			revocationType := rest_model.RevocationTypeEnumAPISESSION
			return runCreateRevocation(&options, &rest_model.RevocationCreate{ID: &args[0], Type: &revocationType})
		},
	}

	options.AddCommonFlags(cmd)
	return cmd
}

func newCreateRevocationJtiCmd(out io.Writer, errOut io.Writer) *cobra.Command {
	options := api.NewEntityOptions(out, errOut)

	cmd := &cobra.Command{
		Use:   "jti <jti>",
		Short: "revokes a specific token by its JTI",
		Long:  "Creates a revocation entry for a specific JWT token ID (the jti claim).",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			options.Cmd = cmd
			options.Args = args
			revocationType := rest_model.RevocationTypeEnumJTI
			return runCreateRevocation(&options, &rest_model.RevocationCreate{ID: &args[0], Type: &revocationType})
		},
	}

	options.AddCommonFlags(cmd)
	return cmd
}

func newCreateRevocationCertCmd(out io.Writer, errOut io.Writer) *cobra.Command {
	options := api.NewEntityOptions(out, errOut)

	var pemFile string
	var fingerprint string
	var expiresAt string

	cmd := &cobra.Command{
		Use:   "cert (--pem <file> [--expires-at <time>] | --fingerprint <sha1> --expires-at <time>)",
		Short: "revokes a certificate by its SHA-1 fingerprint",
		Long: "Creates a revocation entry for a certificate. With --pem the controller computes the SHA-1 fingerprint and keeps the " +
			"entry until the certificate expires, or until the --expires-at time when it is given. With --fingerprint the entry is kept " +
			"until the --expires-at time. Give --expires-at a time after the certificate expires when an auth policy allows expired certificates.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			options.Cmd = cmd
			options.Args = args

			create, err := newCertRevocationCreate(pemFile, fingerprint, expiresAt)
			if err != nil {
				return err
			}

			return runCreateRevocation(&options, create)
		},
	}

	cmd.Flags().StringVar(&pemFile, "pem", "", "path to a PEM file holding the one certificate to revoke")
	cmd.Flags().StringVar(&fingerprint, "fingerprint", "", "SHA-1 fingerprint of the certificate to revoke, requires --expires-at")
	cmd.Flags().StringVar(&expiresAt, "expires-at", "", "RFC 3339 time the revocation expires, e.g. 2030-01-02T15:04:05Z, required with --fingerprint and optional with --pem")

	options.AddCommonFlags(cmd)
	return cmd
}

// newCertRevocationCreate builds the create request for a certificate revocation from either the
// PEM file at pemFile or a fingerprint and an RFC 3339 expiresAt time. The expiresAt time is
// optional with pemFile.
func newCertRevocationCreate(pemFile string, fingerprint string, expiresAt string) (*rest_model.RevocationCreate, error) {
	revocationType := rest_model.RevocationTypeEnumCERTFP
	create := &rest_model.RevocationCreate{
		Type: &revocationType,
	}

	if pemFile == "" && fingerprint == "" {
		return nil, errors.New("one of --pem or --fingerprint is required")
	}

	if pemFile != "" && fingerprint != "" {
		return nil, errors.New("--pem and --fingerprint cannot be used together")
	}

	if expiresAt != "" {
		expiresAtTime, err := time.Parse(time.RFC3339, expiresAt)
		if err != nil {
			return nil, fmt.Errorf("--expires-at must be an RFC 3339 time: %w", err)
		}

		create.ExpiresAt = strfmt.DateTime(expiresAtTime)
	}

	if pemFile != "" {
		certPem, err := os.ReadFile(pemFile)
		if err != nil {
			return nil, fmt.Errorf("--pem must be a readable file: %w", err)
		}

		create.CertPem = string(certPem)

		return create, nil
	}

	if expiresAt == "" {
		return nil, errors.New("--expires-at is required with --fingerprint")
	}

	create.ID = &fingerprint

	return create, nil
}

func runCreateRevocation(options *api.EntityOptions, create *rest_model.RevocationCreate) error {
	managementClient, err := util.NewEdgeManagementClient(options)
	if err != nil {
		return err
	}

	params := revocation.NewCreateRevocationParams()
	params.Revocation = create

	resp, err := managementClient.Revocation.CreateRevocation(params, nil)
	if err != nil {
		return util.WrapIfApiError(err)
	}

	if _, err = fmt.Fprintf(options.Out, "%v\n", resp.GetPayload().Data.ID); err != nil {
		panic(err)
	}

	return nil
}
