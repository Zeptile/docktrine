package database

import (
	"testing"
	"time"
)

func TestImagesFindings(t *testing.T) {
	db, _ := findingsFixture(t)
	got, err := db.ImagesFindings([]HeldImage{
		{Service: "web", Image: "shop:1", Digest: "sha256:arm"},
		{Service: "worker", Image: "shop:1", Digest: "sha256:amd"},
		{Service: "db", Image: "postgres:17"},
	})
	if err != nil {
		t.Fatal(err)
	}
	// openssl's CVE once across both images, then the others
	if len(got) != 4 {
		t.Fatalf("got %d findings, want 4: %+v", len(got), got)
	}
	if got[0].VulnID != "CVE-2024-0001" || len(got[0].Services) != 2 || !got[0].Alerting() {
		t.Errorf("first finding = %+v, want CVE-2024-0001 in web and worker", got[0])
	}
	if none, err := db.ImagesFindings([]HeldImage{{Image: "postgres:17"}}); err != nil || len(none) != 0 {
		t.Errorf("unscanned images: %v, %v", none, err)
	}
}

func TestRiskAcceptances(t *testing.T) {
	db, env := findingsFixture(t)
	now := time.Now()
	if h, err := db.GetDeployHold(env.ID); err != nil || h.Enabled || h.ChangedAt != nil {
		t.Fatalf("default hold = %+v, %v; want off", h, err)
	}
	if err := db.SetDeployHold(env.ID, true, "ana", now); err != nil {
		t.Fatal(err)
	}
	if h, _ := db.GetDeployHold(env.ID); !h.Enabled || h.ChangedBy != "ana" {
		t.Fatalf("hold = %+v", h)
	}

	if _, err := db.AcceptRisk(env.ID, "CVE-2024-0001", "not reachable", "ana", now.Add(24*time.Hour), now); err != nil {
		t.Fatal(err)
	}
	// Expired already: kept in the history only
	if _, err := db.AcceptRisk(env.ID, "CVE-2024-0003", "old", "ana", now.Add(-time.Hour), now.Add(-48*time.Hour)); err != nil {
		t.Fatal(err)
	}
	// Accepting again replaces the active one
	if _, err := db.AcceptRisk(env.ID, "CVE-2024-0001", "patched at the edge", "bo", now.Add(48*time.Hour), now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	active, err := db.ActiveAcceptances(env.ID, now.Add(2*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if len(active) != 1 || active["CVE-2024-0001"].AcceptedBy != "bo" {
		t.Fatalf("active = %+v, want bo's CVE-2024-0001 only", active)
	}
	since := now.Add(-72 * time.Hour)
	history, err := db.ListRiskAcceptances(env.ID, now, &since)
	if err != nil || len(history) != 3 {
		t.Fatalf("history = %+v, %v; want 3", history, err)
	}
	if n, err := db.RevokeRisk(env.ID, "CVE-2024-0001", "cy", now.Add(3*time.Second)); err != nil || n != 1 {
		t.Fatalf("revoke = %d, %v", n, err)
	}
	if active, _ := db.ActiveAcceptances(env.ID, now.Add(4*time.Second)); len(active) != 0 {
		t.Errorf("after revoking: %+v", active)
	}
	// Past its expiry, an acceptance no longer counts
	if _, err := db.AcceptRisk(env.ID, "CVE-2024-0002", "short", "ana", now.Add(time.Hour), now); err != nil {
		t.Fatal(err)
	}
	if active, _ := db.ActiveAcceptances(env.ID, now.Add(2*time.Hour)); len(active) != 0 {
		t.Errorf("after expiry: %+v", active)
	}
}
