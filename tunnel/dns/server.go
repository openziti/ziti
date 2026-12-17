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
	"errors"
	"fmt"
	"math/rand"
	"net"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/miekg/dns"
	"github.com/sirupsen/logrus"
)

var log = logrus.StandardLogger()

type unansweredDisposition int

const (
	unansweredRefused unansweredDisposition = iota
	unansweredServfail
	unansweredTimeout
)

var unansweredKeywords = map[string]unansweredDisposition{
	"refused":  unansweredRefused,
	"servfail": unansweredServfail,
	"timeout":  unansweredTimeout,
}

// upstreamMode controls how the resolver dispatches a query across multiple
// configured upstream DNS servers.
type upstreamMode int

const (
	// upstreamParallel queries every upstream concurrently and returns the
	// first NOERROR response. This is the historical default; with N upstreams
	// it produces up to N outbound queries per request.
	upstreamParallel upstreamMode = iota
	// upstreamSerial queries upstreams one at a time in configured order,
	// always starting at the first and failing through to the next only when
	// an upstream times out, errors, or returns a non-NOERROR response.
	upstreamSerial
	// upstreamFailover behaves like upstreamSerial but remembers the upstream
	// that last answered NOERROR and starts subsequent queries there, so a
	// healthy upstream is reused rather than re-probing from the top each time.
	upstreamFailover
	// upstreamRandom queries upstreams serially starting from a randomly chosen
	// upstream and failing through to the rest in order.
	upstreamRandom
)

var upstreamModeKeywords = map[string]upstreamMode{
	"parallel": upstreamParallel,
	"serial":   upstreamSerial,
	"failover": upstreamFailover,
	"random":   upstreamRandom,
}

// parseUpstreamMode resolves an upstream-dispatch keyword to its upstreamMode.
// An empty string yields the default upstreamParallel mode.
func parseUpstreamMode(raw string) (upstreamMode, error) {
	if raw == "" {
		return upstreamParallel, nil
	}

	if mode, found := upstreamModeKeywords[strings.ToLower(strings.TrimSpace(raw))]; found {
		return mode, nil
	}

	return upstreamParallel, fmt.Errorf("invalid dns upstream mode '%s': must be one of parallel, serial, failover, or random", raw)
}

// ValidateUpstreamMode returns an error if raw is not a recognized upstream
// query mode keyword. An empty string is valid and selects the default mode.
func ValidateUpstreamMode(raw string) error {
	_, err := parseUpstreamMode(raw)
	return err
}

// upstream represents a single upstream DNS server the resolver can forward to.
type upstream struct {
	server string
	client *dns.Client
}

type resolver struct {
	servers      []*dns.Server
	names        map[string]net.IP
	ips          map[string]string
	namesMtx     sync.Mutex
	domains      map[string]*domainEntry
	domainsMtx   sync.Mutex
	upstreams    []upstream
	upstreamMode upstreamMode
	preferred    atomic.Uint32 // start index for upstreamFailover mode
	unanswered   unansweredDisposition
	overrides    *localOverrides
}

func parseUnansweredDisposition(raw string) (unansweredDisposition, error) {
	if raw == "" {
		return unansweredRefused, nil
	}

	if disp, found := unansweredKeywords[strings.ToLower(raw)]; found {
		return disp, nil
	}

	return unansweredRefused, fmt.Errorf("invalid unanswerable response '%s': must be one of timeout, servfail, or refused", raw)
}

// ValidateUnansweredDisposition returns an error if raw is not a recognized
// unanswerable-query disposition keyword. An empty string is valid and selects
// the default disposition.
func ValidateUnansweredDisposition(raw string) error {
	_, err := parseUnansweredDisposition(raw)
	return err
}

