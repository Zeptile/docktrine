package npmmove

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/dnscheck"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/npm"
)

// What happens to a host.
const (
	// Moves by itself
	ClassMove = "move"
	// Stays on NPM until someone does what Reasons say
	ClassStay = "stay"
	// Docktrine's own hostname: on the load balancer from the switch-over
	ClassSystem = "system"
	// On the load balancer already
	ClassDone = "done"
)

// Reason is why a host stays on NPM, and what it needs.
type Reason struct {
	Why   string `json:"why"`
	Needs string `json:"needs"`
}

// Host is one enabled host in NPM.
type Host struct {
	// proxy-3, redirect-1, 404-2
	ID        string   `json:"id"`
	Hostnames []string `json:"hostnames"`
	// app/environment, for a Docktrine app's
	App     string   `json:"app,omitempty"`
	Class   string   `json:"class"`
	Reasons []Reason `json:"reasons,omitempty"`
	Notes   []string `json:"notes,omitempty"`
	// Where the load balancer would send it
	Backend string `json:"backend,omitempty"`
	// Gets a certificate when it moves
	Certificate bool `json:"certificate"`
	// Left out with --only or --skip
	Skipped bool `json:"skipped,omitempty"`
	// Hostnames on the load balancer now
	OnLB []string `json:"on_lb,omitempty"`
}

func (h *Host) stay(why, needs string) {
	if h.Class == ClassMove {
		h.Class = ClassStay
	}
	h.Reasons = append(h.Reasons, Reason{why, needs})
}

