package deploy

import (
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/manifest"
)

func TestHeldFindings(t *testing.T) {
	t.Setenv("CONFIG_PATH", t.TempDir())
	db, err := database.NewDatabaseConnection()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	d := New(db, nil, Config{})
	if err := db.PutRegistryManifest(&database.RegistryManifest{Repo: "shop", Digest: "sha256:a", MediaType: "m",
		Platforms: []string{"linux/amd64"}}, nil, ""); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := db.SaveImageSBOM("sha256:a", "shop", "linux/amd64", []byte("x"), now); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveImageScan("sha256:a", "alpine 3.11", []database.ImageFinding{
		{VulnID: "CVE-2021-44228", PkgName: "log4j-core", InstalledVersion: "2.14.1", FixedVersion: "2.15.0", Severity: "CRITICAL"},
		{VulnID: "CVE-2021-36159", PkgName: "apk-tools", InstalledVersion: "2.10.6", FixedVersion: "2.10.7", Severity: "CRITICAL"},
		// No fix: not held
		{VulnID: "CVE-2024-0002", PkgName: "zlib", InstalledVersion: "1.2", Severity: "CRITICAL"},
		// High, not exploited: not held
		{VulnID: "CVE-2024-0003", PkgName: "curl", InstalledVersion: "8.0", FixedVersion: "8.1", Severity: "HIGH"},
	}, now, now); err != nil {
		t.Fatal(err)
	}
	env, err := db.UpsertEnvironment(&manifest.Spec{App: "shop", Environment: "prod", Node: "local"})
	if err != nil {
		t.Fatal(err)
	}
	images := []database.HeldImage{{Service: "web", Image: "registry.example.com/shop:1", Digest: "sha256:a"}}

	held, accepted, err := d.HeldFindings(env.ID, images, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(held) != 2 || len(accepted) != 0 {
		t.Fatalf("held %d, accepted %d; want 2 and 0", len(held), len(accepted))
	}
	msg := (&HoldError{App: "shop", Env: "prod", Findings: held}).Error()
	for _, want := range []string{"CVE-2021-44228 (critical) in log4j-core 2.14.1, fixed in 2.15.0 [web]",
		"docktrine waf accept shop prod CVE-", "--reason"} {
		if !strings.Contains(msg, want) {
			t.Errorf("message lacks %q:\n%s", want, msg)
		}
	}

	if _, err := db.AcceptRisk(env.ID, "CVE-2021-44228", "VP-0002 blocks it", "ana", now.Add(time.Hour), now); err != nil {
		t.Fatal(err)
	}
	held, accepted, _ = d.HeldFindings(env.ID, images, now)
	if len(held) != 1 || held[0].VulnID != "CVE-2021-36159" || len(accepted) != 1 || accepted[0].Accepted.AcceptedBy != "ana" {
		t.Fatalf("after accepting: held %+v, accepted %+v", held, accepted)
	}
	// Expired: held again
	if held, _, _ = d.HeldFindings(env.ID, images, now.Add(2*time.Hour)); len(held) != 2 {
		t.Errorf("after expiry: held %d, want 2", len(held))
	}
}
