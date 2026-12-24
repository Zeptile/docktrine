package deploy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/logger"
	"golang.org/x/crypto/bcrypt"
)

// RoutePlan is what saving or deleting a custom route did, or would do
// with dry_run.
type RoutePlan struct {
	// create, update, delete or none
	Action string    `json:"action"`
	Route  *lb.Route `json:"route,omitempty"`
	// The route as it was, for an update or a delete
	Before *lb.Route `json:"before,omitempty"`
	// Hostnames Caddy will request a certificate for
	Certificates []string `json:"certificates,omitempty"`
	// tcp and udp: gateway ports the change opens and closes, as tcp/5432
	OpenPorts  []string `json:"open_ports,omitempty"`
	ClosePorts []string `json:"close_ports,omitempty"`
	DryRun     bool     `json:"dry_run"`
	// http: the firewall the route runs with the change, its own settings
	// over the global default's
	Firewall *lb.Firewall `json:"firewall,omitempty"`
	// http, turning block mode on: what it would have refused lately
	BlockPreview *BlockPreview `json:"block_preview,omitempty"`
	// The load balancer runs it; false while it's pending (off,
	// unreachable, paused, reverted or in safe mode)
	Loaded  bool   `json:"loaded"`
	Warning string `json:"warning,omitempty"`
}

// RouteCause is the config version's cause for a route change.
func RouteCause(id int64) string { return "route:" + strconv.FormatInt(id, 10) }

// SaveRoute creates (ID 0) or replaces a custom or imported route, after
// validation, the deny list and the conflict check, and loads it. Basic
// auth passwords are hashed; a user given with neither keeps the hash it
// had. A route Caddy refuses is put back as it was.
func (d *Deployer) SaveRoute(ctx context.Context, r *lb.Route, dryRun bool) (*RoutePlan, error) {
	p := &RoutePlan{Action: "create", DryRun: dryRun}
	var before *lb.Route
	if r.ID != 0 {
		var err error
		if before, err = d.db.GetLBRoute(r.ID); err != nil {
			return nil, err
		}
		if before == nil {
			return nil, fmt.Errorf("route %d doesn't exist", r.ID)
		}
		switch before.Source {
		case lb.SourceGenerated:
			return nil, fmt.Errorf("route %q comes from %s's deploys: change its hostnames in docktrine.yaml", before.Name, before.Name)
		case lb.SourceSystem:
			return nil, fmt.Errorf("route %q is Docktrine's own and can't be changed", before.Name)
		case lb.SourceDatabase:
			return nil, fmt.Errorf("route %q is a managed database's, which keeps it", before.Name)
		}
		p.Action, p.Before = "update", before
		// Imported stays imported: the migration screen shows it
		r.Source = before.Source
		r.CreatedAt = before.CreatedAt
	} else {
		r.Source = lb.SourceCustom
	}
	r.EnvironmentID = nil
	if r.Kind == "" {
		r.Kind = lb.KindHTTP
	}
	// tcp and udp routes default to tls none in Validate
	if r.TLS == "" && r.Kind == lb.KindHTTP {
		r.TLS = lb.TLSAuto
	}
	if err := hashPasswords(r, before); err != nil {
		return nil, err
	}
	if err := lb.Validate(r); err != nil {
		return nil, err
	}
	if err := d.denyList().CheckBackends(ctx, *r); err != nil {
		return nil, err
	}
	// A pinned certificate must exist and cover the hostnames; a wildcard
	// needs DNS-01 or the default certificate
	settings, err := d.db.GetLBSettings()
	if err != nil {
		return nil, err
	}
	certs, err := d.db.ListLBCertificates(nil)
	if err != nil {
		return nil, err
	}
	if err := lb.ValidateTLS(*r, certs, settings); err != nil {
		return nil, err
	}
	if err := d.reservedPorts().CheckListenPort(*r, settings); err != nil {
		return nil, err
	}
	if err := d.checkPrivate(*r); err != nil {
		return nil, err
	}
	routes, err := d.db.ListLBRoutes()
	if err != nil {
		return nil, err
	}
	if err := lb.CheckConflicts(*r, routes); err != nil {
		return nil, err
	}
	p.Route = r
	p.Certificates = newCertificates(before, r)
	p.OpenPorts, p.ClosePorts = portChanges(routes, before, r)
	var warnings []string
	switch {
	case len(p.OpenPorts) > 0 && r.Options.Private:
		warnings = append(warnings, "the gateway opens "+strings.Join(p.OpenPorts, ", ")+" on the WireGuard network only, at its private address; it stays closed to the internet")
	case len(p.OpenPorts) > 0:
		warnings = append(warnings, "the gateway opens "+strings.Join(p.OpenPorts, ", ")+" in its own firewall; a cloud provider's firewall in front of it is yours to open")
	}
	if r.HasBackups() {
		if d.lb != nil && d.lb.NoBackups(ctx) {
			warnings = append(warnings, BackupsUnused)
		}
		if !activeChecks(r) {
			warnings = append(warnings, "without health checks, the backups only take over once requests to the main backends have failed: set health to notice sooner")
		}
	}
	if w := d.rateLimitsUnused(ctx, r); w != "" {
		warnings = append(warnings, w)
	}
	warnings = append(warnings, d.firewallPlan(ctx, p, r, settings)...)
	p.Warning = strings.Join(warnings, "; ")
	if before != nil && sameRoute(*before, *r) {
		p.Action = "none"
	}
	if dryRun || p.Action == "none" {
		return p, nil
	}

	if err := d.db.SaveLBRoute(r); err != nil {
		return nil, err
	}
	undo := func() error { return d.db.DeleteLBRoute(r.ID) }
	if before != nil {
		undo = func() error { b := *before; return d.db.SaveLBRoute(&b) }
	}
	return p, d.applyRoute(ctx, p, RouteCause(r.ID), undo)
}