// Plan is what the check found.
type Plan struct {
	Hosts []Host `json:"hosts"`
	// Why the switch-over can't happen at all
	Blockers []string `json:"blockers,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
	// Ports of NPM's enabled streams, which NPM must keep running for
	Streams []int `json:"streams,omitempty"`
	// Hostnames with a route on the load balancer that NPM doesn't have,
	// and tcp and udp routes: a way back to NPM leaves them unserved
	NotInNPM []string `json:"not_in_npm,omitempty"`

	Router   string `json:"router"`
	NPMHTTP  string `json:"npm_http"`
	NPMHTTPS string `json:"npm_https"`
	Email    string `json:"email"`
	// Docktrine's network or local node uses the Docker socket too
	SocketInUse bool `json:"socket_in_use"`
}

const routeByHand = "a route made by hand (docktrine routes add), then take it off NPM"

// openCopy opens a copy of Docktrine's database, migrated to this release:
// the running one is never touched.
func openCopy(data string) (*database.DB, func(), error) {
	src := filepath.Join(data, "docktrine.db")
	dir, err := os.MkdirTemp("", "docktrine-plan-")
	if err != nil {
		return nil, nil, err
	}
	clean := func() { os.RemoveAll(dir) }
	for try := 0; ; try++ {
		err = copyDB(src, filepath.Join(dir, "docktrine.db"))
		if err == nil {
			break
		}
		if try == 20 {
			clean()
			return nil, nil, fmt.Errorf("copying Docktrine's database: %w", err)
		}
		time.Sleep(250 * time.Millisecond)
	}
	os.Setenv("CONFIG_PATH", dir)
	db, err := database.NewDatabaseConnection()
	if err != nil {
		clean()
		return nil, nil, fmt.Errorf("opening a copy of Docktrine's database: %w", err)
	}
	var check string
	if err := db.QueryRow(`PRAGMA quick_check`).Scan(&check); err != nil || check != "ok" {
		db.Close()
		clean()
		return nil, nil, errors.New("the copy of Docktrine's database is damaged; run this again")
	}
	return db, func() { db.Close(); clean() }, nil
}

// copyDB copies src, and fails when something wrote to it meanwhile.
func copyDB(src, dst string) error {
	before, err := os.Stat(src)
	if err != nil {
		return err
	}
	if _, err := os.Stat(src + "-journal"); err == nil {
		return errors.New("it's being written to")
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	after, err := os.Stat(src)
	if err != nil {
		return err
	}
	if _, err := os.Stat(src + "-journal"); err == nil || !after.ModTime().Equal(before.ModTime()) || after.Size() != before.Size() {
		return errors.New("it's being written to")
	}
	return os.WriteFile(dst, data, 0600)
}

func planStep(ctx context.Context, s *store, data string, only, skip []string) error {
	db, done, err := openCopy(data)
	if err != nil {
		return err
	}
	defer done()
	cfg := deploy.ConfigFromEnv()
	if cfg.NPM == nil {
		return errors.New("Docktrine isn't set up to sign in to NPM (DOCKTRINE_NPM_URL, _EMAIL and _PASSWORD in .env)")
	}
	p, err := buildPlan(ctx, db, deploy.New(db, nil, cfg), cfg.NPM, systemHosts())
	if err != nil {
		return err
	}
	known := map[string]bool{}
	for i := range p.Hosts {
		h := &p.Hosts[i]
		for _, n := range h.Hostnames {
			known[n] = true
		}
		in := func(list []string) bool {
			return slices.ContainsFunc(h.Hostnames, func(n string) bool { return slices.Contains(list, n) })
		}
		h.Skipped = (len(only) > 0 && !in(only)) || in(skip)
	}
	for _, n := range append(only, skip...) {
		if !known[n] {
			return fmt.Errorf("NPM has no enabled host for %s (--only or --skip)", n)
		}
	}
	return s.write("plan.json", p)
}

// systemHosts are the hostnames the load balancer serves as Docktrine's own.
func systemHosts() []string {
	var out []string
	if u, err := url.Parse(strings.TrimSpace(os.Getenv("DOCKTRINE_URL"))); err == nil && u.Hostname() != "" {
		out = append(out, strings.ToLower(u.Hostname()))
	}
	if h := strings.TrimSpace(os.Getenv("DOCKTRINE_REGISTRY_HOST")); h != "" {
		if u, err := url.Parse(h); err == nil && u.Hostname() != "" {
			h = u.Hostname()
		}
		out = append(out, strings.ToLower(h))
	}
	return out
}

// ipRule matches nginx rules by the visitor's address. "all" isn't one: it
// means the same wherever the visitor seems to come from.
var (
	allowRule   = regexp.MustCompile(`(?m)(?:^|[;{}])\s*(?:allow|deny)\s+([^;\s]+)\s*;`)
	addressRule = regexp.MustCompile(`\$(?:binary_)?remote_addr\s*(?:[!=~]|\))|\bgeo\s+`)
	comment     = regexp.MustCompile(`(?m)(^|\s)#.*$`)
)

func hasIPRules(conf string) bool {
	conf = comment.ReplaceAllString(conf, "")
	for _, m := range allowRule.FindAllStringSubmatch(conf, -1) {
		if m[1] != "all" {
			return true
		}
	}
	return addressRule.MatchString(conf)
}

