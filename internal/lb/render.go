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
// to have passed Validate; disabled and non-HTTP routes are left out.
func Render(routes []Route, certs []Certificate, s Settings) ([]byte, error) {
	var httpsRoutes, httpRoutes []any
	// Hostnames by the certificate they must be served with
	pinned := map[int64][]string{}
	var dnsSubjects []string

	for _, rule := range Rules(routes) {
		r := rule.Route
		cr, err := renderRule(rule)
		if err != nil {
			return nil, err
		}
		if r.TLS == TLSNone {
			httpRoutes = append(httpRoutes, cr)
			continue
		}
		httpsRoutes = append(httpsRoutes, cr)
		if id := CertificateID(r.TLS); id != 0 {
			if findCert(certs, id) == nil {
				return nil, fmt.Errorf("route %q: certificate %d doesn't exist", r.Name, id)
			}
			if !slices.Contains(pinned[id], rule.Hostname) {
				pinned[id] = append(pinned[id], rule.Hostname)
			}
		} else if IsWildcard(rule.Hostname) && s.DNSProvider != "" &&
			!coveredByLoaded(rule.Hostname, certs, s) && !slices.Contains(dnsSubjects, rule.Hostname) {
			dnsSubjects = append(dnsSubjects, rule.Hostname)
		}
	}

	protocols := []string{"h1", "h2"}
	if s.HTTP3 {
		protocols = append(protocols, "h3")
	}
	https := obj{
		"listen":       []string{":443"},
		"protocols":    protocols,
		"idle_timeout": duration(idleTimeout),
		"routes":       orEmpty(httpsRoutes),
	}
	if policies := connectionPolicies(pinned); policies != nil {
		https["tls_connection_policies"] = policies
	}
	// Plain HTTP: routes with TLS off, then the redirects to HTTPS that
	// Caddy appends for every other hostname (it answers ACME HTTP-01
	// challenges before any route).
	plain := obj{
		"listen":       []string{":80"},
		"protocols":    []string{"h1"},
		"idle_timeout": duration(idleTimeout),
		"routes":       orEmpty(httpRoutes),
	}

	tlsApp, err := renderTLS(certs, pinned, dnsSubjects, s)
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

func orEmpty(v []any) []any {
	if v == nil {
		return []any{}
	}
	return v
}

func duration(d time.Duration) string { return d.String() }

// renderRule makes one Caddy route of one hostname and path of a route.
func renderRule(rule Rule) (obj, error) {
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

	handlers, err := renderHandlers(r)
	if err != nil {
		return nil, fmt.Errorf("route %q: %w", r.Name, err)
	}
	return obj{
		"match":    []any{match},
		"handle":   []any{obj{"handler": "subroute", "routes": handlers}},
		"terminal": true,
	}, nil
}

// renderHandlers is the inside of a route: refusals first, then what
// changes the request and response, then the proxy or redirect.
func renderHandlers(r *Route) ([]any, error) {
	o := r.Options
	var out []any
	refuse := func(m obj, status int) {
		out = append(out, obj{
			"match":    []any{m},
			"handle":   []any{obj{"handler": "static_response", "status_code": status}},
			"terminal": true,
		})
	}
	if len(o.DenyIPs) > 0 {
		refuse(obj{"remote_ip": obj{"ranges": o.DenyIPs}}, 403)
	}
	if len(o.AllowIPs) > 0 {
		refuse(obj{"not": []any{obj{"remote_ip": obj{"ranges": o.AllowIPs}}}}, 403)
	}
	if o.WebSockets != nil && !*o.WebSockets {
		refuse(obj{"header": obj{"Upgrade": []string{"*"}}}, 400)
	}

	var handle []any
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

	if o.Compression == nil || *o.Compression {
		handle = append(handle, obj{
			"handler":   "encode",
			"encodings": obj{"gzip": obj{}, "zstd": obj{}},
			"prefer":    []string{"zstd", "gzip"},
			"match":     obj{"headers": obj{"Content-Type": compressTypes}},
		})
	}
	handle = append(handle, renderProxy(r))
	return append(out, obj{"handle": handle}), nil
}

func renderProxy(r *Route) obj {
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
	// any a visitor sent, since no proxy in front of it is trusted
	reqHeaders := obj{
		RouteHeader: []string{strconv.FormatInt(r.ID, 10)},
		"X-Real-Ip": []string{"{http.request.remote.host}"},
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
		"upstreams": upstreams,
		"headers":   obj{"request": obj{"set": reqHeaders}},
		"transport": transport,
		// Stream responses (logs, downloads, events) as they come
		"flush_interval": -1,
	}
	if len(upstreams) > 1 {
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
// certificate even when another loaded one covers them too.
func connectionPolicies(pinned map[int64][]string) []any {
	if len(pinned) == 0 {
		return nil
	}
	ids := sortedKeys(pinned)
	var policies []any
	for _, id := range ids {
		policies = append(policies, obj{
			"match":                 obj{"sni": pinned[id]},
			"certificate_selection": obj{"any_tag": []string{certTag(id)}},
		})
	}
	// Every other hostname: Caddy's usual choice
	return append(policies, obj{})
}

func sortedKeys[V any](m map[int64]V) []int64 {
	keys := make([]int64, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func renderTLS(certs []Certificate, pinned map[int64][]string, dnsSubjects []string, s Settings) (obj, error) {
	// Load the certificates routes name, and the default one
	load := map[int64]bool{}
	for id := range pinned {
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
				"key":         c.KeyPEM,
				"tags":        []string{certTag(id)},
			})
		}
		tlsApp["certificates"] = obj{"load_pem": pems}
	}

	var policies []any
	if len(dnsSubjects) > 0 {
		if s.DNSToken == "" {
			return nil, fmt.Errorf("dns provider %s has no token", s.DNSProvider)
		}
		iss := acmeIssuer(s, "")
		iss["challenges"] = obj{"dns": obj{"provider": obj{"name": s.DNSProvider, "api_token": s.DNSToken}}}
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