// FirewallUnused is what a route with its firewall on says while the
// gateway's image is too old for it.
const FirewallUnused = "the load balancer's image has no firewall, so the route runs without it until it's updated to this version's"

// RateLimitsUnused is what a route with rate limits says while the
// gateway's image is too old for them.
const RateLimitsUnused = "the load balancer's image has no rate limits, so the route runs without them until it's updated to this version's"

// rateLimitsUnused is RateLimitsUnused when the route has limits that
// won't run, else empty.
func (d *Deployer) rateLimitsUnused(ctx context.Context, r *lb.Route) string {
	if len(r.Options.RateLimits) > 0 && d.lb != nil && d.lb.NoRateLimits(ctx) {
		return RateLimitsUnused
	}
	return ""
}

// firewallPlan puts what the route's firewall will be into the plan, and
// says when it won't run.
func (d *Deployer) firewallPlan(ctx context.Context, p *RoutePlan, r *lb.Route, s lb.Settings) []string {
	if r.Kind != lb.KindHTTP {
		return nil
	}
	f := lb.EffectiveFirewall(*r, s.Firewall)
	p.Firewall = &f
	var warnings []string
	if f.Mode == lb.FirewallBlock && p.Before != nil &&
		lb.EffectiveFirewall(*p.Before, s.Firewall).Mode != lb.FirewallBlock {
		bp, err := d.blockPreview(p.Before.ID, time.Now())
		if err != nil {
			warnings = append(warnings, "couldn't read the route's firewall events: "+err.Error())
		}
		p.BlockPreview = bp
	}
	if f.Mode != lb.FirewallOff && d.lb != nil && d.lb.NoWAF(ctx) {
		warnings = append(warnings, FirewallUnused)
	}
	return warnings
}

// BlockPreviewDays is how far back a block preview looks.
const BlockPreviewDays = 7

// BlockPreview is what block mode would have refused on a route, from
// the events it logged in detect: requests, and the rules they matched.
// Only what the firewall saw: nothing while it was off, nor beyond the
// events kept.
type BlockPreview struct {
	Since time.Time `json:"since"`
	// Requests it would have refused
	Requests int `json:"requests"`
	// The rules those requests matched, the most first: a request that
	// matched several rules is in each (rule 0: a body over the limit)
	Rules []database.WAFEventCount `json:"rules"`
}

func (d *Deployer) blockPreview(route int64, now time.Time) (*BlockPreview, error) {
	since := now.AddDate(0, 0, -BlockPreviewDays).UTC()
	// Rate limits have a mode of their own
	limits := lb.RuleRateLimit
	f := database.WAFEventFilter{RouteID: &route, Action: lb.ActionWouldBlock, Since: since, NotRule: &limits}
	bp := &BlockPreview{Since: since, Rules: []database.WAFEventCount{}}
	total, err := d.db.CountWAFEvents(f, database.WAFByRoute, 1)
	if err != nil || len(total) == 0 {
		return bp, err
	}
	bp.Requests = total[0].Requests
	bp.Rules, err = d.db.CountWAFEvents(f, database.WAFByRule, 100)
	return bp, err
}

