package deploy

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/npm"
)

func customRoute(host, backend string) *lb.Route {
	return &lb.Route{Name: host, Hostnames: []string{host}, Enabled: true,
		Backends: []lb.Backend{{Address: backend}}}
}

func TestSaveRoute(t *testing.T) {
	d, f, _ := moveFixture(t)
	ctx := context.Background()

	// A dry run changes nothing and says what would happen
	p, err := d.SaveRoute(ctx, customRoute("nas.example.com", "192.168.1.20:5000"), true)
	if err != nil || p.Action != "create" || !p.DryRun || !slices.Equal(p.Certificates, []string{"nas.example.com"}) {
		t.Fatalf("dry run %+v, %v", p, err)
	}
	if routes, _ := d.db.ListLBRoutes(); len(routes) != 0 || len(f.applied) != 0 {
		t.Fatalf("dry run changed something: %v %v", routes, f.applied)
	}

	r := customRoute("nas.example.com", "192.168.1.20:5000")
	r.Options.BasicAuth = []lb.BasicAuthUser{{Username: "alex", Password: "hunter2"}}
	p, err = d.SaveRoute(ctx, r, false)
	if err != nil || p.Action != "create" || !p.Loaded || r.Source != lb.SourceCustom {
		t.Fatalf("create %+v, %v", p, err)
	}
	saved, _ := d.db.GetLBRoute(r.ID)
	if u := saved.Options.BasicAuth[0]; !strings.HasPrefix(u.PasswordHash, "$2") || u.Password != "" {
		t.Fatalf("basic auth stored as %+v", u)
	}
	if !slices.Equal(f.applied, []string{RouteCause(r.ID)}) {
		t.Errorf("applied %v", f.applied)
	}

	// Sent back without the password: the hash stays, nothing changes
	again := *saved
	again.Options.BasicAuth = []lb.BasicAuthUser{{Username: "alex"}}
	if p, err := d.SaveRoute(ctx, &again, false); err != nil || p.Action != "none" {
		t.Fatalf("resave %+v, %v", p, err)
	}

	// An app's hostname, a refused backend, a generated route
	for _, c := range []struct {
		r    *lb.Route
		want string
	}{
		{customRoute("other.example.com", "127.0.0.1:2375"), "Docker"},
		{customRoute("other.example.com", "169.254.169.254:80"), "metadata"},
	} {
		if _, err := d.SaveRoute(ctx, c.r, false); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v: got %v, want %q", c.r.Backends, err, c.want)
		}
	}
	move(t, d, "notes.example.com", lb.RouterLB)
	if _, err := d.SaveRoute(ctx, customRoute("notes.example.com", "10.0.0.9:80"), false); err == nil || !strings.Contains(err.Error(), "belongs to another route") {
		t.Errorf("took an app's hostname: %v", err)
	}
	gen, _ := d.db.ListLBRoutes()
	for _, g := range gen {
		if g.Source == lb.SourceGenerated {
			if _, err := d.SaveRoute(ctx, &g, false); err == nil || !strings.Contains(err.Error(), "docktrine.yaml") {
				t.Errorf("changed a generated route: %v", err)
			}
			if _, err := d.DeleteRoute(ctx, g.ID, false); err == nil {
				t.Errorf("deleted a generated route")
			}
		}
	}

	// Refused by Caddy: put back as it was
	f.err = &lb.AdminError{Status: 400, Message: "no"}
	changed := *saved
	changed.Backends = []lb.Backend{{Address: "192.168.1.21:5000"}}
	changed.Options.BasicAuth = nil
	if _, err := d.SaveRoute(ctx, &changed, false); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("refusal: %v", err)
	}
	if back, _ := d.db.GetLBRoute(r.ID); back.Backends[0].Address != "192.168.1.20:5000" {
		t.Errorf("not put back: %+v", back.Backends)
	}
	f.err = nil

	// Delete: dry run, then for real
	if p, err := d.DeleteRoute(ctx, r.ID, true); err != nil || p.Action != "delete" || !strings.Contains(p.Warning, "NPM") {
		t.Fatalf("delete dry run %+v, %v", p, err)
	}
	if _, err := d.DeleteRoute(ctx, r.ID, false); err != nil {
		t.Fatal(err)
	}
	if back, _ := d.db.GetLBRoute(r.ID); back != nil {
		t.Errorf("still there")
	}
}

