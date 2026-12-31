package lb

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// AdminSocket is where Caddy's admin API listens in the docktrine-lb
// container, shared with the docktrine container through a volume.
const AdminSocket = "/run/docktrine-lb/admin.sock"

// Names of the HTTP servers in the rendered config.
const (
	ServerHTTPS = "https"
	ServerHTTP  = "http"
)

// UnknownHostName is the name of the self-signed certificate hostnames
// with no route get when unknown_host is 404: it says nothing about the
// gateway.
//
// It doesn't name Docktrine: scanners collect certificates' names.
const UnknownHostName = "unknown.invalid"

// oldUnknownHostName is its name up to v0.5.4, which the load balancer still
// serves until it has its first config after an upgrade.
const oldUnknownHostName = "unknown.docktrine.invalid"

// UnknownHostBodies are the pages they get, one at random for each request.
// They say nothing about what runs here: anyone who scans the address sees
// them.
var UnknownHostBodies = []string{
	"You've reached the middle of nowhere. Population: you.\n",
	"Nothing to see here. Literally.\n",
	"You weren't supposed to find this. Luckily, there's nothing to find.\n",
	"This page is on a break. It never started.\n",
	"Congratulations, you've found nothing. Few look this hard.\n",
}

// RouteHeader is set on every proxied request, so a backend (and anyone
// reading its logs) can tell which route sent it.
const RouteHeader = "X-Docktrine-Route"

// Defaults for every HTTP route.
const (
	defaultResponseTimeout = 60 * time.Second
	idleTimeout            = 5 * time.Minute
	// 6 months, like NPM's HSTS toggle
	hstsValue = "max-age=15552000"
)

// ACME directories.
const (
	letsEncryptStaging = "https://acme-staging-v02.api.letsencrypt.org/directory"
	zeroSSL            = "https://acme.zerossl.com/v2/DV90"
)

// Content types compressed with gzip and zstd.
var compressTypes = []string{
	"text/*",
	"application/json*",
	"application/javascript*",
	"application/xml*",
	"application/xhtml+xml*",
	"application/rss+xml*",
	"application/atom+xml*",
	"application/wasm*",
	"image/svg+xml*",
}

type obj = map[string]any

