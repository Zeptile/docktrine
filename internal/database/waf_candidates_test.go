package database

import (
	"testing"
	"time"
)

func TestWAFCandidates(t *testing.T) {
	db, _ := openTestDB(t)
	if w, err := db.GetWAFCandidates(); err != nil || w != nil {
		t.Fatalf("before any build: %+v %v", w, err)
	}
	// Offline from the start: an attempt, no list
	if err := db.FailWAFCandidates(time.Now(), "CISA KEV: no route to host"); err != nil {
		t.Fatal(err)
	}
	w, err := db.GetWAFCandidates()
	if err != nil || w.List != "" || w.BuiltAt != nil || w.Error == "" {
		t.Fatalf("after a failure: %+v %v", w, err)
	}
	built := time.Now().Add(-time.Hour)
	if err := db.SaveWAFCandidates(`{"candidates":[]}`, built); err != nil {
		t.Fatal(err)
	}
	// A later failure keeps the list
	if err := db.FailWAFCandidates(time.Now(), "EPSS: 503"); err != nil {
		t.Fatal(err)
	}
	w, _ = db.GetWAFCandidates()
	if w.List != `{"candidates":[]}` || w.BuiltAt == nil || !w.BuiltAt.Equal(built.UTC()) || w.Error != "EPSS: 503" {
		t.Fatalf("after a later failure: %+v", w)
	}

	if err := db.SkipWAFCandidate(WAFCandidateSkip{CVE: "cve-2025-3248", Reason: "no Langflow here", SkippedBy: "admin", SkippedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	skips, _ := db.ListWAFCandidateSkips()
	if len(skips) != 1 || skips[0].CVE != "CVE-2025-3248" || skips[0].SkippedBy != "admin" {
		t.Fatalf("skips %+v", skips)
	}
	if ok, err := db.UnskipWAFCandidate("CVE-2025-3248"); !ok || err != nil {
		t.Fatalf("unskip: %v %v", ok, err)
	}
	if ok, _ := db.UnskipWAFCandidate("CVE-2025-3248"); ok {
		t.Error("unskipped twice")
	}
}
