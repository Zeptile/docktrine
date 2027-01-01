package lb

import (
	"bytes"
	"crypto"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ExpiryWarning is how close to its expiry a certificate raises an alert.
// Caddy renews ACME certificates with a third of their life left (30 days
// for a 90-day one), so one this close has failed to renew. Short-lived
// ACME certificates (6 days, and Let's Encrypt's shorter defaults to come)
// warn at a sixth of their life instead: half of Caddy's renewal window.
// Uploaded ones aren't renewed by anyone, so they always warn at 14 days.
const ExpiryWarning = 14 * 24 * time.Hour

// ParseCertificate checks an uploaded certificate and its key, and fills
// in its domains (from its names) and expiry. The chain may follow the
// leaf in certPEM.
func ParseCertificate(name, certPEM, keyPEM string) (*Certificate, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, fmt.Errorf("a certificate needs a name")
	}
	pair, err := tls.X509KeyPair([]byte(certPEM), []byte(keyPEM))
	if err != nil {
		return nil, fmt.Errorf("certificate and key: %w", err)
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return nil, fmt.Errorf("certificate: %w", err)
	}
	var domains []string
	for _, d := range leaf.DNSNames {
		d = strings.ToLower(d)
		if !slices.Contains(domains, d) {
			domains = append(domains, d)
		}
	}
	if len(domains) == 0 {
		return nil, fmt.Errorf("the certificate names no DNS names")
	}
	if time.Now().After(leaf.NotAfter) {
		return nil, fmt.Errorf("the certificate expired on %s", leaf.NotAfter.Format(time.DateOnly))
	}
	if _, ok := pair.PrivateKey.(crypto.Signer); !ok {
		return nil, fmt.Errorf("the key can't sign")
	}
	return &Certificate{
		Name:      name,
		Domains:   domains,
		CertPEM:   strings.TrimSpace(certPEM) + "\n",
		KeyPEM:    strings.TrimSpace(keyPEM) + "\n",
		ExpiresAt: leaf.NotAfter.UTC(),
	}, nil
}

// Placeholders stand in for secrets in a rendered config: Render writes
// them, Fill replaces them right before the config is loaded. The config
// history keeps them, so private keys and the DNS token stay encrypted in
// the database and never reach the API.
const (
	placeholderPrefix = "{docktrine.secret."
	dnsTokenSecret    = "dns_token"
	stickySecret      = "sticky"
	keySecretPrefix   = "key."
)

func placeholder(name string) string { return placeholderPrefix + name + "}" }

// keyPlaceholder stands in for certificate id's private key.
func keyPlaceholder(id int64) string {
	return placeholder(keySecretPrefix + strconv.FormatInt(id, 10))
}

var placeholderRE = regexp.MustCompile(`"\{docktrine\.secret\.([a-z0-9_.]+)\}"`)

// Fill puts the secrets a rendered config names in place of their
// placeholders: the config Caddy loads.
func Fill(config []byte, certs []Certificate, s Settings) ([]byte, error) {
	var missing []string
	out := placeholderRE.ReplaceAllFunc(config, func(m []byte) []byte {
		name := string(placeholderRE.FindSubmatch(m)[1])
		var v string
		switch {
		case name == dnsTokenSecret:
			v = s.DNSToken
		case name == stickySecret:
			v = s.StickyKey
		case strings.HasPrefix(name, keySecretPrefix):
			id, _ := strconv.ParseInt(strings.TrimPrefix(name, keySecretPrefix), 10, 64)
			if c := findCert(certs, id); c != nil {
				v = c.KeyPEM
			}
		}
		if v == "" {
			missing = append(missing, name)
			return m
		}
		enc, _ := json.Marshal(v)
		return enc
	})
	if len(missing) > 0 {
		return nil, fmt.Errorf("secrets missing from the config: %s", strings.Join(missing, ", "))
	}
	return out, nil
}

// HasSecrets reports whether a config still has placeholders in it.
func HasSecrets(config []byte) bool { return bytes.Contains(config, []byte(placeholderPrefix)) }

// cloudflareToken is the shape caddy-dns/cloudflare accepts: anything else
// makes Caddy refuse the whole config.
var cloudflareToken = regexp.MustCompile(`^[A-Za-z0-9_-]{35,50}$`)

// ValidateDNSToken checks a DNS provider's token when it's saved.
func ValidateDNSToken(provider, token string) error {
	if provider == "cloudflare" && !cloudflareToken.MatchString(token) {
		return fmt.Errorf("that doesn't look like a Cloudflare API token (35 to 50 letters, digits, - or _); make one with Zone.DNS edit permission")
	}
	return nil
}

// DefaultName is the name connections without SNI are given when
// nosni_default is default: the default certificate's first name, the
// uploaded one first, else the first DNS-01 wildcard. "" when there's no
// default certificate.
func DefaultName(certs []Certificate, s Settings) string {
	var domains []string
	if s.DefaultCertificateID != nil {
		if c := findCert(certs, *s.DefaultCertificateID); c != nil {
			domains = c.Domains
		}
	} else {
		domains = s.DNSWildcards
	}
	// certmagic looks the default name up exactly, without matching
	// wildcards, so it's the certificate's own name, wildcard or not
	if len(domains) > 0 {
		return domains[0]
	}
	return ""
}

// HasDefault reports whether the settings name a default certificate,
// uploaded or by DNS-01.
func (s Settings) HasDefault() bool {
	return s.DefaultCertificateID != nil || (s.DNSProvider != "" && len(s.DNSWildcards) > 0)
}

