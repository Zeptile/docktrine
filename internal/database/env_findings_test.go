package database

import (
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/manifest"
)

// findingsFixture: an index with an amd64 and an arm64 image, both
// scanned, and shop/prod running the arm64 one as web and an amd64 one as
// worker.
func findingsFixture(t *testing.T) (*DB, *Environment) {
	t.Helper()
	db, _ := openTestDB(t)
	put := func(m *RegistryManifest, refs []RegistryRef) {
		if err := db.PutRegistryManifest(m, refs, ""); err != nil {
			t.Fatal(err)
		}
	}
	put(&RegistryManifest{Repo: "shop", Digest: "sha256:amd", MediaType: "m", Platforms: []string{"linux/amd64"}}, nil)
	put(&RegistryManifest{Repo: "shop", Digest: "sha256:arm", MediaType: "m", Platforms: []string{"linux/arm64/v8"}}, nil)
	put(&RegistryManifest{Repo: "shop", Digest: "sha256:idx", MediaType: "i", Platforms: []string{"linux/amd64", "linux/arm64/v8"}},
		[]RegistryRef{{Digest: "sha256:amd", Kind: RegistryRefManifest}, {Digest: "sha256:arm", Kind: RegistryRefManifest}})

	now := time.Now()
	for _, d := range []string{"sha256:amd", "sha256:arm"} {
		if err := db.SaveImageSBOM(d, "shop", "", []byte("x"), now); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.SaveImageScan("sha256:amd", "debian 12", []ImageFinding{
		{VulnID: "CVE-2024-0001", PkgName: "openssl", InstalledVersion: "3.0.1", FixedVersion: "3.0.2", Severity: "CRITICAL"},
		{VulnID: "CVE-2024-0002", PkgName: "zlib", InstalledVersion: "1.2", Severity: "HIGH"},
		{VulnID: "CVE-2024-0003", PkgName: "curl", InstalledVersion: "8.0", FixedVersion: "8.1", Severity: "LOW"},
	}, now, now); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveImageScan("sha256:arm", "debian 12", []ImageFinding{
		{VulnID: "CVE-2024-0001", PkgName: "openssl", InstalledVersion: "3.0.1", FixedVersion: "3.0.2", Severity: "CRITICAL"},
		{VulnID: "CVE-2024-0004", PkgName: "bash", InstalledVersion: "5.1", Severity: "MEDIUM"},
	}, now, now); err != nil {
		t.Fatal(err)
	}
	env, err := db.UpsertEnvironment(&manifest.Spec{App: "shop", Environment: "prod", Node: "local"})
	if err != nil {
		t.Fatal(err)
	}
	return db, env
}

func TestScanDigest(t *testing.T) {
	db, _ := findingsFixture(t)
	for _, c := range []struct {
		digests  []string
		platform string
		want     string
	}{
		{[]string{"sha256:idx"}, "linux/arm64/v8", "sha256:arm"},
		// Docker often reports no variant
		{[]string{"sha256:idx"}, "linux/arm64", "sha256:arm"},
		{[]string{"sha256:idx"}, "linux/amd64", "sha256:amd"},
		{[]string{"sha256:idx"}, "linux/s390x", ""},
		{[]string{"sha256:other", "sha256:amd"}, "linux/arm64", "sha256:amd"},
		{[]string{"sha256:other"}, "linux/amd64", ""},
	} {
		got, err := db.ScanDigest(c.digests, c.platform)
		if err != nil {
			t.Fatal(err)
		}
		if got != c.want {
			t.Errorf("ScanDigest(%v, %s) = %q, want %q", c.digests, c.platform, got, c.want)
		}
	}
}

func TestEnvironmentFindings(t *testing.T) {
	db, env := findingsFixture(t)
	if err := db.SetEnvironmentImages(env.ID, 7, []RunningImage{
		{Service: "web", Image: "registry.example.com/shop:1", Platform: "linux/arm64/v8", Digest: "sha256:arm"},
		{Service: "worker", Image: "registry.example.com/shop:1", Platform: "linux/amd64", Digest: "sha256:amd"},
		{Service: "db", Image: "postgres:17", Platform: "linux/amd64"},
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	// Before any feed: no KEV, no EPSS
	list, err := db.EnvironmentFindings(env.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 4 || list[0].VulnID != "CVE-2024-0001" || list[0].KEV != nil {
		t.Fatalf("findings without feeds: %+v", list)
	}
	if got := list[0].Services; len(got) != 2 || got[0] != "web" || got[1] != "worker" {
		t.Errorf("CVE-2024-0001 is in both services once: %v", got)
	}

	intel := map[string]VulnIntel{
		"CVE-2024-0003": {KEVAdded: "2024-05-01", Ransomware: true, EPSS: 0.2},
		"CVE-2024-0002": {EPSS: 0.9, Percentile: 0.99},
		"CVE-2024-0001": {EPSS: 0.01},
	}
	if err := db.SaveVulnIntel(intel, "2026.12.19", "2026-12-19", 1, time.Now()); err != nil {
		t.Fatal(err)
	}
	list, _ = db.EnvironmentFindings(env.ID)
	order := []string{}
	for _, f := range list {
		order = append(order, f.VulnID)
	}
	// Exploited first, then by EPSS, then severity
	want := []string{"CVE-2024-0003", "CVE-2024-0002", "CVE-2024-0001", "CVE-2024-0004"}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("order %v, want %v", order, want)
		}
	}
	if k := list[0].KEV; k == nil || k.Added != "2024-05-01" || !k.Ransomware || !list[0].Alerting() {
		t.Errorf("exploited with a fix alerts: %+v", list[0])
	}
	if list[1].Alerting() || !list[2].Alerting() || list[3].Alerting() {
		t.Error("only critical or exploited findings with a fix alert")
	}

	images, err := db.ListEnvironmentImages(env.ID)
	if err != nil || len(images) != 3 {
		t.Fatalf("images: %v %+v", err, images)
	}
	if images[0].Service != "db" || images[0].Scan != nil || images[1].Scan == nil || images[1].Scan.Critical != 1 {
		t.Errorf("images and scans: %+v", images)
	}
	if dep, _ := db.RecordedDeployments(); dep[env.ID] != 7 {
		t.Errorf("recorded deployment %v", dep)
	}

	// A deployment that runs nothing is recorded too, without images
	if err := db.SetEnvironmentImages(env.ID, 8, nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	images, _ = db.ListEnvironmentImages(env.ID)
	list, _ = db.EnvironmentFindings(env.ID)
	if dep, _ := db.RecordedDeployments(); dep[env.ID] != 8 || len(images) != 0 || len(list) != 0 {
		t.Errorf("after a deploy without images: %v %v %v", dep, images, list)
	}

	// A failed fetch keeps the scores
	if err := db.FailVulnFeeds(time.Now(), "offline"); err != nil {
		t.Fatal(err)
	}
	f, _ := db.GetVulnFeeds()
	if f == nil || f.Error != "offline" || f.FetchedAt == nil || f.EPSSCount != 3 || f.KEVCount != 1 {
		t.Errorf("feeds after a failure: %+v", f)
	}
}
