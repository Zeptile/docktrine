package postgres

import (
	"strings"
	"testing"
)

func TestNewest(t *testing.T) {
	digest := "@sha256:" + strings.Repeat("a", 64)
	out := []string{"postgres:18.9-trixie", "postgres:18.10-trixie", "postgres:18.11-alpine", "postgres:18.11-alpine3.23", "postgres:18.12", "postgres:18-trixie",
		"postgres:18rc1-trixie", "postgres:19.0-trixie", "postgres:17.13-bookworm", "postgres:17.12-trixie", "postgres:16.17-forky", "postgres:16.18-trixie", "evil/postgres:18.99-trixie"}
	for image, want := range map[string][2]string{
		"postgres:18.7-trixie" + digest:  {"postgres:18.10-trixie", ""},
		"postgres:18.10-trixie" + digest: {"", ""},
		"postgres:18.11-trixie":          {"", ""},
		// Newer, but on another Debian
		"postgres:17.11-trixie": {"postgres:17.12-trixie", "postgres:17.13-bookworm"},
		"postgres:17.12-trixie": {"", "postgres:17.13-bookworm"},
		"postgres:16.16-trixie": {"postgres:16.18-trixie", ""},
		"postgres:15.20-trixie": {"", ""},
		"postgres:18":           {"", ""},
	} {
		if same, elsewhere := New().Newest(image, out); same != want[0] || elsewhere != want[1] {
			t.Errorf("%s: %q and %q, want %q", image, same, elsewhere, want)
		}
	}
	for _, v := range versions {
		if got := New().Minor(v.Image); got != v.Minor {
			t.Errorf("%s has the image of %q", v.Minor, got)
		}
	}
}

func TestCheckMinor(t *testing.T) {
	for version, says := range map[string]string{
		"18": "", "18.7": "", "18.8": "",
		"19":     "another major version than 18",
		"19.0":   "no way back",
		"17.12":  "older major version",
		"18.6":   "older than the 18.7",
		"latest": "isn't a version",
		"18.8; ": "isn't a version",
	} {
		err := New().CheckMinor("postgres:18.7-trixie", version)
		if (err == nil) != (says == "") || err != nil && !strings.Contains(err.Error(), says) {
			t.Errorf("%s: %v, want %q", version, err, says)
		}
	}
}