func buildPlan(ctx context.Context, db *database.DB, d *deploy.Deployer, c *npm.Client, system []string) (*Plan, error) {
	vis, err := c.Visibility()
	if err != nil {
		return nil, fmt.Errorf("reading NPM: %w", err)
	}
	if vis != "all" {
		return nil, errors.New("Docktrine's NPM user only sees the hosts it made itself, so others could be missed.\n" +
			"In NPM, under Users, edit its permissions: Item visibility \"All items\", and at least\n" +
			"\"View only\" on every kind of item. Then run this again")
	}
	hosts, err := c.ListProxyHosts()
	if err != nil {
		return nil, err
	}
	cannot := func(what string, err error) error {
		return fmt.Errorf("Docktrine's NPM user can't read %s: %w\nGive it at least \"View only\" on them in NPM, under Users", what, err)
	}
	lists, err := c.ListAccessLists()
	if err != nil {
		return nil, cannot("access lists", err)
	}
	certs, err := c.ListCertificates()
	if err != nil {
		return nil, cannot("certificates", err)
	}
	redirects, err := c.ListRedirectionHosts()
	if err != nil {
		return nil, cannot("redirection hosts", err)
	}
	dead, err := c.ListDeadHosts()
	if err != nil {
		return nil, cannot("404 hosts", err)
	}
	streams, err := c.ListStreams()
	if err != nil {
		return nil, cannot("streams", err)
	}
	imports, err := d.ImportFromNPM(ctx, true, true)
	if err != nil {
		return nil, err
	}
	routes, err := db.ListLBRoutes()
	if err != nil {
		return nil, err
	}
	settings, err := db.GetLBSettings()
	if err != nil {
		return nil, err
	}
	envs, err := db.ListEnvironments()
	if err != nil {
		return nil, err
	}

	p := &Plan{Router: settings.Router, NPMHTTP: settings.NPMHTTP, NPMHTTPS: settings.NPMHTTPS, Email: settings.ACMEEmail}
	if p.Email == "" {
		p.Email = strings.TrimSpace(os.Getenv("DOCKTRINE_LETSENCRYPT_EMAIL"))
	}
	for _, e := range envs {
		if e.Server == database.LocalServerName {
			p.SocketInUse = true
		}
	}
	byAddress := map[int64]bool{}
	for _, l := range lists {
		byAddress[l.ID] = len(l.Clients) > 0
	}
	uploaded := map[int64]bool{}
	for _, crt := range certs {
		uploaded[crt.ID] = crt.Provider != "letsencrypt"
	}
	imported := map[int64]deploy.ImportHost{}
	for _, ih := range imports.Hosts {
		imported[ih.NPMID] = ih
	}
	inNPM := map[string]bool{}

	for _, h := range hosts {
		ih, ok := imported[h.ID]
		if !bool(h.Enabled) || !ok {
			continue
		}
		out := Host{ID: fmt.Sprintf("proxy-%d", h.ID), Hostnames: ih.Hostnames, Class: ClassMove, Certificate: true,
			Backend: net.JoinHostPort(h.ForwardHost, strconv.Itoa(h.ForwardPort))}
		if ih.App != "" {
			out.App = ih.App + "/" + ih.Env
			for _, e := range envs {
				if e.App != ih.App || e.Name != ih.Env {
					continue
				}
				if srv, err := db.GetServerByName(e.Server); err == nil && srv != nil {
					out.Backend = net.JoinHostPort(srv.IngressHost, strconv.Itoa(srv.IngressPort))
				}
			}
		} else {
			out.Certificate = h.HasCertificate()
			for _, n := range ih.Notes {
				if n != "Caddy gets a new certificate when it moves" {
					out.Notes = append(out.Notes, n)
				}
			}
		}

		// Rules by address stop working for every host behind the load
		// balancer, whether it moves or not
		list := h.AccessListID != 0
		ip := (list && byAddress[h.AccessListID]) || hasIPRules(h.AdvancedConfig) || locationsHaveIPRules(h.Locations)
		names := strings.Join(ih.Hostnames, ", ")
		if ip {
			p.Blockers = append(p.Blockers, names+" allows or refuses visitors by address. Behind the load balancer NPM sees them all as 127.0.0.1, so those rules stop working."+
				" Remove them in NPM, or disable the host there (it's down until then) and make it a route with allowed addresses after the switch-over")
		}
		sys := slices.ContainsFunc(ih.Hostnames, func(n string) bool { return slices.Contains(system, n) })
		if sys && list && !ip {
			p.Blockers = append(p.Blockers, names+" is Docktrine's own hostname and has an access list. The load balancer serves it without one from the switch-over on: take the access list off in NPM first if that's all right (Docktrine has its own sign-in)")
		}

		if strings.TrimSpace(h.AdvancedConfig) != "" {
			out.stay("custom nginx configuration", routeByHand+"; docs/routes.md has the options that replace common settings")
		}
		if len(h.Locations) > 0 {
			out.stay("custom locations", "one route per location, with --path, made by hand (docktrine routes add)")
		}
		if list {
			out.stay("an access list", "a route with basic auth or --allow made by hand: NPM doesn't give out the passwords")
		}
		if h.ForwardScheme == "https" {
			out.stay("its destination speaks HTTPS", "the destination to offer plain HTTP to the gateway: the load balancer doesn't forward over HTTPS yet")
		}
		if id, ok := certID(h.CertificateID); ok && uploaded[id] {
			out.stay("an uploaded certificate", "the certificate uploaded to Docktrine too (docktrine routes certs add), and a route that uses it (--tls certificate:<id>)")
		}
		if slices.ContainsFunc(ih.Hostnames, lb.IsWildcard) {
			out.stay("a wildcard hostname", "a DNS provider for its certificate (Routes, Certificates), then docktrine routes add")
		}
		if ih.App == "" {
			if host := strings.Trim(h.ForwardHost, "[]"); host == "localhost" || isLoopback(host) {
				out.stay("it forwards to "+host+", which is NPM's own container", routeByHand+", with the address the gateway reaches it at")
			}
		}
		if ih.Status == deploy.ImportFlagged && len(out.Reasons) == 0 {
			why, needs := strings.Join(ih.Flags, "; "), routeByHand
			if strings.Contains(why, "only Docker resolves") {
				why = h.ForwardHost + " is a name only Docker resolves"
				needs = "the container's port published on the gateway (127.0.0.1:<port>:<port>), then a route to it made by hand (docktrine routes add)"
			} else if strings.Contains(why, "split it in NPM") {
				needs = "a proxy host of its own in NPM for each"
			}
			out.stay(why, needs)
		}
		out.settle(ih.Hostnames, routes, system)
		p.Hosts = append(p.Hosts, out)
		for _, n := range ih.Hostnames {
			inNPM[n] = true
		}
	}

	other := func(kind, why, needs string, list []npm.OtherHost) {
		for _, h := range list {
			if !bool(h.Enabled) {
				continue
			}
			out := Host{ID: fmt.Sprintf("%s-%d", kind, h.ID), Class: ClassMove}
			for _, n := range h.DomainNames {
				n = strings.ToLower(strings.TrimSpace(n))
				out.Hostnames = append(out.Hostnames, n)
				inNPM[n] = true
			}
			out.stay(why, needs)
			if hasIPRules(h.AdvancedConfig) {
				p.Blockers = append(p.Blockers, strings.Join(out.Hostnames, ", ")+" allows or refuses visitors by address in its nginx configuration, which stops working behind the load balancer: remove that in NPM first")
			}
			out.settle(out.Hostnames, routes, system)
			p.Hosts = append(p.Hosts, out)
		}
	}
	other("redirect", "a redirection host", "a route with options.redirect made by hand (docktrine routes add --file)", redirects)
	other("404", "a 404 host", "nothing but deleting it in NPM at the end: the load balancer answers 404 for unknown hostnames", dead)
	for _, st := range streams {
		if st.Enabled {
			p.Streams = append(p.Streams, st.IncomingPort)
		}
	}
	if len(p.Streams) > 0 {
		p.Warnings = append(p.Warnings, fmt.Sprintf("NPM also forwards ports %v (streams). They keep working, but need NPM: make them tcp or udp routes before retiring it", p.Streams))
	}
	for _, r := range routes {
		if !r.Enabled || r.Source == lb.SourceSystem {
			continue
		}
		if r.Kind != lb.KindHTTP {
			p.NotInNPM = append(p.NotInNPM, r.Name+" ("+r.Kind+")")
			continue
		}
		for _, n := range r.Hostnames {
			if !inNPM[n] {
				p.NotInNPM = append(p.NotInNPM, n)
			}
		}
	}
	perDomain := map[string]int{}
	for _, h := range p.Hosts {
		if h.Class != ClassMove || !h.Certificate {
			continue
		}
		for _, n := range h.Hostnames {
			if l := strings.Split(n, "."); len(l) >= 2 {
				perDomain[strings.Join(l[len(l)-2:], ".")]++
			}
		}
	}
	for dom, n := range perDomain {
		if n > 45 {
			p.Warnings = append(p.Warnings, fmt.Sprintf("%d hostnames under %s need certificates, and Let's Encrypt gives about 50 a week per domain: move them over two weeks, with --only or --skip", n, dom))
		}
	}
	// Things that aren't Docktrine apps first, as the less deployed-to
	sort.SliceStable(p.Hosts, func(i, j int) bool { return p.Hosts[i].App == "" && p.Hosts[j].App != "" })
	return p, nil
}

