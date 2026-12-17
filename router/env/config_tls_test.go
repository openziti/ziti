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

package env

import (
	"crypto/tls"
	"os"
	"path/filepath"
	"testing"

	"github.com/openziti/foundation/v2/tlz"
	"github.com/stretchr/testify/require"
)

const tlsRouterConfigHead = `v: 3
identity:
  cert: c.pem
  server_cert: s.pem
  key: k.pem
  ca: ca.pem
csr:
  country: US
  province: NC
  locality: Charlotte
  organization: NetFoundry
  organizationalUnit: Ops
  sans:
    dns: [localhost]
`

const tlsRouterConfigCtrl = `ctrl:
  endpoint: tls:127.0.0.1:6262
`

const tlsRouterConfigEdgeListener = `listeners:
  - binding: edge
    address: tls:127.0.0.1:6266
    options:
      advertise: 127.0.0.1:6266
`

// loadRouterConfigFile writes yaml to a router config file in dir and loads it without the identity.
func loadRouterConfigFile(dir string, yaml string) (*Config, error) {
	path := filepath.Join(dir, "router.yml")
	if err := os.WriteFile(path, []byte(yaml), 0600); err != nil {
		return nil, err
	}
	return LoadConfigWithOptions(path, false)
}

func Test_LoadConfig_RootTls(t *testing.T) {
	t.Run("root tls values become the process-wide values", func(t *testing.T) {
		req := require.New(t)
		defer tlz.SetConfig(nil)
		yaml := tlsRouterConfigHead + tlsRouterConfigCtrl + "tls:\n  minTLSVersion: TLS1.3\n"

		_, err := loadRouterConfigFile(t.TempDir(), yaml)

		req.NoError(err)
		req.Equal(uint16(tls.VersionTLS13), tlz.GetConfig().MinVersion)
	})

	t.Run("an empty root tls section sets nothing", func(t *testing.T) {
		req := require.New(t)
		defer tlz.SetConfig(nil)
		yaml := tlsRouterConfigHead + tlsRouterConfigCtrl + "tls:\n"

		_, err := loadRouterConfigFile(t.TempDir(), yaml)

		req.NoError(err)
		req.Zero(tlz.GetConfig().MinVersion, "an empty tls section leaves the minimum version unset")
	})

	t.Run("a root tls section that is not a map fails", func(t *testing.T) {
		req := require.New(t)
		defer tlz.SetConfig(nil)
		yaml := tlsRouterConfigHead + tlsRouterConfigCtrl + "tls: TLS1.3\n"

		_, err := loadRouterConfigFile(t.TempDir(), yaml)

		req.ErrorContains(err, "tls: ")
	})

	t.Run("an unsupported root version fails", func(t *testing.T) {
		req := require.New(t)
		defer tlz.SetConfig(nil)
		yaml := tlsRouterConfigHead + tlsRouterConfigCtrl + "tls:\n  minTLSVersion: TLS1.1\n"

		_, err := loadRouterConfigFile(t.TempDir(), yaml)

		req.ErrorContains(err, "tls: ")
	})

	t.Run("transport.tlsConfig is rejected", func(t *testing.T) {
		req := require.New(t)
		defer tlz.SetConfig(nil)
		yaml := tlsRouterConfigHead + tlsRouterConfigCtrl + "transport:\n  tlsConfig: x\n"

		_, err := loadRouterConfigFile(t.TempDir(), yaml)

		req.ErrorContains(err, "transport.tlsConfig is reserved")
	})
}

