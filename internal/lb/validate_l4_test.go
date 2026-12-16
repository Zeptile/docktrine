package lb

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func l4Route(id int64, name, kind string, port int, backend string) Route {
	return Route{
		ID: id, Name: name, Kind: kind, ListenPort: port,
		Backends: []Backend{{Address: backend}},
		Source:   SourceCustom, Enabled: true,
	}
}

func sniRoute(id int64, name string, port int, tls string, hosts ...string) Route {
	r := l4Route(id, name, KindTCP, port, "10.0.0.5:5432")
	r.TLS, r.Hostnames = tls, hosts
	return r
}

func TestValidateL4(t *testing.T) {
	ok := map[string]Route{
		"plain tcp":   l4Route(1, "r", KindTCP, 5432, "10.0.0.5:5432"),
		"udp":         l4Route(1, "r", KindUDP, 27015, "10.0.0.5:27015"),
		"passthrough": sniRoute(1, "r", 443, TLSPassthrough, "git.example.com", "*.git.example.com"),
		"terminate":   sniRoute(1, "r", 8883, TLSAuto, "mqtt.example.com"),
		"certificate": sniRoute(1, "r", 8883, "certificate:2", "mqtt.example.com"),
	}
	pg := sniRoute(1, "r", 5432, TLSAuto, "db.example.com")
	pg.Options.StartTLS = StartTLSPostgres
	ok["postgres"] = pg
	udp := l4Route(1, "r", KindUDP, 27015, "10.0.0.5:27015")
	udp.Options.ProxyProtocol, udp.Options.IdleTimeout = ProxyProtocolV2, Duration(5*time.Minute)
	udp.Options.AllowIPs = []string{"10.0.0.0/8"}
	ok["udp options"] = udp
	v1 := l4Route(1, "r", KindTCP, 25, "10.0.0.5:25")
	v1.Options.ProxyProtocol = ProxyProtocolV1
	ok["proxy v1"] = v1
	off := l4Route(1, "r", KindTCP, 25, "10.0.0.5:25")
	off.Options.ProxyProtocol = ProxyProtocolOff
	ok["proxy off"] = off
	for name, r := range ok {
		if err := Validate(&r); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	plain := l4Route(1, "r", KindTCP, 5432, "10.0.0.5:5432")
	if err := Validate(&plain); err != nil || plain.TLS != TLSNone {
		t.Errorf("tls should default to none: %q %v", plain.TLS, err)
	}
	if err := Validate(&off); err != nil || off.Options.ProxyProtocol != "" {
		t.Errorf("proxy_protocol off is stored as empty: %q", off.Options.ProxyProtocol)
	}

	bad := map[string]func(r *Route){
		"no port":           func(r *Route) { r.ListenPort = 0 },
		"port too big":      func(r *Route) { r.ListenPort = 65536 },
		"path match":        func(r *Route) { r.Match.PathPrefixes = []string{"/x"} },
		"hostnames, no tls": func(r *Route) { r.Hostnames = []string{"db.example.com"} },
		"sni, no hostnames": func(r *Route) { r.TLS = TLSPassthrough },
		"bad hostname":      func(r *Route) { r.TLS, r.Hostnames = TLSPassthrough, []string{"DB.example.com"} },
		"bad tls":           func(r *Route) { r.TLS = "letsencrypt" },
		"http option":       func(r *Route) { r.Options.MaxBodySize = 10 },
		"websockets":        func(r *Route) { r.Options.WebSockets = ptr(true) },
		"redirect":          func(r *Route) { r.Options.Redirect = &Redirect{To: "https://x.example.com"} },
		"bad proxy":         func(r *Route) { r.Options.ProxyProtocol = "v3" },
		"idle on tcp":       func(r *Route) { r.Options.IdleTimeout = Duration(time.Minute) },
		"starttls plain":    func(r *Route) { r.Options.StartTLS = StartTLSPostgres },
		"alpn plain":        func(r *Route) { r.Options.ALPN = []string{"h2"} },
		"no backends":       func(r *Route) { r.Backends = nil },
		"bad backend":       func(r *Route) { r.Backends = []Backend{{Address: "10.0.0.5"}} },
		"bad ip":            func(r *Route) { r.Options.DenyIPs = []string{"x"} },
		"mysql starttls": func(r *Route) {
			r.TLS, r.Hostnames = TLSAuto, []string{"db.example.com"}
			r.Options.StartTLS = "mysql"
		},
		"postgres on 443": func(r *Route) {
			r.TLS, r.Hostnames, r.ListenPort = TLSAuto, []string{"db.example.com"}, 443
			r.Options.StartTLS = StartTLSPostgres
		},
		"starttls passthrough": func(r *Route) {
			r.TLS, r.Hostnames = TLSPassthrough, []string{"db.example.com"}
			r.Options.StartTLS = StartTLSPostgres
		},
	}
	for name, mutate := range bad {
		r := l4Route(1, "r", KindTCP, 5432, "10.0.0.5:5432")
		mutate(&r)
		if err := Validate(&r); err == nil {
			t.Errorf("tcp %s: should be refused", name)
		}
	}
	for name, mutate := range map[string]func(r *Route){
		"tls":       func(r *Route) { r.TLS = TLSPassthrough; r.Hostnames = []string{"a.example.com"} },
		"proxy v1":  func(r *Route) { r.Options.ProxyProtocol = ProxyProtocolV1 },
		"idle 1s":   func(r *Route) { r.Options.IdleTimeout = Duration(time.Second) },
		"idle 2h":   func(r *Route) { r.Options.IdleTimeout = Duration(2 * time.Hour) },
		"hostnames": func(r *Route) { r.Hostnames = []string{"a.example.com"} },
	} {
		r := l4Route(1, "r", KindUDP, 27015, "10.0.0.5:27015")
		mutate(&r)
		if err := Validate(&r); err == nil {
			t.Errorf("udp %s: should be refused", name)
		}
	}
	h := httpRoute(1, "r", "a.example.com")
	h.Options.ProxyProtocol = ProxyProtocolV2
	if err := Validate(&h); err == nil {
		t.Error("an http route has no proxy_protocol")
	}
}

func TestReservedPorts(t *testing.T) {
	res := Reserved{SSHPort: 2222, DocktrinePort: 3000}
	side := DefaultSettings()
	side.NPMHTTP, side.NPMHTTPS = "127.0.0.1:8080", "127.0.0.1:8443"
	for _, c := range []struct {
		route Route
		s     Settings
		why   string
	}{
		{l4Route(1, "r", KindTCP, 2222, "a:1"), DefaultSettings(), "SSH"},
		{l4Route(1, "r", KindTCP, 80, "a:1"), DefaultSettings(), "HTTP's"},
		{l4Route(1, "r", KindTCP, 443, "a:1"), DefaultSettings(), "only tcp routes chosen by SNI"},
		{l4Route(1, "r", KindTCP, 3000, "a:1"), DefaultSettings(), "Docktrine's"},
		{l4Route(1, "r", KindTCP, 2376, "a:1"), DefaultSettings(), "Docker"},
		{l4Route(1, "r", KindTCP, 8443, "a:1"), side, "NPM's"},
		{l4Route(1, "r", KindTCP, 81, "a:1"), side, "NPM's admin"},
		{l4Route(1, "r", KindUDP, 443, "a:1"), DefaultSettings(), "HTTP/3"},
		{l4Route(1, "r", KindUDP, 51820, "a:1"), DefaultSettings(), "WireGuard"},
	} {
		err := res.CheckListenPort(c.route, c.s)
		if err == nil || !strings.Contains(err.Error(), c.why) {
			t.Errorf("%s %d: got %v, want %q", c.route.Kind, c.route.ListenPort, err, c.why)
		}
	}
	for _, r := range []Route{
		l4Route(1, "r", KindTCP, 22, "a:1"), // SSH is on 2222 here
		l4Route(1, "r", KindTCP, 8443, "a:1"),
		l4Route(1, "r", KindTCP, 81, "a:1"),
		l4Route(1, "r", KindUDP, 53, "a:1"),
		l4Route(1, "r", KindUDP, 80, "a:1"),
		l4Route(1, "r", KindUDP, 3000, "a:1"),
		sniRoute(1, "r", 443, TLSPassthrough, "git.example.com"),
		sniRoute(1, "r", 443, "certificate:1", "git.example.com"),
		httpRoute(1, "r", "a.example.com"),
	} {
		if err := res.CheckListenPort(r, DefaultSettings()); err != nil {
			t.Errorf("%s %d: %v", r.Kind, r.ListenPort, err)
		}
	}
	if err := (Reserved{}).CheckListenPort(l4Route(1, "r", KindTCP, 22, "a:1"), DefaultSettings()); err == nil {
		t.Error("SSH defaults to 22")
	}
	if err := (Reserved{WireGuardPort: 51000}).CheckListenPort(l4Route(1, "r", KindUDP, 51820, "a:1"), DefaultSettings()); err != nil {
		t.Errorf("the WireGuard port moved: %v", err)
	}
}

func TestConflictsL4(t *testing.T) {
	pg := sniRoute(10, "pg", 5432, TLSAuto, "db.example.com")
	pg.Options.StartTLS = StartTLSPostgres
	existing := []Route{
		l4Route(1, "plain", KindTCP, 5000, "a:1"),
		l4Route(2, "game", KindUDP, 27015, "a:1"),
		sniRoute(3, "git", 443, TLSPassthrough, "git.example.com", "*.pass.example.com"),
		sniRoute(4, "mqtt", 8883, TLSAuto, "mqtt.example.com"),
		httpRoute(5, "web", "www.example.com", "*.apps.example.com"),
		pg,
	}
	disabled := l4Route(6, "off", KindTCP, 6000, "a:1")
	disabled.Enabled = false
	existing = append(existing, disabled)

	refused := map[string]Route{
		"same tcp port":          l4Route(0, "r", KindTCP, 5000, "a:1"),
		"same udp port":          l4Route(0, "r", KindUDP, 27015, "a:1"),
		"disabled still owns":    l4Route(0, "r", KindTCP, 6000, "a:1"),
		"plain next to sni":      l4Route(0, "r", KindTCP, 8883, "a:1"),
		"sni next to plain":      sniRoute(0, "r", 5000, TLSPassthrough, "x.example.com"),
		"same sni":               sniRoute(0, "r", 8883, TLSPassthrough, "mqtt.example.com"),
		"next to postgres":       sniRoute(0, "r", 5432, TLSPassthrough, "other.example.com"),
		"tcp has http's name":    sniRoute(0, "r", 443, TLSPassthrough, "www.example.com"),
		"tcp wildcard over http": sniRoute(0, "r", 443, TLSPassthrough, "*.example.com"),
		"tcp has http wildcard":  sniRoute(0, "r", 443, TLSPassthrough, "*.apps.example.com"),
		"http has tcp's name":    httpRoute(0, "r", "git.example.com"),
		"http under tcp wild":    httpRoute(0, "r", "x.pass.example.com"),
	}
	for name, r := range refused {
		var ce *ConflictError
		if err := CheckConflicts(r, existing); !errors.As(err, &ce) {
			t.Errorf("%s: should conflict, got %v", name, err)
		} else {
			t.Logf("%s: %v", name, err)
		}
	}
	allowed := map[string]Route{
		"udp on a tcp port":         l4Route(0, "r", KindUDP, 5000, "a:1"),
		"tcp on a udp port":         l4Route(0, "r", KindTCP, 27015, "a:1"),
		"another sni name":          sniRoute(0, "r", 8883, "certificate:1", "broker.example.com"),
		"exact under tcp wildcard":  sniRoute(0, "r", 443, TLSPassthrough, "a.pass.example.com"),
		"tcp exact under http wild": sniRoute(0, "r", 443, TLSPassthrough, "x.apps.example.com"),
		"http's name on other port": sniRoute(0, "r", 8443, TLSPassthrough, "www.example.com"),
		"http next to tcp off 443":  httpRoute(0, "r", "mqtt.example.com"),
		"replacing itself":          l4Route(1, "plain", KindTCP, 5000, "b:1"),
	}
	for name, r := range allowed {
		if err := CheckConflicts(r, existing); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestAppPorts(t *testing.T) {
	s := DefaultSettings()
	if s.AppPortAllowed(5432) {
		t.Error("no app ports by default")
	}
	s.AppPorts = "5432, 6379,27000-27100"
	if err := ValidateSettings(s); err != nil {
		t.Fatal(err)
	}
	for port, want := range map[int]bool{5432: true, 6379: true, 27000: true, 27050: true, 27100: true, 27101: false, 80: false} {
		if got := s.AppPortAllowed(port); got != want {
			t.Errorf("%d: got %v", port, got)
		}
	}
	for _, bad := range []string{"x", "0", "65536", "100-50", "1-", "5432;6379"} {
		s.AppPorts = bad
		if err := ValidateSettings(s); err == nil {
			t.Errorf("%q should be refused", bad)
		}
	}
}