// SetRouteFirewall changes only a route's firewall settings (nil: follow
// the global default) and loads the change. Unlike SaveRoute, it works on
// Docktrine's own routes too, whose firewall starts off. Routes from
// deploys take theirs from docktrine.yaml's http.firewall.
func (d *Deployer) SetRouteFirewall(ctx context.Context, id int64, f *lb.Firewall, dryRun bool) (*RoutePlan, error) {
	return d.changeRoute(ctx, id, "firewall in docktrine.yaml's http.firewall", dryRun, func(r *lb.Route) { r.Firewall = f })
}

// SetRouteRateLimits changes only a route's rate limits (none removes
// them) and loads the change. Like SetRouteFirewall, it works on
// Docktrine's own routes; routes from deploys take theirs from
// docktrine.yaml's http.rate_limits.
func (d *Deployer) SetRouteRateLimits(ctx context.Context, id int64, limits []lb.RateLimit, dryRun bool) (*RoutePlan, error) {
	return d.changeRoute(ctx, id, "rate limits in docktrine.yaml's http.rate_limits", dryRun, func(r *lb.Route) { r.Options.RateLimits = limits })
}

// changeRoute makes one change to a route, Docktrine's own included, and
// loads it. where is what a route from deploys has to change instead.
func (d *Deployer) changeRoute(ctx context.Context, id int64, where string, dryRun bool, change func(*lb.Route)) (*RoutePlan, error) {
	before, err := d.db.GetLBRoute(id)
	if err != nil {
		return nil, err
	}
	if before == nil {
		return nil, fmt.Errorf("route %d doesn't exist", id)
	}
	if before.Source == lb.SourceGenerated {
		return nil, fmt.Errorf("route %q comes from deploys, which rewrite it: set its %s and deploy", before.Name, where)
	}
	if before.Source == lb.SourceDatabase {
		return nil, fmt.Errorf("route %q is a managed database's, which keeps it", before.Name)
	}
	r := *before
	change(&r)
	if err := lb.Validate(&r); err != nil {
		return nil, err
	}
	settings, err := d.db.GetLBSettings()
	if err != nil {
		return nil, err
	}
	p := &RoutePlan{Action: "update", Route: &r, Before: before, DryRun: dryRun}
	var warnings []string
	if w := d.rateLimitsUnused(ctx, &r); w != "" {
		warnings = append(warnings, w)
	}
	p.Warning = strings.Join(append(warnings, d.firewallPlan(ctx, p, &r, settings)...), "; ")
	if sameRoute(*before, r) {
		p.Action = "none"
	}
	if dryRun || p.Action == "none" {
		return p, nil
	}
	if err := d.db.SaveLBRoute(&r); err != nil {
		return nil, err
	}
	undo := func() error { b := *before; return d.db.SaveLBRoute(&b) }
	return p, d.applyRoute(ctx, p, RouteCause(r.ID), undo)
}

// ExcludeFirewallRule turns a rule off on a route (everywhere, or only
// under e.Path), or with remove back on, keeping the rest of the route's
// firewall. Like SetRouteFirewall, it's a load balancer config change.
// Adding an exclusion the route has already changes nothing; removing one
// it doesn't have is an error.
func (d *Deployer) ExcludeFirewallRule(ctx context.Context, id int64, e lb.FirewallExclusion, remove, dryRun bool) (*RoutePlan, error) {
	r, err := d.db.GetLBRoute(id)
	if err != nil {
		return nil, err
	}
	if r == nil {
		return nil, fmt.Errorf("route %d doesn't exist", id)
	}
	if e.Rule < 1 {
		return nil, fmt.Errorf("an exclusion needs a rule ID, not %d", e.Rule)
	}
	f := &lb.Firewall{}
	if r.Firewall != nil {
		c := *r.Firewall
		c.Exclusions = slices.Clone(c.Exclusions)
		f = &c
	}
	if remove {
		i := slices.Index(f.Exclusions, e)
		if i < 0 {
			return nil, fmt.Errorf("route %q has no exclusion of rule %d%s", r.Name, e.Rule, underPath(e.Path))
		}
		f.Exclusions = slices.Delete(f.Exclusions, i, i+1)
	} else if e.Rule == lb.RuleRateLimit {
		return nil, fmt.Errorf("rule %d is a rate limit, not a firewall rule: change the route's rate_limits", e.Rule)
	} else if e.Rule == lb.RuleBan {
		return nil, fmt.Errorf("rule %d is a ban, not a firewall rule: lift it, or put the address on the bans' allowlist", e.Rule)
	} else if !slices.Contains(f.Exclusions, e) {
		f.Exclusions = append(f.Exclusions, e)
	}
	if f.IsZero() {
		f = nil
	}
	return d.SetRouteFirewall(ctx, id, f, dryRun)
}

