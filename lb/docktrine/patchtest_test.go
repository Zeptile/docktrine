package docktrine

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/caddyserver/caddy/v2"
)

const localRule = `SecRule ARGS:cmd "@rx ^exploit-[0-9]+$" "id:4000100,phase:1,deny,status:403,log,msg:'test patch',tag:'virtual-patch'"`

func TestRunPatchTest(t *testing.T) {
	before := theEvents.since(0, 1).Last
	res, err := RunPatchTest(PatchTest{
		Patch: PatchSetEntry{ID: "LP-0001", CVEs: []string{"CVE-2024-1234"}, Title: "t", Rules: localRule},
		Requests: []TestRequest{
			{Name: "caught", Method: "GET", Target: "/x?cmd=exploit-1"},
			{Name: "pass", Method: "GET", Target: "/x?cmd=list"},
			{Name: "bad", Method: "GET", Target: "/x y z"},
			{Name: "own host", Method: "GET", Target: "/x?cmd=exploit-3", Headers: map[string]string{"Host": "wiki.example.com"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	r := res.Results
	if r[0].Status != http.StatusForbidden || r[0].Passed || len(r[0].Events) != 1 || r[0].Events[0].Patch != "LP-0001" {
		t.Errorf("caught: %+v", r[0])
	}
	if r[1].Status != http.StatusOK || !r[1].Passed || len(r[1].Events) != 0 {
		t.Errorf("pass: %+v", r[1])
	}
	if r[3].Status != http.StatusForbidden || r[3].Events[0].Host != "wiki.example.com" {
		t.Errorf("own host: %+v", r[3])
	}
	if r[2].Error == "" {
		t.Errorf("bad target: %+v", r[2])
	}
	// The ring isn't touched
	if theEvents.since(0, 1).Last != before {
		t.Error("a test's events went to the ring")
	}
	for name, p := range map[string]PatchSetEntry{
		"out of range": {ID: "LP-0002", CVEs: []string{"CVE-2024-1234"}, Title: "t", Rules: localRule},
		"include":      {ID: "LP-0001", CVEs: []string{"CVE-2024-1234"}, Title: "t", Rules: "Include /etc/passwd"},
		"bad rule":     {ID: "LP-0001", CVEs: []string{"CVE-2024-1234"}, Title: "t", Rules: `SecRule ARGS "@nope x" "id:4000100,phase:1,deny"`},
	} {
		if _, err := RunPatchTest(PatchTest{Patch: p, Requests: []TestRequest{{Name: "a", Method: "GET", Target: "/"}}}); err == nil {
			t.Errorf("%s: ran", name)
		}
	}
}

// A local patch in detect logs in block mode, and never refuses.
func TestLocalPatchDetect(t *testing.T) {
	for _, detect := range []bool{false, true} {
		app := &PatchSetApp{Local: []PatchSetEntry{{ID: "LP-0001", CVEs: []string{"CVE-2024-1234"}, Title: "t", Rules: localRule, Detect: detect}}}
		if err := app.Provision(caddy.Context{}); err != nil {
			t.Fatal(err)
		}
		// The image's patches, then the local one
		if n := len(app.set.list); n < 2 || app.set.list[n-1].ID != "LP-0001" || app.set.version != bundledVersion {
			t.Fatalf("set: %+v", app.set)
		}
		w := &WAF{Route: "7", Mode: ModeBlock, set: app.set}
		w.Validate()
		built, err := buildWAF(w.Directives())
		if err != nil {
			t.Fatal(err)
		}
		w.waf = built
		s := serve(t, w, get("/x?cmd=exploit-2"))
		built.Destruct()
		if !slices.Contains(patchesIn(s.events), "LP-0001") {
			t.Fatalf("detect %v: no event: %+v", detect, s.events)
		}
		if detect && (s.rec.Code == http.StatusForbidden || !s.backend.called || !s.events[0].WouldBlock || s.events[0].Blocked) {
			t.Errorf("detect: %d %+v", s.rec.Code, s.events)
		}
		if !detect && s.rec.Code != http.StatusForbidden {
			t.Errorf("block: %d", s.rec.Code)
		}
	}
	for name, app := range map[string]*PatchSetApp{
		"VP as local":    {Local: []PatchSetEntry{{ID: "VP-0001", CVEs: []string{"CVE-2024-1234"}, Title: "t", Rules: strings.Replace(localRule, "4000100", "3000100", 1)}}},
		"detect in set":  {Version: "2026-12-19", Patches: []PatchSetEntry{{ID: "VP-0001", CVEs: []string{"CVE-2024-1234"}, Title: "t", Detect: true, Rules: strings.Replace(localRule, "4000100", "3000100", 1)}}},
		"local in set":   {Version: "2026-12-19", Patches: []PatchSetEntry{{ID: "LP-0001", CVEs: []string{"CVE-2024-1234"}, Title: "t", Rules: localRule}}},
		"nothing at all": {},
	} {
		if err := app.Provision(caddy.Context{}); err == nil {
			t.Errorf("%s: provisioned", name)
		}
	}
}

// A set's patch in its staged rollout (detect) logs in block mode, and
// never refuses; the image's patches are shared, so the change is a copy.
func TestStagedPatchDetect(t *testing.T) {
	vp := PatchSetEntry{ID: "VP-0001", CVEs: []string{"CVE-2024-1234"}, Title: "t", Rules: strings.Replace(localRule, "4000100", "3000100", 1)}
	for _, detect := range []bool{true, false} {
		app := &PatchSetApp{Version: "2026-12-19", Patches: []PatchSetEntry{vp}, Detect: []string{"VP-0009"}}
		if detect {
			app.Detect = append(app.Detect, "VP-0001")
		}
		if err := app.Provision(caddy.Context{}); err != nil {
			t.Fatal(err)
		}
		w := &WAF{Route: "7", Mode: ModeBlock, set: app.set}
		w.Validate()
		built, err := buildWAF(w.Directives())
		if err != nil {
			t.Fatal(err)
		}
		w.waf = built
		s := serve(t, w, get("/x?cmd=exploit-2"))
		built.Destruct()
		if !slices.Contains(patchesIn(s.events), "VP-0001") {
			t.Fatalf("detect %v: no event: %+v", detect, s.events)
		}
		if detect && (s.rec.Code == http.StatusForbidden || !s.backend.called || !s.events[0].WouldBlock || s.events[0].Blocked) {
			t.Errorf("detect: %d %+v", s.rec.Code, s.events)
		}
		if !detect && s.rec.Code != http.StatusForbidden {
			t.Errorf("block: %d", s.rec.Code)
		}
	}
	// The image's set, with one in detect
	app := &PatchSetApp{Detect: []string{"VP-0001"}}
	if err := app.Provision(caddy.Context{}); err != nil {
		t.Fatal(err)
	}
	base, err := patches()
	if err != nil {
		t.Fatal(err)
	}
	if app.set.version != bundledVersion || len(app.set.list) != len(base.list) || !app.set.list[0].detect || app.set.key == base.key {
		t.Errorf("set: %+v", app.set)
	}
	for _, p := range base.list {
		if p.detect {
			t.Errorf("the image's %s was changed", p.ID)
		}
	}
	if err := (&PatchSetApp{Detect: []string{"LP-0001"}}).Provision(caddy.Context{}); err == nil {
		t.Error("a local patch in detect: provisioned")
	}
}