// settle looks at where the hostnames are now, which beats any reason to
// stay: someone may have made the route by hand.
func (h *Host) settle(names []string, routes []lb.Route, system []string) {
	all, allSystem := true, true
	for _, n := range names {
		if slices.Contains(system, n) {
			continue
		}
		allSystem = false
		on := slices.ContainsFunc(routes, func(r lb.Route) bool {
			return r.Enabled && r.Kind == lb.KindHTTP && slices.Contains(r.Hostnames, n)
		})
		if on {
			h.OnLB = append(h.OnLB, n)
		} else {
			all = false
		}
	}
	switch {
	case allSystem:
		h.Class, h.Reasons = ClassSystem, nil
	case all:
		h.Class, h.Reasons = ClassDone, nil
	}
}

func locationsHaveIPRules(locations []any) bool {
	for _, l := range locations {
		if m, ok := l.(map[string]any); ok {
			if conf, _ := m["advanced_config"].(string); hasIPRules(conf) {
				return true
			}
		}
	}
	return false
}

func certID(v any) (int64, bool) {
	switch v := v.(type) {
	case float64:
		return int64(v), v != 0
	case string:
		id, err := strconv.ParseInt(v, 10, 64)
		return id, err == nil && id != 0
	}
	return 0, false
}

func isLoopback(host string) bool {
	a, err := netip.ParseAddr(host)
	return err == nil && a.IsLoopback()
}