// CheckName is the name to ask for when checking which certificate a
// hostname gets: a wildcard's own name can't be sent as SNI.
func CheckName(hostname string) string {
	if IsWildcard(hostname) {
		return "docktrine-check" + hostname[1:]
	}
	return hostname
}

// ServedCertificate is what a hostname gets from the load balancer.
type ServedCertificate struct {
	Hostname string `json:"hostname"`
	// The gateway port it was checked on (443, or a tcp route's)
	Port      int       `json:"port,omitempty"`
	Issuer    string    `json:"issuer,omitempty"`
	Names     []string  `json:"names,omitempty"`
	NotBefore time.Time `json:"not_before"`
	NotAfter  time.Time `json:"not_after"`
	// The uploaded certificate it is, when it's one
	CertificateID *int64 `json:"certificate_id,omitempty"`
	// None yet: the hostname gets the self-signed certificate of hostnames
	// with no route, or a failed handshake
	Missing bool   `json:"missing,omitempty"`
	Error   string `json:"error,omitempty"`
	// When it was looked at
	CheckedAt time.Time `json:"checked_at"`
}

// Expiring reports whether the certificate is close enough to its expiry
// at now to raise an alert (see ExpiryWarning).
func (c ServedCertificate) Expiring(now time.Time) bool {
	if c.Missing || c.NotAfter.IsZero() {
		return false
	}
	warn := ExpiryWarning
	if life := c.NotAfter.Sub(c.NotBefore); c.CertificateID == nil && !c.NotBefore.IsZero() && life/6 < warn {
		warn = life / 6
	}
	return c.NotAfter.Sub(now) < warn
}

// Describe reads what a served leaf certificate is.
func Describe(hostname string, leaf *x509.Certificate, certs []Certificate, now time.Time) ServedCertificate {
	sc := ServedCertificate{
		Hostname:  hostname,
		Issuer:    leaf.Issuer.CommonName,
		Names:     leaf.DNSNames,
		NotBefore: leaf.NotBefore.UTC(),
		NotAfter:  leaf.NotAfter.UTC(),
		CheckedAt: now.UTC(),
	}
	if sc.Issuer == "" && len(leaf.Issuer.Organization) > 0 {
		sc.Issuer = leaf.Issuer.Organization[0]
	}
	if slices.Contains(leaf.DNSNames, UnknownHostName) || slices.Contains(leaf.DNSNames, oldUnknownHostName) {
		sc.Missing = true
	}
	for i := range certs {
		if certs[i].ExpiresAt.Equal(leaf.NotAfter.UTC()) && slices.Equal(certs[i].Domains, lower(leaf.DNSNames)) {
			id := certs[i].ID
			sc.CertificateID = &id
		}
	}
	return sc
}

func lower(names []string) []string {
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = strings.ToLower(n)
	}
	return out
}

// CertTarget is a hostname the load balancer ends TLS for, and where its
// certificate is checked.
type CertTarget struct {
	Hostname string
	// The gateway port: 443 for HTTP routes, a tcp route's listen port
	Port int
	// A Postgres route: the check sends an SSLRequest before TLS
	Postgres bool
	// When the route that serves it was last written
	Written time.Time
}

// CertTargets are the hostnames to check, HTTP routes' first (on 443, in
// precedence order), then those of enabled tcp routes that end TLS, on
// their own port. A hostname is checked once; tcp routes on a port in
// taken aren't loaded, so they're left out.
func CertTargets(routes []Route, taken map[string]bool) []CertTarget {
	var out []CertTarget
	seen := map[string]int{}
	add := func(t CertTarget) {
		if i, ok := seen[t.Hostname]; ok {
			if t.Written.After(out[i].Written) {
				out[i].Written = t.Written
			}
			return
		}
		seen[t.Hostname] = len(out)
		out = append(out, t)
	}
	for _, rule := range Rules(routes) {
		if rule.Route.TLS != TLSNone {
			add(CertTarget{Hostname: rule.Hostname, Port: 443, Written: rule.Route.UpdatedAt})
		}
	}
	for i := range routes {
		r := &routes[i]
		if !r.Enabled || !r.Terminates() || taken[PortKey(r.Kind, r.ListenPort)] {
			continue
		}
		for _, h := range r.Hostnames {
			add(CertTarget{Hostname: h, Port: r.ListenPort, Postgres: r.Options.StartTLS == StartTLSPostgres, Written: r.UpdatedAt})
		}
	}
	return out
}

// Redact puts placeholders back in place of the secrets in a config Caddy
// runs, so it can be kept in the history like a rendered one.
func Redact(config []byte, certs []Certificate, s Settings) ([]byte, error) {
	secrets := map[string]string{}
	if s.DNSToken != "" {
		secrets[s.DNSToken] = placeholder(dnsTokenSecret)
	}
	if s.StickyKey != "" {
		secrets[s.StickyKey] = placeholder(stickySecret)
	}
	for _, c := range certs {
		if c.KeyPEM != "" {
			secrets[c.KeyPEM] = keyPlaceholder(c.ID)
		}
	}
	if len(secrets) == 0 {
		return config, nil
	}
	var v any
	if err := json.Unmarshal(config, &v); err != nil {
		return nil, err
	}
	var walk func(any) any
	walk = func(v any) any {
		switch t := v.(type) {
		case map[string]any:
			for k, x := range t {
				t[k] = walk(x)
			}
		case []any:
			for i, x := range t {
				t[i] = walk(x)
			}
		case string:
			if p, ok := secrets[t]; ok {
				return p
			}
		}
		return v
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(walk(v)); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
