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

package pki

import (
	"fmt"
	"io"

	"github.com/openziti/ziti/v2/ziti/cmd/common"
	"github.com/openziti/ziti/v2/ziti/internal/log"
	"github.com/openziti/ziti/v2/ziti/pki/certificate"
	"github.com/openziti/ziti/v2/ziti/pki/pki"
	"github.com/openziti/ziti/v2/ziti/pki/store"
	"github.com/spf13/cobra"
)

// PKICreateKeyOptions the options for the create spring command
type PKICreateKeyOptions struct {
	PKICreateOptions
}

// NewCmdPKICreateKey creates a command object for the "create" command
func NewCmdPKICreateKey(out io.Writer, errOut io.Writer) *cobra.Command {
	options := &PKICreateKeyOptions{
		PKICreateOptions: PKICreateOptions{
			PKIOptions: PKIOptions{
				CommonOptions: common.CommonOptions{
					Out: out,
					Err: errOut,
				},
				viper: common.NewViper(),
			},
		},
	}

	cmd := &cobra.Command{
		Use:     "key",
		Short:   "Creates new private key (to be used when creating server/client certs)",
		Aliases: []string{"k"},
		RunE: func(cmd *cobra.Command, args []string) error {
			options.Cmd = cmd
			options.Args = args
			return options.Run()
		},
	}

	options.addPKICreateKeyFlags(cmd)
	return cmd
}

func addKeyFlags(cmd *cobra.Command, options *PKIOptions) {
	cmd.Flags().IntVarP(&options.Flags.CAPrivateKeySize, "private-key-size", "", 0,
		"if set generate RSA private key with the given size")
	cmd.Flags().StringVarP(&options.Flags.EcCurve, "curve", "", "P384",
		"EC curve to generate private key, options: P224, P256, P384, P521, ignored if -private-key-size is set")
}

func (options *PKICreateKeyOptions) addPKICreateKeyFlags(cmd *cobra.Command) {
	cmd.PersistentFlags().StringVarP(&options.Flags.PKIRoot, "pki-root", "", "", "Directory in which to store CA")
	err := options.viper.BindPFlag("pki_root", cmd.PersistentFlags().Lookup("pki-root"))
	options.panicOnErr(err)

	cmd.Flags().StringVarP(&options.Flags.PKIRoot, "pki-root", "", "", "Directory in which PKI resides")
	cmd.Flags().StringVarP(&options.Flags.CAName, "ca-name", "", "intermediate", "Name of Intermediate CA (within PKI_ROOT) to use to sign the new Client certificate")
	cmd.Flags().StringVarP(&options.Flags.KeyFile, "key-file", "", "key", "Name of file (under chosen CA) in which to store new private key")
	addKeyFlags(cmd, &options.PKIOptions)
}

// Run implements this command
func (options *PKICreateKeyOptions) Run() error {

	pkiRoot, err := options.ObtainPKIRoot()
	if err != nil {
		return fmt.Errorf("%s", err)
	}

	options.Flags.PKI = &pki.ZitiPKI{Store: &store.Local{}}
	local := options.Flags.PKI.Store.(*store.Local)
	local.Root = pkiRoot

	keyFile, err := options.ObtainKeyFile(true)
	if err != nil {
		return fmt.Errorf("%s", err)
	}

	caName, err := options.ObtainCAName(pkiRoot)
	if err != nil {
		return fmt.Errorf("%s", err)
	}

	template, err := options.ObtainPKIRequestTemplate("")
	if err != nil {
		return err
	}
	var signer *certificate.Bundle

	signer, err = options.Flags.PKI.GetCA(caName)
	if err != nil {
		return fmt.Errorf("cannot locate signer: %v", err)
	}

	privateKeyOptions, err := options.ObtainPrivateKeyOptions()

	if err != nil {
		return fmt.Errorf("could not resolve private key options: %w", err)
	}

	req := &pki.Request{
		KeyName:             keyFile,
		Template:            template,
		IsClientCertificate: false,
		PrivateKeyOptions:   privateKeyOptions,
	}

	if err := options.Flags.PKI.GeneratePrivateKey(signer, req); err != nil {
		return fmt.Errorf("cannot Generate Private key: %v", err)
	}

	log.Infoln("Success")

	return nil
}
