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

package handler_edge_ctrl

import (
	"strings"
	"testing"

	"github.com/openziti/sdk-golang/v2/ziti/edge"
	"github.com/openziti/ziti/v2/common/netsettings"
	"github.com/stretchr/testify/require"
)

func e2eePeerData(supportedModes string) map[uint32][]byte {
	return map[uint32][]byte{uint32(edge.E2EESupportedModesHeader): []byte(supportedModes)}
}

func Test_PickE2EEMode_Picks(t *testing.T) {
	builtIn := []netsettings.E2EEMode{netsettings.E2EEModeTLS13, netsettings.E2EEModeLibsodium}
	noHeader := map[uint32][]byte{uint32(edge.PublicKeyHeader): []byte("key")}

	tests := []struct {
		name        string
		allowed     []netsettings.E2EEMode
		allowLegacy bool
		dialer      map[uint32][]byte
		host        map[uint32][]byte
		expected    netsettings.E2EEMode
	}{
		{"both support every allowed mode", builtIn, true, e2eePeerData("tls13,libsodium"), e2eePeerData("tls13,libsodium"), netsettings.E2EEModeTLS13},
		{"the order of the allowed modes decides", []netsettings.E2EEMode{"libsodium", "tls13"}, true, e2eePeerData("tls13,libsodium"), e2eePeerData("tls13,libsodium"), netsettings.E2EEModeLibsodium},
		{"the order in the headers decides nothing", builtIn, true, e2eePeerData("libsodium,tls13"), e2eePeerData("libsodium,tls13"), netsettings.E2EEModeTLS13},
		{"the first allowed mode both support", builtIn, true, e2eePeerData("tls13,libsodium"), e2eePeerData("libsodium"), netsettings.E2EEModeLibsodium},
		{"a custom mode", []netsettings.E2EEMode{"my-mode", "tls13"}, false, e2eePeerData("tls13,my-mode"), e2eePeerData("my-mode,tls13"), "my-mode"},
		{"a name that is not allowed is skipped", []netsettings.E2EEMode{"tls13"}, false, e2eePeerData("libsodium,tls13"), e2eePeerData("tls13,my-mode"), netsettings.E2EEModeTLS13},
		{"a new mode is preferred when legacy is allowed", builtIn, true, e2eePeerData("libsodium"), e2eePeerData("libsodium"), netsettings.E2EEModeLibsodium},
		{"legacy when the dialer sent no modes", builtIn, true, noHeader, e2eePeerData("tls13"), netsettings.E2EEModeLegacy},
		{"legacy when the host sent no modes", builtIn, true, e2eePeerData("tls13"), noHeader, netsettings.E2EEModeLegacy},
		{"legacy when neither sent modes", builtIn, true, noHeader, nil, netsettings.E2EEModeLegacy},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			mode, err := pickE2EEMode(test.allowed, test.allowLegacy, test.dialer, test.host)

			require.Nil(t, err)
			require.Equal(t, test.expected, mode)
		})
	}
}

