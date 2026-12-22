// Package dnscheck tells whether an app's hostnames resolve to the
// gateway: the machine running Docktrine and Nginx Proxy Manager, which
// every hostname has to reach. It catches a missing record, one still
// pointing at an old server, and typos, before visitors do.
package dnscheck

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	StatusOK       = "ok"
	StatusWarning  = "warning"
	StatusMismatch = "mismatch"
	StatusProxied  = "proxied"
	StatusMissing  = "missing"
	StatusError    = "error"
	StatusUnknown  = "unknown"
	StatusInvalid  = "invalid"
)

// Where the gateway's addresses came from
const (
	SourcePublicIP = "DOCKTRINE_PUBLIC_IP"
	SourceURL      = "DOCKTRINE_URL"
	SourceRequest  = "request"
)

// MaxHostnames is how many hostnames one check takes.
const MaxHostnames = 20

// SampleLabel stands in for {branch} and the * of a wildcard, so the
// wildcard record that covers them is what gets checked.
const SampleLabel = "docktrine-dns-check"

// Resolver looks up a name's addresses, following CNAMEs. *net.Resolver
// is one.
type Resolver interface {
	LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error)
}

// Gateway is where hostnames should resolve to.
type Gateway struct {
	// Empty when it can't be told
	Addresses []string `json:"addresses"`
	// SourcePublicIP, SourceURL or SourceRequest; empty when unknown
	Source string `json:"source,omitempty"`
	// The DNS name the addresses came from, which a CNAME can point at
	Host string `json:"host,omitempty"`
	// Why the addresses are unknown, or what was skipped
	Note string `json:"note,omitempty"`

	addrs []netip.Addr
}

// Known says whether the gateway's addresses are known.
func (g Gateway) Known() bool { return len(g.addrs) > 0 }

// Result is the check of one hostname.
type Result struct {
	Hostname string `json:"hostname"`
	// The name looked up, when it differs: a wildcard or {branch}
	// template is checked with a sample label
	Checked string `json:"checked,omitempty"`
	Status  string `json:"status"`
	Title   string `json:"title"`
	Detail  string `json:"detail,omitempty"`
	// What it resolves to
	Addresses []string `json:"addresses,omitempty"`
	// Those that aren't the gateway's
	Mismatched []string `json:"mismatched,omitempty"`
}

// Report is the check of a set of hostnames.
type Report struct {
	Gateway Gateway  `json:"gateway"`
	Results []Result `json:"results"`
}

// Checker checks hostnames against the gateway, caching lookups briefly
// so a form re-checking as someone types doesn't hammer DNS.
type Checker struct {
	Resolver Resolver
	// Per lookup
	Timeout time.Duration
	// How long lookups are cached
	TTL time.Duration
	// DOCKTRINE_PUBLIC_IP: the gateway's addresses, comma-separated
	PublicIP string
	// DOCKTRINE_URL: where Docktrine is reached, on the same gateway
	PublicURL string
	// Says whether a hostname needs no public address record: a private
	// hostname whose certificate comes over DNS-01. nil: every one does.
	NoRecord func(host string) bool

	now   func() time.Time
	mu    sync.Mutex
	cache map[string]lookup
}

type lookup struct {
	addrs []netip.Addr
	err   error
	at    time.Time
}

// FromEnv makes a checker with the system resolver and the gateway's
// settings from DOCKTRINE_PUBLIC_IP and DOCKTRINE_URL.
func FromEnv() *Checker {
	return &Checker{
		Resolver:  &net.Resolver{PreferGo: true},
		PublicIP:  os.Getenv("DOCKTRINE_PUBLIC_IP"),
		PublicURL: strings.TrimRight(strings.TrimSpace(os.Getenv("DOCKTRINE_URL")), "/"),
	}
}

func (c *Checker) timeout() time.Duration {
	if c.Timeout > 0 {
		return c.Timeout
	}
	return 3 * time.Second
}