// NewResolver constructs a Resolver from a listener URL, zero or more upstream URLs,
// an unanswered-query disposition, and an upstream-dispatch mode. An empty upstreams
// slice disables upstream forwarding. The upstreamModeConfig keyword (parallel, serial,
// failover, or random; empty defaults to parallel) selects how multiple upstreams are
// queried (see queryUpstreams).
//
// overrideConfig names an optional hosts file and exclusion list that are checked
// before the resolver's own intercept tables; see LocalOverrideConfig.
func NewResolver(configs []string, upstreams []string, unansweredConfig string, upstreamModeConfig string, overrideConfig LocalOverrideConfig) (Resolver, error) {
	flushDnsCaches()
	if len(configs) == 0 || (len(configs) == 1 && configs[0] == "") {
		return nil, nil
	}

	// Parse unanswered disposition and scheme from the first entry.
	firstURL, err := url.Parse(configs[0])
	if err != nil {
		return nil, fmt.Errorf("failed to parse resolver configuration '%s': %w", configs[0], err)
	}

	mode, err := parseUpstreamMode(upstreamModeConfig)
	if err != nil {
		return nil, err
	}

	unanswered := unansweredRefused
	if unansweredConfig != "" {
		unanswered, err = parseUnansweredDisposition(unansweredConfig)
		if err != nil {
			return nil, err
		}
	} else if firstURL.RawQuery != "" {
		values := firstURL.Query()
		if raw := strings.TrimSpace(values.Get("response")); raw != "" {
			unanswered, err = parseUnansweredDisposition(raw)
			if err != nil {
				return nil, err
			}
		} else if raw := strings.TrimSpace(values.Get("unanswerable")); raw != "" {
			unanswered, err = parseUnansweredDisposition(raw)
			if err != nil {
				return nil, err
			}
		} else {
			for key := range values {
				if disp, found := unansweredKeywords[strings.ToLower(key)]; found {
					unanswered = disp
					break
				}
			}
		}
	}

	switch firstURL.Scheme {
	case "", "file":
		if len(configs) > 1 {
			return nil, fmt.Errorf("file:// resolver does not support multiple addresses")
		}
		if overrideConfig.HostsFile != "" || len(overrideConfig.Exclude) > 0 {
			log.Warn("dnsHostsFile/dnsExclude are ignored by the file:// resolver")
		}
		return NewRefCountingResolver(NewHostFile(firstURL.Path)), nil
	case "udp":
		addrs := make([]string, 0, len(configs))
		for _, c := range configs {
			u, err := url.Parse(c)
			if err != nil {
				return nil, fmt.Errorf("failed to parse resolver configuration '%s': %w", c, err)
			}
			if u.Scheme != "udp" {
				return nil, fmt.Errorf("all resolver addresses must use the same scheme; '%s' differs from 'udp'", c)
			}
			addrs = append(addrs, u.Host)
		}
		overrides, err := newLocalOverrides(overrideConfig)
		if err != nil {
			return nil, err
		}
		dnsResolver, err := NewDnsServer(addrs, upstreams, unanswered, mode, overrides)
		if err != nil {
			return nil, err
		}
		return NewRefCountingResolver(dnsResolver), nil
	}

	return nil, fmt.Errorf("invalid resolver configuration '%s'. must be 'file://' or 'udp://' URL", configs[0])
}

func (r *resolver) testSystemResolver() error {
	const resolverTestHostname = "ziti-tunnel.resolver.test"
	resolverTestIP := net.IP{19, 65, 28, 94}
	log.Debug("testing system resolver configuration")

	err := r.AddHostname(resolverTestHostname, resolverTestIP)
	if err != nil {
		return errors.New("failed to add self-test hostname")
	}

	resolved, err := net.ResolveIPAddr("ip", resolverTestHostname)
	if err != nil {
		return fmt.Errorf("failed to resolve %s: %v", resolverTestHostname, err)
	}

	// resolverTestIP = net.IP{19, 65, 28, 96} // force test failure by uncommenting
	if !resolved.IP.Equal(resolverTestIP) {
		return fmt.Errorf("unexpected resolved address %s", resolved.IP.String())
	}

	_ = r.RemoveHostname(resolverTestHostname)
	return nil
}

func (r *resolver) LookupIP(name string) (net.IP, bool) {
	r.namesMtx.Lock()
	defer r.namesMtx.Unlock()
	canonical := strings.ToLower(name)
	ip, found := r.names[canonical]
	return ip, found
}

func (r *resolver) getAddress(name string) (net.IP, error) {
	a, ok := r.LookupIP(name)
	if ok {
		return a, nil
	}

	canonical := strings.ToLower(name)

	r.domainsMtx.Lock()
	defer r.domainsMtx.Unlock()
	for {
		idx := strings.IndexByte(canonical[1:], '.')
		if idx < 0 {
			break
		}
		canonical = canonical[idx+1:]

		de, ok := r.domains[canonical]

		if ok {
			name = name[:len(name)-1]
			ip, err := de.getIP(name)
			if err != nil {
				return nil, err
			}
			log.Debugf("assigned %v => %v", name, ip)
			// the getIP callback registers the hostname -> IP mapping (see
			// Resolver.AddDomain), so later queries short-circuit via the
			// LookupIP check above. Registering it here directly would bypass
			// the refcounting layer wrapping this resolver and let a cleanup
			// of one service remove a hostname other services still use.
			return ip, err
		}
	}

	return nil, errors.New("not found")
}