func underPath(p string) string {
	if p == "" {
		return " on the whole route"
	}
	return " under " + p
}

// BackupsUnused is what a route with backups says while the gateway's image
// is too old for them.
const BackupsUnused = "the load balancer's image is too old for backup backends, so the route runs on its main ones only until it's updated to this version's"

// activeChecks reports whether the gateway checks the route's backends
// itself, rather than noticing failed requests.
func activeChecks(r *lb.Route) bool {
	h := r.Options.Health
	return h != nil && (r.Kind == lb.KindTCP || r.Kind == lb.KindHTTP && h.Path != "")
}

// DeleteRoute deletes a custom or imported route and loads the change.
func (d *Deployer) DeleteRoute(ctx context.Context, id int64, dryRun bool) (*RoutePlan, error) {
	before, err := d.db.GetLBRoute(id)
	if err != nil {
		return nil, err
	}
	if before == nil {
		return nil, fmt.Errorf("route %d doesn't exist", id)
	}
	switch before.Source {
	case lb.SourceGenerated:
		return nil, fmt.Errorf("route %q comes from deploys: remove the hostnames from docktrine.yaml, or destroy the environment", before.Name)
	case lb.SourceSystem:
		return nil, fmt.Errorf("route %q is Docktrine's own and can't be deleted", before.Name)
	case lb.SourceDatabase:
		return nil, fmt.Errorf("route %q is a managed database's: it goes with the database", before.Name)
	}
	p := &RoutePlan{Action: "delete", Before: before, DryRun: dryRun}
	if routes, err := d.db.ListLBRoutes(); err == nil {
		p.OpenPorts, p.ClosePorts = portChanges(routes, before, nil)
	}
	switch {
	case before.Kind == lb.KindTCP || before.Kind == lb.KindUDP:
		if len(p.ClosePorts) > 0 {
			p.Warning = "the gateway closes " + strings.Join(p.ClosePorts, ", ")
		}
	case before.Enabled:
		if s, err := d.db.GetLBSettings(); err == nil && s.SideBySide() {
			p.Warning = "its hostnames fall through to NPM again"
		} else {
			p.Warning = "its hostnames get the page for unknown hostnames"
		}
	}
	if dryRun {
		return p, nil
	}
	if err := d.db.DeleteLBRoute(id); err != nil {
		return nil, err
	}
	undo := func() error {
		b := *before
		b.ID = 0
		return d.db.SaveLBRoute(&b)
	}
	return p, d.applyRoute(ctx, p, RouteCause(id), undo)
}

// applyRoute loads a route change; a refusal runs undo and fails, an
// unreachable or paused instance leaves it pending.
func (d *Deployer) applyRoute(ctx context.Context, p *RoutePlan, cause string, undo func() error) error {
	if d.lb == nil {
		return nil
	}
	loaded, err := d.lb.Apply(ctx, cause)
	var refused *lb.AdminError
	switch {
	case errors.As(err, &refused):
		if uerr := undo(); uerr != nil {
			logger.Warn(fmt.Sprintf("Load balancer: putting back %s: %v", cause, uerr))
		} else {
			d.lb.Push(cause)
		}
		return fmt.Errorf("the load balancer refused the change, so nothing changed: %s", refused.Message)
	case err != nil:
		logger.Warn(fmt.Sprintf("Load balancer: %s is pending: %v", cause, err))
	}
	p.Loaded = loaded
	return nil
}

// reservedPorts are the gateway ports tcp and udp routes can't take,
// besides NPM's (from the settings).
func (d *Deployer) reservedPorts() lb.Reserved {
	res := lb.Reserved{DocktrinePort: DocktrineHostPort()}
	if n, err := d.db.GetNetwork(); err == nil && n != nil {
		res.WireGuardPort = n.ListenPort
	}
	return res
}