func (c *Checker) ttl() time.Duration {
	if c.TTL > 0 {
		return c.TTL
	}
	return 30 * time.Second
}

func (c *Checker) clock() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

// lookup resolves a name, from the cache unless fresh.
func (c *Checker) lookup(ctx context.Context, name string, fresh bool) ([]netip.Addr, error) {
	now := c.clock()
	c.mu.Lock()
	if e, ok := c.cache[name]; ok && !fresh && now.Sub(e.at) < c.ttl() {
		c.mu.Unlock()
		return e.addrs, e.err
	}
	c.mu.Unlock()

	lctx, cancel := context.WithTimeout(ctx, c.timeout())
	defer cancel()
	ips, err := c.Resolver.LookupIPAddr(lctx, name)
	var addrs []netip.Addr
	for _, ip := range ips {
		if a, ok := netip.AddrFromSlice(ip.IP); ok {
			addrs = append(addrs, a.Unmap())
		}
	}
	if err == nil && len(addrs) == 0 {
		err = &net.DNSError{Err: "no such host", Name: name, IsNotFound: true}
	}

	// A timeout or a failing server may be over in a moment; an answer
	// (records, or none) is kept
	if err == nil || isNotFound(err) {
		c.mu.Lock()
		if c.cache == nil {
			c.cache = map[string]lookup{}
		}
		if len(c.cache) > 1000 {
			for k, e := range c.cache {
				if now.Sub(e.at) >= c.ttl() {
					delete(c.cache, k)
				}
			}
		}
		c.cache[name] = lookup{addrs: addrs, err: err, at: now}
		c.mu.Unlock()
	}
	return addrs, err
}

func isNotFound(err error) bool {
	var dnsErr *net.DNSError
	return errors.As(err, &dnsErr) && dnsErr.IsNotFound
}

// Gateway works out the gateway's addresses: DOCKTRINE_PUBLIC_IP, else
// what DOCKTRINE_URL's host resolves to, else the host the request came
// in on. Addresses that only mean something on a private network, and
// Cloudflare's proxy, don't count for the last two.
func (c *Checker) Gateway(ctx context.Context, requestHost string, fresh bool) Gateway {
	var notes []string

	if c.PublicIP != "" {
		var addrs []netip.Addr
		var bad []string
		for _, part := range strings.Split(c.PublicIP, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			if a, err := netip.ParseAddr(part); err == nil {
				addrs = append(addrs, a.Unmap())
			} else {
				bad = append(bad, part)
			}
		}
		if len(addrs) > 0 {
			g := gatewayOf(addrs, SourcePublicIP, "")
			if len(bad) > 0 {
				g.Note = "Ignored " + strings.Join(bad, ", ") + " in DOCKTRINE_PUBLIC_IP: not IP addresses."
			}
			return g
		}
		notes = append(notes, "DOCKTRINE_PUBLIC_IP has no IP addresses.")
	}

	if c.PublicURL != "" {
		host := ""
		if u, err := url.Parse(c.PublicURL); err == nil {
			host = u.Hostname()
		}
		if host == "" {
			notes = append(notes, "DOCKTRINE_URL has no host.")
		} else if g, note := c.gatewayFromHost(ctx, host, SourceURL, fresh); g != nil {
			return *g
		} else {
			notes = append(notes, "DOCKTRINE_URL's host "+host+" "+note)
		}
	}

	if requestHost != "" {
		host := requestHost
		if h, _, err := net.SplitHostPort(requestHost); err == nil {
			host = h
		}
		host = strings.Trim(host, "[]")
		if g, note := c.gatewayFromHost(ctx, host, SourceRequest, fresh); g != nil {
			return *g
		} else if c.PublicURL == "" {
			notes = append(notes, "Docktrine was opened at "+host+", which "+note)
		}
	}

	notes = append(notes, "Set DOCKTRINE_URL to the address people open Docktrine at, or DOCKTRINE_PUBLIC_IP to the gateway's public IP.")
	return Gateway{Addresses: []string{}, Note: "Can't tell where the gateway is. " + strings.Join(notes, " ")}
}

