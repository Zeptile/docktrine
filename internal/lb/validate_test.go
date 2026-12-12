package lb

import (
	"slices"
	"strings"
	"testing"
)

func ptr[T any](v T) *T { return &v }

func httpRoute(id int64, name string, hosts ...string) Route {
	return Route{
		ID: id, Name: name, Kind: KindHTTP, Hostnames: hosts,
		Backends: []Backend{{Address: "10.0.0.5:8080"}},
		TLS:      TLSAuto, Source: SourceCustom, Enabled: true,
	}
}

func TestValidateHostname(t *testing.T) {
	for _, ok := range []string{
		"example.com", "notes.dev.example.com", "*.dev.example.com", "a-b.example.com",
		"xn--bcher-kva.example", "nas", "1.example.com",
	} {
		if err := ValidateHostname(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{
		"", "Example.com", "*.com", "a.*.example.com", "*.*.example.com", "a*.example.com",
		"-a.example.com", "a-.example.com", "a..example.com", ".example.com", "example.com.",
		"exa_mple.com", "bücher.example", "10.0.0.1", "[::1]", "a.b.123",
		strings.Repeat("a", 64) + ".com",
	} {
		if err := ValidateHostname(bad); err == nil {
			t.Errorf("%q should be refused", bad)
		}
	}
}

func TestValidateRoute(t *testing.T) {
	r := httpRoute(1, "api", "api.example.com")
	r.Match = Match{
		PathPrefixes: []string{"/api/", "/api", "/v2"},
		Methods:      []string{"post", "GET", "get"},
		Headers:      map[string][]string{"x-tenant": {"b", "a", "b"}},
	}
	if err := Validate(&r); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.Match.PathPrefixes, []string{"/api", "/v2"}) {
		t.Errorf("paths not normalised: %v", r.Match.PathPrefixes)
	}
	if !slices.Equal(r.Match.Methods, []string{"GET", "POST"}) {
		t.Errorf("methods not normalised: %v", r.Match.Methods)
	}
	if got := r.Match.Headers["X-Tenant"]; !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("headers not normalised: %v", r.Match.Headers)
	}

	root := httpRoute(1, "root", "example.com")
	root.Match.PathPrefixes = []string{"/", "/x"}
	if err := Validate(&root); err != nil || root.Match.PathPrefixes != nil {
		t.Errorf("a / prefix should match everything: %v %v", root.Match.PathPrefixes, err)
	}

	envID := int64(3)
	cases := map[string]func(r *Route){
		"no name":            func(r *Route) { r.Name = " " },
		"tcp":                func(r *Route) { r.Kind = KindTCP },
		"unknown kind":       func(r *Route) { r.Kind = "smtp" },
		"listen port":        func(r *Route) { r.ListenPort = 8080 },
		"no hostnames":       func(r *Route) { r.Hostnames = nil },
		"bad hostname":       func(r *Route) { r.Hostnames = []string{"A.example.com"} },
		"duplicate hostname": func(r *Route) { r.Hostnames = []string{"a.example.com", "a.example.com"} },
		"relative path":      func(r *Route) { r.Match.PathPrefixes = []string{"api"} },
		"wildcard path":      func(r *Route) { r.Match.PathPrefixes = []string{"/api/*"} },
		"bad method":         func(r *Route) { r.Match.Methods = []string{"GE T"} },
		"bad header":         func(r *Route) { r.Match.Headers = map[string][]string{"a b": nil} },
		"passthrough":        func(r *Route) { r.TLS = TLSPassthrough },
		"bad tls":            func(r *Route) { r.TLS = "letsencrypt" },
		"bad certificate":    func(r *Route) { r.TLS = "certificate:x" },
		"no backends":        func(r *Route) { r.Backends = nil },
		"socket backend":     func(r *Route) { r.Backends = []Backend{{Address: "unix//var/run/docker.sock"}} },
		"url backend":        func(r *Route) { r.Backends = []Backend{{Address: "http://10.0.0.5:80"}} },
		"no port":            func(r *Route) { r.Backends = []Backend{{Address: "10.0.0.5"}} },
		"bad port":           func(r *Route) { r.Backends = []Backend{{Address: "10.0.0.5:70000"}} },
		"empty host":         func(r *Route) { r.Backends = []Backend{{Address: ":80"}} },
		"negative weight":    func(r *Route) { r.Backends[0].Weight = -1 },
		"redirect + backend": func(r *Route) { r.Options.Redirect = &Redirect{To: "https://a.example.com"} },
		"relative redirect":  func(r *Route) { r.Options.Redirect = &Redirect{To: "/elsewhere"}; r.Backends = nil },
		"redirect code": func(r *Route) {
			r.Options.Redirect = &Redirect{To: "https://a.example.com", Code: 200}
			r.Backends = nil
		},
		"plain password":      func(r *Route) { r.Options.BasicAuth = []BasicAuthUser{{Username: "me", PasswordHash: "hunter2"}} },
		"bad ip":              func(r *Route) { r.Options.AllowIPs = []string{"10.0.0.0/33"} },
		"rate limit":          func(r *Route) { r.Options.RateLimit = &RateLimit{Requests: 10} },
		"negative body":       func(r *Route) { r.Options.MaxBodySize = -1 },
		"generated, no env":   func(r *Route) { r.Source = SourceGenerated },
		"custom with env":     func(r *Route) { r.EnvironmentID = &envID },
		"unknown source":      func(r *Route) { r.Source = "npm" },
		"bad response header": func(r *Route) { r.Options.ResponseHeaders = map[string]string{"X: y": "z"} },
	}
	for name, mutate := range cases {
		r := httpRoute(1, "r", "a.example.com")
		mutate(&r)
		if err := Validate(&r); err == nil {
			t.Errorf("%s: should be refused", name)
		}
	}

	redirect := httpRoute(1, "old", "old.example.com")
	redirect.Backends = nil
	redirect.Options.Redirect = &Redirect{To: "https://new.example.com", KeepPath: true, Code: 301}
	if err := Validate(&redirect); err != nil {
		t.Errorf("redirect: %v", err)
	}
}

