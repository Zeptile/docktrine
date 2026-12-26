package imagescan

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/registry"
	_ "github.com/mattn/go-sqlite3"
)

func newRegistry(t *testing.T) (*database.DB, *registry.Store) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("CONFIG_PATH", dir)
	db, err := database.NewDatabaseConnection()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	signer, err := registry.LoadSigner(dir)
	if err != nil {
		t.Fatal(err)
	}
	store, err := registry.Open(db, filepath.Join(dir, "registry"), signer)
	if err != nil {
		t.Fatal(err)
	}
	return db, store
}

func digestOf(b []byte) string { return fmt.Sprintf("sha256:%x", sha256.Sum256(b)) }

func pushBlob(t *testing.T, s *registry.Store, repo string, b []byte) string {
	t.Helper()
	id, err := s.StartUpload(repo)
	if err != nil {
		t.Fatal(err)
	}
	d := digestOf(b)
	if _, err := s.FinishUpload(repo, id, d, bytes.NewReader(b)); err != nil {
		t.Fatal(err)
	}
	return d
}

// pushImage pushes an image of one layer and returns its digest.
func pushImage(t *testing.T, s *registry.Store, repo, tag, platform string, layer []byte) string {
	t.Helper()
	os, arch, _ := strings.Cut(platform, "/")
	config, _ := json.Marshal(map[string]any{"os": os, "architecture": arch,
		"rootfs": map[string]any{"type": "layers", "diff_ids": []string{digestOf(layer)}}})
	cd, ld := pushBlob(t, s, repo, config), pushBlob(t, s, repo, layer)
	m, _ := json.Marshal(map[string]any{
		"schemaVersion": 2, "mediaType": registry.MediaTypeOCIManifest,
		"config": map[string]any{"mediaType": "application/vnd.oci.image.config.v1+json", "digest": cd, "size": len(config)},
		"layers": []any{map[string]any{"mediaType": "application/vnd.oci.image.layer.v1.tar", "digest": ld, "size": len(layer)}},
	})
	d, err := s.PutManifest(repo, tag, registry.MediaTypeOCIManifest, m, "test")
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func pushIndex(t *testing.T, s *registry.Store, repo, tag string, children map[string]string) string {
	t.Helper()
	list := []any{}
	for d, platform := range children {
		os, arch, _ := strings.Cut(platform, "/")
		m, _, err := s.GetManifest(repo, d)
		if err != nil {
			t.Fatal(err)
		}
		list = append(list, map[string]any{"mediaType": m.MediaType, "digest": d, "size": m.Size,
			"platform": map[string]string{"os": os, "architecture": arch}})
	}
	body, _ := json.Marshal(map[string]any{"schemaVersion": 2, "mediaType": registry.MediaTypeOCIIndex, "manifests": list})
	d, err := s.PutManifest(repo, tag, registry.MediaTypeOCIIndex, body, "test")
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// layerTar is an image layer with these files.
func layerTar(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for name, content := range files {
		tw.WriteHeader(&tar.Header{Name: name, Mode: 0644, Size: int64(len(content))})
		tw.Write([]byte(content))
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// fakeTrivy answers like Trivy, and records what it was asked.
type fakeTrivy struct {
	t       *testing.T
	calls   []string
	dbAt    time.Time
	dbFail  error
	sbomErr error
	// The files of the last image layout it was given
	layout map[string][]byte
}

func (f *fakeTrivy) Run(ctx context.Context, args []string, input func(*tar.Writer) error, outputs []string) (map[string][]byte, error) {
	files := map[string][]byte{}
	if input != nil {
		var buf bytes.Buffer
		tw := tar.NewWriter(&buf)
		if err := input(tw); err != nil {
			return nil, err
		}
		tw.Close()
		tr := tar.NewReader(&buf)
		for {
			h, err := tr.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				return nil, err
			}
			if h.Typeflag != tar.TypeReg {
				continue
			}
			data, _ := io.ReadAll(tr)
			files["/scan/"+h.Name] = data
		}
	}
	switch {
	case args[0] == "image" && contains(args, "--download-db-only"):
		f.calls = append(f.calls, "db")
		if f.dbFail != nil {
			return nil, f.dbFail
		}
		meta, _ := json.Marshal(map[string]any{"UpdatedAt": f.dbAt, "DownloadedAt": f.dbAt.Add(time.Hour)})
		return map[string][]byte{outputs[0]: meta}, nil
	case args[0] == "image":
		f.calls = append(f.calls, "sbom")
		if f.sbomErr != nil {
			return nil, f.sbomErr
		}
		f.layout = files
		var index struct {
			Manifests []struct{ Digest string } `json:"manifests"`
		}
		json.Unmarshal(files["/scan/image/index.json"], &index)
		return map[string][]byte{outputs[0]: []byte(`{"bomFormat":"CycloneDX","for":"` + index.Manifests[0].Digest + `"}`)}, nil
	case args[0] == "sbom":
		f.calls = append(f.calls, "scan")
		if !strings.Contains(string(files["/scan/sbom.json"]), "CycloneDX") {
			f.t.Errorf("the scan wasn't given the SBOM: %q", files["/scan/sbom.json"])
		}
		report, err := os.ReadFile("testdata/report.json")
		if err != nil {
			f.t.Fatal(err)
		}
		return map[string][]byte{outputs[0]: report}, nil
	}
	return nil, fmt.Errorf("unexpected trivy %v", args)
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func TestPass(t *testing.T) {
	db, store := newRegistry(t)
	trivy := &fakeTrivy{t: t, dbAt: time.Date(2026, 12, 19, 1, 0, 0, 0, time.UTC)}
	s := New(db, store, OptionsFromEnv(), trivy)
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }

	notified := 0
	store.OnPush = func(repo, digest string) { notified++ }
	layer := layerTar(t, map[string]string{"etc/alpine-release": "3.11.6\n"})
	amd := pushImage(t, store, "shop/web", "1", "linux/amd64", layer)
	arm := pushImage(t, store, "shop/web", "1-arm", "linux/arm64", layer)
	index := pushIndex(t, store, "shop/web", "multi", map[string]string{amd: "linux/amd64", arm: "linux/arm64"})
	// An attestation, as buildx pushes them: never scanned
	pushImage(t, store, "shop/web", "att", "unknown/unknown", []byte("attestation"))
	// The same image in another repository is scanned once
	pushImage(t, store, "other/web", "1", "linux/amd64", layer)
	if notified != 5 {
		t.Errorf("OnPush called %d times for 5 manifests", notified)
	}

	s.Pass(context.Background())
	if got := strings.Join(trivy.calls, ","); got != "db,sbom,scan,sbom,scan" {
		t.Fatalf("first pass: %s", got)
	}
	// The layout Trivy got: the manifest, its config and layer
	for _, name := range []string{"/scan/image/oci-layout", "/scan/image/index.json"} {
		if trivy.layout[name] == nil {
			t.Errorf("no %s in the layout", name)
		}
	}
	if n := len(trivy.layout); n != 5 {
		t.Errorf("layout of %d files, want oci-layout, index.json and 3 blobs", n)
	}
	if _, ok := trivy.layout["/scan/image/blobs/sha256/"+strings.TrimPrefix(digestOf(layer), "sha256:")]; !ok {
		t.Error("the layer isn't in the layout")
	}
	if sc, _ := db.GetImageScan(index); sc != nil {
		t.Error("the index was scanned")
	}

	scan, err := db.GetImageScan(amd)
	if err != nil || scan == nil {
		t.Fatal(scan, err)
	}
	if scan.Platform != "linux/amd64" || scan.OS != "alpine 3.11.6" || scan.Critical != 1 || scan.High != 1 || scan.Medium != 0 || scan.Unknown != 1 ||
		scan.DBUpdatedAt == nil || !scan.DBUpdatedAt.Equal(trivy.dbAt) || scan.Error != "" {
		t.Errorf("scan %+v", scan)
	}
	findings, err := db.ListImageFindings(amd)
	if err != nil {
		t.Fatal(err)
	}
	// Most severe first, the duplicate once, the OS by name
	if len(findings) != 3 || findings[0].VulnID != "CVE-2021-36159" || findings[0].FixedVersion != "2.10.7-r0" ||
		findings[0].Target != "alpine 3.11.6" || findings[0].PkgType != "alpine" || findings[2].Severity != "UNKNOWN" {
		t.Errorf("findings %+v", findings)
	}

	// Nothing new: nothing runs
	trivy.calls = nil
	s.Pass(context.Background())
	if len(trivy.calls) != 0 {
		t.Fatalf("second pass: %v", trivy.calls)
	}

	// A day later, a new database: every SBOM is scanned again, no image read
	now = now.Add(25 * time.Hour)
	trivy.dbAt = trivy.dbAt.Add(24 * time.Hour)
	s.Pass(context.Background())
	if got := strings.Join(trivy.calls, ","); got != "db,scan,scan" {
		t.Fatalf("daily pass: %s", got)
	}
	if scan, _ := db.GetImageScan(arm); !scan.DBUpdatedAt.Equal(trivy.dbAt) {
		t.Errorf("not rescanned with the new database: %+v", scan)
	}

	// A day later the mirror is down: the scans stay, it tries again in 3 h
	now = now.Add(25 * time.Hour)
	trivy.calls, trivy.dbFail = nil, errors.New("offline")
	s.Pass(context.Background())
	now = now.Add(time.Hour)
	s.Pass(context.Background())
	if got := strings.Join(trivy.calls, ","); got != "db" {
		t.Fatalf("offline: %s", got)
	}
	if st, _ := db.GetImageScanner(); st.Error != "offline" || st.DBUpdatedAt == nil {
		t.Errorf("scanner %+v", st)
	}

	// An image Trivy can't read: the error is kept, retried after 3 h
	trivy.calls, trivy.dbFail, trivy.sbomErr = nil, nil, errors.New("broken")
	bad := pushImage(t, store, "shop/web", "2", "linux/amd64", layerTar(t, map[string]string{"x": "y"}))
	s.Pass(context.Background())
	s.Pass(context.Background())
	if got := strings.Join(trivy.calls, ","); got != "sbom" {
		t.Fatalf("broken image: %s", got)
	}
	if sc, _ := db.GetImageScan(bad); sc == nil || sc.Error != "broken" {
		t.Errorf("broken scan %+v", sc)
	}
	trivy.sbomErr = nil
	now = now.Add(3 * time.Hour)
	s.Pass(context.Background())
	if sc, _ := db.GetImageScan(bad); sc.Error != "" || sc.ScannedAt == nil {
		t.Errorf("retried scan %+v", sc)
	}

	// Deleted from every repository: forgotten, with its findings
	if err := store.DeleteManifest("shop/web", bad); err != nil {
		t.Fatal(err)
	}
	s.Pass(context.Background())
	if sc, _ := db.GetImageScan(bad); sc != nil {
		t.Error("the deleted image's scan is still there")
	}
	if f, _ := db.ListImageFindings(bad); len(f) != 0 {
		t.Error("the deleted image's findings are still there")
	}
}

func TestDockerTrivy(t *testing.T) {
	if os.Getenv("DOCKTRINE_TRIVY_TEST") == "" {
		t.Skip("set DOCKTRINE_TRIVY_TEST=1 to run Trivy in Docker (downloads its database, ~150 MB)")
	}
	db, store := newRegistry(t)
	opts := OptionsFromEnv()
	opts.CacheVolume = "docktrine-trivy-test-cache"
	s := New(db, store, opts, nil)

	// Alpine 3.11 with an apk-tools that has CVE-2021-36159
	layer := layerTar(t, map[string]string{
		"etc/alpine-release": "3.11.6\n",
		"etc/os-release":     "NAME=\"Alpine Linux\"\nID=alpine\nVERSION_ID=3.11.6\n",
		"lib/apk/db/installed": "C:Q1hWp4vQ7MOQVsHqv5TmZ7XFSUx7g=\nP:apk-tools\nV:2.10.4-r3\nA:x86_64\nS:1\nI:1\nT:Alpine Package Keeper\n" +
			"U:https://gitlab.alpinelinux.org/alpine/apk-tools\nL:GPL-2.0-only\no:apk-tools\nm:Natanael Copa <ncopa@alpinelinux.org>\nt:1\nc:1\n\n",
	})
	d := pushImage(t, store, "shop/web", "1", "linux/amd64", layer)
	start := time.Now()
	s.Pass(context.Background())
	t.Logf("first pass (database and scan) in %s", time.Since(start))

	scan, err := db.GetImageScan(d)
	if err != nil || scan == nil || scan.Error != "" || scan.ScannedAt == nil {
		t.Fatalf("scan %+v %v", scan, err)
	}
	findings, _ := db.ListImageFindings(d)
	found := false
	for _, f := range findings {
		if f.VulnID == "CVE-2021-36159" && f.PkgName == "apk-tools" && f.FixedVersion != "" {
			found = true
		}
	}
	if !found {
		t.Errorf("CVE-2021-36159 not found in %+v", findings)
	}
	t.Logf("%s: %+v", scan.OS, findings)
}

func TestScanNow(t *testing.T) {
	db, store := newRegistry(t)
	trivy := &fakeTrivy{t: t, dbAt: time.Date(2026, 12, 19, 1, 0, 0, 0, time.UTC),
		dbFail: fmt.Errorf("no space left on device"), sbomErr: fmt.Errorf("no space left on device")}
	s := New(db, store, OptionsFromEnv(), trivy)
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	status := func() *Status {
		t.Helper()
		st, err := s.Status()
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	if st := status(); st.Running || st.Images != 0 || st.DBAttemptedAt != nil || st.RetryAt != nil {
		t.Errorf("before anything: %+v", st)
	}
	pushImage(t, store, "shop/web", "1", "linux/amd64", layerTar(t, map[string]string{"a": "b"}))

	// A full disk: nothing works, and the status says so
	s.Pass(context.Background())
	st := status()
	if st.DBUpdatedAt != nil || st.DBError != "no space left on device" || st.Images != 1 || st.Scanned != 0 || st.Failed != 1 ||
		st.RetryAt == nil || !st.RetryAt.Equal(now.Add(3*time.Hour)) {
		t.Errorf("after a failure: %+v", st)
	}

	// Space again: a pass still waits, unless it's asked for
	trivy.dbFail, trivy.sbomErr, trivy.calls = nil, nil, nil
	now = now.Add(time.Minute)
	s.Pass(context.Background())
	if len(trivy.calls) != 0 {
		t.Fatalf("a pass within the wait ran %v", trivy.calls)
	}
	s.ScanNow()
	if !status().Running {
		t.Error("asked for, but not running")
	}
	s.Pass(context.Background())
	if got := strings.Join(trivy.calls, ","); got != "db,sbom,scan" {
		t.Fatalf("asked for: %s", got)
	}
	if st := status(); st.Running || st.DBError != "" || st.DBUpdatedAt == nil || st.Scanned != 1 || st.Failed != 0 || st.RetryAt != nil {
		t.Errorf("after ScanNow: %+v", st)
	}
	// Asked once, not for good
	trivy.calls = nil
	s.Pass(context.Background())
	if len(trivy.calls) != 0 {
		t.Errorf("the pass after ran %v", trivy.calls)
	}
}