func TestSaveRouteWithBackups(t *testing.T) {
	d, f, _ := moveFixture(t)
	ctx := context.Background()
	route := func() *lb.Route {
		r := customRoute("nas.example.com", "192.168.1.20:5000")
		r.Backends = []lb.Backend{{Address: "192.168.1.30:5000", Backup: true}, r.Backends[0]}
		return r
	}
	const noChecks, oldImage = "without health checks", "too old for backup backends"
	p, err := d.SaveRoute(ctx, route(), true)
	if err != nil || !strings.Contains(p.Warning, noChecks) || strings.Contains(p.Warning, oldImage) {
		t.Fatalf("dry run %+v, %v", p, err)
	}
	f.noBackups = true
	r := route()
	r.Options.Health = &lb.Health{Path: "/up"}
	p, err = d.SaveRoute(ctx, r, false)
	if err != nil || strings.Contains(p.Warning, noChecks) || !strings.Contains(p.Warning, oldImage) {
		t.Fatalf("old image %+v, %v", p, err)
	}
	// Saved in the order given, old image or not
	if saved, _ := d.db.GetLBRoute(r.ID); !slices.Equal(saved.Backends, route().Backends) {
		t.Errorf("saved %+v", saved.Backends)
	}
	// Sent back without the flag, as an older client does: that's a change
	again := *r
	again.Backends = []lb.Backend{{Address: "192.168.1.30:5000"}, {Address: "192.168.1.20:5000"}}
	if p, err := d.SaveRoute(ctx, &again, true); err != nil || p.Action != "update" || p.Warning != "" {
		t.Errorf("without the flag %+v, %v", p, err)
	}
	// Backups pass the same address checks
	bad := route()
	bad.Backends[0].Address = "169.254.169.254:80"
	if _, err := d.SaveRoute(ctx, bad, true); err == nil || !strings.Contains(err.Error(), "metadata") {
		t.Errorf("refused backup: %v", err)
	}

	for _, noBackups := range []bool{true, false} {
		states, err := d.RouteStates(lb.LiveState{State: &lb.GatewayState{}, NoBackups: noBackups})
		if err != nil || len(states) != 1 {
			t.Fatalf("%+v %v", states, err)
		}
		st := states[0]
		if b := st.Backends[0]; (st.BackupsUnused != "") != noBackups || (b.TakesTraffic != nil && !*b.TakesTraffic) != noBackups || (b.Error != "") != noBackups {
			t.Errorf("no backups %v: %+v", noBackups, st)
		}
	}
}

func TestTestRoute(t *testing.T) {
	d, _, _ := moveFixture(t)
	ctx := context.Background()
	// A wildcard needs DNS-01
	if _, err := d.SaveRoute(ctx, customRoute("*.lab.example.com", "10.0.0.5:80"), false); err == nil || !strings.Contains(err.Error(), "DNS") {
		t.Fatalf("a wildcard with no DNS provider: %v", err)
	}
	s, _ := d.db.GetLBSettings()
	s.DNSProvider, s.DNSTokenSet = "cloudflare", true
	if err := d.db.SaveLBSettings(s); err != nil {
		t.Fatal(err)
	}
	if _, err := d.SaveRoute(ctx, customRoute("*.lab.example.com", "10.0.0.5:80"), false); err != nil {
		t.Fatal(err)
	}
	api := customRoute("nas.lab.example.com", "10.0.0.6:80")
	api.Match.PathPrefixes = []string{"/api"}
	if _, err := d.SaveRoute(ctx, api, false); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ url, route, why string }{
		{"https://nas.lab.example.com/api/x?y=1", "nas.lab.example.com", "path prefix /api"},
		{"nas.lab.example.com/photos", "*.lab.example.com", "wildcard"},
		{"https://NAS.lab.example.com:8443/", "*.lab.example.com", "wildcard"},
		{"https://nope.example.com/", "", "falls through to NPM"},
	} {
		got, err := d.TestRoute(c.url, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		name := ""
		if got.Route != nil {
			name = got.Route.Name
		}
		if name != c.route || !strings.Contains(got.Why, c.why) {
			t.Errorf("%s: route %q, why %q", c.url, name, got.Why)
		}
	}
}