func Test_LoadConfig_SectionTls(t *testing.T) {
	t.Run("ctrl.options.tls is stored", func(t *testing.T) {
		req := require.New(t)
		defer tlz.SetConfig(nil)
		yaml := tlsRouterConfigHead + tlsRouterConfigCtrl + "  options:\n    tls:\n      minTLSVersion: TLS1.3\n"

		cfg, err := loadRouterConfigFile(t.TempDir(), yaml)

		req.NoError(err)
		req.Equal(&tlz.Config{MinVersion: tls.VersionTLS13}, cfg.Ctrl.Tls)
	})

	t.Run("no ctrl.options.tls stores nil", func(t *testing.T) {
		req := require.New(t)
		defer tlz.SetConfig(nil)
		yaml := tlsRouterConfigHead + tlsRouterConfigCtrl

		cfg, err := loadRouterConfigFile(t.TempDir(), yaml)

		req.NoError(err)
		req.Nil(cfg.Ctrl.Tls)
	})

	t.Run("a ctrl.options.tls minimum above the root maximum fails", func(t *testing.T) {
		req := require.New(t)
		defer tlz.SetConfig(nil)
		yaml := tlsRouterConfigHead + tlsRouterConfigCtrl + "  options:\n    tls:\n      minTLSVersion: TLS1.3\n" +
			"tls:\n  maxTLSVersion: TLS1.2\n"

		_, err := loadRouterConfigFile(t.TempDir(), yaml)

		req.ErrorContains(err, "ctrl.options.tls: ")
	})

	t.Run("ctrl.listeners options.tls is stored on the listener", func(t *testing.T) {
		req := require.New(t)
		defer tlz.SetConfig(nil)
		yaml := tlsRouterConfigHead + tlsRouterConfigCtrl +
			"  listeners:\n    - bind: tls:127.0.0.1:6263\n      bindInterface: lo\n      options:\n        tls:\n          maxTLSVersion: TLS1.2\n"

		cfg, err := loadRouterConfigFile(t.TempDir(), yaml)

		req.NoError(err)
		req.Len(cfg.Ctrl.Listeners, 1)
		req.Equal(&tlz.Config{MaxVersion: tls.VersionTLS12}, cfg.Ctrl.Listeners[0].Tls)
	})

	t.Run("an invalid link.listeners options.tls fails", func(t *testing.T) {
		req := require.New(t)
		defer tlz.SetConfig(nil)
		yaml := tlsRouterConfigHead + tlsRouterConfigCtrl +
			"link:\n  listeners:\n    - binding: transport\n      bind: tls:127.0.0.1:6264\n      options:\n        tls:\n          cipherSuites: [NOT_A_SUITE]\n"

		_, err := loadRouterConfigFile(t.TempDir(), yaml)

		req.ErrorContains(err, "link.listeners[0].options.tls: ")
	})

	t.Run("a link.listeners tls section on a dtls bind fails", func(t *testing.T) {
		req := require.New(t)
		defer tlz.SetConfig(nil)
		yaml := tlsRouterConfigHead + tlsRouterConfigCtrl +
			"link:\n  listeners:\n    - binding: transport\n      bind: dtls:127.0.0.1:6264\n      options:\n        tls:\n          minTLSVersion: TLS1.3\n"

		_, err := loadRouterConfigFile(t.TempDir(), yaml)

		req.ErrorContains(err, "link.listeners[0].options.tls: a tls section does not apply to the dtls address")
	})

	t.Run("an invalid link.dialers options.tls fails", func(t *testing.T) {
		req := require.New(t)
		defer tlz.SetConfig(nil)
		yaml := tlsRouterConfigHead + tlsRouterConfigCtrl +
			"link:\n  dialers:\n    - binding: transport\n      options:\n        tls: [a]\n"

		_, err := loadRouterConfigFile(t.TempDir(), yaml)

		req.ErrorContains(err, "link.dialers[0].options.tls: ")
	})

	t.Run("an invalid listeners options.tls fails", func(t *testing.T) {
		req := require.New(t)
		defer tlz.SetConfig(nil)
		yaml := tlsRouterConfigHead + tlsRouterConfigCtrl +
			"listeners:\n  - binding: transport\n    address: tls:127.0.0.1:6265\n  - binding: edge\n    address: tls:127.0.0.1:6266\n    options:\n      tls:\n        curvePreferences: [NOT_A_CURVE]\n"

		_, err := loadRouterConfigFile(t.TempDir(), yaml)

		req.ErrorContains(err, "listeners[1].options.tls: ")
	})

	t.Run("an invalid dialers options.tls fails", func(t *testing.T) {
		req := require.New(t)
		defer tlz.SetConfig(nil)
		yaml := tlsRouterConfigHead + tlsRouterConfigCtrl +
			"dialers:\n  - binding: transport\n    options:\n      tls:\n        minTLSVersion: TLS1.0\n"

		_, err := loadRouterConfigFile(t.TempDir(), yaml)

		req.ErrorContains(err, "dialers[0].options.tls: ")
	})

	t.Run("edge.enrollment.tls is stored", func(t *testing.T) {
		req := require.New(t)
		defer tlz.SetConfig(nil)
		yaml := tlsRouterConfigHead + tlsRouterConfigCtrl + tlsRouterConfigEdgeListener +
			"edge:\n  enrollment:\n    tls:\n      minTLSVersion: TLS1.3\n"

		cfg, err := loadRouterConfigFile(t.TempDir(), yaml)

		req.NoError(err)
		req.Equal(&tlz.Config{MinVersion: tls.VersionTLS13}, cfg.Edge.EnrollmentTls)
	})

	t.Run("no edge.enrollment section stores nil", func(t *testing.T) {
		req := require.New(t)
		defer tlz.SetConfig(nil)
		yaml := tlsRouterConfigHead + tlsRouterConfigCtrl + tlsRouterConfigEdgeListener + "edge:\n  db: router.db\n"

		cfg, err := loadRouterConfigFile(t.TempDir(), yaml)

		req.NoError(err)
		req.Nil(cfg.Edge.EnrollmentTls)
	})

	t.Run("an edge.enrollment section with no tls section stores nil", func(t *testing.T) {
		req := require.New(t)
		defer tlz.SetConfig(nil)
		yaml := tlsRouterConfigHead + tlsRouterConfigCtrl + tlsRouterConfigEdgeListener + "edge:\n  enrollment:\n"

		cfg, err := loadRouterConfigFile(t.TempDir(), yaml)

		req.NoError(err)
		req.Nil(cfg.Edge.EnrollmentTls)
	})

	t.Run("an invalid edge.enrollment.tls fails", func(t *testing.T) {
		req := require.New(t)
		defer tlz.SetConfig(nil)
		yaml := tlsRouterConfigHead + tlsRouterConfigCtrl + tlsRouterConfigEdgeListener +
			"edge:\n  enrollment:\n    tls:\n      minTLSVersion: TLS1.0\n"

		_, err := loadRouterConfigFile(t.TempDir(), yaml)

		req.ErrorContains(err, "edge.enrollment.tls: ")
	})

	t.Run("an edge.enrollment.tls minimum above the root maximum fails", func(t *testing.T) {
		req := require.New(t)
		defer tlz.SetConfig(nil)
		yaml := tlsRouterConfigHead + tlsRouterConfigCtrl + tlsRouterConfigEdgeListener +
			"edge:\n  enrollment:\n    tls:\n      minTLSVersion: TLS1.3\n" +
			"tls:\n  maxTLSVersion: TLS1.2\n"

		_, err := loadRouterConfigFile(t.TempDir(), yaml)

		req.ErrorContains(err, "edge.enrollment.tls: ")
	})

	t.Run("an edge.enrollment section that is not a map fails", func(t *testing.T) {
		req := require.New(t)
		defer tlz.SetConfig(nil)
		yaml := tlsRouterConfigHead + tlsRouterConfigCtrl + tlsRouterConfigEdgeListener + "edge:\n  enrollment: yes\n"

		_, err := loadRouterConfigFile(t.TempDir(), yaml)

		req.ErrorContains(err, "edge.enrollment")
	})

	t.Run("an empty options.tls section loads", func(t *testing.T) {
		req := require.New(t)
		defer tlz.SetConfig(nil)
		yaml := tlsRouterConfigHead + tlsRouterConfigCtrl +
			"dialers:\n  - binding: transport\n    options:\n      tls:\n"

		_, err := loadRouterConfigFile(t.TempDir(), yaml)

		req.NoError(err)
	})
}
