package lb

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/lb/patches"
)

var update = flag.Bool("update", false, "rewrite the golden files in testdata")

// bcrypt of "secret"
const secretHash = "$2a$14$IDXbrl04lsuUhV3ECJgcIOvudGIdFuryc.fDtSW2pUskcxidBUOI2"

func readTestdata(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func testCerts(t *testing.T) []Certificate {
	return []Certificate{
		{ID: 1, Name: "dev wildcard", Domains: []string{"*.dev.example.com"},
			CertPEM: readTestdata(t, "dev-cert.pem"), KeyPEM: readTestdata(t, "dev-key.pem")},
		{ID: 2, Name: "nas", Domains: []string{"nas.lab.example.com"},
			CertPEM: readTestdata(t, "nas-cert.pem"), KeyPEM: readTestdata(t, "nas-key.pem")},
	}
}

// fullRoutes has one of everything. Backends are names the integration
// test gives its whoami containers.
func fullRoutes() []Route {
	env := int64(4)
	route := func(id int64, name, backend string, hosts ...string) Route {
		r := httpRoute(id, name, hosts...)
		r.Backends = []Backend{{Address: backend}}
		return r
	}
	system := route(1, "docktrine", "docktrine:3000", "docktrine.example.com")
	system.Source = SourceSystem

	notes := route(2, "notes", "app:80", "notes.dev.example.com")
	notes.Source, notes.EnvironmentID = SourceGenerated, &env

	api := route(3, "notes api", "app:80", "notes.dev.example.com")
	api.Match.PathPrefixes = []string{"/api"}
	api.Options.RequestHeaders = map[string]string{"X-Api": "1"}
	api.Options.ResponseHeaders = map[string]string{"Cache-Control": "no-store"}
	api.Options.ResponseTimeout = Duration(300e9)

	nas := route(4, "nas", "nas:80", "nas.lab.example.com")
	nas.TLS = "certificate:2"
	nas.Options.BasicAuth = []BasicAuthUser{{Username: "me", PasswordHash: secretHash}}
	nas.Options.MaxBodySize = 1 << 20
	nas.Options.AllowIPs = []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"}

	blocked := route(5, "blocked", "app:80", "blocked.dev.example.com")
	blocked.Options.DenyIPs = []string{"0.0.0.0/0", "::/0"}

	old := httpRoute(6, "old site", "old.example.com")
	old.TLS = TLSNone
	old.Backends = nil
	old.Options.Redirect = &Redirect{To: "https://new.example.com/", KeepPath: true, Code: 301}

	plain := route(7, "plain", "app:80", "plain.example.com")
	plain.TLS = TLSNone
	plain.Backends = []Backend{{Address: "app:80", Weight: 3}, {Address: "nas:80"}}

	wild := route(8, "dev wildcard", "nas:80", "*.dev.example.com")
	wild.Source = SourceImported

	grpc := route(9, "grpc", "app:80", "grpc.dev.example.com")
	grpc.Options.H2C = true
	grpc.Options.WebSockets = ptr(false)
	grpc.Options.HSTS = ptr(false)
	grpc.Options.Compression = ptr(false)
	grpc.Match = Match{Methods: []string{"POST"}, Headers: map[string][]string{"Content-Type": {"application/grpc"}, "Te": nil}}

	off := route(10, "off", "app:80", "off.example.com")
	off.Enabled = false

	// Out of order on purpose
	return []Route{off, grpc, wild, plain, old, blocked, nas, api, notes, system}
}

func TestRender(t *testing.T) {
	certs := testCerts(t)
	staging := DefaultSettings()
	staging.ACMECA = ACMEStaging
	staging.ACMEEmail = "ops@example.com"
	staging.DefaultCertificateID = ptr(int64(1))
	// As on a gateway; the others are what an image that can't count gets
	staging.Traffic = true

	production := DefaultSettings()
	production.ACMEEmail = "ops@example.com"

	dns := DefaultSettings()
	dns.ACMECA = ACMEStaging
	dns.DNSProvider, dns.DNSToken = "cloudflare", testDNSToken
	dns.HTTP3 = true
	wild := httpRoute(1, "lab", "*.lab.example.com", "lab.example.com")
	wild.Backends = []Backend{{Address: "nas:80"}}

	// NPM behind: HTTP/3 stays off even when asked for
	sideBySide := staging
	sideBySide.NPMHTTP, sideBySide.NPMHTTPS = "127.0.0.1:8080", "127.0.0.1:8443"
	sideBySide.HTTP3 = true

	reject := production
	reject.UnknownHost = UnknownHostReject
	noSNI := production
	noSNI.NoSNIDefault = NoSNIDefault
	rejectNoSNI := reject
	rejectNoSNI.NoSNIDefault = NoSNIDefault

	// An uploaded default certificate for connections without SNI
	defaultCert := reject
	defaultCert.NoSNIDefault = NoSNIDefault
	defaultCert.DefaultCertificateID = ptr(int64(1))
	// A DNS-01 wildcard as the default certificate: covered hostnames get
	// no certificate of their own
	defaultDNS := production
	defaultDNS.NoSNIDefault = NoSNIDefault
	defaultDNS.DNSProvider, defaultDNS.DNSToken = "cloudflare", testDNSToken
	defaultDNS.DNSWildcards = []string{"*.apps.example.com"}
	covered := httpRoute(1, "shop", "shop.apps.example.com", "shop.example.com")

	// Private hostnames: the matcher on the route, port 80 refusing
	// outsiders; over HTTP-01, or DNS-01 with a provider
	private := privateHTTPRoute(7, "admin.example.com")
	public := httpRoute(8, "shop", "shop.example.com")
	public.Backends = []Backend{{Address: "shop:80"}}

	for _, c := range []struct {
		name     string
		routes   []Route
		settings Settings
	}{
		{"empty", nil, production},
		{"full", fullRoutes(), staging},
		{"dns", []Route{wild}, dns},
		{"private-http01", []Route{private, public}, production},
		{"private-dns01", []Route{private, public}, dns},
		{"side-by-side", fullRoutes(), sideBySide},
		{"side-by-side-empty", nil, sideBySide},
		{"reject", nil, reject},
		{"nosni-default", nil, noSNI},
		{"reject-nosni-default", nil, rejectNoSNI},
		{"default-cert", nil, defaultCert},
		{"default-dns", []Route{covered}, defaultDNS},
		{"l4", l4Routes(), staging},
		{"l4-side-by-side", l4Routes(), sideBySide},
		// Every proxied HTTP route but Docktrine's own (and the redirect)
		{"firewall-detect", fullRoutes(), withFirewall(staging, Firewall{Mode: FirewallDetect})},
		{"firewall-block", firewallRoutes(), withFirewall(staging, Firewall{Mode: FirewallBlock, Paranoia: 2,
			BodyLimit: 32 << 10, OverLimit: &OverLimit{Uploads: OverLimitRefuse}})},
	} {
		t.Run(c.name, func(t *testing.T) {
			for i := range c.routes {
				if c.routes[i].Enabled {
					if err := Validate(&c.routes[i]); err != nil {
						t.Fatalf("route %q: %v", c.routes[i].Name, err)
					}
					if err := ValidateTLS(c.routes[i], certs, c.settings); err != nil {
						t.Fatalf("route %q: %v", c.routes[i].Name, err)
					}
				}
			}
			got, err := Render(c.routes, certs, c.settings)
			if err != nil {
				t.Fatal(err)
			}
			if !json.Valid(got) {
				t.Fatal("not valid JSON")
			}
			again, _ := Render(c.routes, certs, c.settings)
			if !bytes.Equal(got, again) {
				t.Fatal("Render isn't deterministic")
			}
			golden := filepath.Join("testdata", c.name+".golden.json")
			if *update {
				if err := os.WriteFile(golden, got, 0644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(golden)
			if err != nil {
				t.Fatalf("%v (run go test ./internal/lb -run TestRender -update)", err)
			}
			if !bytes.Equal(got, want) {
				t.Errorf("config differs from %s; if the change is meant, run with -update and review the diff", golden)
			}
		})
	}
}

func withFirewall(s Settings, f Firewall) Settings {
	s.WAF, s.Firewall = true, f
	return s
}

// firewallRoutes set their own firewall over a block default.
func firewallRoutes() []Route {
	route := func(id int64, name, host string, f *Firewall) Route {
		r := httpRoute(id, name, host)
		r.Backends = []Backend{{Address: "app:80"}}
		r.Firewall = f
		return r
	}
	system := route(1, "docktrine", "docktrine.example.com", nil)
	system.Source = SourceSystem
	registry := route(2, "docktrine-registry", "registry.example.com", &Firewall{Mode: FirewallDetect})
	registry.Source = SourceSystem
	return []Route{
		system,
		registry,
		route(3, "follows", "follows.example.com", nil),
		route(4, "off", "off.example.com", &Firewall{Mode: FirewallOff}),
		route(5, "api", "api.example.com", &Firewall{Mode: FirewallDetect, Paranoia: 1, BodyLimit: 1 << 20,
			OverLimit:  &OverLimit{Others: OverLimitPass, UploadTypes: []string{"Application/PDF", "image/png"}},
			Exclusions: []FirewallExclusion{{Rule: 942100}, {Rule: 920420, Path: "/upload"}}}),
	}
}

// A fetched patch set is pushed as the docktrine_patches app, once, when a
// route runs the firewall.
func TestRenderPatchSet(t *testing.T) {
	s := withFirewall(DefaultSettings(), Firewall{Mode: FirewallDetect})
	set := *patches.Bundled()
	set.Version = "2026-12-19"
	s.PatchSet = &set
	got, err := Render([]Route{httpRoute(3, "shop", "shop.example.com")}, nil, s)
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		Apps map[string]struct {
			Version string `json:"version"`
			Patches []struct {
				ID    string `json:"id"`
				Rules string `json:"rules"`
			} `json:"patches"`
		} `json:"apps"`
	}
	if err := json.Unmarshal(got, &c); err != nil {
		t.Fatal(err)
	}
	app, ok := c.Apps[PatchSetApp]
	if !ok || app.Version != "2026-12-19" || len(app.Patches) != len(set.Patches) ||
		app.Patches[0].ID != "VP-0001" || !strings.Contains(app.Patches[0].Rules, "id:3000100") {
		t.Fatalf("%s", got)
	}
}

// A route with the firewall off renders exactly as before, whatever the
// image can do.
func TestRenderFirewallOff(t *testing.T) {
	certs := testCerts(t)
	s := DefaultSettings()
	s.ACMECA = ACMEStaging
	s.ACMEEmail = "ops@example.com"
	s.DefaultCertificateID = ptr(int64(1))
	s.Traffic = true
	routes := fullRoutes()
	for i := range routes {
		if routes[i].Enabled {
			if err := Validate(&routes[i]); err != nil {
				t.Fatal(err)
			}
		}
	}
	want, err := os.ReadFile(filepath.Join("testdata", "full.golden.json"))
	if err != nil {
		t.Fatal(err)
	}
	// The global default off, and on with an image without the firewall
	for name, s := range map[string]Settings{
		"default off":    withFirewall(s, Firewall{Mode: FirewallOff}),
		"old image":      func() Settings { s.Firewall = Firewall{Mode: FirewallBlock}; return s }(),
		"routes off":     withFirewall(s, Firewall{Mode: FirewallOff, Paranoia: 3, BodyLimit: 1 << 10}),
		"upgrade (\"\")": withFirewall(s, Firewall{}),
		// A fetched patch set goes only with a firewall that runs it
		"patch set": func() Settings {
			s := withFirewall(s, Firewall{Mode: FirewallOff})
			s.PatchSet = patches.Bundled()
			return s
		}(),
	} {
		got, err := Render(routes, certs, s)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s: config differs from full.golden.json", name)
		}
	}
}

func TestRenderErrors(t *testing.T) {
	certs := testCerts(t)
	r := httpRoute(1, "r", "a.example.com")
	r.TLS = "certificate:9"
	if _, err := Render([]Route{r}, certs, DefaultSettings()); err == nil || !strings.Contains(err.Error(), "certificate 9") {
		t.Errorf("missing certificate: %v", err)
	}
	s := DefaultSettings()
	s.DefaultCertificateID = ptr(int64(9))
	if _, err := Render(nil, certs, s); err == nil {
		t.Error("missing default certificate should fail")
	}
	s = DefaultSettings()
	s.DNSProvider = "cloudflare"
	w := httpRoute(1, "w", "*.x.example.com")
	if _, err := Render([]Route{w}, certs, s); err == nil {
		t.Error("a DNS provider with no token should fail")
	}
}

func TestRenderAdminOnSocket(t *testing.T) {
	out, err := Render(nil, nil, DefaultSettings())
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Admin struct{ Listen string }
	}
	if err := json.Unmarshal(out, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Admin.Listen != "unix//run/docktrine-lb/admin.sock|0600" {
		t.Errorf("admin listens on %q", cfg.Admin.Listen)
	}
}

// Shaped like a Cloudflare API token: Caddy's provider refuses anything else
const testDNSToken = "0123456789abcdefghijABCDEFGHIJ0123456789"

func TestFill(t *testing.T) {
	certs := testCerts(t)
	s := DefaultSettings()
	s.DefaultCertificateID = ptr(int64(1))
	s.DNSProvider, s.DNSToken = "cloudflare", testDNSToken
	s.DNSWildcards = []string{"*.apps.example.com"}
	config, err := Render(nil, certs, s)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(config), "PRIVATE KEY") || strings.Contains(string(config), testDNSToken) {
		t.Fatal("a rendered config must not hold secrets")
	}
	filled, err := Fill(config, certs, s)
	if err != nil {
		t.Fatal(err)
	}
	if HasSecrets(filled) || !json.Valid(filled) {
		t.Fatalf("not filled: %s", filled)
	}
	for _, want := range []string{"PRIVATE KEY", testDNSToken} {
		if !strings.Contains(string(filled), want) {
			t.Errorf("filled config lacks %s", want)
		}
	}
	s.DNSToken = ""
	if _, err := Fill(config, certs, s); err == nil || !strings.Contains(err.Error(), "dns_token") {
		t.Errorf("a missing token should fail: %v", err)
	}
	if _, err := Fill(config, nil, DefaultSettings()); err == nil || !strings.Contains(err.Error(), "key.1") {
		t.Errorf("a missing key should fail: %v", err)
	}
}

// privateHTTPRoute is an environment's generated route with http: {
// private: true }.
func privateHTTPRoute(id int64, hosts ...string) Route {
	env := int64(40)
	r := GeneratedRoute("admin", "prod", env, hosts, "admin:80")
	r.ID = id
	r.Options.Private = true
	return *r
}