func TestMoveHostnameDryRun(t *testing.T) {
	d, f, r := moveFixture(t)
	m, err := d.MoveHostname(context.Background(), "notes.example.com", lb.RouterLB, true, true)
	if err != nil || !m.Changed || !m.DryRun || m.Route != "notes/dev" || !slices.Equal(m.Certificates, []string{"notes.example.com"}) {
		t.Fatalf("dry run %+v, %v", m, err)
	}
	if got := hostnames(t, d, r.env); len(got) != 0 || len(f.applied) != 0 {
		t.Fatalf("dry run changed something: %v %v", got, f.applied)
	}
}

func TestImportFromNPM(t *testing.T) {
	d, f, _ := moveFixture(t)
	hosts := []map[string]any{
		// Docktrine's own proxy host for notes/dev
		{"id": 1, "domain_names": []string{"notes.example.com"}, "forward_scheme": "http", "forward_host": "10.0.0.2", "forward_port": 8081, "enabled": true, "certificate_id": 3},
		// A NAS, HTTPS with websockets, NPM 2.9 style booleans
		{"id": 2, "domain_names": []string{"nas.example.com", "photos.example.com"}, "forward_scheme": "http", "forward_host": "192.168.1.20", "forward_port": 5000, "enabled": 1, "certificate_id": 4, "ssl_forced": 1, "allow_websocket_upgrade": 1, "hsts_enabled": 0},
		{"id": 3, "domain_names": []string{"wiki.example.com"}, "forward_scheme": "http", "forward_host": "192.168.1.30", "forward_port": 80, "enabled": true, "certificate_id": 0, "advanced_config": "location /x { }"},
		{"id": 4, "domain_names": []string{"old.example.com"}, "forward_scheme": "http", "forward_host": "192.168.1.31", "forward_port": 80, "enabled": false, "certificate_id": 0},
		{"id": 5, "domain_names": []string{"docker.example.com"}, "forward_scheme": "http", "forward_host": "127.0.0.1", "forward_port": 2375, "enabled": true, "certificate_id": 0},
		{"id": 6, "domain_names": []string{"git.example.com"}, "forward_scheme": "http", "forward_host": "gitea", "forward_port": 3000, "enabled": true, "certificate_id": 0},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tokens":
			json.NewEncoder(w).Encode(map[string]any{"token": "t", "expires": "2099-01-01T00:00:00Z"})
		case "/api/nginx/proxy-hosts":
			json.NewEncoder(w).Encode(hosts)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	d.cfg.NPM = npm.New(srv.URL, "a@b.c", "x")

	preview, err := d.ImportFromNPM(context.Background(), true, true)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{ImportApp, ImportNew, ImportFlagged, ImportSkipped, ImportFlagged, ImportFlagged}
	for i, h := range preview.Hosts {
		if h.Status != want[i] {
			t.Errorf("host %d: %s (%v), want %s", h.NPMID, h.Status, h.Flags, want[i])
		}
	}
	if f := preview.Hosts[5].Flags; len(f) != 1 || !strings.Contains(f[0], "only Docker resolves") {
		t.Errorf("container name flags: %v", f)
	}
	if preview.Hosts[0].App != "notes" || preview.Hosts[0].Env != "dev" || preview.Created != 1 {
		t.Errorf("preview %+v", preview)
	}
	if routes, _ := d.db.ListLBRoutes(); len(routes) != 0 {
		t.Fatalf("preview created routes")
	}

	plan, err := d.ImportFromNPM(context.Background(), false, true)
	if err != nil || plan.Created != 1 {
		t.Fatalf("import %+v, %v", plan, err)
	}
	r, _ := d.db.GetLBRoute(plan.Hosts[1].RouteID)
	if r == nil || r.Enabled || r.Source != lb.SourceImported || r.TLS != lb.TLSAuto ||
		r.Options.HSTS == nil || *r.Options.HSTS || r.Options.WebSockets != nil ||
		!slices.Equal(r.Hostnames, []string{"nas.example.com", "photos.example.com"}) {
		t.Fatalf("imported %+v", r)
	}
	if len(f.applied) != 0 {
		t.Errorf("import loaded something: %v", f.applied)
	}
	// Again: it exists
	plan, _ = d.ImportFromNPM(context.Background(), false, true)
	if plan.Created != 0 || plan.Hosts[1].Status != ImportExists {
		t.Errorf("second import %+v", plan.Hosts[1])
	}
	// The switch enables it, with both hostnames
	m := move(t, d, "photos.example.com", lb.RouterLB)
	if !slices.Equal(m.With, []string{"nas.example.com"}) {
		t.Errorf("move %+v", m)
	}
}

func TestDockerOnlyName(t *testing.T) {
	for host, want := range map[string]bool{
		"gitea": true, "Gitea": true, "host.docker.internal": true, "wiki-prod": true,
		"192.168.1.20": false, "::1": false, "localhost": false, "nas.lan": false, "app.example.com": false,
	} {
		if got := dockerOnlyName(host); got != want {
			t.Errorf("%s: %v, want %v", host, got, want)
		}
	}
}

func TestSaveL4Route(t *testing.T) {
	d, f, _ := moveFixture(t)
	ctx := context.Background()
	tcp := func(port int) *lb.Route {
		return &lb.Route{Name: "echo", Kind: lb.KindTCP, ListenPort: port, Enabled: true,
			Backends: []lb.Backend{{Address: "192.168.1.20:7000"}}}
	}

	p, err := d.SaveRoute(ctx, tcp(7000), true)
	if err != nil || p.Action != "create" || !slices.Equal(p.OpenPorts, []string{"tcp/7000"}) || p.Route.TLS != lb.TLSNone ||
		len(p.Certificates) != 0 || !strings.Contains(p.Warning, "cloud provider") {
		t.Fatalf("dry run %+v, %v", p, err)
	}
	r := tcp(7000)
	if p, err = d.SaveRoute(ctx, r, false); err != nil || !p.Loaded {
		t.Fatalf("create %+v, %v", p, err)
	}

	// Reserved ports, and one route per port and protocol
	for port, want := range map[int]string{22: "SSH", 80: "HTTP", 3000: "Docktrine", 443: "HTTPS", 7000: "port"} {
		if _, err := d.SaveRoute(ctx, tcp(port), true); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("port %d: %v", port, err)
		}
	}
	udp := &lb.Route{Name: "game", Kind: lb.KindUDP, ListenPort: 51820, Enabled: true,
		Backends: []lb.Backend{{Address: "192.168.1.20:27015"}}}
	if _, err := d.SaveRoute(ctx, udp, true); err == nil || !strings.Contains(err.Error(), "WireGuard") {
		t.Errorf("udp 51820: %v", err)
	}
	udp.ListenPort = 7000 // tcp/7000 and udp/7000 are different ports
	if p, err := d.SaveRoute(ctx, udp, false); err != nil || !slices.Equal(p.OpenPorts, []string{"udp/7000"}) {
		t.Fatalf("udp %+v, %v", p, err)
	}

	// Moving and disabling close the old port; deleting closes it
	moved := *r
	moved.ListenPort = 7001
	if p, err := d.SaveRoute(ctx, &moved, true); err != nil || !slices.Equal(p.OpenPorts, []string{"tcp/7001"}) || !slices.Equal(p.ClosePorts, []string{"tcp/7000"}) {
		t.Fatalf("move %+v, %v", p, err)
	}
	off := *r
	off.Enabled = false
	if p, err := d.SaveRoute(ctx, &off, true); err != nil || len(p.OpenPorts) != 0 || !slices.Equal(p.ClosePorts, []string{"tcp/7000"}) {
		t.Fatalf("disable %+v, %v", p, err)
	}
	if p, err := d.DeleteRoute(ctx, r.ID, false); err != nil || !slices.Equal(p.ClosePorts, []string{"tcp/7000"}) || !strings.Contains(p.Warning, "closes tcp/7000") {
		t.Fatalf("delete %+v, %v", p, err)
	}
	if len(f.applied) != 3 {
		t.Errorf("applied %v", f.applied)
	}

	// Which route a port takes
	pt, err := d.TestPort("udp://:7000", "", nil)
	if err != nil || !pt.Matched || pt.Route.Name != "game" {
		t.Fatalf("test udp %+v, %v", pt, err)
	}
	if pt, err = d.TestPort("udp://:7000", "", map[string]bool{"udp/7000": true}); err != nil || pt.Matched || pt.Route == nil {
		t.Fatalf("taken %+v, %v", pt, err)
	}
	if pt, err = d.TestPort("tcp://db.example.com:7000", "", nil); err != nil || pt.Matched || pt.SNI != "db.example.com" {
		t.Fatalf("test tcp %+v, %v", pt, err)
	}
	if _, err = d.TestPort("tcp://db.example.com", "", nil); err == nil {
		t.Error("a port is needed")
	}
}
