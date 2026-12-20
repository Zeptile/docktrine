package docktrine

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/caddyserver/caddy/v2"
)

// A set pushed in the config replaces the image's, and a bad one fails the
// whole load: Caddy keeps running the last good config.
func TestPatchSetApp(t *testing.T) {
	bundled, err := LoadPatches(testPatchesDir)
	if err != nil {
		t.Fatal(err)
	}
	var entries []PatchSetEntry
	for _, p := range bundled.list {
		entries = append(entries, PatchSetEntry{ID: p.ID, CVEs: p.CVEs, Title: p.Title, Rules: p.rules})
	}
	newer := append(entries[1:len(entries):len(entries)], PatchSetEntry{
		ID: "VP-0099", CVEs: []string{"CVE-2099-0001"}, Title: "Test patch",
		Rules: `SecRule &REQUEST_HEADERS:x-test-exploit "@gt 0" "id:3009900,phase:1,deny,status:403,log,msg:'test exploit'"`,
	})
	addr := freeAddr(t)
	load := func(set []PatchSetEntry, version string) error {
		apps := map[string]any{"http": map[string]any{"servers": map[string]any{"t": map[string]any{
			"listen":          []string{addr},
			"automatic_https": map[string]any{"disable": true},
			"routes": []any{map[string]any{"handle": []any{
				map[string]any{"handler": "docktrine_waf", "route": "7", "mode": "block"},
				map[string]any{"handler": "static_response", "status_code": 200},
			}}},
		}}}}
		if set != nil {
			apps[PatchSetAppID] = map[string]any{"version": version, "patches": set}
		}
		cfg, _ := json.Marshal(map[string]any{
			"admin":   map[string]any{"disabled": true, "config": map[string]any{"persist": false}},
			"logging": map[string]any{"logs": map[string]any{"default": map[string]any{"level": "PANIC"}}},
			"apps":    apps,
		})
		return caddy.Load(cfg, true)
	}
	t.Cleanup(func() { _ = caddy.Stop() })
	status := func(header string) int {
		t.Helper()
		r, _ := http.NewRequest("GET", "http://"+addr+"/", nil)
		r.Header.Set("User-Agent", "Mozilla/5.0")
		r.Header.Set("Accept", "text/html")
		if header != "" {
			r.Header.Set(header, "1")
		}
		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}

	// The image's set
	if err := load(nil, ""); err != nil {
		t.Fatal(err)
	}
	if got := status("X-Test-Exploit"); got != 200 {
		t.Fatalf("bundled set: %d", got)
	}

	// A newer one: VP-0099 runs, and its events name it
	if err := load(newer, "2026-12-19"); err != nil {
		t.Fatal(err)
	}
	theEvents = newEvents(EventRingSize)
	if got := status("X-Test-Exploit"); got != 403 {
		t.Fatalf("newer set: %d", got)
	}
	events := theEvents.since(0, maxEventPage).Events
	if len(events) == 0 || events[0].Patch != "VP-0099" || events[0].CVE != "CVE-2099-0001" ||
		!strings.HasPrefix(events[0].Message, "Virtual patch VP-0099 (CVE-2099-0001): ") {
		t.Fatalf("%+v", events)
	}

	// Refused, whole: what ran before still runs
	bad := append(append([]PatchSetEntry(nil), newer...), PatchSetEntry{
		ID: "VP-0100", CVEs: []string{"CVE-2099-0002"}, Title: "Bad", Rules: "SecRuleEngine Off\n",
	})
	for name, set := range map[string][]PatchSetEntry{
		"directive": bad,
		"out of range": {{ID: "VP-0098", CVEs: []string{"CVE-2099-0003"}, Title: "x",
			Rules: `SecRule ARGS "@rx x" "id:942100,phase:1,deny,log"`}},
		"not SecLang": {{ID: "VP-0098", CVEs: []string{"CVE-2099-0003"}, Title: "x",
			Rules: `SecRule ARGS "@nosuchoperator x" "id:3009800,phase:1,deny,log"`}},
	} {
		if err := load(set, "2026-12-20"); err == nil {
			t.Errorf("%s: loaded", name)
		}
	}
	if got := status("X-Test-Exploit"); got != 403 {
		t.Fatalf("after refused sets: %d", got)
	}
	if err := load(newer, ""); err == nil {
		t.Error("a set with no version loaded")
	}
}