// Render turns routes into a Caddy JSON config. It's a pure function: the
// same routes, certificates and settings always give the same bytes, so the
// config's hash says whether an instance is up to date. Routes are expected
// to have passed Validate; disabled routes are left out. tcp and udp routes
// add a layer4 app, which a config without them doesn't have.
// Private keys and the DNS token are placeholders: Fill puts them in.
func Render(routes []Route, certs []Certificate, s Settings) ([]byte, error) {
	var httpsRoutes, httpRoutes []any
	// Hostnames by the certificate they must be served with
	pinned := map[int64][]string{}
	var dnsSubjects []string
	// Hostnames Caddy's HTTPS server answers; with NPM behind, every other
	// TLS connection passes to it
	var tlsHosts []string
	// Hostnames a default certificate covers: Caddy gets none of their own
	var skip []string

	routes = withTiers(routes, s.Tiers)
	for _, rule := range Rules(routes) {
		r := rule.Route
		cr, err := renderRule(rule, s)
		if err != nil {
			return nil, err
		}
		if r.TLS == TLSNone {
			httpRoutes = append(httpRoutes, cr)
			continue
		}
		httpsRoutes = append(httpsRoutes, cr)
		if !slices.Contains(tlsHosts, rule.Hostname) {
			tlsHosts = append(tlsHosts, rule.Hostname)
		}
		if id := CertificateID(r.TLS); id != 0 {
			if findCert(certs, id) == nil {
				return nil, fmt.Errorf("route %q: certificate %d doesn't exist", r.Name, id)
			}
			if !slices.Contains(pinned[id], rule.Hostname) {
				pinned[id] = append(pinned[id], rule.Hostname)
			}
		} else if coveredByDefault(rule.Hostname, certs, s) {
			if !slices.Contains(skip, rule.Hostname) {
				skip = append(skip, rule.Hostname)
			}
		} else if (IsWildcard(rule.Hostname) || r.IsPrivateHTTP()) && s.DNSProvider != "" && !slices.Contains(dnsSubjects, rule.Hostname) {
			// Private hostnames too: DNS-01 needs no public address record
			dnsSubjects = append(dnsSubjects, rule.Hostname)
		}
		if r.IsPrivateHTTP() {
			// Outsiders on port 80 get what an unknown hostname gets, not
			// the redirect to HTTPS Caddy adds for the names it serves
			httpRoutes = append(httpRoutes, privateRefusal(rule, s))
		}
	}
	l4, err := renderL4(routes, certs, s)
	if err != nil {
		return nil, err
	}
	for _, w := range l4.dnsSubjects {
		if !slices.Contains(dnsSubjects, w) {
			dnsSubjects = append(dnsSubjects, w)
		}
	}
	// The DNS-01 default certificate, whether a route names it or not
	if s.DNSProvider != "" {
		for _, w := range s.DNSWildcards {
			if !slices.Contains(dnsSubjects, w) {
				dnsSubjects = append(dnsSubjects, w)
			}
		}
	}

	protocols := []string{"h1", "h2"}
	// HTTP/3 skips the SNI fall-through (it's UDP), so it stays off while
	// NPM is behind
	if s.HTTP3 && !s.SideBySide() {
		protocols = append(protocols, "h3")
	}
	// A hostname with no route, or a Host header no route matches on a
	// connection that got through: last, after every route
	httpsRoutes = append(httpsRoutes, unknownHostRoute(s))
	https := obj{
		"listen":       []string{":443"},
		"protocols":    protocols,
		"idle_timeout": duration(idleTimeout),
		"routes":       httpsRoutes,
	}
	// tcp routes on 443 see the connection first, then NPM while it's
	// behind, then Caddy's TLS
	if s.SideBySide() {
		https["listener_wrappers"] = []any{fallThrough(l4.on443, tlsHosts, s.NPMHTTPS), obj{"wrapper": "tls"}}
	} else if len(l4.on443) > 0 {
		https["listener_wrappers"] = []any{obj{"wrapper": "layer4", "routes": l4.on443}, obj{"wrapper": "tls"}}
	}
	if policies := connectionPolicies(pinned, certs, s); policies != nil {
		https["tls_connection_policies"] = policies
	}
	if len(skip) > 0 {
		https["automatic_https"] = obj{"skip_certificates": skip}
	}
	// Plain HTTP: routes with TLS off, then the redirects to HTTPS that
	// Caddy inserts for every other hostname it serves (after the last
	// route with a host, so before the catch-all), then the catch-all:
	// NPM while it's behind, else unknown_host. Caddy answers ACME HTTP-01
	// challenges before any route, but only its own: NPM's reach NPM.
	httpRoutes = append(httpRoutes, plainCatchAll(s))
	plain := obj{
		"listen":       []string{":80"},
		"protocols":    []string{"h1"},
		"idle_timeout": duration(idleTimeout),
		"routes":       httpRoutes,
	}

	trustProxies(https, s)
	trustProxies(plain, s)

	tlsApp, err := renderTLS(certs, pinned, l4, dnsSubjects, s)
	if err != nil {
		return nil, err
	}
	apps := obj{
		"http": obj{
			"http_port":  80,
			"https_port": 443,
			"servers":    obj{ServerHTTPS: https, ServerHTTP: plain},
		},
	}
	if tlsApp != nil {
		apps["tls"] = tlsApp
	}
	if len(l4.servers) > 0 {
		apps["layer4"] = obj{"servers": l4.servers}
	}
	// A newer virtual patch set than the image's, for the routes with the
	// firewall on: none, none, so the config stays as it was without it
	if (s.PatchSet != nil || len(s.LocalPatches) > 0 || len(s.StagedPatches) > 0) && hasHandler(apps["http"], WAFHandler) {
		apps[PatchSetApp] = renderPatchSet(s.PatchSet, s.LocalPatches, s.StagedPatches)
	}
	if selfSigned(s) {
		// Caddy's own CA signs the certificate for hostnames with no
		// route; it stays inside the container
		apps["pki"] = obj{"certificate_authorities": obj{"local": obj{"install_trust": false}}}
	}
	config := obj{
		// Explicit, though the image's CADDY_ADMIN says the same: the admin
		// API must never reach TCP
		"admin": obj{"listen": "unix/" + AdminSocket + "|0600"},
		"apps":  apps,
	}

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(config); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// fallThrough is the SNI fall-through to NPM, a layer-4 listener wrapper
// in front of Caddy's TLS: a TLS connection for a hostname Caddy serves
// goes on to it, and anything else (another hostname, no SNI, not TLS)
// passes to NPM still encrypted, so NPM keeps its certificates.
func fallThrough(first []any, tlsHosts []string, npm string) obj {
	route := obj{"handle": []any{obj{
		"handler":   "proxy",
		"upstreams": []any{obj{"dial": []string{npm}}},
	}}}
	if len(tlsHosts) > 0 {
		route["match"] = []any{obj{"not": []any{obj{"tls": obj{"sni": tlsHosts}}}}}
	}
	return obj{"wrapper": "layer4", "routes": append(slices.Clone(first), route)}
}

// unknownHostRoute answers a hostname with no route: a plain 404 page,
// or a closed connection with unknown_host reject.
func unknownHostRoute(s Settings) obj {
	if s.UnknownHost == UnknownHostReject {
		return obj{"handle": []any{obj{"handler": "static_response", "abort": true}}}
	}
	// The request's ID is random: its first digit picks the page
	const digits = "0123456789abcdef"
	n := len(UnknownHostBodies)
	pages := []any{}
	for i, body := range UnknownHostBodies {
		pages = append(pages, obj{
			"input_regexp": "^[" + digits[i*len(digits)/n:(i+1)*len(digits)/n] + "]",
			"outputs":      []string{body},
		})
	}
	return obj{"handle": []any{
		obj{
			"handler":      "map",
			"source":       "{http.request.uuid}",
			"destinations": []string{"{unknown_host_page}"},
			"mappings":     pages,
			"defaults":     []string{UnknownHostBodies[0]},
		},
		obj{
			"handler":     "static_response",
			"status_code": 404,
			"headers":     obj{"Content-Type": []string{"text/plain; charset=utf-8"}},
			"body":        "{unknown_host_page}",
		},
	}}
}

// plainCatchAll is what port 80 answers for a hostname with no route:
// NPM while it's behind, else unknown_host.
func plainCatchAll(s Settings) obj {
	if s.SideBySide() {
		return obj{"handle": []any{obj{
			"handler":        "reverse_proxy",
			"upstreams":      []any{obj{"dial": s.NPMHTTP}},
			"flush_interval": -1,
		}}}
	}
	return unknownHostRoute(s)
}

// privateRefusal answers a private hostname on port 80 to everyone its
// matcher doesn't let in, as if it had no route. Routes with TLS only: one
// with TLS off has its matcher on port 80 itself, as on 443.
func privateRefusal(rule Rule, s Settings) obj {
	match := obj{
		"host": []string{rule.Hostname},
		"not":  []any{obj{PrivateMatcher: obj{"route": strconv.FormatInt(rule.Route.ID, 10)}}},
	}
	if p := rule.PathPrefix; p != "" {
		match["path"] = []string{p, p + "/*"}
	}
	out := plainCatchAll(s)
	out["match"] = []any{match}
	out["terminal"] = true
	return out
}

// selfSigned reports whether the config needs the self-signed certificate
// for hostnames with no route (unknown_host 404) or connections without
// SNI (nosni_default default, when there's no default certificate). With
// NPM behind, neither reaches Caddy.
func selfSigned(s Settings) bool {
	return !s.SideBySide() && (s.UnknownHost == UnknownHost404 || (s.NoSNIDefault == NoSNIDefault && !s.HasDefault()))
}

func duration(d time.Duration) string { return d.String() }

// renderRule makes one Caddy route of one hostname and path of a route,
// with traffic counted around everything it does (when s.Traffic).
func renderRule(rule Rule, s Settings) (obj, error) {
	r := rule.Route
	match := obj{"host": []string{rule.Hostname}}
	if p := rule.PathPrefix; p != "" {
		match["path"] = []string{p, p + "/*"}
	}
	if len(r.Match.Methods) > 0 {
		match["method"] = r.Match.Methods
	}
	if len(r.Match.Headers) > 0 {
		headers := obj{}
		for k, v := range r.Match.Headers {
			if len(v) == 0 {
				// Caddy: any value, as long as the header is there
				v = []string{"*"}
			}
			headers[k] = v
		}
		match["header"] = headers
	}
	if r.IsPrivateHTTP() {
		match[PrivateMatcher] = obj{"route": strconv.FormatInt(r.ID, 10)}
	}

	handlers, err := renderHandlers(r, s)
	if err != nil {
		return nil, fmt.Errorf("route %q: %w", r.Name, err)
	}
	handle := []any{obj{"handler": "subroute", "routes": handlers}}
	if s.Traffic {
		handle = slices.Insert(handle, 0, any(obj{"handler": TrafficHandler, "route": strconv.FormatInt(r.ID, 10)}))
	}
	return obj{
		"match":    []any{match},
		"handle":   handle,
		"terminal": true,
	}, nil
}

// renderHandlers is the inside of a route: refusals and rate limits first, then what
// changes the request and response, then the firewall (when the gateway's
// image has it) and the proxy, or the redirect.
func renderHandlers(r *Route, s Settings) ([]any, error) {
	o := r.Options
	var out []any
	// The banned get nothing, not even the other refusals
	if ban := renderBan(r, s); ban != nil {
		out = append(out, obj{"handle": []any{ban}})
	}
	refuse := func(m obj, status int) {
		out = append(out, obj{
			"match":    []any{m},
			"handle":   []any{obj{"handler": "static_response", "status_code": status}},
			"terminal": true,
		})
	}
	// The visitor's address: with proxies to trust, from their header
	from := "remote_ip"
	if len(s.TrustedProxies) > 0 {
		from = "client_ip"
	}
	if len(o.DenyIPs) > 0 {
		refuse(obj{from: obj{"ranges": o.DenyIPs}}, 403)
	}
	if len(o.AllowIPs) > 0 {
		refuse(obj{"not": []any{obj{from: obj{"ranges": o.AllowIPs}}}}, 403)
	}
	if o.WebSockets != nil && !*o.WebSockets {
		refuse(obj{"header": obj{"Upgrade": []string{"*"}}}, 400)
	}

	var handle []any
	// Before basic auth, whose passwords they protect too
	if s.RateLimits {
		if limits := renderRateLimits(r); limits != nil {
			handle = append(handle, limits)
		}
	}
	if len(o.BasicAuth) > 0 {
		var accounts []any
		for _, u := range o.BasicAuth {
			accounts = append(accounts, obj{"username": u.Username, "password": u.PasswordHash})
		}
		handle = append(handle, obj{
			"handler": "authentication",
			"providers": obj{"http_basic": obj{
				"accounts": accounts,
				"hash":     obj{"algorithm": "bcrypt"},
				"realm":    "restricted",
			}},
		})
	}
	if o.MaxBodySize > 0 {
		handle = append(handle, obj{"handler": "request_body", "max_size": o.MaxBodySize})
	}

	respHeaders := obj{}
	if r.TLS != TLSNone && (o.HSTS == nil || *o.HSTS) {
		respHeaders["Strict-Transport-Security"] = []string{hstsValue}
	}
	for k, v := range o.ResponseHeaders {
		respHeaders[k] = []string{v}
	}
	if len(respHeaders) > 0 {
		// Deferred, so they replace what the backend sent instead of
		// being sent alongside it
		handle = append(handle, obj{
			"handler":  "headers",
			"response": obj{"set": respHeaders, "deferred": true},
		})
	}

	if rd := o.Redirect; rd != nil {
		code := rd.Code
		if code == 0 {
			code = 302
		}
		to := rd.To
		if rd.KeepPath {
			to = strings.TrimRight(to, "/") + "{http.request.uri}"
		}
		handle = append(handle, obj{
			"handler":     "static_response",
			"status_code": code,
			"headers":     obj{"Location": []string{to}},
		})
		return append(out, obj{"handle": handle}), nil
	}

	// After basic auth and max_body_size: what they refuse isn't
	// inspected, and the firewall reads no more than max_body_size allows
	if s.WAF {
		if waf := renderWAF(r, s.Firewall, s.RuleRanges); waf != nil {
			handle = append(handle, waf)
		}
	}
	if o.Compression == nil || *o.Compression {
		handle = append(handle, obj{
			"handler":   "encode",
			"encodings": obj{"gzip": obj{}, "zstd": obj{}},
			"prefer":    []string{"zstd", "gzip"},
			"match":     obj{"headers": obj{"Content-Type": compressTypes}},
		})
	}
	handle = append(handle, renderProxy(r, s))
	return append(out, obj{"handle": handle}), nil
}

func renderProxy(r *Route, s Settings) obj {
	o := r.Options
	var upstreams []any
	weighted := false
	var weights []int
	for _, b := range r.Backends {
		upstreams = append(upstreams, obj{"dial": b.Address})
		w := b.Weight
		if w == 0 {
			w = 1
		}
		weights = append(weights, w)
		if w != 1 {
			weighted = true
		}
	}

	// Caddy sets X-Forwarded-For, -Proto and -Host itself, and replaces
	// any a visitor sent, unless it's one of the trusted proxies
	visitor := "{http.request.remote.host}"
	if len(s.TrustedProxies) > 0 {
		visitor = "{http.vars.client_ip}"
	}
	reqHeaders := obj{
		RouteHeader: []string{strconv.FormatInt(r.ID, 10)},
		"X-Real-Ip": []string{visitor},
	}
	for k, v := range o.RequestHeaders {
		reqHeaders[k] = []string{v}
	}

	timeout := time.Duration(o.ResponseTimeout)
	if timeout == 0 {
		timeout = defaultResponseTimeout
	}
	transport := obj{
		"protocol":                "http",
		"response_header_timeout": duration(timeout),
	}
	if o.H2C {
		transport["versions"] = []string{"h2c", "2"}
	}

	proxy := obj{
		"handler":   "reverse_proxy",
		"headers":   obj{"request": obj{"set": reqHeaders}},
		"transport": transport,
		// Stream responses (logs, downloads, events) as they come
		"flush_interval": -1,
	}
	if r.Dynamic {
		// The module offers healthy backends, weights applied by sampling,
		// and max_requests with each; it runs the active checks
		src := obj{"source": DynamicSource, "route": strconv.FormatInt(r.ID, 10)}
		if o.Sticky != "" {
			src["all_backends"] = true
		}
		proxy["dynamic_upstreams"] = src
		httpBalancing(proxy, o, nil, false, false)
		return proxy
	}
	proxy["upstreams"] = upstreams
	if r.Balancing() {
		if o.MaxRequests > 0 {
			for _, u := range upstreams {
				u.(obj)["max_requests"] = o.MaxRequests
			}
		}
		httpBalancing(proxy, o, weights, weighted, true)
		balancing := proxy["load_balancing"].(obj)
		balancing["selection_policy"] = tiered(r, balancing["selection_policy"])
	} else if len(upstreams) > 1 {
		policy := obj{"policy": "round_robin"}
		if weighted {
			policy = obj{"policy": "weighted_round_robin", "weights": weights}
		}
		proxy["load_balancing"] = obj{"selection_policy": policy}
	}
	return proxy
}

func certTag(id int64) string { return "docktrine-cert-" + strconv.FormatInt(id, 10) }

// connectionPolicies makes hostnames on certificate:<id> use that
// certificate even when another loaded one covers them too, and gives
// hostnames with no route and connections without SNI their certificate,
// or none.
func connectionPolicies(pinned map[int64][]string, certs []Certificate, s Settings) []any {
	last := obj{}
	var policies []any
	if !s.SideBySide() {
		if s.NoSNIDefault == NoSNIDefault {
			last["default_sni"] = UnknownHostName
			if name := DefaultName(certs, s); name != "" {
				last["default_sni"] = name
			}
		} else if s.UnknownHost == UnknownHost404 || s.HasDefault() {
			// The fallback, or a default certificate, would answer them
			policies = append(policies, obj{"match": obj{"sni": []string{""}}, "drop": true})
		}
		if s.UnknownHost == UnknownHost404 {
			last["fallback_sni"] = UnknownHostName
		}
	}
	if len(pinned) == 0 && len(last) == 0 {
		return nil
	}
	ids := sortedKeys(pinned)
	for _, id := range ids {
		policies = append(policies, obj{
			"match":                 obj{"sni": pinned[id]},
			"certificate_selection": obj{"any_tag": []string{certTag(id)}},
		})
	}
	// Every other hostname: Caddy's usual choice
	return append(policies, last)
}

func sortedKeys[V any](m map[int64]V) []int64 {
	keys := make([]int64, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func renderTLS(certs []Certificate, pinned map[int64][]string, l4 *l4Rendered, dnsSubjects []string, s Settings) (obj, error) {
	// Load the certificates routes name, and the default one
	load := map[int64]bool{}
	for id := range pinned {
		load[id] = true
	}
	for _, id := range l4.load {
		load[id] = true
	}
	if s.DefaultCertificateID != nil {
		if findCert(certs, *s.DefaultCertificateID) == nil {
			return nil, fmt.Errorf("the default certificate %d doesn't exist", *s.DefaultCertificateID)
		}
		load[*s.DefaultCertificateID] = true
	}
	tlsApp := obj{}
	if len(load) > 0 {
		var pems []any
		for _, id := range sortedKeys(load) {
			c := findCert(certs, id)
			pems = append(pems, obj{
				"certificate": c.CertPEM,
				"key":         keyPlaceholder(id),
				"tags":        []string{certTag(id)},
			})
		}
		tlsApp["certificates"] = obj{"load_pem": pems}
	}

	var policies []any
	if selfSigned(s) {
		tlsApp["certificates"] = mergeObj(tlsApp["certificates"], obj{"automate": []string{UnknownHostName}})
		policies = append(policies, obj{"subjects": []string{UnknownHostName}, "issuers": []any{obj{"module": "internal"}}})
	}
	if len(s.DNSWildcards) > 0 && s.DNSProvider != "" {
		tlsApp["certificates"] = mergeObj(tlsApp["certificates"], obj{"automate": automate(tlsApp["certificates"], s.DNSWildcards)})
	}
	// Names only tcp routes end TLS for: no HTTP route makes Caddy manage
	// them
	if len(l4.automate) > 0 {
		tlsApp["certificates"] = mergeObj(tlsApp["certificates"], obj{"automate": automate(tlsApp["certificates"], l4.automate)})
	}
	if len(dnsSubjects) > 0 {
		if s.DNSToken == "" && !s.DNSTokenSet {
			return nil, fmt.Errorf("dns provider %s has no token", s.DNSProvider)
		}
		iss := acmeIssuer(s, "")
		iss["challenges"] = obj{"dns": obj{"provider": obj{"name": s.DNSProvider, "api_token": placeholder(dnsTokenSecret)}}}
		policies = append(policies, obj{"subjects": dnsSubjects, "issuers": []any{iss}})
	}
	// The default policy, for every other name Caddy manages
	issuers := []any{}
	if s.ACMEDirectory != "" {
		issuers = append(issuers, acmeIssuer(s, s.ACMEDirectory))
	} else if s.ACMECA == ACMEStaging {
		issuers = append(issuers, acmeIssuer(s, letsEncryptStaging))
	} else {
		issuers = append(issuers, acmeIssuer(s, ""))
		// ZeroSSL as the fallback; Caddy gets its account credentials with
		// the email, so it needs one
		if s.ACMEEmail != "" {
			issuers = append(issuers, acmeIssuer(s, zeroSSL))
		}
	}
	if s.SelfSignedFallback {
		issuers = append(issuers, obj{"module": "internal"})
	}
	policies = append(policies, obj{"issuers": issuers})
	tlsApp["automation"] = obj{"policies": policies}
	return tlsApp, nil
}

// automate adds names to a certificates object's automate list.
func automate(certificates any, names []string) []string {
	var out []string
	if m, ok := certificates.(obj); ok {
		out, _ = m["automate"].([]string)
	}
	out = slices.Clone(out)
	for _, n := range names {
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

func mergeObj(a any, b obj) obj {
	out := obj{}
	if m, ok := a.(obj); ok {
		for k, v := range m {
			out[k] = v
		}
	}
	for k, v := range b {
		out[k] = v
	}
	return out
}

func acmeIssuer(s Settings, ca string) obj {
	iss := obj{"module": "acme"}
	if ca == "" && s.ACMEDirectory != "" {
		ca = s.ACMEDirectory
	} else if ca == "" && s.ACMECA == ACMEStaging {
		ca = letsEncryptStaging
	}
	if s.ACMERoots != "" && ca == s.ACMEDirectory {
		iss["trusted_roots_pem_files"] = []string{s.ACMERoots}
	}
	if ca != "" {
		iss["ca"] = ca
	}
	if s.ACMEEmail != "" {
		iss["email"] = s.ACMEEmail
	}
	return iss
}
