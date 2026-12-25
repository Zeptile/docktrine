// Package lb is Docktrine's load balancer: the routes it serves, how they're
// checked, and the Caddy config they become. Everything here but the admin
// client is pure; storing routes is internal/database's job, and pushing
// configs is the reconcile loop's.
//
// Design: docs/roadmap/load-balancer.md.
package lb

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/lb/patches"
)

// Kinds of route. tcp and udp routes take a port on the gateway (phase 3).
const (
	KindHTTP = "http"
	KindTCP  = "tcp"
	KindUDP  = "udp"
)

// Where a route came from.
const (
	// From an environment's hostnames, rewritten on each deploy
	SourceGenerated = "generated"
	// Made by someone in the UI, CLI, API or MCP
	SourceCustom = "custom"
	// Docktrine's own UI, API and registry; always matched first
	SourceSystem = "system"
	// Imported from NPM; acts like a custom route
	SourceImported = "imported"
	// A managed database's name, kept by internal/managed
	SourceDatabase = "database"
)

// TLS modes. A route's TLS is one of these, or TLSCertificatePrefix and a
// certificate's ID.
const (
	// Caddy gets a certificate by ACME (or a loaded one covers the name)
	TLSAuto = "auto"
	// Plain HTTP only, no redirect
	TLSNone = "none"
	// The connection goes to the backend still encrypted (phase 3)
	TLSPassthrough       = "passthrough"
	TLSCertificatePrefix = "certificate:"
)

