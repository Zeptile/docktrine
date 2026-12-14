package main

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/wgnet"
)

// The gateway's name is looked up when there's no endpoint yet, not again
// while the handshake is fresh, again once it's stale (then every 5
// minutes), and a failed lookup keeps the old address.
func TestEndpointsResolveWhenStale(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	gwKey := "R2F0ZXdheUtleUdhdGV3YXlLZXlHYXRld2F5S2V5MDA="
	dump := func(ep string, handshake time.Time) string {
		hs := int64(0)
		if !handshake.IsZero() {
			hs = handshake.Unix()
		}
		return fmt.Sprintf("cHJpdg==\tcHVi\t34120\toff\n%s\t(none)\t%s\t10.88.0.0/16\t%d\t10\t20\t25\n", gwKey, ep, hs)
	}
	r := &fakeRunner{answers: map[string]fakeAnswer{"wg show wg0 dump": {out: dump("(none)", time.Time{})}}}
	lookups, answer := 0, "203.0.113.1"
	var lookupErr error
	a := &Agent{Run: r, Now: func() time.Time { return now },
		Resolve: func(ctx context.Context, host string) ([]netip.Addr, error) {
			lookups++
			if host != "wg.test" {
				t.Errorf("looked up %q", host)
			}
			if lookupErr != nil {
				return nil, lookupErr
			}
			return []netip.Addr{netip.MustParseAddr(answer)}, nil
		}}
	c := &wgnet.Config{Interface: wgnet.InterfaceConfig{Name: "wg0"},
		Peers: []wgnet.Peer{{PublicKey: gwKey, Endpoint: "wg.test:51820"}}}
	check := func(step, want string, wantLookups int) {
		t.Helper()
		got, _, err := a.endpoints(c)
		if err != nil {
			t.Fatalf("%s: %v", step, err)
		}
		if got[gwKey] != want || lookups != wantLookups {
			t.Fatalf("%s: endpoint %q after %d lookups, want %q after %d", step, got[gwKey], lookups, want, wantLookups)
		}
	}
	check("no endpoint yet", "203.0.113.1:51820", 1)

	// Fresh handshake: the gateway moved, but nothing's looked up
	answer = "203.0.113.2"
	r.answers["wg show wg0 dump"] = fakeAnswer{out: dump("203.0.113.1:51820", now.Add(-time.Minute))}
	check("fresh", "203.0.113.1:51820", 1)

	// Stale: looked up again, and the new address used
	now = now.Add(10 * time.Minute)
	check("stale", "203.0.113.2:51820", 2)

	// Still stale a minute later: not looked up again until 5 minutes on
	r.answers["wg show wg0 dump"] = fakeAnswer{out: dump("203.0.113.2:51820", now.Add(-13*time.Minute))}
	now = now.Add(time.Minute)
	check("stale, a minute on", "203.0.113.2:51820", 2)
	now = now.Add(5 * time.Minute)
	check("stale, 6 minutes on", "203.0.113.2:51820", 3)

	// A failed lookup keeps the address it has, with a warning
	lookupErr = errors.New("no such host")
	now = now.Add(5 * time.Minute)
	_, warnings, err := a.endpoints(c)
	if err != nil || len(warnings) != 1 || !strings.Contains(warnings[0], "keeping 203.0.113.2:51820") {
		t.Fatalf("failed lookup: %v, %q", err, warnings)
	}

	// The config's port changed: looked up at once
	lookupErr = nil
	r.answers["wg show wg0 dump"] = fakeAnswer{out: dump("203.0.113.2:51820", now)}
	c.Peers[0].Endpoint = "wg.test:51999"
	check("new port", "203.0.113.2:51999", 5)

	// With no endpoint at all, a failed lookup is an error
	b := &Agent{Run: &fakeRunner{answers: map[string]fakeAnswer{"wg show wg0 dump": {out: dump("(none)", time.Time{})}}},
		Resolve: func(ctx context.Context, host string) ([]netip.Addr, error) { return nil, errors.New("no such host") }}
	if _, _, err := b.endpoints(c); err == nil || !strings.Contains(err.Error(), "wg.test") {
		t.Fatalf("no endpoint, failed lookup: %v", err)
	}

	// An address is used as is
	c.Peers[0].Endpoint = "198.51.100.9:51820"
	if got, _, _ := b.endpoints(c); got[gwKey] != "198.51.100.9:51820" {
		t.Fatalf("address: %q", got)
	}
}
