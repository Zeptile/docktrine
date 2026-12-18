package lb

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// privateRoutes: a private tcp route (Postgres on a node), a private udp
// route limited to one node, and a public tcp route next to them.
func privateRoutes(t *testing.T) []Route {
	db := l4Route(1, "db", KindTCP, 5432, "10.88.0.18:40000")
	db.Options.Private = true
	game := l4Route(2, "game", KindUDP, 27015, "10.88.0.18:40001")
	game.Options.Private = true
	game.Options.AllowIPs = []string{"10.88.0.19/32"}
	web := l4Route(3, "web", KindTCP, 7000, "10.88.0.18:40002")
	routes := []Route{db, game, web}
	for i := range routes {
		if err := Validate(&routes[i]); err != nil {
			t.Fatal(err)
		}
	}
	return routes
}

func TestPrivateRoutesRender(t *testing.T) {
	routes := privateRoutes(t)

	// Network off: private routes aren't loaded, the public one is
	s := DefaultSettings()
	out, err := Render(routes, nil, s)
	if err != nil {
		t.Fatal(err)
	}
	if ports, _ := ConfigPorts(out); strings.Join(ports, " ") != "tcp/7000" {
		t.Errorf("network off: ports %v", ports)
	}
	if p, _ := ConfigPrivatePorts(out); len(p) != 0 {
		t.Errorf("network off: private ports %v", p)
	}

	s.Network = "10.88.0.0/16"
	out, err = Render(routes, nil, s)
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Apps struct {
			Layer4 struct {
				Servers map[string]json.RawMessage
			}
		}
	}
	if err := json.Unmarshal(out, &cfg); err != nil {
		t.Fatal(err)
	}
	servers := map[string]string{}
	for name, raw := range cfg.Apps.Layer4.Servers {
		var b bytes.Buffer
		if err := json.Compact(&b, raw); err != nil {
			t.Fatal(err)
		}
		servers[name] = b.String()
	}
	for _, name := range []string{"tcp-5432-private", "udp-27015-private", "tcp-7000"} {
		if _, ok := servers[name]; !ok {
			t.Errorf("no server %s: %s", name, out)
		}
	}
	// Every port is listened on (and opened by the gateway), the private
	// ones on the WireGuard network only
	if ports, _ := ConfigPorts(out); strings.Join(ports, " ") != "tcp/5432 tcp/7000 udp/27015" {
		t.Errorf("ports %v", ports)
	}
	if p, _ := ConfigPrivatePorts(out); strings.Join(p, " ") != "tcp/5432 udp/27015" {
		t.Errorf("private ports %v", p)
	}

	// tcp: from the network, to the gateway's address on it
	db := servers["tcp-5432-private"]
	for _, want := range []string{`"listen":["tcp/:5432"]`, `"remote_ip":{"ranges":["10.88.0.0/16"]}`, `"local_ip":{"ranges":["10.88.0.1/32"]}`} {
		if !strings.Contains(db, want) {
			t.Errorf("db: no %s in %s", want, db)
		}
	}
	// udp: its allow list (inside the network); a udp listener's local
	// address is its own, so no local_ip
	game := servers["udp-27015-private"]
	if !strings.Contains(game, `"remote_ip":{"ranges":["10.88.0.19/32"]}`) || strings.Contains(game, "local_ip") {
		t.Errorf("game: %s", game)
	}
	if web := servers["tcp-7000"]; strings.Contains(web, "remote_ip") || strings.Contains(web, "local_ip") {
		t.Errorf("a public route got a private match: %s", web)
	}
}

func TestPrivateRouteValidation(t *testing.T) {
	h := httpRoute(1, "web", "app.example.com")
	h.Backends = []Backend{{Address: "app:80"}}
	h.Options.Private = true
	if err := Validate(&h); err == nil || !strings.Contains(err.Error(), "private") {
		t.Errorf("http route with private: %v", err)
	}

	on443 := l4Route(2, "git", KindTCP, 443, "10.88.0.18:40000")
	on443.TLS, on443.Hostnames = TLSPassthrough, []string{"git.example.com"}
	on443.Options.Private = true
	if err := Validate(&on443); err == nil || !strings.Contains(err.Error(), "443") {
		t.Errorf("private on 443: %v", err)
	}

	db := l4Route(3, "db", KindTCP, 5432, "10.88.0.18:40000")
	if err := CheckPrivate(db, ""); err != nil {
		t.Errorf("a public route needs no network: %v", err)
	}
	db.Options.Private = true
	if err := CheckPrivate(db, ""); err == nil || !strings.Contains(err.Error(), "network enable") {
		t.Errorf("network off: %v", err)
	}
	if err := CheckPrivate(db, "10.88.0.0/16"); err != nil {
		t.Errorf("network on: %v", err)
	}
	db.Options.AllowIPs = []string{"10.88.0.18", "10.88.0.16/28"}
	if err := CheckPrivate(db, "10.88.0.0/16"); err != nil {
		t.Errorf("allow inside the network: %v", err)
	}
	for _, outside := range []string{"203.0.113.7/32", "10.0.0.0/8"} {
		db.Options.AllowIPs = []string{outside}
		if err := CheckPrivate(db, "10.88.0.0/16"); err == nil || !strings.Contains(err.Error(), "isn't on the WireGuard network") {
			t.Errorf("allow %s: %v", outside, err)
		}
	}
}

func TestPrivateAndPublicDontSharePorts(t *testing.T) {
	sni := func(id int64, host string, private bool) Route {
		r := l4Route(id, host, KindTCP, 7445, "10.88.0.18:40000")
		r.TLS, r.Hostnames = TLSPassthrough, []string{host}
		r.Options.Private = private
		return r
	}
	err := CheckConflicts(sni(1, "a.example.com", true), []Route{sni(2, "b.example.com", false)})
	if err == nil || !strings.Contains(err.Error(), "private route can't share") {
		t.Errorf("private next to public: %v", err)
	}
	if err := CheckConflicts(sni(1, "a.example.com", true), []Route{sni(2, "b.example.com", true)}); err != nil {
		t.Errorf("two private SNI routes share a port: %v", err)
	}
}