// Route is one row of lb_routes.
type Route struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
	// Lowercase; at most one wildcard, as the leftmost label
	Hostnames []string `json:"hostnames"`
	// tcp and udp only: the gateway port they take, 1-65535
	ListenPort int       `json:"listen_port,omitempty"`
	Match      Match     `json:"match"`
	Backends   []Backend `json:"backends"`
	TLS        string    `json:"tls"`
	Options    Options   `json:"options"`
	// Breaks ties between routes that are otherwise as specific; higher wins
	Priority      int    `json:"priority"`
	Source        string `json:"source"`
	EnvironmentID *int64 `json:"environment_id,omitempty"`
	// The managed database a route of source database leads to
	ManagedDatabaseID *int64 `json:"managed_database_id,omitempty"`
	// http: the backends come from the docktrine module (UpstreamList),
	// not the config, so they change without a load. Set when rendering a
	// generated route whose environment has more than one replica; not
	// stored. See "Dynamic upstreams" in the design.
	Dynamic bool `json:"dynamic,omitempty"`
	// http only: the firewall's settings, over the global default's.
	// None follows the default (Docktrine's own routes: off).
	Firewall  *Firewall `json:"firewall,omitempty"`
	Enabled   bool      `json:"enabled"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Match narrows an HTTP route beyond its hostnames.
type Match struct {
	// A prefix "/api" matches "/api" and "/api/...", not "/apix". None
	// matches every path.
	PathPrefixes []string `json:"path_prefixes,omitempty"`
	// Upper case. None matches every method.
	Methods []string `json:"methods,omitempty"`
	// Each header must have one of the values given; an empty list only
	// needs the header to be there.
	Headers map[string][]string `json:"headers,omitempty"`
}

// Rules is how many match rules beyond the path a route has, for
// precedence: a route that checks more is more specific.
func (m Match) Rules() int {
	n := len(m.Headers)
	if len(m.Methods) > 0 {
		n++
	}
	return n
}

// Backend is where a route sends traffic.
type Backend struct {
	// host:port
	Address string `json:"address"`
	// Relative share when there are several; 0 counts as 1
	Weight int `json:"weight,omitempty"`
	// Only used when every main backend (the ones without it) is down;
	// custom http and tcp routes
	Backup bool `json:"backup,omitempty"`
}

// HasBackups reports whether any of the route's backends is a backup.
func (r Route) HasBackups() bool {
	return slices.ContainsFunc(r.Backends, func(b Backend) bool { return b.Backup })
}

// Options change a route's defaults. The zero value is what every HTTP
// route gets (see "Defaults for every HTTP route" in the design).
type Options struct {
	// On unless set to false
	WebSockets *bool `json:"websockets,omitempty"`
	// Bytes; 0 is unlimited and streamed
	MaxBodySize int64 `json:"max_body_size,omitempty"`
	// Time to the backend's first byte, 60 s when unset. Streams after
	// that are never cut.
	ResponseTimeout Duration `json:"response_timeout,omitempty" swaggertype:"string" example:"60s"`
	// The backend speaks HTTP/2 without TLS (gRPC)
	H2C bool `json:"h2c,omitempty"`
	// On unless set to false; only sent on HTTPS
	HSTS *bool `json:"hsts,omitempty"`
	// gzip and zstd for text types; on unless set to false
	Compression *bool `json:"compression,omitempty"`
	// Set on the request to the backend, and on the response to the visitor
	RequestHeaders  map[string]string `json:"request_headers,omitempty"`
	ResponseHeaders map[string]string `json:"response_headers,omitempty"`
	// Answer with a redirect instead of proxying; the route then has no
	// backends
	Redirect *Redirect `json:"redirect,omitempty"`
	// Visitors must log in; passwords are bcrypt hashes
	BasicAuth []BasicAuthUser `json:"basic_auth,omitempty"`
	// Addresses or CIDRs. With an allow list, everyone else gets 403 (a
	// closed connection on tcp and udp routes); the deny list is checked
	// first.
	AllowIPs []string `json:"allow_ips,omitempty"`
	DenyIPs  []string `json:"deny_ips,omitempty"`
	// Most requests per visitor, by path (ratelimit.go). Every one that
	// matches a request counts it
	RateLimits []RateLimit `json:"rate_limits,omitempty"`

	// The rest are for tcp and udp routes only.

	// Listens only on the WireGuard network: the gateway's port isn't
	// opened to the internet, and only members of the network (nodes'
	// containers, at the gateway's private address) can connect, within
	// AllowIPs if it's set. Needs the network on; a private route isn't
	// loaded while it's off.
	// On an environment's generated http route: private hostnames, served
	// only to the devices that may connect to it (privatehosts.go).
	Private bool `json:"private,omitempty"`

	// A private service's route (docktrine.yaml's private:), generated
	// only: the service's address and port on the network,
	// "10.88.255.254:5432", that the gateway's agent redirects to
	// ListenPort, the service's own port (20000-24999). The agent's rules
	// decide who gets in, so that port is never opened in the gateway's
	// firewall.
	Service string `json:"service,omitempty"`

	// Sends the visitor's address to the backends: off (or empty), v1
	// (tcp only) or v2
	ProxyProtocol string `json:"proxy_protocol,omitempty"`
	// udp: how long a client's session lasts with no packets; 60 s when
	// unset, 5 s to 1 h
	IdleTimeout Duration `json:"idle_timeout,omitempty" swaggertype:"string" example:"60s"`
	// tcp with TLS termination: "postgres" when the backend is Postgres,
	// whose clients ask for TLS in plain text first
	StartTLS string `json:"starttls,omitempty"`
	// tcp with TLS termination: the protocols offered, e.g. ["postgresql"]
	ALPN []string `json:"alpn,omitempty"`

	// Phase 4, for routes with several backends (see policy.go). Any of
	// them also turns on passive checks and retries.

	// Active checks of each backend (not udp)
	Health *Health `json:"health,omitempty"`
	// round_robin (default), least_conn, random_two or first
	Balance string `json:"balance,omitempty"`
	// off (default), cookie (http) or client_ip
	Sticky string `json:"sticky,omitempty"`
	// Which requests are tried again on another backend (not udp)
	Retries *Retries `json:"retries,omitempty"`
	// http: most requests in flight to each backend; 0 is no limit
	MaxRequests int `json:"max_requests,omitempty"`
	// tcp with health checks: close open connections to a backend that
	// fails them
	CloseIfUnhealthy bool `json:"close_if_unhealthy,omitempty"`
}

// PROXY protocol versions for tcp and udp routes.
const (
	ProxyProtocolOff = "off"
	ProxyProtocolV1  = "v1"
	ProxyProtocolV2  = "v2"
)

// StartTLSPostgres is the only in-band TLS a tcp route can end.
const StartTLSPostgres = "postgres"

// UDP session idle timeouts.
const (
	DefaultUDPIdleTimeout = 60 * time.Second
	minUDPIdleTimeout     = 5 * time.Second
	maxUDPIdleTimeout     = time.Hour
)

// Redirect sends visitors elsewhere.
type Redirect struct {
	// An absolute URL. With KeepPath, the request's path and query are
	// added to it.
	To       string `json:"to"`
	KeepPath bool   `json:"keep_path,omitempty"`
	// 301, 302, 307 or 308; 302 when unset
	Code int `json:"code,omitempty"`
}

// BasicAuthUser is one login for a route with basic auth.
type BasicAuthUser struct {
	Username string `json:"username"`
	// bcrypt
	PasswordHash string `json:"password_hash"`
	// Only on the way in: the API hashes it into PasswordHash on save, and
	// it's never stored or returned
	Password string `json:"password,omitempty"`
}

// Duration is a time.Duration that reads and writes as "60s" in JSON.
type Duration time.Duration

func (d Duration) MarshalJSON() ([]byte, error) {
	return []byte(strconv.Quote(time.Duration(d).String())), nil
}

func (d *Duration) UnmarshalJSON(b []byte) error {
	s, err := strconv.Unquote(string(b))
	if err != nil {
		// A bare number of nanoseconds, as encoding/json writes a
		// time.Duration
		n, nerr := strconv.ParseInt(string(b), 10, 64)
		if nerr != nil {
			return err
		}
		*d = Duration(n)
		return nil
	}
	v, err := time.ParseDuration(s)
	if err != nil {
		return err
	}
	*d = Duration(v)
	return nil
}

// CertificateID is the certificate a TLS value names, or 0.
func CertificateID(tls string) int64 {
	if !strings.HasPrefix(tls, TLSCertificatePrefix) {
		return 0
	}
	id, err := strconv.ParseInt(strings.TrimPrefix(tls, TLSCertificatePrefix), 10, 64)
	if err != nil || id <= 0 {
		return 0
	}
	return id
}

// Certificate is an uploaded certificate (lb_certificates), with its key
// already decrypted.
type Certificate struct {
	ID      int64    `json:"id"`
	Name    string   `json:"name"`
	Domains []string `json:"domains"`
	CertPEM string   `json:"cert_pem"`
	KeyPEM  string   `json:"-"`
	// When the certificate stops being valid, read from it on upload
	ExpiresAt time.Time `json:"expires_at"`
	CreatedAt time.Time `json:"created_at"`
}

// Where new deploys put their hostnames.
const (
	RouterNPM = "npm"
	RouterLB  = "lb"
)

// ACME CAs.
const (
	ACMEProduction = "production"
	ACMEStaging    = "staging"
)

// What a hostname with no route gets.
const (
	UnknownHost404    = "404"
	UnknownHostReject = "reject"
)

// What a TLS connection without SNI gets, once NPM is gone.
const (
	NoSNIReject  = "reject"
	NoSNIDefault = "default"
)

// Settings is lb_settings, with the DNS provider's token already decrypted.
type Settings struct {
	Router               string `json:"router"`
	DefaultCertificateID *int64 `json:"default_certificate_id,omitempty"`
	ACMEEmail            string `json:"acme_email"`
	ACMECA               string `json:"acme_ca"`
	// Empty, or "cloudflare"
	DNSProvider string `json:"dns_provider"`
	// The provider's token: write-only, stored encrypted like secrets,
	// and only set here when it's needed (rendering, saving)
	DNSToken string `json:"-"`
	// Whether a token is stored
	DNSTokenSet bool `json:"dns_token_set"`
	// Wildcards Caddy gets by DNS-01 even with no route for them, the
	// default certificate when none is uploaded: every hostname they
	// cover uses them instead of a certificate of its own
	DNSWildcards []string `json:"dns_wildcards"`
	UnknownHost  string   `json:"unknown_host"`
	HTTP3        bool     `json:"http3"`
	NoSNIDefault string   `json:"nosni_default"`
	// Where NPM listens while it's behind the load balancer, side by side
	// (host:port, plain HTTP and TLS): hostnames with no route go there,
	// TLS still encrypted. Empty once NPM is gone.
	NPMHTTP  string `json:"npm_http,omitempty"`
	NPMHTTPS string `json:"npm_https,omitempty"`
	// Gateway ports apps may take for tcp and udp routes, as ports and
	// ranges ("5432,6379,27000-27100"); only admins set it. Empty: none.
	AppPorts string `json:"app_ports"`
	// The firewall's default for HTTP routes that don't set their own
	// (no exclusions). Off on installs from before it; detect on new ones.
	Firewall Firewall `json:"firewall"`
	// Not stored: the body limit suggested for the gateway, from its CPUs
	// and memory; only in the API's answers, when they're known
	FirewallSuggestion *BodyLimitSuggestion `json:"firewall_suggestion,omitempty"`
	// How long the firewall's events are kept in Docktrine's database
	FirewallEvents EventRetention `json:"firewall_events"`

	// Proxies in front of the gateway (a CDN), as addresses and CIDRs:
	// only their X-Forwarded-For says who the visitor is, for rate limits,
	// address rules, the firewall's events and the backends. Empty: the
	// visitor is always the connection's address
	TrustedProxies []string `json:"trusted_proxies"`

	// Temporary bans of visitors who keep being refused; off by default
	Bans BanSettings `json:"bans"`

	// Not stored: an ACME directory to use instead of ACMECA's, and a PEM
	// file of roots to trust for it, as the docktrine-lb container sees it.
	// For tests against Pebble (DOCKTRINE_LB_ACME_DIRECTORY and
	// DOCKTRINE_LB_ACME_ROOTS).
	ACMEDirectory string `json:"-"`
	ACMERoots     string `json:"-"`
	// Not stored: when every ACME CA fails, issue a self-signed
	// certificate, so safe mode always serves something
	SelfSignedFallback bool `json:"-"`
	// Not stored: the secret sticky cookies are signed with, derived from
	// the secrets box's key
	StickyKey string `json:"-"`
	// Not stored: gateway ports something else holds ("tcp/5432", see
	// PortKey); their tcp and udp routes are left out of the render, so
	// the rest of the config still loads
	TakenPorts map[string]bool `json:"-"`
	// Not stored: count each HTTP route's traffic, when the gateway's
	// image can (a config with it is refused by one that can't)
	Traffic bool `json:"-"`
	// Not stored: the gateway's image can use backup backends
	// (TiersPolicy). Without it, routes render with their main ones only
	Tiers bool `json:"-"`
	// Not stored: the gateway's image has the firewall (docktrine_waf).
	// Without it, routes render with the firewall off
	WAF bool `json:"-"`
	// Not stored: the gateway's image has rate limits (docktrine_limit).
	// Without them, routes render without theirs
	RateLimits bool `json:"-"`
	// Not stored: the gateway's image has bans (docktrine_ban). Without
	// them, nobody is banned
	CanBan bool `json:"-"`
	// Not stored: the gateway's firewall takes exclusions of a range of
	// rules. Without it, Docktrine's own routes only get the single ones of ownExclusions
	RuleRanges bool `json:"-"`
	// Not stored: the virtual patch set to push, newer than the image's,
	// when its image takes one (docktrine_patches); nil keeps the image's.
	// Rendered only when a route has the firewall on.
	PatchSet *patches.Set `json:"-"`
	// Not stored: this install's local patches that are on, when its image
	// takes them. Rendered only when a route has the firewall on.
	LocalPatches []LocalPatch `json:"-"`
	// Not stored: official patches in their staged rollout, logged only,
	// when its image takes them. Rendered only when a route has the
	// firewall on.
	StagedPatches []string `json:"-"`
	// Not stored: the WireGuard network's CIDR while it's on, which
	// private routes are limited to; empty leaves them out of the render
	Network string `json:"-"`
}

// LocalPatch is a local patch as the gateway gets it.
type LocalPatch struct {
	patches.SetPatch
	// In its first days: logged, never refused
	Detect bool
}

// DefaultSettings are what a new install starts with: deploys stay on NPM
// until the migration starts.
func DefaultSettings() Settings {
	return Settings{
		Router:         RouterNPM,
		ACMECA:         ACMEProduction,
		UnknownHost:    UnknownHost404,
		NoSNIDefault:   NoSNIReject,
		Firewall:       Firewall{Mode: FirewallDetect},
		FirewallEvents: EventRetention{}.WithDefaults(),
		TrustedProxies: []string{},
		Bans:           BanSettings{}.WithDefaults(),
	}
}

// SideBySide reports whether NPM is behind the load balancer, so hostnames
// with no route fall through to it.
func (s Settings) SideBySide() bool { return s.NPMHTTPS != "" }

// Active reports whether the load balancer runs: deploys route through it,
// or NPM is behind it during the migration. Otherwise it's stopped, since
// it holds ports 80 and 443.
func (s Settings) Active() bool { return s.Router == RouterLB || s.SideBySide() }

// DNS providers built into the docktrine-lb image.
var DNSProviders = []string{"cloudflare"}

// What an instance's status column says.
const (
	// Running the config Docktrine wants (or the version it's pinned to)
	InstanceOK = "ok"
	// The admin API doesn't answer
	InstanceUnreachable = "unreachable"
	// Running, but refused the config Docktrine wants; it keeps the last
	// one it accepted
	InstanceRefused = "refused"
	// The container couldn't be created or started
	InstanceFailed = "failed"
)
