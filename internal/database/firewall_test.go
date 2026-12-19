package database

import (
	"reflect"
	"testing"

	"github.com/Zeptile/docktrine/internal/lb"
)

// An install that had the load balancer before the firewall keeps it off;
// a new one starts in detect.
func TestFirewallMigration(t *testing.T) {
	db, _ := openTestDB(t)
	if s, err := db.GetLBSettings(); err != nil || s.Firewall.Mode != lb.FirewallDetect {
		t.Fatalf("new install: %+v, %v", s.Firewall, err)
	}
	if err := db.SaveLBSettings(lb.DefaultSettings()); err != nil {
		t.Fatal(err)
	}
	r := &lb.Route{Name: "a", Kind: lb.KindHTTP, Hostnames: []string{"a.example.com"},
		Backends: []lb.Backend{{Address: "10.0.0.2:80"}}, TLS: lb.TLSAuto, Source: lb.SourceCustom, Enabled: true}
	if err := db.SaveLBRoute(r); err != nil {
		t.Fatal(err)
	}
	// As a database from before it
	for _, q := range []string{`ALTER TABLE lb_settings DROP COLUMN firewall`, `ALTER TABLE lb_routes DROP COLUMN firewall`,
		`ALTER TABLE lb_settings DROP COLUMN firewall_events`} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.migrate(); err != nil {
		t.Fatal(err)
	}
	s, err := db.GetLBSettings()
	if err != nil || !reflect.DeepEqual(s.Firewall, lb.Firewall{Mode: lb.FirewallOff}) {
		t.Fatalf("upgraded install: %+v, %v", s.Firewall, err)
	}
	if s.FirewallEvents != (lb.EventRetention{Days: 14, Events: 100000}) {
		t.Fatalf("upgraded retention: %+v", s.FirewallEvents)
	}
	got, err := db.GetLBRoute(r.ID)
	if err != nil || got.Firewall != nil {
		t.Fatalf("upgraded route: %+v, %v", got, err)
	}
}

func TestFirewallSettings(t *testing.T) {
	db, _ := openTestDB(t)
	s := lb.DefaultSettings()
	s.Firewall = lb.Firewall{Mode: lb.FirewallBlock, Paranoia: 2, BodyLimit: 16 << 10,
		OverLimit: &lb.OverLimit{Others: lb.OverLimitPass}}
	if err := db.SaveLBSettings(s); err != nil {
		t.Fatal(err)
	}
	got, err := db.GetLBSettings()
	if err != nil || !reflect.DeepEqual(got.Firewall, s.Firewall) {
		t.Fatalf("settings: %+v, %v", got.Firewall, err)
	}

	f := &lb.Firewall{Mode: lb.FirewallDetect, Exclusions: []lb.FirewallExclusion{{Rule: 942100, Path: "/search"}}}
	r := &lb.Route{Name: "a", Kind: lb.KindHTTP, Hostnames: []string{"a.example.com"},
		Backends: []lb.Backend{{Address: "10.0.0.2:80"}}, TLS: lb.TLSAuto, Source: lb.SourceCustom, Enabled: true,
		Firewall: f}
	if err := db.SaveLBRoute(r); err != nil {
		t.Fatal(err)
	}
	route, err := db.GetLBRoute(r.ID)
	if err != nil || !reflect.DeepEqual(route.Firewall, f) {
		t.Fatalf("route: %+v, %v", route.Firewall, err)
	}
	// An empty one is stored as none
	r.Firewall = &lb.Firewall{}
	if err := db.SaveLBRoute(r); err != nil {
		t.Fatal(err)
	}
	var stored *string
	if err := db.QueryRow(`SELECT firewall FROM lb_routes WHERE id = ?`, r.ID).Scan(&stored); err != nil || stored != nil {
		t.Fatalf("empty firewall stored as %v, %v", stored, err)
	}
}

// Docktrine's own routes are rewritten at each start; their firewall stays.
func TestSystemRoutesKeepTheirFirewall(t *testing.T) {
	db, _ := openTestDB(t)
	system := func() []lb.Route { return lb.SystemRoutes("docktrine.example.com", "", "172.17.0.1:3000") }
	if err := db.ReplaceLBSystemRoutes(system()); err != nil {
		t.Fatal(err)
	}
	routes, err := db.ListLBSystemRoutes()
	if err != nil || len(routes) != 1 || routes[0].Firewall != nil {
		t.Fatalf("%+v, %v", routes, err)
	}
	r := routes[0]
	r.Firewall = &lb.Firewall{Mode: lb.FirewallDetect}
	if err := db.SaveLBRoute(&r); err != nil {
		t.Fatal(err)
	}
	if err := db.ReplaceLBSystemRoutes(system()); err != nil {
		t.Fatal(err)
	}
	routes, err = db.ListLBSystemRoutes()
	if err != nil || len(routes) != 1 || routes[0].Firewall == nil || routes[0].Firewall.Mode != lb.FirewallDetect {
		t.Fatalf("after a restart: %+v, %v", routes[0].Firewall, err)
	}
}
