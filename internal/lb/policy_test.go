package lb

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// policyRoutes has every phase 4 option on custom routes with several
// backends.
func policyRoutes() []Route {
	three := []Backend{{Address: "app1:80"}, {Address: "app2:80"}, {Address: "app3:80"}}

	checked := httpRoute(1, "checked", "checked.example.com")
	checked.Backends = three
	checked.Options.Health = &Health{Path: "/healthz", Interval: Duration(time.Second), Fall: 3, Status: "200"}

	sticky := httpRoute(2, "sticky", "sticky.example.com")
	sticky.Backends = []Backend{{Address: "app1:80", Weight: 3}, {Address: "app2:80"}}
	sticky.Options.Sticky = StickyCookie
	sticky.Options.Retries = &Retries{Methods: []string{"get", "PUT"}, Duration: Duration(10 * time.Second)}

	byIP := httpRoute(3, "by ip", "ip.example.com")
	byIP.Backends = three
	byIP.Options.Sticky = StickyClientIP
	byIP.Options.Health = &Health{Path: "/up", Status: "3xx"}

	limited := httpRoute(4, "limited", "limited.example.com")
	limited.Backends = three
	limited.Options.Balance = BalanceLeastConn
	limited.Options.MaxRequests = 100

	two := httpRoute(5, "random two", "two.example.com")
	two.Backends = three
	two.Options.Balance = BalanceRandomTwo
	two.Options.Health = &Health{}

	failover := httpRoute(6, "failover", "failover.example.com")
	failover.Backends = []Backend{{Address: "primary:80"}, {Address: "standby:80"}}
	failover.Options.Balance = BalanceFirst
	failover.Options.Sticky = StickyOff

	db := l4Route(7, "db", KindTCP, 5432, "db1:5432")
	db.Backends = []Backend{{Address: "db1:5432"}, {Address: "db2:5432"}}
	db.Options.Health = &Health{Port: 8008, Interval: Duration(5 * time.Second)}
	db.Options.CloseIfUnhealthy = true
	db.Options.Balance = BalanceFirst

	echo := l4Route(8, "echo", KindTCP, 7000, "echo1:7000")
	echo.Backends = []Backend{{Address: "echo1:7000", Weight: 2}, {Address: "echo2:7000"}}
	echo.Options.Retries = &Retries{Duration: Duration(2 * time.Second)}

	game := l4Route(9, "game", KindUDP, 27015, "game1:27015")
	game.Backends = []Backend{{Address: "game1:27015"}, {Address: "game2:27015"}}
	game.Options.Sticky = StickyClientIP

	return []Route{checked, sticky, byIP, limited, two, failover, db, echo, game}
}

func TestRenderPolicies(t *testing.T) {
	routes := policyRoutes()
	for i := range routes {
		if err := Validate(&routes[i]); err != nil {
			t.Fatalf("route %q: %v", routes[i].Name, err)
		}
	}
	if m := routes[1].Options.Retries.Methods; strings.Join(m, ",") != "GET,PUT" {
		t.Errorf("methods not normalised: %v", m)
	}
	if routes[5].Options.Sticky != "" {
		t.Errorf("sticky off should be unset")
	}
	s := DefaultSettings()
	s.ACMEEmail = "ops@example.com"
	got, err := Render(routes, nil, s)
	if err != nil {
		t.Fatal(err)
	}
	golden := filepath.Join("testdata", "policies.golden.json")
	if *update {
		if err := os.WriteFile(golden, got, 0644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("%v (run go test ./internal/lb -run TestRenderPolicies -update)", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("config differs from %s; if the change is meant, run with -update and review the diff", golden)
	}

	// The cookie's secret is a placeholder until Fill, and Redact puts
	// it back
	if !strings.Contains(string(got), `"secret": "{docktrine.secret.sticky}"`) {
		t.Error("the sticky secret should be a placeholder")
	}
	if _, err := Fill(got, nil, s); err == nil || !strings.Contains(err.Error(), "sticky") {
		t.Errorf("a missing sticky key should fail: %v", err)
	}
	s.StickyKey = "0123456789abcdef"
	filled, err := Fill(got, nil, s)
	if err != nil || HasSecrets(filled) {
		t.Fatalf("fill: %v", err)
	}
	redacted, err := Redact(filled, nil, s)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(redacted), s.StickyKey) {
		t.Error("redact left the sticky key in")
	}
}

// One backend and no options renders as before: no checks, no retries,
// no load_balancing.
func TestRenderPlainUnchanged(t *testing.T) {
	r := httpRoute(1, "one", "one.example.com")
	out, err := Render([]Route{r}, nil, DefaultSettings())
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"health_checks", "load_balancing", "try_duration"} {
		if bytes.Contains(out, []byte(s)) {
			t.Errorf("a plain route got %s", s)
		}
	}
	// Asking for a check turns on the rest
	r.Options.Health = &Health{Path: "/"}
	out, _ = Render([]Route{r}, nil, DefaultSettings())
	var cfg any
	if err := json.Unmarshal(out, &cfg); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"health_checks", "load_balancing", "try_duration", "passive"} {
		if !bytes.Contains(out, []byte(s)) {
			t.Errorf("a checked route lacks %s", s)
		}
	}
}