// portChanges are the gateway ports saving after in place of before opens
// and closes (after nil: deleting before), as PortKeys. A port stays open
// while any enabled route still listens on it.
func portChanges(routes []lb.Route, before, after *lb.Route) (open, closed []string) {
	others := map[string]bool{}
	for _, o := range routes {
		if before != nil && o.ID == before.ID {
			continue
		}
		if o.Enabled && (o.Kind == lb.KindTCP || o.Kind == lb.KindUDP) {
			others[lb.PortKey(o.Kind, o.ListenPort)] = true
		}
	}
	key := func(r *lb.Route) string {
		if r == nil || !r.Enabled || (r.Kind != lb.KindTCP && r.Kind != lb.KindUDP) {
			return ""
		}
		// tcp/443 is the HTTPS listener's: it's open anyway
		if r.Kind == lb.KindTCP && r.ListenPort == 443 {
			return ""
		}
		return lb.PortKey(r.Kind, r.ListenPort)
	}
	was, is := key(before), key(after)
	if is != "" && is != was && !others[is] {
		open = []string{is}
	}
	if was != "" && was != is && !others[was] {
		closed = []string{was}
	}
	return open, closed
}

// hashPasswords turns basic auth passwords into bcrypt hashes. A user with
// neither keeps the hash it had before, so a form can send a route back
// without knowing its passwords.
func hashPasswords(r *lb.Route, before *lb.Route) error {
	for i := range r.Options.BasicAuth {
		u := &r.Options.BasicAuth[i]
		switch {
		case u.Password != "":
			h, err := bcrypt.GenerateFromPassword([]byte(u.Password), bcrypt.DefaultCost)
			if err != nil {
				return err
			}
			u.PasswordHash, u.Password = string(h), ""
		case u.PasswordHash == "" && before != nil:
			for _, o := range before.Options.BasicAuth {
				if o.Username == u.Username {
					u.PasswordHash = o.PasswordHash
				}
			}
			if u.PasswordHash == "" {
				return fmt.Errorf("basic auth for %q needs a password", u.Username)
			}
		case u.PasswordHash == "":
			return fmt.Errorf("basic auth for %q needs a password", u.Username)
		}
	}
	return nil
}

// newCertificates are the hostnames of r that Caddy will request a
// certificate for and didn't have one for before.
func newCertificates(before, r *lb.Route) []string {
	if !r.Enabled || r.TLS != lb.TLSAuto {
		return nil
	}
	var out []string
	for _, h := range r.Hostnames {
		if before != nil && before.Enabled && before.TLS == lb.TLSAuto && slices.Contains(before.Hostnames, h) {
			continue
		}
		out = append(out, h)
	}
	return out
}

// sameRoute reports whether saving b over a changes nothing.
func sameRoute(a, b lb.Route) bool {
	a.CreatedAt, a.UpdatedAt = b.CreatedAt, b.UpdatedAt
	ja, err1 := json.Marshal(a)
	jb, err2 := json.Marshal(b)
	return err1 == nil && err2 == nil && string(ja) == string(jb)
}

// TestResult is which route a request would hit, and why.
type TestResult struct {
	URL      string `json:"url"`
	Hostname string `json:"hostname"`
	Path     string `json:"path"`
	Matched  bool   `json:"matched"`
	// The route, its hostname and path prefix that matched
	Route      *lb.Route `json:"route,omitempty"`
	RuleHost   string    `json:"rule_hostname,omitempty"`
	RulePrefix string    `json:"rule_path_prefix,omitempty"`
	Why        string    `json:"why"`
}

