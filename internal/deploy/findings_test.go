package deploy

import (
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/manifest"
)

func TestFindingAlerts(t *testing.T) {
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
	scan := func(findings ...database.ImageFinding) {
		t.Helper()
		if err := db.SaveImageScan("sha256:a", "alpine 3.11", findings, now, now); err != nil {
			t.Fatal(err)
		}
	}
	envs := map[string]*database.Environment{}
	for _, name := range []string{"prod", "pr-1"} {
		env, err := db.UpsertEnvironment(&manifest.Spec{App: "shop", Environment: name, Node: "local", Preview: name == "pr-1"})
		if err != nil {
			t.Fatal(err)
		}
		if err := db.SetEnvironmentImages(env.ID, 1, []database.RunningImage{{Image: "shop:1", Digest: "sha256:a"}}, now); err != nil {
			t.Fatal(err)
		}
		envs[name] = env
	}
	open := func() []database.Alert {
		t.Helper()
		if err := d.findingAlerts(); err != nil {
			t.Fatal(err)
		}
		list, _ := db.ListAlerts(false, 0)
		out := []database.Alert{}
		for _, a := range list {
			if a.Kind == AlertImageCVE {
				out = append(out, a)
			}
		}
		return out
	}

	// High without KEV, and critical without a fix: nothing to do yet
	scan(database.ImageFinding{VulnID: "CVE-2021-1", PkgName: "musl", InstalledVersion: "1.1", FixedVersion: "1.2", Severity: "HIGH"},
		database.ImageFinding{VulnID: "CVE-2021-2", PkgName: "zlib", InstalledVersion: "1.2", Severity: "CRITICAL"})
	if a := open(); len(a) != 0 {
		t.Fatalf("no alert expected: %+v", a)
	}

	// Critical with a fix: a warning, previews left out
	scan(database.ImageFinding{VulnID: "CVE-2021-36159", PkgName: "apk-tools", InstalledVersion: "2.10.6-r0", FixedVersion: "2.10.7-r0", Severity: "CRITICAL"},
		database.ImageFinding{VulnID: "CVE-2021-1", PkgName: "musl", InstalledVersion: "1.1", FixedVersion: "1.2", Severity: "HIGH"})
	a := open()
	if len(a) != 1 || a[0].Subject != "shop/prod" || a[0].Severity != database.AlertWarning ||
		!strings.Contains(a[0].Message, "CVE-2021-36159 in apk-tools (fixed in 2.10.7-r0)") {
		t.Fatalf("critical with a fix: %+v", a)
	}

	// The HIGH one is exploited: critical
	if err := db.SaveVulnIntel(map[string]database.VulnIntel{"CVE-2021-1": {KEVAdded: "2022-01-01"}}, "v", "d", 1, now); err != nil {
		t.Fatal(err)
	}
	a = open()
	if len(a) != 1 || a[0].Severity != database.AlertCritical || !strings.Contains(a[0].Message, "exploited in the wild: CVE-2021-1 in musl") {
		t.Fatalf("exploited: %+v", a)
	}

	// A deploy that no longer runs the image resolves it
	if err := db.SetEnvironmentImages(envs["prod"].ID, 2, []database.RunningImage{{Image: "shop:2"}}, now); err != nil {
		t.Fatal(err)
	}
	if a := open(); len(a) != 0 {
		t.Fatalf("resolved after the deploy: %+v", a)
	}
}