// backupRoutes have backups: the backends are whoami containers in
// TestAgainstCaddyBackups, and saved in an order the config can't keep.
func backupRoutes() []Route {
	backends := []Backend{{Address: "app3:80", Backup: true}, {Address: "app1:80"}, {Address: "app2:80"}}
	web := httpRoute(1, "web", "web.example.com")
	web.TLS, web.Backends = TLSNone, backends
	web.Options.Health = &Health{Path: "/health"}
	plain := httpRoute(2, "no options", "plain.example.com")
	plain.TLS, plain.Backends = TLSNone, backends
	limited := httpRoute(3, "limited", "limited.example.com")
	limited.TLS, limited.Backends = TLSNone, backends
	limited.Options.Balance, limited.Options.MaxRequests = BalanceRandomTwo, 100
	tcp := l4Route(4, "tcp", KindTCP, 7000, "")
	tcp.Backends = backends
	tcp.Options.Health = &Health{}
	tcpPlain := l4Route(5, "tcp no options", KindTCP, 7001, "")
	tcpPlain.Backends = backends
	tcpPlain.Options.Balance = BalanceLeastConn
	return []Route{web, plain, limited, tcp, tcpPlain}
}

func TestRenderBackups(t *testing.T) {
	routes := backupRoutes()
	for i := range routes {
		if err := Validate(&routes[i]); err != nil {
			t.Fatalf("route %q: %v", routes[i].Name, err)
		}
	}
	for name, tiers := range map[string]bool{"backups": true, "backups-old-image": false} {
		s := DefaultSettings()
		s.Tiers = tiers
		got, err := Render(routes, nil, s)
		if err != nil {
			t.Fatal(err)
		}
		golden := filepath.Join("testdata", name+".golden.json")
		if *update {
			if err := os.WriteFile(golden, got, 0644); err != nil {
				t.Fatal(err)
			}
		}
		want, err := os.ReadFile(golden)
		if err != nil {
			t.Fatalf("%v (run go test ./internal/lb -run TestRenderBackups -update)", err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("config differs from %s; if the change is meant, run with -update and review the diff", golden)
		}
		// An image without the policy gets neither it nor the backups
		for _, part := range []string{TiersPolicy, "app3:80"} {
			if strings.Contains(string(got), part) != tiers {
				t.Errorf("%s: has %s: %v", name, part, !tiers)
			}
		}
	}
	// Rendering reorders a copy
	if b := routes[0].Backends; !b[0].Backup || b[0].Address != "app3:80" || routes[1].Options.Retries != nil {
		t.Errorf("Render changed the route: %+v", routes[0])
	}
}

func TestValidatePolicy(t *testing.T) {
	three := []Backend{{Address: "a:80"}, {Address: "b:80"}, {Address: "c:80"}}
	http := func(f func(r *Route)) Route {
		r := httpRoute(1, "r", "r.example.com")
		r.Backends = slices.Clone(three)
		f(&r)
		return r
	}
	l4 := func(kind string, f func(r *Route)) Route {
		r := l4Route(1, "r", kind, 7000, "a:7000")
		r.Backends = []Backend{{Address: "a:7000"}, {Address: "b:7000"}}
		f(&r)
		return r
	}
	ok := []Route{
		http(func(r *Route) { r.Options.Health = &Health{Path: "/healthz", Status: "2xx", Rise: 1, Fall: 10} }),
		http(func(r *Route) { r.Options.Health = &Health{} }),
		http(func(r *Route) {
			r.Backends[0].Weight = 5
			r.Options.Sticky = StickyCookie
		}),
		http(func(r *Route) { r.Options.Retries = &Retries{Methods: []string{"post"}} }),
		l4(KindTCP, func(r *Route) {
			r.Options.Health = &Health{Port: 9000}
			r.Options.CloseIfUnhealthy = true
		}),
		l4(KindTCP, func(r *Route) { r.Options.Sticky = StickyClientIP }),
		l4(KindUDP, func(r *Route) { r.Options.Balance = BalanceLeastConn }),
	}
	for i, r := range ok {
		if err := Validate(&r); err != nil {
			t.Errorf("ok %d: %v", i, err)
		}
	}
	bad := map[string]Route{
		"one of":                  http(func(r *Route) { r.Options.Balance = "ip_hash" }),
		"off, cookie or":          http(func(r *Route) { r.Options.Sticky = "yes" }),
		"start with /":            http(func(r *Route) { r.Options.Health = &Health{Path: "healthz"} }),
		"health.path is needed":   http(func(r *Route) { r.Options.Health = &Health{Interval: Duration(time.Second)} }),
		"like 200":                http(func(r *Route) { r.Options.Health = &Health{Path: "/", Status: "ok"} }),
		"health.port is for tcp":  http(func(r *Route) { r.Options.Health = &Health{Path: "/", Port: 81} }),
		"500ms to 5m":             http(func(r *Route) { r.Options.Health = &Health{Path: "/", Interval: Duration(time.Millisecond)} }),
		"between 1 and 10":        http(func(r *Route) { r.Options.Health = &Health{Path: "/", Fall: 11} }),
		"round_robin, not":        http(func(r *Route) { r.Backends[0].Weight = 2; r.Options.Balance = BalanceLeastConn }),
		"don't work with sticky":  http(func(r *Route) { r.Backends[0].Weight = 2; r.Options.Sticky = StickyClientIP }),
		"isn't an HTTP method":    http(func(r *Route) { r.Options.Retries = &Retries{Methods: []string{"G T"}} }),
		"0s to 1m":                http(func(r *Route) { r.Options.Retries = &Retries{Duration: Duration(2 * time.Minute)} }),
		"max_requests must":       http(func(r *Route) { r.Options.MaxRequests = -1 }),
		"close_if_unhealthy":      http(func(r *Route) { r.Options.CloseIfUnhealthy = true }),
		"sticky cookie is for":    l4(KindTCP, func(r *Route) { r.Options.Sticky = StickyCookie }),
		"max_requests is for":     l4(KindTCP, func(r *Route) { r.Options.MaxRequests = 5 }),
		"retries.methods is for":  l4(KindTCP, func(r *Route) { r.Options.Retries = &Retries{Methods: []string{"GET"}} }),
		"are for http routes; a":  l4(KindTCP, func(r *Route) { r.Options.Health = &Health{Path: "/"} }),
		"udp route has no health": l4(KindUDP, func(r *Route) { r.Options.Health = &Health{Port: 80} }),
		"udp route has no retri":  l4(KindUDP, func(r *Route) { r.Options.Retries = &Retries{} }),
		"with health checks":      l4(KindTCP, func(r *Route) { r.Options.CloseIfUnhealthy = true }),
	}
	backup := func(r *Route) { r.Backends[1].Backup = true }
	for want, r := range map[string]Route{
		"at least one must be a main": http(func(r *Route) {
			r.Backends = []Backend{{Address: "a:80", Backup: true}}
		}),
		"both a main backend and a backup": http(func(r *Route) {
			r.Backends = []Backend{{Address: "a:80"}, {Address: "a:80", Backup: true}}
		}),
		"with balance first":        http(func(r *Route) { backup(r); r.Options.Balance = BalanceFirst }),
		"with sticky cookie":        http(func(r *Route) { backup(r); r.Options.Sticky = StickyCookie }),
		"with sticky client_ip":     l4(KindTCP, func(r *Route) { backup(r); r.Options.Sticky = StickyClientIP }),
		"with backend weights":      http(func(r *Route) { backup(r); r.Backends[0].Weight = 2 }),
		"a udp route has no backup": l4(KindUDP, backup),
	} {
		bad[want] = r
	}
	redirect := httpRoute(1, "r", "r.example.com")
	redirect.Backends = nil
	redirect.Options.Redirect = &Redirect{To: "https://example.com/"}
	redirect.Options.Balance = BalanceFirst
	bad["redirects has no health"] = redirect
	for want, r := range bad {
		err := Validate(&r)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v", want, err)
		}
	}
}

