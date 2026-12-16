package lb

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// l4Routes has one of every kind of tcp and udp route, next to two HTTP
// routes on 443. Backends are on "tester", where the integration test runs
// its echo servers: 7001 (tcp, tagged "one"), 7002 (udp), 7003 (TLS with
// the dev wildcard certificate) and 7004 (tcp, tagged "two").
func l4Routes() []Route {
	tcp := func(id int64, name string, port int, backend string) Route {
		return l4Route(id, name, KindTCP, port, backend)
	}
	notes := httpRoute(1, "notes", "notes.dev.example.com")
	notes.Backends = []Backend{{Address: "app:80"}}
	wild := httpRoute(2, "dev wildcard", "*.dev.example.com")
	wild.Backends = []Backend{{Address: "nas:80"}}

	echo := tcp(3, "echo", 7000, "tester:7001")
	game := l4Route(4, "game", KindUDP, 7000, "tester:7002")
	game.Options.IdleTimeout = Duration(2 * time.Minute)

	nas := tcp(5, "nas tls", 7443, "tester:7001")
	nas.TLS, nas.Hostnames = "certificate:2", []string{"nas.lab.example.com"}

	// Exact under the HTTP wildcard: the tcp route wins for it
	git := tcp(6, "git", 443, "tester:7003")
	git.TLS, git.Hostnames = TLSPassthrough, []string{"pass.dev.example.com"}

	// Two routes sharing a port by SNI; the wildcard sorts after both
	// exact names
	sharedA := tcp(7, "shared a", 7445, "tester:7001")
	sharedA.TLS, sharedA.Hostnames = "certificate:1", []string{"a.dev.example.com"}
	sharedB := tcp(8, "shared b", 7445, "tester:7003")
	sharedB.TLS, sharedB.Hostnames = TLSPassthrough, []string{"*.pass.example.com", "b.dev.example.com"}

	db := tcp(9, "db", 5432, "tester:7001")
	db.TLS, db.Hostnames = "certificate:1", []string{"db.dev.example.com"}
	db.Options.StartTLS = StartTLSPostgres

	blocked := tcp(10, "blocked", 7010, "tester:7001")
	blocked.Options.DenyIPs = []string{"0.0.0.0/0", "::/0"}

	proxied := tcp(11, "proxied", 7011, "tester:7001")
	proxied.Options.ProxyProtocol = ProxyProtocolV1
	proxied.Options.AllowIPs = []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"}
	proxied.Backends = []Backend{{Address: "tester:7001", Weight: 2}, {Address: "tester:7004"}}

	mqtt := tcp(12, "mqtt", 8883, "tester:7001")
	mqtt.TLS, mqtt.Hostnames = TLSAuto, []string{"mqtt.example.com"}
	mqtt.Options.ALPN = []string{"mqtt"}

	dns := l4Route(13, "dns", KindUDP, 7053, "tester:7002")
	dns.Options.ProxyProtocol = ProxyProtocolV2
	dns.Backends = append(dns.Backends, Backend{Address: "tester:7006"})

	off := tcp(14, "off", 7099, "tester:7001")
	off.Enabled = false

	// Out of order on purpose
	return []Route{off, dns, mqtt, proxied, blocked, db, sharedB, sharedA, git, nas, game, echo, wild, notes}
}

func TestL4RoutesDontConflict(t *testing.T) {
	routes := l4Routes()
	for i, r := range routes {
		if err := CheckConflicts(r, append(routes[:i:i], routes[i+1:]...)); err != nil {
			t.Errorf("%s: %v", r.Name, err)
		}
	}
}