func TestValidateTLS(t *testing.T) {
	certs := []Certificate{{ID: 7, Name: "wild", Domains: []string{"*.dev.example.com"}}}
	s := DefaultSettings()

	r := httpRoute(1, "r", "notes.dev.example.com")
	r.TLS = "certificate:7"
	if err := ValidateTLS(r, certs, s); err != nil {
		t.Error(err)
	}
	r.Hostnames = []string{"a.b.dev.example.com"}
	if err := ValidateTLS(r, certs, s); err == nil {
		t.Error("a wildcard certificate covers one label only")
	}
	r.TLS = "certificate:8"
	if err := ValidateTLS(r, certs, s); err == nil {
		t.Error("a missing certificate should be refused")
	}

	wild := httpRoute(2, "w", "*.dev.example.com")
	if err := ValidateTLS(wild, certs, s); err == nil {
		t.Error("a wildcard on auto needs DNS-01 or a default certificate")
	}
	s.DefaultCertificateID = ptr(int64(7))
	if err := ValidateTLS(wild, certs, s); err != nil {
		t.Errorf("the default certificate covers it: %v", err)
	}
	s.DefaultCertificateID = nil
	s.DNSProvider, s.DNSToken = "cloudflare", "token"
	if err := ValidateTLS(wild, certs, s); err != nil {
		t.Errorf("DNS-01 can get it: %v", err)
	}
}

func TestValidateSettings(t *testing.T) {
	if err := ValidateSettings(DefaultSettings()); err != nil {
		t.Fatal(err)
	}
	side := DefaultSettings()
	side.NPMHTTP, side.NPMHTTPS = "127.0.0.1:8080", "127.0.0.1:8443"
	if err := ValidateSettings(side); err != nil || !side.SideBySide() || !side.Active() {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(s *Settings){
		"npm alone":   func(s *Settings) { s.NPMHTTPS = "127.0.0.1:8443" },
		"npm no port": func(s *Settings) { s.NPMHTTP, s.NPMHTTPS = "127.0.0.1", "127.0.0.1:8443" },
		"npm on 443":  func(s *Settings) { s.NPMHTTP, s.NPMHTTPS = "127.0.0.1:8080", "127.0.0.1:443" },
		"npm on :80":  func(s *Settings) { s.NPMHTTP, s.NPMHTTPS = ":80", "127.0.0.1:8443" },
		"router":      func(s *Settings) { s.Router = "traefik" },
		"ca":          func(s *Settings) { s.ACMECA = "zerossl" },
		"provider":    func(s *Settings) { s.DNSProvider, s.DNSToken = "route53", "x" },
		"no token":    func(s *Settings) { s.DNSProvider = "cloudflare" },
		"unknown":     func(s *Settings) { s.UnknownHost = "502" },
		"no sni":      func(s *Settings) { s.NoSNIDefault = "npm" },
	} {
		s := DefaultSettings()
		mutate(&s)
		if err := ValidateSettings(s); err == nil {
			t.Errorf("%s: should be refused", name)
		}
	}
}
