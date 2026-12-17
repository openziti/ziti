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

package dns

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/miekg/dns"
	"github.com/stretchr/testify/require"
)

// captureWriter is a minimal dns.ResponseWriter that records the reply.
type captureWriter struct {
	msg *dns.Msg
}

func (c *captureWriter) LocalAddr() net.Addr       { return &net.UDPAddr{} }
func (c *captureWriter) RemoteAddr() net.Addr      { return &net.UDPAddr{} }
func (c *captureWriter) WriteMsg(m *dns.Msg) error { c.msg = m; return nil }
func (c *captureWriter) Write([]byte) (int, error) { return 0, nil }
func (c *captureWriter) Close() error              { return nil }
func (c *captureWriter) TsigStatus() error         { return nil }
func (c *captureWriter) TsigTimersOnly(bool)       {}
func (c *captureWriter) Hijack()                   {}

func writeHosts(t *testing.T, dir, content string) string {
	t.Helper()
	p := filepath.Join(dir, "hosts")
	require.NoError(t, os.WriteFile(p, []byte(content), 0644))
	return p
}

// zitiResolver returns a resolver that intercepts *.ziti, handing out
// 100.64.0.1 the way the tproxy interceptor would.
func zitiResolver(t *testing.T, o *localOverrides, upstreams ...string) *resolver {
	t.Helper()
	r := makeResolver(upstreams...)
	r.names = map[string]net.IP{}
	r.ips = map[string]string{}
	r.domains = map[string]*domainEntry{}
	r.overrides = o
	require.NoError(t, r.AddDomain("*.ziti", func(string) (net.IP, error) {
		return net.IP{100, 64, 0, 1}, nil
	}))
	return r
}

func ask(r *resolver, name string, qtype uint16) *dns.Msg {
	q := &dns.Msg{}
	q.SetQuestion(dns.Fqdn(name), qtype)
	w := &captureWriter{}
	r.ServeDNS(w, q)
	return w.msg
}

func TestParseHosts(t *testing.T) {
	req := require.New(t)
	h := parseHosts(strings.NewReader(`
# comment line
127.0.0.1   localhost
192.168.1.10  MyAERHost.ziti  aer   # trailing comment
fe80::1%eth0  linklocal.ziti
::1           localhost ip6-localhost
192.168.1.10  myaerhost.ziti.
not-an-ip     bogus.ziti
100.64.0.9	svc.ziti	# NetFoundry
`))
	req.Len(h["myaerhost.ziti"], 1, "case and trailing dot are normalized; duplicate IP collapsed")
	req.True(h["myaerhost.ziti"][0].Equal(net.ParseIP("192.168.1.10")))
	req.Len(h["aer"], 1)
	req.Len(h["localhost"], 2, "v4 and v6 addresses accumulate")
	req.True(h["linklocal.ziti"][0].Equal(net.ParseIP("fe80::1")), "zone index is stripped")
	req.NotContains(h, "bogus.ziti")
	req.NotContains(h, "svc.ziti", "router-written '# NetFoundry' lines are ignored")
}

func TestHostsFileBeatsZitiWildcard(t *testing.T) {
	req := require.New(t)
	p := writeHosts(t, t.TempDir(), "192.168.1.10 myaerhost.ziti\n")
	o, err := newLocalOverrides(LocalOverrideConfig{HostsFile: p})
	req.NoError(err)
	r := zitiResolver(t, o)

	m := ask(r, "myaerhost.ziti", dns.TypeA)
	req.Equal(dns.RcodeSuccess, m.Rcode)
	req.True(m.Authoritative)
	req.Len(m.Answer, 1)
	req.Equal("192.168.1.10", m.Answer[0].(*dns.A).A.String())

	m = ask(r, "myaerhost.ziti", dns.TypeAAAA)
	req.Equal(dns.RcodeSuccess, m.Rcode)
	req.Empty(m.Answer, "v4-only hosts entry yields NODATA for AAAA, not a ziti answer")

	m = ask(r, "other.ziti", dns.TypeA)
	req.Len(m.Answer, 1)
	req.Equal("100.64.0.1", m.Answer[0].(*dns.A).A.String(), "names not in the hosts file still get a ziti address")
}

