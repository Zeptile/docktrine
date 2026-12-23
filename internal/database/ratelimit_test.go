package database

import (
	"reflect"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/lb"
)

// Limits and trusted proxies are kept, and an upgraded install has none.
func TestRateLimitsAndTrustedProxies(t *testing.T) {
	db, _ := openTestDB(t)
	s := lb.DefaultSettings()
	s.TrustedProxies = []string{"203.0.113.0/24"}
	if err := db.SaveLBSettings(s); err != nil {
		t.Fatal(err)
	}
	if got, err := db.GetLBSettings(); err != nil || !reflect.DeepEqual(got.TrustedProxies, s.TrustedProxies) {
		t.Fatalf("%v %v", got.TrustedProxies, err)
	}
	limits := []lb.RateLimit{{Path: "/login", Methods: []string{"POST"}, Requests: 10, Per: lb.Duration(time.Minute), Mode: lb.FirewallBlock}}
	r := &lb.Route{Name: "a", Kind: lb.KindHTTP, Hostnames: []string{"a.example.com"}, Backends: []lb.Backend{{Address: "10.0.0.2:80"}},
		TLS: lb.TLSAuto, Source: lb.SourceCustom, Enabled: true, Options: lb.Options{RateLimits: limits}}
	if err := db.SaveLBRoute(r); err != nil {
		t.Fatal(err)
	}
	if got, err := db.GetLBRoute(r.ID); err != nil || !reflect.DeepEqual(got.Options.RateLimits, limits) {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err := db.Exec(`ALTER TABLE lb_settings DROP COLUMN trusted_proxies`); err != nil {
		t.Fatal(err)
	}
	if err := db.migrate(); err != nil {
		t.Fatal(err)
	}
	if got, err := db.GetLBSettings(); err != nil || got.TrustedProxies == nil || len(got.TrustedProxies) != 0 {
		t.Fatalf("upgraded: %v %v", got.TrustedProxies, err)
	}
}