// rcodeScore ranks non-NOERROR DNS response codes. Higher is better.
// NXDOMAIN is an authoritative "doesn't exist" and is most useful to the
// caller, followed by SERVFAIL (server problem) and REFUSED (policy).
func rcodeScore(rcode int) int {
	switch rcode {
	case dns.RcodeNameError:
		return 3
	case dns.RcodeServerFailure:
		return 2
	case dns.RcodeRefused:
		return 1
	default:
		return 0
	}
}

// queryUpstreams forwards the query to the configured upstreams and returns the
// selected response. The dispatch strategy is governed by the resolver's
// upstreamMode: upstreamParallel fans out to all upstreams at once, while the
// serial modes query one upstream at a time and fail through to the next.
func (r *resolver) queryUpstreams(query *dns.Msg) (*dns.Msg, error) {
	if len(r.upstreams) == 0 {
		return nil, errors.New("no upstream server configured")
	}

	switch r.upstreamMode {
	case upstreamSerial:
		return r.queryUpstreamsSerial(query, 0, false)
	case upstreamFailover:
		start := int(r.preferred.Load()) % len(r.upstreams)
		return r.queryUpstreamsSerial(query, start, true)
	case upstreamRandom:
		return r.queryUpstreamsSerial(query, rand.Intn(len(r.upstreams)), false)
	default:
		return r.queryUpstreamsParallel(query)
	}
}

// queryUpstreamsSerial queries upstreams one at a time, starting at startIdx and
// wrapping around the list. It returns the first NOERROR response; failing that,
// the best-ranked non-NOERROR response (NXDOMAIN > SERVFAIL > REFUSED > other);
// failing that, the last transport error so the caller can fall through to
// handleUnanswerable.
//
// Unlike the parallel path, at most one upstream query is in flight at a time and
// iteration stops as soon as an upstream answers NOERROR, so a healthy first
// upstream costs exactly one outbound query regardless of how many are configured.
// When updatePreferred is set (failover mode), the index of the upstream that
// produced the winning NOERROR is recorded so subsequent queries start there.
func (r *resolver) queryUpstreamsSerial(query *dns.Msg, startIdx int, updatePreferred bool) (*dns.Msg, error) {
	var bestResp *dns.Msg
	bestScore := -1
	var lastErr error

	n := len(r.upstreams)
	for i := 0; i < n; i++ {
		idx := (startIdx + i) % n
		u := r.upstreams[idx]
		log.Debugf("forwarding query to upstream server %s: %s", u.server, query.Question[0].Name)
		resp, _, err := u.client.Exchange(query, u.server)
		if err != nil || resp == nil {
			if err != nil {
				log.Warnf("upstream query to %s failed: %v", u.server, err)
				lastErr = err
			}
			continue
		}
		if resp.Rcode == dns.RcodeSuccess {
			log.Debugf("received NOERROR from %s: %d answers", u.server, len(resp.Answer))
			if updatePreferred {
				r.preferred.Store(uint32(idx))
			}
			return resp, nil
		}
		if s := rcodeScore(resp.Rcode); s > bestScore {
			bestScore = s
			bestResp = resp
		}
	}

	if bestResp != nil {
		return bestResp, nil
	}
	return nil, lastErr
}