// gatewayFromHost uses a host's public addresses, or says why it can't.
func (c *Checker) gatewayFromHost(ctx context.Context, host, source string, fresh bool) (*Gateway, string) {
	var addrs []netip.Addr
	name := ""
	if a, err := netip.ParseAddr(host); err == nil {
		addrs = []netip.Addr{a.Unmap()}
	} else {
		resolved, err := c.lookup(ctx, strings.ToLower(strings.TrimSuffix(host, ".")), fresh)
		if err != nil {
			return nil, "couldn't be looked up (" + shortError(err) + ")."
		}
		addrs, name = resolved, strings.ToLower(host)
	}
	var public []netip.Addr
	for _, a := range addrs {
		if isPublic(a) {
			public = append(public, a)
		}
	}
	switch {
	case len(public) == 0:
		return nil, "only has local or private addresses (" + joinAddrs(addrs) + ")."
	case allCloudflare(public):
		return nil, "is behind Cloudflare's proxy, which hides the gateway's address."
	}
	g := gatewayOf(public, source, name)
	return &g, ""
}

func gatewayOf(addrs []netip.Addr, source, host string) Gateway {
	addrs = uniqueSorted(addrs)
	return Gateway{Addresses: strs(addrs), Source: source, Host: host, addrs: addrs}
}

// isPublic is false for addresses that don't say where a machine is on
// the internet: loopback, private, link-local, CGNAT (also Tailscale's)
// and unspecified.
func isPublic(a netip.Addr) bool {
	if a.IsLoopback() || a.IsPrivate() || a.IsLinkLocalUnicast() || a.IsUnspecified() || a.IsMulticast() {
		return false
	}
	return !cgnat.Contains(a)
}

var cgnat = netip.MustParsePrefix("100.64.0.0/10")

// Hostnames as the launch form takes them, plus a leading "*." and the
// {branch} placeholder of preview environments.
var hostnamePattern = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)

// Normalize lowercases a hostname and drops a trailing dot, a scheme and
// a path, as typed into a form.
func Normalize(host string) string {
	h := strings.ToLower(strings.TrimSpace(host))
	h = strings.TrimPrefix(strings.TrimPrefix(h, "https://"), "http://")
	if i := strings.IndexByte(h, '/'); i >= 0 {
		h = h[:i]
	}
	return strings.TrimSuffix(h, ".")
}

// probe is the name to look up for a hostname, and the wildcard record
// that would cover it, if it's a wildcard or template.
func probe(host string) (name, wildcard string, ok bool) {
	name, wildcard = host, ""
	switch {
	case strings.HasPrefix(host, "*."):
		name = SampleLabel + host[1:]
		wildcard = host
	case strings.Contains(host, "{branch}"):
		name = strings.ReplaceAll(host, "{branch}", SampleLabel)
		// DNS wildcards are a whole leftmost label: the one record covers
		// whatever is below the label {branch} sits in
		labels := strings.Split(host, ".")
		for i, l := range labels {
			if strings.Contains(l, "{branch}") {
				wildcard = "*." + strings.Join(labels[i+1:], ".")
				break
			}
		}
	}
	if len(name) > 253 || !hostnamePattern.MatchString(name) {
		return "", "", false
	}
	return name, wildcard, true
}

// Check checks each hostname, at most MaxHostnames of them, at once.
// requestHost is the host Docktrine was reached at, the last resort for
// the gateway's address. fresh skips the cache, to check again.
func (c *Checker) Check(ctx context.Context, hostnames []string, requestHost string, fresh bool) Report {
	gw := c.Gateway(ctx, requestHost, fresh)
	seen := map[string]bool{}
	var hosts []string
	for _, h := range hostnames {
		h = Normalize(h)
		if h == "" || seen[h] {
			continue
		}
		seen[h] = true
		hosts = append(hosts, h)
		if len(hosts) == MaxHostnames {
			break
		}
	}
	results := make([]Result, len(hosts))
	var wg sync.WaitGroup
	for i, h := range hosts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i] = c.checkOne(ctx, h, gw, fresh)
		}()
	}
	wg.Wait()
	return Report{Gateway: gw, Results: results}
}

