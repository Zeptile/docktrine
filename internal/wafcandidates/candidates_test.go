package wafcandidates

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// recorded serves testdata: trimmed copies of the real feeds and OSV
// answers, recorded on 2026-12-19. No test reaches the network.
func recorded(t *testing.T) (*Feeds, *atomic.Int32) {
	t.Helper()
	var osvCalls atomic.Int32
	mux := http.NewServeMux()
	file := func(name string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			http.ServeFile(w, r, filepath.Join("testdata", name))
		}
	}
	mux.Handle("/kev.json", file("kev.json"))
	mux.Handle("/epss.csv.gz", file("epss.csv.gz"))
	mux.Handle("/cves.json", file("cves.json"))
	mux.Handle("/emerging.rules.tar.gz", file("emerging.rules.tar.gz"))
	mux.HandleFunc("/v1/vulns/{id}", func(w http.ResponseWriter, r *http.Request) {
		osvCalls.Add(1)
		id := r.PathValue("id")
		if strings.ContainsAny(id, "/.") {
			http.NotFound(w, r)
			return
		}
		b, err := os.ReadFile(filepath.Join("testdata", "osv", id+".json"))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Write(b)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return &Feeds{
		KEVURL:     srv.URL + "/kev.json",
		EPSSURL:    srv.URL + "/epss.csv.gz",
		NucleiURL:  srv.URL + "/cves.json",
		NucleiRaw:  "https://raw.example/",
		NucleiBlob: "https://blob.example/",
		ETURL:      srv.URL + "/emerging.rules.tar.gz",
		OSVURL:     srv.URL,
		Client:     srv.Client(),
	}, &osvCalls
}

func ids(cs []Candidate) []string {
	var out []string
	for _, c := range cs {
		out = append(out, c.CVE)
	}
	return out
}

func find(t *testing.T, cs []Candidate, id string) Candidate {
	t.Helper()
	for _, c := range cs {
		if c.CVE == id {
			return c
		}
	}
	t.Fatalf("%s isn't a candidate: %v", id, ids(cs))
	return Candidate{}
}

func TestBuildFromRecordedFeeds(t *testing.T) {
	f, osvCalls := recorded(t)
	list, err := Build(context.Background(), f, nil)
	if err != nil {
		t.Fatal(err)
	}

	// Kept: exploited and reachable over HTTP (a template, or only an ET
	// rule for CVE-2026-154269), or not exploited yet but with a high EPSS.
	// Left out: Cisco (an appliance), Acronis's local privilege escalation
	// (nothing over HTTP), Roundcube's CVE-2023-5631 (its ET rules are on
	// responses: a client's exploit), Ivanti by its template's name, a low
	// EPSS, and a network template. Exploited first, then by EPSS.
	want := []string{"CVE-2025-3248", "CVE-2025-49113", "CVE-2025-29927", "CVE-2026-154269", "CVE-2024-32651"}
	got := ids(list.Candidates)
	if !slices.Equal(got, want) {
		t.Fatalf("candidates %v, want %v", got, want)
	}
	for i := 1; i < 4; i++ {
		if list.Candidates[i-1].EPSS < list.Candidates[i].EPSS {
			t.Errorf("not ranked by EPSS: %v", got)
		}
	}

	lf := find(t, list.Candidates, "CVE-2025-3248")
	if lf.KEV == nil || lf.KEV.Added == "" || lf.Vendor != "Langflow" || lf.EPSS < 0.9 {
		t.Errorf("Langflow: %+v", lf)
	}
	if len(lf.Templates) != 1 || lf.Templates[0].Licence != "MIT" ||
		lf.Templates[0].URL != "https://blob.example/http/cves/2025/CVE-2025-3248.yaml" {
		t.Errorf("Langflow's template: %+v", lf.Templates)
	}
	if len(lf.Rules) != 1 || lf.Rules[0].SID != 2061448 || lf.Rules[0].Licence != LicenceET || !strings.HasPrefix(lf.Rules[0].Rule, "alert http") {
		t.Errorf("Langflow's rules (the tcp one isn't HTTP): %+v", lf.Rules)
	}
	if len(lf.Packages) == 0 || lf.Packages[0].Ecosystem != "PyPI" || lf.Packages[0].Name != "langflow" ||
		len(lf.Packages[0].Fixed) == 0 || !strings.HasPrefix(lf.Advisories[0], "https://github.com/advisories/GHSA-") {
		t.Errorf("Langflow from OSV: %+v %v", lf.Packages, lf.Advisories)
	}

	rc := find(t, list.Candidates, "CVE-2025-49113")
	for _, r := range rc.Rules {
		if r.SID == 2100001 {
			t.Errorf("a GPL-range rule was kept: %+v", r)
		}
	}
	if len(rc.Rules) == 0 {
		t.Error("Roundcube has no ET rule")
	}

	etOnly := find(t, list.Candidates, "CVE-2026-154269")
	if len(etOnly.Templates) != 0 || len(etOnly.Rules) == 0 || !slices.ContainsFunc(etOnly.Why, func(w string) bool { return strings.Contains(w, "Emerging Threats") }) {
		t.Errorf("an ET-only candidate: %+v", etOnly)
	}

	cd := find(t, list.Candidates, "CVE-2024-32651")
	if cd.KEV != nil || cd.EPSS < MinEPSS || cd.Description == "" || cd.Title == "" {
		t.Errorf("an EPSS candidate: %+v", cd)
	}

	for _, s := range list.Sources {
		if s.Error != "" || (s.Count == 0 && s.Name != "OSV") {
			t.Errorf("source %+v", s)
		}
	}
	if list.Sources[0].Version == "" || list.Sources[1].Version == "" {
		t.Errorf("versions: %+v", list.Sources)
	}

	// A day later, OSV's answers are reused
	before := osvCalls.Load()
	again, err := Build(context.Background(), f, list)
	if err != nil {
		t.Fatal(err)
	}
	if osvCalls.Load() != before || again.Sources[4].Count != 5 {
		t.Errorf("OSV was asked again: %d calls", osvCalls.Load()-before)
	}
	if p := find(t, again.Candidates, "CVE-2025-3248").Packages; len(p) == 0 {
		t.Error("the reused answer was lost")
	}
	// Past a week, they're asked again
	for i := range list.Candidates {
		list.Candidates[i].OSVAt = time.Now().Add(-8 * 24 * time.Hour)
	}
	if _, err := Build(context.Background(), f, list); err != nil {
		t.Fatal(err)
	}
	if osvCalls.Load() == before {
		t.Error("stale answers were reused")
	}
}

func TestVisibleHidesCoveredAndSkipped(t *testing.T) {
	f, _ := recorded(t)
	list, err := Build(context.Background(), f, nil)
	if err != nil {
		t.Fatal(err)
	}
	out, covered, skipped := Visible(list.Candidates, map[string]string{"CVE-2025-29927": "VP-0001"}, map[string]bool{"CVE-2026-154269": true})
	if covered != 1 || skipped != 1 || slices.Contains(ids(out), "CVE-2025-29927") || slices.Contains(ids(out), "CVE-2026-154269") || len(out) != 3 {
		t.Errorf("visible %v, covered %d, skipped %d", ids(out), covered, skipped)
	}
}

// Offline: the required feeds fail, so there is no list.
func TestOfflineBuildsNothing(t *testing.T) {
	f, _ := recorded(t)
	f.KEVURL = "http://127.0.0.1:1/kev.json"
	list, err := Build(context.Background(), f, nil)
	if err == nil || len(list.Candidates) != 0 || !strings.Contains(err.Error(), "CISA KEV") {
		t.Fatalf("offline: %v, %d candidates", err, len(list.Candidates))
	}
	// Emerging Threats alone failing still builds, without rules
	f, _ = recorded(t)
	f.ETURL = f.OSVURL + "/nothing.tar.gz"
	list, err = Build(context.Background(), f, nil)
	if err != nil || len(list.Candidates) != 4 || list.Sources[3].Error == "" {
		t.Fatalf("without ET: %v, %v", err, ids(list.Candidates))
	}
}

func TestRanges(t *testing.T) {
	for _, tc := range []struct {
		events []osvEvent
		want   []string
		fixed  []string
	}{
		{[]osvEvent{{Introduced: "0"}, {Fixed: "1.3.1"}}, []string{"< 1.3.1"}, []string{"1.3.1"}},
		{[]osvEvent{{Introduced: "13.0.0"}, {Fixed: "13.5.9"}}, []string{">= 13.0.0, < 13.5.9"}, []string{"13.5.9"}},
		{[]osvEvent{{Introduced: "2.0"}, {LastAffected: "2.4"}}, []string{">= 2.0, <= 2.4"}, nil},
		{[]osvEvent{{Introduced: "0"}}, []string{"every version"}, nil},
		{[]osvEvent{{Introduced: "1.0"}, {Introduced: "2.0"}, {Fixed: "2.1"}}, []string{">= 1.0", ">= 2.0, < 2.1"}, []string{"2.1"}},
	} {
		got, fixed := ranges(tc.events)
		if !slices.Equal(got, tc.want) || !slices.Equal(fixed, tc.fixed) {
			t.Errorf("%+v: %v %v, want %v %v", tc.events, got, fixed, tc.want, tc.fixed)
		}
	}
}

func TestExcludedProduct(t *testing.T) {
	for _, tc := range []struct {
		vendor, product string
		want            bool
	}{
		{"Adobe", "Acrobat and Reader", true},
		{"Adobe", "ColdFusion", false},
		{"Oracle", "Java SE JDK and JRE", true},
		{"Oracle", "WebLogic Server", false},
		{"cisco", "IOS XE", true},
		{"Roundcube", "Webmail", false},
	} {
		if excluded(tc.vendor, tc.product) != tc.want {
			t.Errorf("%s %s: %v", tc.vendor, tc.product, !tc.want)
		}
	}
}

func TestExcludedName(t *testing.T) {
	for name, want := range map[string]bool{
		"Cisco IOS HTTP Configuration - Authentication Bypass": true,
		"Ivanti Connect Secure - XXE":                          true,
		"Ciscoworks thing":                                     false,
		"Change Detection - Server Side Template Injection":    false,
	} {
		if excludedName(name) != want {
			t.Errorf("%q: %v", name, !want)
		}
	}
}