// queryUpstreamsParallel forwards the query to all configured upstreams concurrently
// and selects a winner based on response code:
//   - the first NOERROR response is returned immediately;
//   - otherwise, after all upstreams have returned, the best-ranked
//     non-NOERROR response wins (NXDOMAIN > SERVFAIL > REFUSED > other);
//   - if every upstream errored at the transport layer, the last error
//     is returned so the caller can fall through to handleUnanswerable.
//
// When the fast path returns early, goroutines for slower upstreams remain
// running until their per-client Timeout fires. The results channel is
// buffered so these late writes don't block. This is a bounded wait, not a
// leak — miekg/dns ExchangeContext honors ctx.Deadline but not ctx.Done,
// so there's no mechanism to abort an in-flight UDP read sooner.
func (r *resolver) queryUpstreamsParallel(query *dns.Msg) (*dns.Msg, error) {
	type result struct {
		resp *dns.Msg
		err  error
		from string
	}

	results := make(chan result, len(r.upstreams))
	for _, u := range r.upstreams {
		u := u
		go func() {
			log.Debugf("forwarding query to upstream server %s: %s", u.server, query.Question[0].Name)
			resp, _, err := u.client.Exchange(query, u.server)
			results <- result{resp: resp, err: err, from: u.server}
		}()
	}

	var bestResp *dns.Msg
	bestScore := -1
	var lastErr error
	for i := 0; i < len(r.upstreams); i++ {
		res := <-results
		if res.err != nil || res.resp == nil {
			if res.err != nil {
				log.Warnf("upstream query to %s failed: %v", res.from, res.err)
				lastErr = res.err
			}
			continue
		}
		if res.resp.Rcode == dns.RcodeSuccess {
			log.Debugf("received NOERROR from %s: %d answers", res.from, len(res.resp.Answer))
			return res.resp, nil
		}
		if s := rcodeScore(res.resp.Rcode); s > bestScore {
			bestScore = s
			bestResp = res.resp
		}
	}

	if bestResp != nil {
		return bestResp, nil
	}
	return nil, lastErr
}

func (r *resolver) ServeDNS(w dns.ResponseWriter, query *dns.Msg) {
	log.Tracef("received:\n%s\n", query.String())
	msg := dns.Msg{}
	msg.SetReply(query)
	msg.RecursionAvailable = len(r.upstreams) > 0
	q := query.Question[0]

	// Local overrides take precedence over Ziti intercepts, the way libc
	// consults /etc/hosts before DNS.
	if q.Qtype == dns.TypeA || q.Qtype == dns.TypeAAAA {
		if ips, matched := r.overrides.lookup(q.Name); matched {
			if len(ips) > 0 {
				r.answerFromOverrides(w, &msg, q, ips)
			} else {
				log.Debugf("%s is excluded from ziti resolution; forwarding", q.Name)
				r.forwardOrUnanswerable(w, query)
			}
			return
		}
	}

	switch q.Qtype {
	case dns.TypeA:
		name := q.Name
		address, err := r.getAddress(name)
		if err == nil {
			msg.Authoritative = true
			msg.Rcode = dns.RcodeSuccess
			answer := &dns.A{
				Hdr: dns.RR_Header{Name: name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 60},
				A:   address,
			}
			msg.Answer = append(msg.Answer, answer)
			log.Tracef("response:\n%s\n", msg.String())
			err := w.WriteMsg(&msg)
			if err != nil {
				log.Errorf("write failed: %s", err)
			}
			return
		}
		if len(r.upstreams) > 0 {
			if upstreamResp, err := r.queryUpstreams(query); err == nil {
				err := w.WriteMsg(upstreamResp)
				if err != nil {
					log.Errorf("write failed: %s", err)
				}
				return
			}
		}
		// No local match or upstream failed
		r.handleUnanswerable(w, query)
		return
	case dns.TypeAAAA:
		if _, err := r.getAddress(q.Name); err == nil {
			msg.Authoritative = true
			msg.Rcode = dns.RcodeSuccess
			log.Tracef("response:\n%s\n", msg.String())
			if err := w.WriteMsg(&msg); err != nil {
				log.Errorf("write failed: %s", err)
			}
			return
		}

		if len(r.upstreams) > 0 {
			if upstreamResp, err := r.queryUpstreams(query); err == nil {
				if err := w.WriteMsg(upstreamResp); err != nil {
					log.Errorf("write failed: %s", err)
				}
				return
			}
		}

		r.handleUnanswerable(w, query)
		return
	}

	r.handleUnanswerable(w, query)
}

// answerFromOverrides writes an authoritative answer built from hosts-file
// addresses. A name with addresses of only the other family gets NOERROR with
// no answer records (NODATA), so clients don't fall through to a Ziti address.
func (r *resolver) answerFromOverrides(w dns.ResponseWriter, msg *dns.Msg, q dns.Question, ips []net.IP) {
	msg.Authoritative = true
	msg.Rcode = dns.RcodeSuccess
	for _, ip := range ips {
		v4 := ip.To4()
		switch {
		case q.Qtype == dns.TypeA && v4 != nil:
			msg.Answer = append(msg.Answer, &dns.A{
				Hdr: dns.RR_Header{Name: q.Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 60},
				A:   v4,
			})
		case q.Qtype == dns.TypeAAAA && v4 == nil:
			msg.Answer = append(msg.Answer, &dns.AAAA{
				Hdr:  dns.RR_Header{Name: q.Name, Rrtype: dns.TypeAAAA, Class: dns.ClassINET, Ttl: 60},
				AAAA: ip,
			})
		}
	}
	log.Tracef("hosts-file response:\n%s\n", msg.String())
	if err := w.WriteMsg(msg); err != nil {
		log.Errorf("write failed: %s", err)
	}
}

