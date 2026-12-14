package lb

import (
	"reflect"
	"testing"
	"time"
)

func TestExpiring(t *testing.T) {
	now := time.Now()
	day := 24 * time.Hour
	id := int64(1)
	for _, c := range []struct {
		name     string
		c        ServedCertificate
		expiring bool
	}{
		{"90-day ACME, 13 days left", ServedCertificate{NotBefore: now.Add(-77 * day), NotAfter: now.Add(13 * day)}, true},
		{"90-day ACME, 20 days left", ServedCertificate{NotBefore: now.Add(-70 * day), NotAfter: now.Add(20 * day)}, false},
		{"6-day ACME, 3 days left", ServedCertificate{NotBefore: now.Add(-3 * day), NotAfter: now.Add(3 * day)}, false},
		{"6-day ACME, 12 hours left", ServedCertificate{NotBefore: now.Add(-5*day - 12*time.Hour), NotAfter: now.Add(12 * time.Hour)}, true},
		{"uploaded 9-day, 8 days left", ServedCertificate{NotBefore: now.Add(-day), NotAfter: now.Add(8 * day), CertificateID: &id}, true},
		{"missing", ServedCertificate{Missing: true}, false},
	} {
		if got := c.c.Expiring(now); got != c.expiring {
			t.Errorf("%s: expiring %v", c.name, got)
		}
	}
}

func TestCertTargets(t *testing.T) {
	old, recent := time.Unix(1000, 0), time.Unix(2000, 0)
	routes := []Route{
		{Name: "web", Kind: KindHTTP, Hostnames: []string{"a.example.com", "db.example.com"}, TLS: TLSAuto, Enabled: true, UpdatedAt: old},
		{Name: "plain", Kind: KindHTTP, Hostnames: []string{"plain.example.com"}, TLS: TLSNone, Enabled: true},
		{Name: "pg", Kind: KindTCP, ListenPort: 5432, Hostnames: []string{"db.example.com", "pg.example.com"}, TLS: TLSAuto,
			Options: Options{StartTLS: StartTLSPostgres}, Enabled: true, UpdatedAt: recent},
		{Name: "git", Kind: KindTCP, ListenPort: 443, Hostnames: []string{"git.example.com"}, TLS: TLSPassthrough, Enabled: true},
		{Name: "mq", Kind: KindTCP, ListenPort: 8883, Hostnames: []string{"mq.example.com"}, TLS: "certificate:3", Enabled: true},
		{Name: "off", Kind: KindTCP, ListenPort: 9000, Hostnames: []string{"off.example.com"}, TLS: TLSAuto},
		{Name: "taken", Kind: KindTCP, ListenPort: 7000, Hostnames: []string{"taken.example.com"}, TLS: TLSAuto, Enabled: true},
	}
	got := CertTargets(routes, map[string]bool{"tcp/7000": true})
	want := []CertTarget{
		{Hostname: "a.example.com", Port: 443, Written: old},
		// On an HTTP route and a tcp one: checked once, on 443, with the
		// later write
		{Hostname: "db.example.com", Port: 443, Written: recent},
		{Hostname: "pg.example.com", Port: 5432, Postgres: true, Written: recent},
		{Hostname: "mq.example.com", Port: 8883},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
}