func TestExcludeForwardsUpstream(t *testing.T) {
	req := require.New(t)
	up := startTestUpstream(t, func(q *dns.Msg) *dns.Msg { return responseA(q, "10.0.0.5") })
	o, err := newLocalOverrides(LocalOverrideConfig{Exclude: []string{"MyAERHost.ziti.", "*.mgmt.ziti"}})
	req.NoError(err)
	r := zitiResolver(t, o, up.addr)

	for _, n := range []string{"myaerhost.ziti", "a.mgmt.ziti", "b.c.mgmt.ziti"} {
		m := ask(r, n, dns.TypeA)
		req.Len(m.Answer, 1, n)
		req.Equal("10.0.0.5", m.Answer[0].(*dns.A).A.String(), n)
	}

	m := ask(r, "mgmt.ziti", dns.TypeA)
	req.Equal("100.64.0.1", m.Answer[0].(*dns.A).A.String(), "*.mgmt.ziti does not cover the apex")
}

func TestExcludeWithoutUpstreamIsUnanswerable(t *testing.T) {
	req := require.New(t)
	o, err := newLocalOverrides(LocalOverrideConfig{Exclude: []string{"myaerhost.ziti"}})
	req.NoError(err)
	r := zitiResolver(t, o)
	m := ask(r, "myaerhost.ziti", dns.TypeA)
	req.Equal(dns.RcodeRefused, m.Rcode)
	req.Empty(m.Answer)
}

func TestHostsFileReload(t *testing.T) {
	req := require.New(t)
	dir := t.TempDir()
	p := writeHosts(t, dir, "192.168.1.10 myaerhost.ziti\n")
	o, err := newLocalOverrides(LocalOverrideConfig{HostsFile: p, ReloadInterval: 10 * time.Millisecond})
	req.NoError(err)
	r := zitiResolver(t, o)
	req.Equal("192.168.1.10", ask(r, "myaerhost.ziti", dns.TypeA).Answer[0].(*dns.A).A.String())

	// change content and size; bump mtime explicitly in case the fs is coarse
	writeHosts(t, dir, "192.168.1.200 myaerhost.ziti\n192.168.1.201 newhost.ziti\n")
	future := time.Now().Add(2 * time.Second)
	req.NoError(os.Chtimes(p, future, future))
	time.Sleep(20 * time.Millisecond)
	req.Equal("192.168.1.200", ask(r, "myaerhost.ziti", dns.TypeA).Answer[0].(*dns.A).A.String())
	req.Equal("192.168.1.201", ask(r, "newhost.ziti", dns.TypeA).Answer[0].(*dns.A).A.String())

	// removing the file drops the overrides; ziti resolution resumes
	req.NoError(os.Remove(p))
	time.Sleep(20 * time.Millisecond)
	req.Equal("100.64.0.1", ask(r, "myaerhost.ziti", dns.TypeA).Answer[0].(*dns.A).A.String())
}

func TestMissingHostsFileAtStartup(t *testing.T) {
	req := require.New(t)
	o, err := newLocalOverrides(LocalOverrideConfig{HostsFile: filepath.Join(t.TempDir(), "nope")})
	req.NoError(err, "a missing file is not fatal; it may be mounted later")
	r := zitiResolver(t, o)
	req.Equal("100.64.0.1", ask(r, "x.ziti", dns.TypeA).Answer[0].(*dns.A).A.String())
}

func TestInvalidExclusions(t *testing.T) {
	for _, bad := range []string{"foo.*.ziti", "*", "*.", "*.*.ziti"} {
		_, err := newLocalOverrides(LocalOverrideConfig{Exclude: []string{bad}})
		require.Error(t, err, bad)
		require.Error(t, ValidateExclusions([]string{bad}), bad)
	}
	require.NoError(t, ValidateExclusions([]string{"a.ziti", "*.b.ziti", "", " C.Ziti. "}))
}

func TestNoOverridesIsNil(t *testing.T) {
	o, err := newLocalOverrides(LocalOverrideConfig{})
	require.NoError(t, err)
	require.Nil(t, o)
	_, matched := o.lookup("anything.ziti")
	require.False(t, matched, "nil overrides must be safe and match nothing")
}