// forwardOrUnanswerable sends query to the upstreams if any are configured,
// otherwise (or if they all fail) applies the unanswerable disposition.
func (r *resolver) forwardOrUnanswerable(w dns.ResponseWriter, query *dns.Msg) {
	if len(r.upstreams) > 0 {
		if upstreamResp, err := r.queryUpstreams(query); err == nil {
			if err := w.WriteMsg(upstreamResp); err != nil {
				log.Errorf("write failed: %s", err)
			}
			return
		}
	}
	r.handleUnanswerable(w, query)
}

func (r *resolver) handleUnanswerable(w dns.ResponseWriter, query *dns.Msg) {
	switch r.unanswered {
	case unansweredTimeout:
		log.Tracef("unanswerable query for %s: handling with timeout (no response)", query.Question[0].Name)
		return
	case unansweredServfail:
		log.Tracef("unanswerable query for %s: responding with SERVFAIL", query.Question[0].Name)
		resp := dns.Msg{}
		resp.SetReply(query)
		resp.RecursionAvailable = len(r.upstreams) > 0
		resp.Rcode = dns.RcodeServerFailure
		if err := w.WriteMsg(&resp); err != nil {
			log.Errorf("write failed: %s", err)
		}
	default:
		log.Tracef("unanswerable query for %s: responding with REFUSED", query.Question[0].Name)
		resp := dns.Msg{}
		resp.SetReply(query)
		resp.RecursionAvailable = len(r.upstreams) > 0
		resp.Rcode = dns.RcodeRefused
		if err := w.WriteMsg(&resp); err != nil {
			log.Errorf("write failed: %s", err)
		}
	}
}

func (r *resolver) AddDomain(name string, ipCB func(string) (net.IP, error)) error {
	if name[0] != '*' {
		return fmt.Errorf("invalid wildcard domain")
	}
	domainSfx := name[1:] + "."
	entry := &domainEntry{
		name:  name,
		getIP: ipCB,
	}

	r.domainsMtx.Lock()
	defer r.domainsMtx.Unlock()
	if _, found := r.domains[domainSfx]; found {
		log.Warnf("domain[%v] is overwriting registered domain", name)
	}
	r.domains[domainSfx] = entry

	return nil
}

func (r *resolver) RemoveDomain(name string) {
	if name[0] != '*' {
		log.Warnf("invalid wildcard domain '%s'", name)
		return
	}
	domainSfx := name[1:] + "."
	r.domainsMtx.Lock()
	defer r.domainsMtx.Unlock()
	log.Infof("removing domain %s from resolver", domainSfx)
	delete(r.domains, domainSfx)
}

func (r *resolver) AddHostname(hostname string, ip net.IP) error {
	r.namesMtx.Lock()
	defer r.namesMtx.Unlock()

	canonical := strings.ToLower(hostname) + "."
	if _, found := r.names[canonical]; !found {
		log.Infof("adding %s = %s to resolver", hostname, ip.String())
		r.names[canonical] = ip
		r.ips[ip.String()] = canonical[0 : len(canonical)-1] // drop the dot
	} else {
		log.Infof("hostname %s already assigned (%s)", hostname, r.names[canonical])
	}

	return nil
}

func (r *resolver) Lookup(ip net.IP) (string, error) {
	if ip == nil {
		return "", errors.New("illegal argument")
	}
	key := ip.String()
	name, found := r.ips[key]
	if found {
		return name, nil
	}

	return "", errors.New("not found")
}

func (r *resolver) RemoveHostname(hostname string) net.IP {
	r.namesMtx.Lock()
	defer r.namesMtx.Unlock()

	key := strings.ToLower(hostname) + "."
	var ip net.IP
	var ok bool
	if ip, ok = r.names[key]; ok {
		log.Infof("removing %s from resolver", hostname)
		delete(r.ips, ip.String())
		delete(r.names, key)
	}

	return ip
}

func (r *resolver) Cleanup() error {
	log.Debug("shutting down")
	var lastErr error
	for _, s := range r.servers {
		if err := s.Shutdown(); err != nil {
			lastErr = err
		}
	}
	return lastErr
}
