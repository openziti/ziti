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
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

type keyFlagCase struct {
	name string
	args []string
	// check asserts the type and parameters of the generated private key
	check func(t *testing.T, key crypto.PrivateKey)
	// wantErr, if set, is a fragment of the error the command must fail with; check is not used
	wantErr string
}

func ecCurveCheck(curve elliptic.Curve) func(t *testing.T, key crypto.PrivateKey) {
	return func(t *testing.T, key crypto.PrivateKey) {
		t.Helper()
		ecKey, ok := key.(*ecdsa.PrivateKey)
		require.True(t, ok, "expected an EC key, got %T", key)
		require.Equal(t, curve.Params().Name, ecKey.Curve.Params().Name)
	}
}

func rsaSizeCheck(bits int) func(t *testing.T, key crypto.PrivateKey) {
	return func(t *testing.T, key crypto.PrivateKey) {
		t.Helper()
		rsaKey, ok := key.(*rsa.PrivateKey)
		require.True(t, ok, "expected an RSA key, got %T", key)
		require.Equal(t, bits, rsaKey.N.BitLen())
	}
}

// keyFlagCases lists how --private-key-size and --curve combine: EC P-384 is the default, an
// explicit RSA size wins over the curve, an explicit curve is honored, and an empty or unknown
// curve is rejected instead of falling back to RSA.
func keyFlagCases() []keyFlagCase {
	return []keyFlagCase{
		{name: "defaults to EC P-384", args: nil, check: ecCurveCheck(elliptic.P384())},
		{name: "explicit curve", args: []string{"--curve=P256"}, check: ecCurveCheck(elliptic.P256())},
		{name: "explicit RSA size", args: []string{"--private-key-size=2048"}, check: rsaSizeCheck(2048)},
		{
			name:  "RSA size wins over curve",
			args:  []string{"--private-key-size=2048", "--curve=P256"},
			check: rsaSizeCheck(2048),
		},
		{name: "empty curve is rejected", args: []string{"--curve="}, wantErr: "unknown curve name ''"},
		{name: "unknown curve is rejected", args: []string{"--curve=P999"}, wantErr: "unknown curve name 'P999'"},
		{
			name:  "RSA size wins over empty curve",
			args:  []string{"--private-key-size=2048", "--curve="},
			check: rsaSizeCheck(2048),
		},
	}
}

func TestCreateCAKeyFlags(t *testing.T) {
	for _, tc := range keyFlagCases() {
		t.Run(tc.name, func(t *testing.T) {
			out, errOut := streams()
			ca := NewCmdPKICreateCA(out, errOut)
			name := uuid.New().String()

			ca.SetArgs(append([]string{
				fmt.Sprintf("--pki-root=%s", where),
				fmt.Sprintf("--ca-file=%s", name),
				fmt.Sprintf("--ca-name=%s", name),
			}, tc.args...))
			if tc.wantErr != "" {
				require.ErrorContains(t, ca.Execute(), tc.wantErr)
				return
			}
			require.NoError(t, ca.Execute())

			bundle, err := testPki.GetCA(name)
			require.NoError(t, err)
			tc.check(t, bundle.Key)
		})
	}
}

func TestCreateKeyFlags(t *testing.T) {
	for _, tc := range keyFlagCases() {
		t.Run(tc.name, func(t *testing.T) {
			out, errOut := streams()
			keyCmd := NewCmdPKICreateKey(out, errOut)
			keyFile := uuid.New().String()

			keyCmd.SetArgs(append([]string{
				fmt.Sprintf("--pki-root=%s", where),
				fmt.Sprintf("--ca-name=%s", rootCaWithoutSpiffeIdName),
				fmt.Sprintf("--key-file=%s", keyFile),
			}, tc.args...))
			if tc.wantErr != "" {
				require.ErrorContains(t, keyCmd.Execute(), tc.wantErr)
				return
			}
			require.NoError(t, keyCmd.Execute())

			key, err := testPki.GetPrivateKey(rootCaWithoutSpiffeIdName, keyFile)
			require.NoError(t, err)
			tc.check(t, key)
		})
	}
}