// reachStep runs on the host's network, where the load balancer will be:
// whether it can reach each destination, and DNS for the certificates.
func reachStep(ctx context.Context, s *store) error {
	var p Plan
	if err := s.read("plan.json", &p); err != nil {
		return err
	}
	dns := dnscheck.FromEnv()
	// A test CA, which may check private addresses
	testCA := os.Getenv("DOCKTRINE_LB_ACME_DIRECTORY") != ""
	for i := range p.Hosts {
		h := &p.Hosts[i]
		if h.Class != ClassMove && h.Class != ClassSystem {
			continue
		}
		if h.Class == ClassMove {
			conn, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp", h.Backend)
			if err != nil {
				h.stay("the gateway itself can't reach "+h.Backend+" (only NPM's container may)",
					"an address that works on the gateway: for a container, publish its port on 127.0.0.1 and add a route to it by hand; for an app, fix its node's ingress address")
				continue
			}
			conn.Close()
		}
		if !h.Certificate {
			continue
		}
		for _, n := range h.Hostnames {
			r := dns.Check(ctx, []string{n}, "", false)
			if len(r.Results) == 0 {
				continue
			}
			bad := ""
			switch res := r.Results[0]; res.Status {
			case dnscheck.StatusMissing:
				bad = n + " has no DNS record"
			case dnscheck.StatusMismatch:
				bad = n + " doesn't point at this gateway: " + res.Detail
			case dnscheck.StatusProxied:
				h.Notes = append(h.Notes, n+" is behind Cloudflare's proxy: its SSL mode must be Full, not Flexible")
			case dnscheck.StatusWarning:
				h.Notes = append(h.Notes, n+": "+res.Detail)
			case dnscheck.StatusUnknown:
				if !testCA && allPrivate(res.Addresses) {
					bad = n + " points at a private address, which Let's Encrypt can't check"
				}
			case dnscheck.StatusError:
				h.Notes = append(h.Notes, n+": "+res.Detail)
			}
			if bad == "" {
				continue
			}
			if h.Class == ClassSystem {
				p.Blockers = append(p.Blockers, bad+". It's Docktrine's own hostname, and gets a new certificate at the switch-over")
			} else {
				h.stay(bad, "DNS pointing at this gateway, for its certificate")
			}
		}
	}
	return s.write("plan.json", &p)
}