func TestRenderL4Shape(t *testing.T) {
	certs := testCerts(t)
	s := DefaultSettings()
	s.DefaultCertificateID = ptr(int64(1))
	routes := l4Routes()
	for i := range routes {
		if err := Validate(&routes[i]); err != nil {
			t.Fatal(err)
		}
	}
	out, err := Render(routes, certs, s)
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Apps struct {
			Layer4 struct {
				Servers map[string]json.RawMessage
			}
			HTTP struct {
				Servers map[string]struct {
					ListenerWrappers []json.RawMessage `json:"listener_wrappers"`
				}
			}
			TLS struct {
				Certificates struct {
					Automate []string
				}
			}
		}
	}
	if err := json.Unmarshal(out, &cfg); err != nil {
		t.Fatal(err)
	}
	var names []string
	for n := range cfg.Apps.Layer4.Servers {
		names = append(names, n)
	}
	for _, want := range []string{"tcp-7000", "udp-7000", "tcp-5432", "tcp-7445", "udp-7053"} {
		if _, ok := cfg.Apps.Layer4.Servers[want]; !ok {
			t.Errorf("no server %s in %v", want, names)
		}
	}
	for _, not := range []string{"tcp-443", "tcp-7099"} {
		if _, ok := cfg.Apps.Layer4.Servers[not]; ok {
			t.Errorf("server %s shouldn't be there", not)
		}
	}
	w := cfg.Apps.HTTP.Servers[ServerHTTPS].ListenerWrappers
	if len(w) != 2 || !strings.Contains(string(w[0]), "pass.dev.example.com") || !strings.Contains(string(w[1]), `"tls"`) {
		t.Errorf("443's tcp routes should go in a layer4 wrapper before tls: %s", w)
	}
	if a := cfg.Apps.TLS.Certificates.Automate; strings.Join(a, ",") != UnknownHostName+",mqtt.example.com" {
		t.Errorf("only mqtt.example.com needs a certificate managed for it: %v", a)
	}
	shared := string(cfg.Apps.Layer4.Servers["tcp-7445"])
	a, b, w2 := strings.Index(shared, `"a.dev.example.com"`), strings.Index(shared, `"b.dev.example.com"`), strings.Index(shared, `"*.pass.example.com"`)
	if a < 0 || b < 0 || w2 < 0 || !(a < b && b < w2) {
		t.Errorf("SNI routes should go exact names first, then wildcards: %s", shared)
	}

	// Disabling every tcp and udp route gives the HTTP-only config back
	var httpOnly []Route
	for i := range routes {
		if routes[i].Kind == KindHTTP {
			httpOnly = append(httpOnly, routes[i])
		} else {
			routes[i].Enabled = false
		}
	}
	withOff, _ := Render(routes, certs, s)
	plain, _ := Render(httpOnly, certs, s)
	if string(withOff) != string(plain) || strings.Contains(string(plain), "layer4") {
		t.Error("a config with no enabled tcp or udp route must be the HTTP-only config")
	}
}

func TestTakenPortsAndConfigPorts(t *testing.T) {
	certs := testCerts(t)
	s := DefaultSettings()
	s.DefaultCertificateID = ptr(int64(1))
	routes := l4Routes()
	for i := range routes {
		if err := Validate(&routes[i]); err != nil {
			t.Fatal(err)
		}
	}
	all, err := Render(routes, certs, s)
	if err != nil {
		t.Fatal(err)
	}
	ports, err := ConfigPorts(all)
	if err != nil {
		t.Fatal(err)
	}
	want := "tcp/5432 tcp/7000 tcp/7010 tcp/7011 tcp/7443 tcp/7445 tcp/8883 udp/7000 udp/7053"
	if got := strings.Join(ports, " "); got != want {
		t.Errorf("ports %s\nwant  %s", got, want)
	}

	// 5432 and udp 7000 taken; 443 can't be (it's Caddy's own)
	s.TakenPorts = map[string]bool{"tcp/5432": true, "udp/7000": true, "tcp/443": true}
	out, err := Render(routes, certs, s)
	if err != nil {
		t.Fatal(err)
	}
	ports, _ = ConfigPorts(out)
	if got := strings.Join(ports, " "); got != "tcp/7000 tcp/7010 tcp/7011 tcp/7443 tcp/7445 tcp/8883 udp/7053" {
		t.Errorf("with taken ports: %s", got)
	}
	if !strings.Contains(string(out), "pass.dev.example.com") {
		t.Error("the 443 passthrough route was left out")
	}
	if got := RoutesOnPort(routes, "tcp/5432"); len(got) != 1 || got[0] != "db" {
		t.Errorf("routes on 5432: %v", got)
	}
	if p, _ := ConfigPorts(nil); p != nil {
		t.Errorf("no config: %v", p)
	}
}

func TestPortInUse(t *testing.T) {
	for in, want := range map[string]string{
		`loading new config: loading layer4 app module: start: listen tcp :5432: bind: address already in use`: "tcp/5432",
		`listen udp6 [::]:53: bind: address already in use`:                                                    "udp/53",
		`listening on :443: permission denied`:                                                                 "",
	} {
		if got := PortInUse(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}
