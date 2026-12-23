package main

import (
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/database"
)

// Bans over the API: only while they're on, never of who must not be, and
// lifted by any address of a /64. The fake gateway has no bans, so they
// stay pending.
func TestBansAPI(t *testing.T) {
	s := newServer(t)
	expect := func(code int, has, method, path, body string) {
		t.Helper()
		got, out := s.do("admin", method, path, body)
		if got != code || !strings.Contains(out, has) {
			t.Errorf("%s %s %s: %d %s, want %d with %q", method, path, body, got, out, code, has)
		}
	}
	const bans, settings = "/api/firewall/bans", "/api/lb/settings"

	expect(200, `"enabled":false`, "GET", bans, "")
	expect(409, "bans are off", "POST", bans, `{"address": "203.0.113.9"}`)

	for _, bad := range []string{`{"hits": 1}`, `{"hits": 0}`, `{"first": "2h", "longest": "1h"}`, `{"window": "1s"}`, `{"allow": ["office"]}`, `{"nope": 1}`} {
		expect(400, "bans", "PATCH", settings, `{"bans": `+bad+`}`)
	}
	expect(200, `"enabled":true`, "PATCH", settings+"?dry_run=true", `{"bans": {"enabled": true}}`)
	expect(200, `"enabled":false`, "GET", bans, "")
	expect(200, `"allow":["198.51.100.0/24"]`, "PATCH", settings, `{"bans": {"enabled": true, "allow": ["198.51.100.7/24"]}}`)
	// Fields left out keep their value, also when other settings change
	expect(200, `"hits":30`, "PATCH", settings, `{"bans": {"hits": 30}}`)
	expect(200, `"allow":["198.51.100.0/24"]`, "PATCH", settings, `{"http3": false}`)

	for body, why := range map[string]string{
		`{"address": "198.51.100.3"}`:                                              "allowlist",
		`{"address": "10.88.0.4"}`:                                                 "public address",
		`{"address": "203.0.113.0/24"}`:                                            "deny_ips",
		`{"address": "shop.example.com"}`:                                          "isn't an IPv4 address",
		`{"address": "203.0.113.9", "for": "10s"}`:                                 "for must be",
		`{"address": "203.0.113.9", "for": "9000h"}`:                               "for must be",
		`{"address": "203.0.113.9", "for": "forever"}`:                             "invalid",
		`{"address": "203.0.113.9", "reason": "` + strings.Repeat("x", 201) + `"}`: "200 characters",
	} {
		expect(400, why, "POST", bans, body)
	}
	expect(200, `"address":"203.0.113.9"`, "POST", bans, `{"address": "203.0.113.9", "for": "2h", "reason": "scraper"}`)
	expect(200, `"created_by":"admin (admin)"`, "POST", bans, `{"address": "2001:db8:1::5"}`)
	expect(200, `"total":2`, "GET", bans, "")
	expect(200, `"total":1`, "GET", bans+"?q=2001:db8:1::77", "")

	expect(400, "give an address", "DELETE", bans, "")
	expect(400, "give an address", "DELETE", bans+"?all=true&address=203.0.113.9", "")
	expect(404, "isn't banned", "DELETE", bans+"?address=203.0.113.10", "")
	expect(200, `"lifted":1`, "DELETE", bans+"?address=2001:db8:1::77", "")
	events, err := s.db.ListAudit(database.AuditFilter{Limit: 1})
	if err != nil || len(events) != 1 || events[0].Action != "firewall.ban.lift" || events[0].Target != "2001:db8:1::/64" {
		t.Errorf("audit: %+v %v", events, err)
	}
	expect(200, `"lifted":1`, "DELETE", bans+"?all=true", "")
	expect(200, `"total":0`, "GET", bans, "")
}
