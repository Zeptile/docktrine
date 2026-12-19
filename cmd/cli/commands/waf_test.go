package commands

import (
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/lb"
)

func TestParseBytes(t *testing.T) {
	for in, want := range map[string]int64{"16384": 16384, "16KiB": 16384, "16k": 16384, "1MiB": 1 << 20, "2 MB": 2 << 20, "512b": 512} {
		if got, err := parseBytes(in); err != nil || got != want {
			t.Errorf("%q: %d, %v; want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"", "0", "-1", "KiB", "1.5MiB", "ten"} {
		if _, err := parseBytes(in); err == nil {
			t.Errorf("%q: no error", in)
		}
	}
}

func TestParseTimeFlag(t *testing.T) {
	now := time.Now()
	if got, err := parseTimeFlag("since", "1h"); err != nil || got.Sub(now.Add(-time.Hour)).Abs() > time.Minute {
		t.Errorf("1h: %v, %v", got, err)
	}
	if got, err := parseTimeFlag("since", "7d"); err != nil || got.Sub(now.AddDate(0, 0, -7)).Abs() > time.Minute {
		t.Errorf("7d: %v, %v", got, err)
	}
	if got, err := parseTimeFlag("since", "2026-12-18T10:00:00Z"); err != nil || !got.Equal(time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)) {
		t.Errorf("RFC 3339: %v, %v", got, err)
	}
	if got, err := parseTimeFlag("since", "2026-12-18 10:00"); err != nil || !got.Equal(time.Date(2026, 12, 18, 10, 0, 0, 0, time.Local)) {
		t.Errorf("local: %v, %v", got, err)
	}
	for _, in := range []string{"yesterday", "d", "-d", "2026-13-01"} {
		if _, err := parseTimeFlag("since", in); err == nil {
			t.Errorf("%q: no error", in)
		}
	}
}

func TestExclusions(t *testing.T) {
	e, err := parseExclusion("942100:/search")
	if err != nil || e != (lb.FirewallExclusion{Rule: 942100, Path: "/search"}) || exclusionString(e) != "942100:/search" {
		t.Errorf("with a path: %+v, %v", e, err)
	}
	if e, err := parseExclusion("941100"); err != nil || e != (lb.FirewallExclusion{Rule: 941100}) || exclusionString(e) != "941100" {
		t.Errorf("without: %+v, %v", e, err)
	}
	for _, in := range []string{"", "x", "0", ":/search"} {
		if _, err := parseExclusion(in); err == nil {
			t.Errorf("%q: no error", in)
		}
	}
}

func TestOwnFirewall(t *testing.T) {
	for _, c := range []struct {
		f    *lb.Firewall
		want string
	}{
		{nil, "follows the default"},
		{&lb.Firewall{}, "follows the default"},
		{&lb.Firewall{Mode: "block", Paranoia: 2}, "block, paranoia 2"},
		{&lb.Firewall{BodyLimit: 65536, Exclusions: []lb.FirewallExclusion{{Rule: 942100, Path: "/search"}}},
			"body limit 64 KiB, excluding 942100:/search, the rest from the default"},
	} {
		if got := ownFirewall(c.f); got != c.want {
			t.Errorf("%+v: %q, want %q", c.f, got, c.want)
		}
	}
}
