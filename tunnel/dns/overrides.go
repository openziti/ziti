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
	"bufio"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// LocalOverrideConfig controls which names the resolver answers (or declines)
// before it consults its own intercept tables.
//
// HostsFile, when set, is read in /etc/hosts format. Any name found there is
// answered with the address(es) from the file, the same precedence libc gives
// "files" over "dns" in nsswitch.conf. The file is re-read when its mtime or
// size changes (checked at most once per ReloadInterval).
//
// Exclude lists names that must never receive a Ziti address. Entries are
// either exact names ("myaerhost.ziti") or leading-wildcard suffixes
// ("*.mgmt.ziti", which matches subdomains but not "mgmt.ziti" itself).
// Excluded names that are not also in HostsFile are sent to the configured
// upstreams, or get the unanswerable disposition if there are none.
type LocalOverrideConfig struct {
	HostsFile      string
	Exclude        []string
	ReloadInterval time.Duration
}

const defaultHostsReloadInterval = 5 * time.Second

// lines the router's own file:// resolver writes into a hosts file. They point
// at Ziti-assigned addresses, so honoring them would defeat the purpose.
const zitiHostsMarker = "# NetFoundry"

type localOverrides struct {
	path     string
	interval time.Duration

	exact    map[string]struct{}
	suffixes []string // each begins with "."

	mtx      sync.RWMutex
	hosts    map[string][]net.IP
	modTime  time.Time
	size     int64
	loaded   bool
	nextScan atomic.Int64 // unix nanos; gates stat() calls on the query path
}

func newLocalOverrides(cfg LocalOverrideConfig) (*localOverrides, error) {
	if cfg.HostsFile == "" && len(cfg.Exclude) == 0 {
		return nil, nil
	}

	o := &localOverrides{
		path:     cfg.HostsFile,
		interval: cfg.ReloadInterval,
		hosts:    map[string][]net.IP{},
	}
	if o.interval <= 0 {
		o.interval = defaultHostsReloadInterval
	}

	var err error
	if o.exact, o.suffixes, err = parseExclusions(cfg.Exclude); err != nil {
		return nil, err
	}

	if o.path != "" {
		o.reload(true)
	}
	log.Infof("dns local overrides: hostsFile=%q, %d exact exclusion(s), %d wildcard exclusion(s)",
		o.path, len(o.exact), len(o.suffixes))
	return o, nil
}

// ValidateExclusions returns an error if any dnsExclude entry is malformed. Call
// it while loading configuration so a typo fails fast instead of surfacing only
// when the resolver starts.
func ValidateExclusions(entries []string) error {
	_, _, err := parseExclusions(entries)
	return err
}

func parseExclusions(entries []string) (map[string]struct{}, []string, error) {
	exact := map[string]struct{}{}
	var suffixes []string
	for _, raw := range entries {
		p := canonicalName(raw)
		switch {
		case p == "":
			continue
		case strings.HasPrefix(p, "*."):
			if len(p) < 3 || strings.Contains(p[2:], "*") {
				return nil, nil, fmt.Errorf("invalid dns exclusion '%s'", raw)
			}
			suffixes = append(suffixes, p[1:])
		case strings.Contains(p, "*"):
			return nil, nil, fmt.Errorf("invalid dns exclusion '%s': only a leading '*.' wildcard is supported", raw)
		default:
			exact[p] = struct{}{}
		}
	}
	return exact, suffixes, nil
}

// lookup reports whether name is handled locally. When matched is true and ips
// is non-empty the caller should answer with ips; when ips is empty the caller
// should forward upstream (or apply the unanswerable disposition) and must not
// hand out a Ziti address. Safe on a nil receiver.
func (o *localOverrides) lookup(name string) (ips []net.IP, matched bool) {
	if o == nil {
		return nil, false
	}
	n := canonicalName(name)

	if o.path != "" {
		o.reload(false)
		o.mtx.RLock()
		ips, matched = o.hosts[n]
		o.mtx.RUnlock()
		if matched {
			return ips, true
		}
	}

	if _, found := o.exact[n]; found {
		return nil, true
	}
	for _, sfx := range o.suffixes {
		if strings.HasSuffix(n, sfx) {
			return nil, true
		}
	}
	return nil, false
}

func (o *localOverrides) reload(force bool) {
	now := time.Now().UnixNano()
	next := o.nextScan.Load()
	if !force {
		if now < next || !o.nextScan.CompareAndSwap(next, now+int64(o.interval)) {
			return // not due yet, or another goroutine is already checking
		}
	} else {
		o.nextScan.Store(now + int64(o.interval))
	}

	fi, err := os.Stat(o.path)
	if err != nil {
		o.mtx.Lock()
		hadEntries := len(o.hosts) > 0
		o.hosts = map[string][]net.IP{}
		o.loaded = false
		o.mtx.Unlock()
		if force || hadEntries {
			log.WithError(err).Warnf("dns hosts file %s unavailable; no host overrides in effect", o.path)
		}
		return
	}

	o.mtx.RLock()
	unchanged := o.loaded && fi.ModTime().Equal(o.modTime) && fi.Size() == o.size
	o.mtx.RUnlock()
	if unchanged {
		return
	}

	f, err := os.Open(o.path)
	if err != nil {
		log.WithError(err).Warnf("failed to open dns hosts file %s; keeping previous overrides", o.path)
		return
	}
	defer func() { _ = f.Close() }()

	hosts := parseHosts(f)

	o.mtx.Lock()
	o.hosts = hosts
	o.modTime = fi.ModTime()
	o.size = fi.Size()
	o.loaded = true
	o.mtx.Unlock()
	log.Infof("loaded %d name(s) from dns hosts file %s", len(hosts), o.path)
}

// parseHosts reads /etc/hosts syntax: "<ip> <name> [aliases...] [# comment]".
func parseHosts(r io.Reader) map[string][]net.IP {
	hosts := map[string][]net.IP{}
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		line := sc.Text()
		if strings.Contains(line, zitiHostsMarker) {
			continue
		}
		if i := strings.IndexByte(line, '#'); i >= 0 {
			line = line[:i]
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		addr := fields[0]
		if i := strings.IndexByte(addr, '%'); i >= 0 { // fe80::1%eth0
			addr = addr[:i]
		}
		ip := net.ParseIP(addr)
		if ip == nil {
			continue
		}
		for _, h := range fields[1:] {
			n := canonicalName(h)
			if n == "" {
				continue
			}
			dup := false
			for _, existing := range hosts[n] {
				if existing.Equal(ip) {
					dup = true
					break
				}
			}
			if !dup {
				hosts[n] = append(hosts[n], ip)
			}
		}
	}
	return hosts
}

func canonicalName(name string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(name)), ".")
}