func Test_PickE2EEMode_Denies(t *testing.T) {
	builtIn := []netsettings.E2EEMode{netsettings.E2EEModeTLS13, netsettings.E2EEModeLibsodium}
	onlyTLS13 := []netsettings.E2EEMode{netsettings.E2EEModeTLS13}

	tests := []struct {
		name        string
		allowed     []netsettings.E2EEMode
		allowLegacy bool
		dialer      map[uint32][]byte
		host        map[uint32][]byte
		code        uint32
		contains    string
	}{
		{"the dialer supports no allowed mode", onlyTLS13, true, e2eePeerData("libsodium"), e2eePeerData("tls13"), edge.ErrorCodeE2eeNoSupportedMode, "dialer"},
		{"the host supports no allowed mode", onlyTLS13, true, e2eePeerData("tls13"), e2eePeerData("libsodium"), edge.ErrorCodeE2eeNoSupportedMode, "host"},
		{"no allowed mode outranks legacy", onlyTLS13, true, e2eePeerData("libsodium"), nil, edge.ErrorCodeE2eeNoSupportedMode, "dialer"},
		{"an empty header", builtIn, true, e2eePeerData(""), e2eePeerData("tls13"), edge.ErrorCodeE2eeNoSupportedMode, "dialer"},
		{"a header with a space", builtIn, true, e2eePeerData("tls13, libsodium"), e2eePeerData("tls13"), edge.ErrorCodeE2eeNoSupportedMode, "dialer"},
		{"a header with an empty name", builtIn, true, e2eePeerData("tls13"), e2eePeerData("tls13,,libsodium"), edge.ErrorCodeE2eeNoSupportedMode, "host"},
		{"a header that names legacy", builtIn, true, e2eePeerData("legacy"), e2eePeerData("tls13"), edge.ErrorCodeE2eeNoSupportedMode, "dialer"},
		{"a header that names legacy beside an allowed mode", builtIn, true, e2eePeerData("tls13,legacy"), e2eePeerData("tls13"), edge.ErrorCodeE2eeNoSupportedMode, "dialer"},
		{"a header that is not UTF-8", builtIn, true, map[uint32][]byte{uint32(edge.E2EESupportedModesHeader): {0xff, 0xfe}}, e2eePeerData("tls13"), edge.ErrorCodeE2eeNoSupportedMode, "dialer"},
		{"no mode in common and legacy not allowed", builtIn, false, e2eePeerData("tls13"), e2eePeerData("libsodium"), edge.ErrorCodeE2eeNoCommonMode, "tls13"},
		{"no mode in common and legacy allowed", builtIn, true, e2eePeerData("tls13"), e2eePeerData("libsodium"), edge.ErrorCodeE2eeNoCommonMode, "libsodium"},
		{"the dialer sent no modes and legacy not allowed", builtIn, false, nil, e2eePeerData("tls13"), edge.ErrorCodeE2eeLegacyNotAllowed, "dialer"},
		{"the host sent no modes and legacy not allowed", builtIn, false, e2eePeerData("tls13"), nil, edge.ErrorCodeE2eeLegacyNotAllowed, "host"},
		{"neither sent modes and legacy not allowed", builtIn, false, nil, nil, edge.ErrorCodeE2eeLegacyNotAllowed, "dialer"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			mode, err := pickE2EEMode(test.allowed, test.allowLegacy, test.dialer, test.host)

			require.NotNil(t, err)
			require.Empty(t, mode, "a denial picks no mode")
			require.Equal(t, test.code, err.ErrorCode())
			require.Equal(t, edge.RetryNotRetriable, err.GetRetryHint())
			require.Contains(t, err.Error(), test.contains)
		})
	}
}

func Test_ValidateE2EEDialNonce(t *testing.T) {
	valid := map[string]string{
		"the shortest":          strings.Repeat("a", 16),
		"the longest":           strings.Repeat("Z", 64),
		"every kind of allowed": "AZaz09-_AZaz09-_",
		"a UUIDv7":              "0190b3a2-7c1e-7f3a-9d2b-5e6f7a8b9c0d",
		"a ULID":                "01J2ZK4T9W8Q6R5P3N1M0HGFED",
	}
	for name, nonce := range valid {
		t.Run("accepts "+name, func(t *testing.T) {
			err := validateE2EEDialNonce(map[uint32][]byte{uint32(edge.E2EEDialNonceHeader): []byte(nonce)})

			require.Nil(t, err)
		})
	}

	invalid := map[string][]byte{
		"an empty value":      {},
		"too short":           []byte(strings.Repeat("a", 15)),
		"too long":            []byte(strings.Repeat("a", 65)),
		"a slash":             []byte("aaaaaaaa/aaaaaaaa"),
		"a space":             []byte("aaaaaaaa aaaaaaaa"),
		"a plus":              []byte("aaaaaaaa+aaaaaaaa"),
		"a dot":               []byte("aaaaaaaa.aaaaaaaa"),
		"a newline":           []byte("aaaaaaaaaaaaaaaa\n"),
		"a NUL":               append([]byte("aaaaaaaaaaaaaaaa"), 0),
		"a non-ASCII letter":  []byte("aaaaaaaaaaaaaaaé"),
		"bytes not in UTF-8":  append([]byte("aaaaaaaaaaaaaaa"), 0xff),
		"a full-width letter": []byte("aaaaaaaaaaaaaaaＡ"),
	}
	for name, nonce := range invalid {
		t.Run("rejects "+name, func(t *testing.T) {
			err := validateE2EEDialNonce(map[uint32][]byte{uint32(edge.E2EEDialNonceHeader): nonce})

			require.NotNil(t, err)
			require.Equal(t, edge.ErrorCodeE2eeInvalidDialNonce, err.ErrorCode())
			require.Equal(t, edge.RetryNotRetriable, err.GetRetryHint())
		})
	}

	t.Run("rejects a dialer that sent none", func(t *testing.T) {
		err := validateE2EEDialNonce(e2eePeerData("tls13"))

		require.NotNil(t, err)
		require.Equal(t, edge.ErrorCodeE2eeInvalidDialNonce, err.ErrorCode())
	})
}
