package database

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/manifest"
)

func TestLBRoutes(t *testing.T) {
	db, _ := openTestDB(t)

	spec := &manifest.Spec{App: "notes", Environment: "dev", Node: "local", Image: "notes:1"}
	env, err := db.UpsertEnvironment(spec)
	if err != nil {
		t.Fatal(err)
	}

	gen := &lb.Route{
		Name: "notes dev", Kind: lb.KindHTTP, Hostnames: []string{"notes.dev.example.com"},
		Backends: []lb.Backend{{Address: "10.0.0.12:8000"}}, TLS: lb.TLSAuto,
		Source: lb.SourceGenerated, EnvironmentID: &env.ID, Enabled: true,
	}
	if err := db.SaveLBRoute(gen); err != nil {
		t.Fatal(err)
	}
	custom := &lb.Route{
		Name: "nas", Kind: lb.KindHTTP, Hostnames: []string{"nas.example.com"},
		Match:    lb.Match{PathPrefixes: []string{"/photos/"}, Methods: []string{"get"}},
		Backends: []lb.Backend{{Address: "192.168.1.20:5000", Weight: 2}}, TLS: "certificate:3",
		Options: lb.Options{
			WebSockets: new(bool), MaxBodySize: 1 << 30, ResponseTimeout: lb.Duration(5e9),
			AllowIPs: []string{"192.168.0.0/16"},
		},
		Priority: 5, Source: lb.SourceCustom, Enabled: true,
	}
	if err := db.SaveLBRoute(custom); err != nil {
		t.Fatal(err)
	}

	got, err := db.GetLBRoute(custom.ID)
	if err != nil || got == nil {
		t.Fatal(got, err)
	}
	if !slices.Equal(got.Match.PathPrefixes, []string{"/photos"}) || !slices.Equal(got.Match.Methods, []string{"GET"}) {
		t.Errorf("match not normalised and stored: %+v", got.Match)
	}
	if got.Options.WebSockets == nil || *got.Options.WebSockets || got.Options.ResponseTimeout != lb.Duration(5e9) ||
		got.Backends[0].Weight != 2 || got.Priority != 5 || got.TLS != "certificate:3" || got.CreatedAt.IsZero() {
		t.Errorf("route didn't round-trip: %+v", got)
	}

	// A custom route can't take the generated route's hostname, and the
	// failed save leaves nothing behind
	thief := &lb.Route{
		Name: "thief", Kind: lb.KindHTTP, Hostnames: []string{"notes.dev.example.com"},
		Backends: []lb.Backend{{Address: "10.0.0.13:80"}}, TLS: lb.TLSAuto,
		Source: lb.SourceCustom, Enabled: true,
	}
	var ce *lb.ConflictError
	if err := db.SaveLBRoute(thief); !errors.As(err, &ce) || ce.Other.ID != gen.ID {
		t.Fatalf("expected a conflict with the generated route, got %v", err)
	}
	if err := db.SaveLBRoute(&lb.Route{Name: "bad", Kind: lb.KindHTTP, Source: lb.SourceCustom}); err == nil {
		t.Error("an invalid route should be refused")
	}

	// Updating a route doesn't conflict with itself
	custom.Hostnames = append(custom.Hostnames, "photos.example.com")
	if err := db.SaveLBRoute(custom); err != nil {
		t.Fatal(err)
	}
	routes, err := db.ListLBRoutes()
	if err != nil || len(routes) != 2 || len(routes[1].Hostnames) != 2 {
		t.Fatalf("routes: %+v %v", routes, err)
	}

	system := &lb.Route{
		Name: "docktrine", Kind: lb.KindHTTP, Hostnames: []string{"docktrine.example.com"},
		Backends: []lb.Backend{{Address: "127.0.0.1:3000"}}, TLS: lb.TLSAuto,
		Source: lb.SourceSystem, Enabled: true,
	}
	if err := db.SaveLBRoute(system); err != nil {
		t.Fatal(err)
	}
	if err := db.DeleteLBRoute(system.ID); err == nil {
		t.Error("a system route can't be deleted")
	}
	if err := db.DeleteLBRoute(custom.ID); err != nil {
		t.Fatal(err)
	}
	if err := db.DeleteLBRoute(custom.ID); err == nil {
		t.Error("deleting a missing route should fail")
	}

	// Generated routes go with their environment
	if _, err := db.Exec(`DELETE FROM environments WHERE id = ?`, env.ID); err != nil {
		t.Fatal(err)
	}
	if r, _ := db.GetLBRoute(gen.ID); r != nil {
		t.Error("the generated route should be deleted with its environment")
	}
}