// TestRoute finds the route a request would hit, as Caddy chooses it.
func (d *Deployer) TestRoute(rawURL, method string, headers map[string][]string) (*TestResult, error) {
	host, path, err := splitURL(rawURL)
	if err != nil {
		return nil, err
	}
	if method == "" {
		method = "GET"
	}
	routes, err := d.db.ListLBRoutes()
	if err != nil {
		return nil, err
	}
	t := &TestResult{URL: rawURL, Hostname: host, Path: path}
	rule := lb.Find(routes, host, strings.ToUpper(method), path, headers)
	if rule == nil {
		s, _ := d.db.GetLBSettings()
		switch {
		case s.SideBySide():
			t.Why = "no route has this hostname, path and match rules: it falls through to NPM"
		case s.UnknownHost == lb.UnknownHostReject:
			t.Why = "no route matches: the connection is refused (unknown_host is reject)"
		default:
			t.Why = "no route matches: the visitor gets the 404 page"
		}
		return t, nil
	}
	t.Matched, t.Route, t.RuleHost, t.RulePrefix = true, rule.Route, rule.Hostname, rule.PathPrefix
	var why []string
	if rule.Route.Source == lb.SourceSystem {
		why = append(why, "system routes come first")
	}
	if lb.IsWildcard(rule.Hostname) {
		why = append(why, "wildcard "+rule.Hostname+" (no exact hostname matched)")
	} else {
		why = append(why, "exact hostname "+rule.Hostname)
	}
	if rule.PathPrefix != "" {
		why = append(why, "longest matching path prefix "+rule.PathPrefix)
	} else {
		why = append(why, "every path")
	}
	if n := rule.Route.Match.Rules(); n > 0 {
		why = append(why, fmt.Sprintf("%d method/header rule(s) matched", n))
	}
	if rule.Route.Priority != 0 {
		why = append(why, fmt.Sprintf("priority %d", rule.Route.Priority))
	}
	t.Why = strings.Join(why, "; ")
	return t, nil
}

// PortTestResult is which tcp or udp route a connection to a gateway port
// would reach, and why.
type PortTestResult struct {
	URL  string `json:"url"`
	Kind string `json:"kind"`
	Port int    `json:"port"`
	// The TLS server name the client sends (tcp)
	SNI     string    `json:"sni,omitempty"`
	Matched bool      `json:"matched"`
	Route   *lb.Route `json:"route,omitempty"`
	// The hostname the SNI matched
	RuleHost string `json:"rule_hostname,omitempty"`
	Why      string `json:"why"`
	// With connect: the backends dialed, and the TLS handshake
	Connect *lb.PortConnect `json:"connect,omitempty"`
}

// IsPortURL reports whether a test URL is tcp:// or udp://.
func IsPortURL(raw string) bool {
	s := strings.ToLower(strings.TrimSpace(raw))
	return strings.HasPrefix(s, "tcp://") || strings.HasPrefix(s, "udp://")
}

// TestPort finds the route a connection to "tcp://host:port" or
// "udp://:port" would reach. The host is the SNI unless sni is given (an
// address sends none); taken are the ports something else holds.
func (d *Deployer) TestPort(rawURL, sni string, taken map[string]bool) (*PortTestResult, error) {
	s := strings.TrimSpace(rawURL)
	scheme, rest, _ := strings.Cut(s, "://")
	kind := strings.ToLower(scheme)
	host, portStr, err := net.SplitHostPort(strings.TrimSuffix(rest, "/"))
	if err != nil {
		return nil, fmt.Errorf("%q: give %s://host:port", rawURL, kind)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return nil, fmt.Errorf("%q: the port must be 1-65535", rawURL)
	}
	if sni == "" && kind == lb.KindTCP && host != "" {
		if _, err := netip.ParseAddr(host); err != nil {
			sni = strings.ToLower(strings.TrimSuffix(host, "."))
		}
	}
	if kind == lb.KindUDP {
		sni = ""
	}
	routes, err := d.db.ListLBRoutes()
	if err != nil {
		return nil, err
	}
	settings, err := d.db.GetLBSettings()
	if err != nil {
		return nil, err
	}
	settings.TakenPorts = taken
	m := lb.FindL4(routes, kind, port, sni, settings)
	t := &PortTestResult{URL: rawURL, Kind: kind, Port: port, SNI: sni, Route: m.Route, RuleHost: m.Hostname, Why: m.Why}
	t.Matched = m.Route != nil && !taken[lb.PortKey(kind, port)]
	return t, nil
}

// splitURL reads "https://host/path", "host/path" or "host".
func splitURL(raw string) (string, string, error) {
	s := strings.TrimSpace(raw)
	if i := strings.Index(s, "://"); i >= 0 {
		s = s[i+3:]
	}
	host, path, _ := strings.Cut(s, "/")
	path = "/" + path
	if i := strings.IndexAny(path, "?#"); i >= 0 {
		path = path[:i]
	}
	host = host[strings.LastIndex(host, "@")+1:]
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if host == "" {
		return "", "", fmt.Errorf("no hostname in %q", raw)
	}
	return host, path, nil
}