// random_two on TCP and UDP is Docktrine's own policy: caddy-l4's
// random_choose can end the gateway. An image without it gets least_conn.
func TestL4RandomTwo(t *testing.T) {
	for _, kind := range []string{KindTCP, KindUDP} {
		r := l4Route(1, "two", kind, 5432, "db1:5432")
		r.Backends = []Backend{{Address: "db1:5432"}, {Address: "db2:5432"}}
		r.Options.Balance = BalanceRandomTwo
		if kind == KindTCP {
			r.Backends = append(r.Backends, Backend{Address: "db3:5432", Backup: true})
			r.Options.Health = &Health{}
		}
		if err := Validate(&r); err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		for tiers, want := range map[bool]string{true: L4RandomChoosePolicy, false: "least_conn"} {
			proxy := obj{}
			l4Balancing(proxy, &r, false, tiers)
			sel := proxy["load_balancing"].(obj)["selection"]
			if sel.(obj)["policy"] == TiersPolicy {
				sel = sel.(obj)["inner"]
			}
			if got := sel.(obj)["policy"]; got != want {
				t.Errorf("%s, tiers %v: %v, want %s", kind, tiers, got, want)
			}
			if out, _ := json.Marshal(proxy); strings.Contains(string(out), `"random_choose"`) {
				t.Errorf("%s, tiers %v: caddy-l4's random_choose in %s", kind, tiers, out)
			}
		}
	}
}