func TestLBSettings(t *testing.T) {
	db, _ := openTestDB(t)

	s, err := db.GetLBSettings()
	if err != nil || !reflect.DeepEqual(s, lb.DefaultSettings()) {
		t.Fatalf("defaults: %+v %v", s, err)
	}
	s.Router = lb.RouterLB
	s.ACMEEmail = "ops@example.com"
	s.ACMECA = lb.ACMEStaging
	s.HTTP3 = true
	if err := db.SaveLBSettings(s); err != nil {
		t.Fatal(err)
	}
	s.UnknownHost = lb.UnknownHostReject
	s.AppPorts = "5432,27000-27100"
	if err := db.SaveLBSettings(s); err != nil {
		t.Fatal(err)
	}
	got, err := db.GetLBSettings()
	if err != nil || !reflect.DeepEqual(got, s) {
		t.Fatalf("got %+v, want %+v (%v)", got, s, err)
	}
}

func TestAlertsOpenOncePerSubject(t *testing.T) {
	db, _ := openTestDB(t)
	open := `INSERT INTO alerts (kind, subject, severity, message) VALUES ('cert-expiry', 'a.example.com', 'warning', 'x')`
	if _, err := db.Exec(open); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(open); err == nil {
		t.Error("a second open alert for the same subject should be refused")
	}
	if _, err := db.Exec(`UPDATE alerts SET resolved_at = CURRENT_TIMESTAMP`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(open); err != nil {
		t.Errorf("a new alert after the last resolved: %v", err)
	}
}

func TestLBSystemAndEnvironmentRoutes(t *testing.T) {
	db, _ := openTestDB(t)

	system := lb.SystemRoutes("Docktrine.example.com", "registry.example.com", "127.0.0.1:3000")
	if len(system) != 2 || system[0].Hostnames[0] != "docktrine.example.com" {
		t.Fatalf("system routes %+v", system)
	}
	if err := db.ReplaceLBSystemRoutes(system); err != nil {
		t.Fatal(err)
	}
	first, _ := db.ListLBSystemRoutes()
	// The same again at the next start changes nothing
	if err := db.ReplaceLBSystemRoutes(lb.SystemRoutes("docktrine.example.com", "registry.example.com", "127.0.0.1:3000")); err != nil {
		t.Fatal(err)
	}
	again, _ := db.ListLBSystemRoutes()
	if len(again) != 2 || again[0].ID != first[0].ID || !again[0].UpdatedAt.Equal(first[0].UpdatedAt) {
		t.Errorf("rewritten: %+v then %+v", first, again)
	}
	// The registry on Docktrine's host is one route
	if err := db.ReplaceLBSystemRoutes(lb.SystemRoutes("docktrine.example.com", "docktrine.example.com", "127.0.0.1:3000")); err != nil {
		t.Fatal(err)
	}
	if again, _ = db.ListLBSystemRoutes(); len(again) != 1 {
		t.Errorf("system routes %+v", again)
	}

	env, _ := db.UpsertEnvironment(&manifest.Spec{App: "notes", Environment: "dev", Node: "local", Image: "notes:1"})
	gen := lb.GeneratedRoute("notes", "dev", env.ID, []string{"docktrine.example.com"}, "10.0.0.2:8081")
	var conflict *lb.ConflictError
	if _, err := db.ReplaceLBEnvironmentRoutes(env.ID, []lb.Route{*gen}); !errors.As(err, &conflict) {
		t.Fatalf("took the system route's hostname: %v", err)
	}
	gen = lb.GeneratedRoute("notes", "dev", env.ID, []string{"b.example.com", "A.example.com"}, "10.0.0.2:8081")
	if prev, err := db.ReplaceLBEnvironmentRoutes(env.ID, []lb.Route{*gen}); err != nil || len(prev) != 0 {
		t.Fatal(prev, err)
	}
	prev, err := db.ReplaceLBEnvironmentRoutes(env.ID, nil)
	if err != nil || len(prev) != 1 || !slices.Equal(prev[0].Hostnames, []string{"a.example.com", "b.example.com"}) {
		t.Fatal(prev, err)
	}
	if left, _ := db.ListLBEnvironmentRoutes(env.ID); len(left) != 0 {
		t.Errorf("left %+v", left)
	}
	other := lb.GeneratedRoute("shop", "prod", env.ID+1, []string{"x.example.com"}, "10.0.0.2:8081")
	if _, err := db.ReplaceLBEnvironmentRoutes(env.ID, []lb.Route{*other}); err == nil {
		t.Error("wrote another environment's route")
	}
}

func TestLBDNSTokenAndCertificates(t *testing.T) {
	db, _ := openTestDB(t)
	s := lb.DefaultSettings()
	s.DNSProvider = "cloudflare"
	s.DNSWildcards = []string{"*.apps.example.com"}
	if err := db.SaveLBSettings(s); err != nil {
		t.Fatal(err)
	}
	if err := db.SetLBDNSToken([]byte("sealed")); err != nil {
		t.Fatal(err)
	}
	// Saving the settings keeps the token
	if err := db.SaveLBSettings(s); err != nil {
		t.Fatal(err)
	}
	got, _ := db.GetLBSettings()
	token, _ := db.LBDNSToken()
	if !got.DNSTokenSet || string(token) != "sealed" || got.DNSWildcards[0] != "*.apps.example.com" {
		t.Fatalf("settings %+v, token %q", got, token)
	}
	if err := db.SetLBDNSToken(nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := db.GetLBSettings(); got.DNSTokenSet {
		t.Error("the token should be gone")
	}

	c := &lb.Certificate{Name: "wild", Domains: []string{"*.example.com"}, CertPEM: "cert", ExpiresAt: time.Now().Add(time.Hour)}
	if err := db.SaveLBCertificate(c, []byte("sealed-key")); err != nil {
		t.Fatal(err)
	}
	certs, err := db.ListLBCertificates(func(b []byte) (string, error) { return "open:" + string(b), nil })
	if err != nil || len(certs) != 1 || certs[0].KeyPEM != "open:sealed-key" || certs[0].Domains[0] != "*.example.com" {
		t.Fatalf("certificates %+v (%v)", certs, err)
	}
	s.DefaultCertificateID = &c.ID
	if err := db.SaveLBSettings(s); err != nil {
		t.Fatal(err)
	}
	r := lb.Route{Name: "pinned", Kind: lb.KindHTTP, Hostnames: []string{"a.example.com"},
		Backends: []lb.Backend{{Address: "app:80"}}, TLS: fmt.Sprintf("certificate:%d", c.ID), Source: lb.SourceCustom, Enabled: true}
	if err := db.SaveLBRoute(&r); err != nil {
		t.Fatal(err)
	}
	if err := db.DeleteLBCertificate(c.ID); err == nil {
		t.Fatal("a certificate a route uses can't be deleted")
	}
	if err := db.DeleteLBRoute(r.ID); err != nil {
		t.Fatal(err)
	}
	if err := db.DeleteLBCertificate(c.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := db.GetLBSettings(); got.DefaultCertificateID != nil {
		t.Error("deleting the default certificate should clear the setting")
	}
}

func TestAlertsResolveByThemselves(t *testing.T) {
	db, _ := openTestDB(t)
	for _, h := range []string{"a.example.com", "b.example.com"} {
		if err := db.OpenAlert("cert-expiry", h, AlertWarning, "expires soon"); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.OpenAlert("cert-expiry", "a.example.com", AlertCritical, "expires tomorrow"); err != nil {
		t.Fatal(err)
	}
	if err := db.ResolveAlerts("cert-expiry", []string{"a.example.com"}); err != nil {
		t.Fatal(err)
	}
	open, _ := db.ListAlerts(false, 0)
	if len(open) != 1 || open[0].Subject != "a.example.com" || open[0].Severity != AlertCritical || open[0].Message != "expires tomorrow" {
		t.Fatalf("open alerts %+v", open)
	}
	all, _ := db.ListAlerts(true, 10)
	if len(all) != 2 || all[1].ResolvedAt == nil {
		t.Fatalf("all alerts %+v", all)
	}
	if err := db.ResolveAlerts("cert-expiry", nil); err != nil {
		t.Fatal(err)
	}
	if open, _ := db.ListAlerts(false, 0); len(open) != 0 {
		t.Fatalf("still open: %+v", open)
	}
}

func TestSeedLBSettings(t *testing.T) {
	db, _ := openTestDB(t)

	first := lb.DefaultSettings()
	first.Router = lb.RouterLB
	first.ACMEEmail = "ops@example.com"
	if seeded, err := db.SeedLBSettings(first); err != nil || !seeded {
		t.Fatalf("first: %v %v", seeded, err)
	}
	// Saved settings win: a restart with other env changes nothing
	second := lb.DefaultSettings()
	if seeded, err := db.SeedLBSettings(second); err != nil || seeded {
		t.Fatalf("second: %v %v", seeded, err)
	}
	if got, err := db.GetLBSettings(); err != nil || !reflect.DeepEqual(got, first) {
		t.Fatalf("got %+v, want %+v (%v)", got, first, err)
	}
}