func (c *Checker) checkOne(ctx context.Context, host string, gw Gateway, fresh bool) Result {
	r := Result{Hostname: host}
	name, wildcard, ok := probe(host)
	if !ok {
		r.Status, r.Title = StatusInvalid, "Not a hostname"
		r.Detail = host + " isn't a hostname, like app.example.com."
		return r
	}
	if name != host {
		r.Checked = name
	}
	// The record the fix is about
	record := host
	prefix := ""
	if wildcard != "" {
		record = wildcard
		prefix = fmt.Sprintf("Checked as %s, to test the wildcard record %s. ", name, wildcard)
	}

	addrs, err := c.lookup(ctx, name, fresh)
	if err != nil {
		if isNotFound(err) && c.NoRecord != nil && c.NoRecord(host) {
			r.Status, r.Title = StatusOK, "Private: no public record needed"
			r.Detail = "Only devices on the network open it, through the network's DNS, and its certificate comes over DNS-01."
			return r
		}
		if isNotFound(err) {
			r.Status, r.Title = StatusMissing, "No DNS record yet"
			r.Detail = prefix + createHint(record, gw)
			return r
		}
		r.Status, r.Title = StatusError, "Couldn't look it up"
		r.Detail = prefix + "The DNS lookup failed: " + shortError(err) + ". Check again in a moment."
		return r
	}
	addrs = uniqueSorted(addrs)
	r.Addresses = strs(addrs)
	got := joinAddrs(addrs)

	if allCloudflare(addrs) {
		r.Status, r.Title = StatusProxied, "Proxied by Cloudflare"
		r.Detail = prefix + fmt.Sprintf("It resolves to Cloudflare (%s), so where the proxy sends it can't be checked from here.", got)
		if gw.Known() {
			r.Detail += " Make sure the record in Cloudflare points to " + joinAddrs(gw.addrs) + "."
		}
		return r
	}
	if !gw.Known() {
		r.Status, r.Title = StatusUnknown, "Resolves, but the gateway's address is unknown"
		r.Detail = prefix + fmt.Sprintf("It resolves to %s. Set DOCKTRINE_URL or DOCKTRINE_PUBLIC_IP so Docktrine can tell whether that's the gateway.", got)
		return r
	}

	var match, other []netip.Addr
	for _, a := range addrs {
		if contains(gw.addrs, a) {
			match = append(match, a)
		} else {
			other = append(other, a)
		}
	}
	r.Mismatched = strs(other)
	gwAddrs := joinAddrs(gw.addrs)
	switch {
	case len(other) == 0:
		r.Status, r.Title = StatusOK, "Points to this gateway"
		r.Detail = prefix + "It resolves to " + got + "."
	case len(match) > 0:
		r.Status, r.Title = StatusWarning, "Partly points elsewhere"
		r.Detail = prefix + fmt.Sprintf("It resolves to %s, but also to %s, which %s the gateway's (%s). Some visitors will reach the wrong server: remove the %s for %s.",
			joinAddrs(match), joinAddrs(other), isnt(len(other)), gwAddrs, plural(len(other), "record", "records"), joinAddrs(other))
		r.Detail += familyHint(other, gw)
	default:
		r.Status, r.Title = StatusMismatch, "Points to another node"
		r.Detail = prefix + fmt.Sprintf("It resolves to %s, but the gateway is at %s. %s", got, gwAddrs, changeHint(record, gw))
	}
	return r
}

