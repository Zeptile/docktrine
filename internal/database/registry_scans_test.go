package database

import (
	"testing"
	"time"
)

func TestRegistryImageScans(t *testing.T) {
	db, _ := findingsFixture(t)
	now := time.Now()
	if err := db.SaveVulnIntel(map[string]VulnIntel{"CVE-2024-0001": {KEVAdded: "2024-01-02"}}, "1", "", 1, now); err != nil {
		t.Fatal(err)
	}
	for _, tag := range [][2]string{{"1.0", "sha256:idx"}, {"latest", "sha256:idx"}, {"amd", "sha256:amd"}} {
		if _, err := db.Exec(`INSERT INTO registry_tags (repo, tag, digest) VALUES ('shop', ?, ?)`, tag[0], tag[1]); err != nil {
			t.Fatal(err)
		}
	}
	// Tagged, not scanned; and tagged, not an image
	for _, m := range []*RegistryManifest{
		{Repo: "api", Digest: "sha256:new", MediaType: "m", Platforms: []string{"linux/amd64"}},
		{Repo: "api", Digest: "sha256:chart", MediaType: "m", Platforms: []string{}},
	} {
		if err := db.PutRegistryManifest(m, nil, m.Digest[7:]); err != nil {
			t.Fatal(err)
		}
	}

	got, err := db.RegistryImageScans()
	if err != nil {
		t.Fatal(err)
	}
	// openssl is in both platforms, and counts once
	idx := got["sha256:idx"]
	if idx == nil || idx.Images != 2 || idx.Scanned != 2 || idx.ScannedAt == nil ||
		idx.Critical != 1 || idx.High != 1 || idx.Medium != 1 || idx.Low != 1 || idx.Exploited != 1 {
		t.Errorf("index: %+v", idx)
	}
	if amd := got["sha256:amd"]; amd == nil || amd.Images != 1 || amd.Critical != 1 || amd.Medium != 0 {
		t.Errorf("image: %+v", amd)
	}
	if n := got["sha256:new"]; n == nil || n.Images != 1 || n.Scanned != 0 || n.ScannedAt != nil {
		t.Errorf("not scanned: %+v", n)
	}
	if got["sha256:chart"] != nil || got["sha256:arm"] != nil || len(got) != 3 {
		t.Errorf("only tagged images: %v", got)
	}
	if err := db.FailImageScan("sha256:new", "api", "linux/amd64", now, "no space left"); err != nil {
		t.Fatal(err)
	}
	if got, _ = db.RegistryImageScans(); got["sha256:new"].Failed != 1 || got["sha256:new"].Error != "no space left" {
		t.Errorf("failed: %+v", got["sha256:new"])
	}
}