func allPrivate(addrs []string) bool {
	for _, s := range addrs {
		a, err := netip.ParseAddr(s)
		if err != nil || !(a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast() || netip.MustParsePrefix("100.64.0.0/10").Contains(a)) {
			return false
		}
	}
	return len(addrs) > 0
}

func reportStep(s *store, out io.Writer) error {
	var p Plan
	if err := s.read("plan.json", &p); err != nil {
		return err
	}
	var base map[string]Seen
	_ = s.read("baseline.json", &base)
	if len(p.Hosts) == 0 {
		fmt.Fprintln(out, "  NPM has no enabled hosts.")
	}
	for _, h := range p.Hosts {
		for _, n := range h.Hostnames {
			what := ""
			switch h.Class {
			case ClassMove:
				what = "can move"
				if h.Skipped {
					what = "can move, left out this time"
				}
			case ClassStay:
				what = "stays on NPM"
			case ClassSystem:
				what = "Docktrine itself: moves at the switch-over"
				if p.NPMHTTPS != "" {
					what = "Docktrine itself, on the load balancer"
				}
			case ClassDone:
				what = "on the load balancer"
			}
			if h.App != "" {
				what += " (" + h.App + ")"
			}
			// The baseline is how it answers now only until the switch-over
			if b, ok := base[n]; ok && p.NPMHTTPS == "" {
				what += ", " + b.String()
			}
			fmt.Fprintf(out, "  %-32s %s\n", n, what)
		}
		for _, r := range h.Reasons {
			fmt.Fprintf(out, "      why:   %s\n      needs: %s\n", r.Why, r.Needs)
		}
		if h.Class == ClassMove {
			for _, n := range h.Notes {
				fmt.Fprintf(out, "      note:  %s\n", n)
			}
		}
	}
	for _, w := range p.Warnings {
		fmt.Fprintf(out, "\n  Note: %s.\n", w)
	}
	return nil
}

// factsStep prints what the installer needs, one key=value a line.
func factsStep(s *store, out io.Writer) error {
	var p Plan
	if err := s.read("plan.json", &p); err != nil {
		return err
	}
	fact := func(k string, v any) {
		fmt.Fprintf(out, "%s=%s\n", k, strings.ReplaceAll(fmt.Sprint(v), "\n", " "))
	}
	fact("router", p.Router)
	fact("npm_http", p.NPMHTTP)
	fact("npm_https", p.NPMHTTPS)
	fact("email", p.Email)
	fact("socket_in_use", p.SocketInUse)
	count := map[string]int{}
	var left []string
	apps := 0
	for _, h := range p.Hosts {
		class := h.Class
		if class == ClassMove && h.Skipped {
			class = "skipped"
		}
		count[class]++
		if h.Class == ClassMove || h.Class == ClassStay {
			if h.App != "" {
				apps++
			}
			for _, n := range h.Hostnames {
				if !slices.Contains(h.OnLB, n) {
					left = append(left, n)
				}
			}
		}
	}
	for _, c := range []string{ClassMove, ClassStay, ClassDone, ClassSystem, "skipped"} {
		fact(c, count[c])
	}
	fact("apps_left", apps)
	fact("left", strings.Join(left, ", "))
	fact("streams", strings.Trim(fmt.Sprint(p.Streams), "[]"))
	fact("not_in_npm", strings.Join(p.NotInNPM, ", "))
	for _, b := range p.Blockers {
		fact("blocker", b)
	}
	return nil
}