// createHint says which records to create for a hostname.
func createHint(record string, gw Gateway) string {
	if !gw.Known() {
		return "Create an A record for " + record + " pointing at the gateway's public IP."
	}
	hint := "Create " + recordList(record, gw.addrs)
	if gw.Host != "" && canCNAME(record) {
		hint += ", or a CNAME record for " + record + " → " + gw.Host
	}
	return hint + "."
}

func changeHint(record string, gw Gateway) string {
	v4, v6 := byFamily(gw.addrs)
	var parts []string
	if len(v4) > 0 {
		parts = append(parts, "the A record for "+record+" at "+joinAddrs(v4))
	}
	if len(v6) > 0 {
		what := "the AAAA record"
		if len(v4) == 0 {
			what += " for " + record
		}
		parts = append(parts, what+" at "+joinAddrs(v6))
	}
	hint := "Point " + strings.Join(parts, " and ")
	if gw.Host != "" && canCNAME(record) {
		hint += ", or make it a CNAME to " + gw.Host
	}
	return hint + "."
}

// recordList is "an A record for x → 1.2.3.4 and an AAAA record for x → ::1".
func recordList(record string, addrs []netip.Addr) string {
	v4, v6 := byFamily(addrs)
	var parts []string
	if len(v4) > 0 {
		parts = append(parts, fmt.Sprintf("an A record for %s → %s", record, joinAddrs(v4)))
	}
	if len(v6) > 0 {
		parts = append(parts, fmt.Sprintf("an AAAA record for %s → %s", record, joinAddrs(v6)))
	}
	return strings.Join(parts, " and ")
}

// canCNAME is false at a domain's apex, where a CNAME isn't allowed; two
// labels is taken as the apex (it isn't always, as with example.co.uk)
func canCNAME(record string) bool {
	return strings.Count(record, ".") >= 2
}

// familyHint explains addresses of a family the gateway has none of: if
// DOCKTRINE_PUBLIC_IP lists only IPv4, an AAAA record may be right.
func familyHint(other []netip.Addr, gw Gateway) string {
	if gw.Source != SourcePublicIP {
		return ""
	}
	has4, has6 := false, false
	for _, a := range gw.addrs {
		has4 = has4 || a.Is4()
		has6 = has6 || a.Is6()
	}
	for _, a := range other {
		if (a.Is6() && !has6) || (a.Is4() && !has4) {
			return " If " + a.String() + " is the gateway's too, add it to DOCKTRINE_PUBLIC_IP."
		}
	}
	return ""
}

func shortError(err error) string {
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		switch {
		case dnsErr.IsTimeout:
			return "it timed out"
		case dnsErr.Err != "":
			return dnsErr.Err
		}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "it timed out"
	}
	return err.Error()
}

func contains(list []netip.Addr, a netip.Addr) bool {
	for _, b := range list {
		if a == b {
			return true
		}
	}
	return false
}

func uniqueSorted(addrs []netip.Addr) []netip.Addr {
	out := make([]netip.Addr, 0, len(addrs))
	for _, a := range addrs {
		if !contains(out, a) {
			out = append(out, a)
		}
	}
	// IPv4 first, then in order
	sort.Slice(out, func(i, j int) bool {
		if out[i].Is4() != out[j].Is4() {
			return out[i].Is4()
		}
		return out[i].Less(out[j])
	})
	return out
}

func strs(addrs []netip.Addr) []string {
	out := make([]string, len(addrs))
	for i, a := range addrs {
		out[i] = a.String()
	}
	return out
}

func joinAddrs(addrs []netip.Addr) string {
	return strings.Join(strs(addrs), ", ")
}

func isnt(n int) string {
	if n == 1 {
		return "isn't"
	}
	return "aren't"
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func byFamily(addrs []netip.Addr) (v4, v6 []netip.Addr) {
	for _, a := range addrs {
		if a.Is4() {
			v4 = append(v4, a)
		} else {
			v6 = append(v6, a)
		}
	}
	return v4, v6
}
