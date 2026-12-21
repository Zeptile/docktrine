// Package imagescan scans the images in Docktrine's built-in registry for
// known vulnerabilities with Trivy, run as a container on the gateway.
//
// On push, Trivy builds an SBOM of each platform's image (CycloneDX, from
// an OCI layout of the image copied into its container) and Docktrine
// stores it; Trivy then finds the vulnerabilities in the SBOM. Once a day
// the scanner updates Trivy's database and, when it changed, scans every
// stored SBOM again, which takes a fraction of a second each instead of
// reading the images. Findings are stored per image digest
// (database.ImageFinding).
//
// Design: docs/roadmap/waf.md, "Guarding against known CVEs".
package imagescan

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/logger"
)

// DefaultImage is Trivy's image, pinned as the Security workflow pins it.
const DefaultImage = "aquasec/trivy:0.77.0@sha256:6c905f47039ccead7e05e9c452b9a880e02d5a410d7eb6b70fa71fd9f7f54a36"

// CacheDir is where Trivy's database volume is mounted in its container.
const CacheDir = "/cache"

// The largest file read back from Trivy (an SBOM or a report)
const maxOutput = 256 << 20

// Options say where Trivy runs and how often.
type Options struct {
	Image string
	// The gateway's Docker daemon
	DockerHost string
	// The volume that keeps Trivy's databases between runs
	CacheVolume string
	// The CPUs a scan may use
	CPUs float64
	// How often the database is updated, and how long to wait after a
	// failure (offline, the mirror down, a broken image) before trying again
	Every time.Duration
	Retry time.Duration
	// How often the registry is checked for images to scan, besides pushes
	Interval time.Duration
	// The longest one Trivy run may take
	Timeout time.Duration
}

// Enabled is false when DOCKTRINE_IMAGE_SCANNING=off.
func Enabled() bool {
	return !strings.EqualFold(os.Getenv("DOCKTRINE_IMAGE_SCANNING"), "off")
}

// OptionsFromEnv are the scanner's options, with DOCKTRINE_TRIVY_IMAGE and
// the gateway's DOCKTRINE_LB_DOCKER_HOST.
func OptionsFromEnv() Options {
	o := Options{
		Image:       DefaultImage,
		DockerHost:  "unix://" + database.LocalDockerSocket,
		CacheVolume: "docktrine-trivy-cache",
		CPUs:        1,
		Every:       24 * time.Hour,
		Retry:       3 * time.Hour,
		Interval:    5 * time.Minute,
		Timeout:     30 * time.Minute,
	}
	if v := os.Getenv("DOCKTRINE_TRIVY_IMAGE"); v != "" {
		o.Image = v
	}
	if v := os.Getenv("DOCKTRINE_LB_DOCKER_HOST"); v != "" {
		o.DockerHost = v
	}
	return o
}

// Source is the registry, as the scanner reads it.
type Source interface {
	WriteOCILayout(repo, digest string, tw *tar.Writer, dir string) error
}

// Scanner scans the registry's images, one at a time.
type Scanner struct {
	db   *database.DB
	src  Source
	run  Runner
	opts Options
	wake chan struct{}
	now  func() time.Time
	// One pass at a time
	mu sync.Mutex
	// ScanNow was asked for: the next pass doesn't wait after failures
	asked atomic.Bool
	// Trivy is running, or about to
	busy atomic.Bool
}

// Status is where the scanner stands, for the UI: without it, a database
// that never arrived looks like images nobody scanned.
type Status struct {
	// Scanning now, or about to
	Running bool `json:"running"`
	// When Aqua built the database in use; absent before the first
	DBUpdatedAt *time.Time `json:"db_updated_at,omitempty"`
	// The last attempt to update it, and why it failed
	DBAttemptedAt *time.Time `json:"db_attempted_at,omitempty"`
	DBError       string     `json:"db_error,omitempty"`
	// The registry's images: all, scanned at least once, and those whose
	// last scan failed
	Images  int `json:"images"`
	Scanned int `json:"scanned"`
	Failed  int `json:"failed"`
	// When what failed is tried again; absent when nothing did
	RetryAt *time.Time `json:"retry_at,omitempty"`
}

// Status reads where the scanner stands.
func (s *Scanner) Status() (*Status, error) {
	state, err := s.db.GetImageScanner()
	if err != nil {
		return nil, err
	}
	targets, err := s.db.ListImageScanTargets()
	if err != nil {
		return nil, err
	}
	out := &Status{Running: s.busy.Load() || s.asked.Load(), Images: len(targets)}
	retry := func(attempted time.Time) {
		if at := attempted.Add(s.opts.Retry); out.RetryAt == nil || at.Before(*out.RetryAt) {
			out.RetryAt = &at
		}
	}
	if state != nil {
		out.DBUpdatedAt, out.DBAttemptedAt, out.DBError = state.DBUpdatedAt, &state.AttemptedAt, state.Error
		if state.Error != "" {
			retry(state.AttemptedAt)
		}
	}
	for _, t := range targets {
		if t.ScannedAt != nil {
			out.Scanned++
		}
		if t.Error != "" {
			out.Failed++
			if t.AttemptedAt != nil {
				retry(*t.AttemptedAt)
			}
		}
	}
	return out, nil
}

// ScanNow asks for a pass that updates the database and tries again what
// failed, without the wait after a failure. It returns at once.
func (s *Scanner) ScanNow() {
	s.asked.Store(true)
	s.Notify("", "")
}

// New returns a scanner running Trivy on the gateway's Docker; run nil
// means Docker, others are for tests.
func New(db *database.DB, src Source, opts Options, run Runner) *Scanner {
	if run == nil {
		run = &dockerRunner{opts: opts}
	}
	return &Scanner{db: db, src: src, run: run, opts: opts, wake: make(chan struct{}, 1), now: time.Now}
}

// Notify asks for a pass soon: an image was pushed. It never blocks, so
// the registry can call it on every manifest.
func (s *Scanner) Notify(repo, digest string) {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Run makes a pass shortly after start, then on every push and every
// Interval, until ctx ends.
func (s *Scanner) Run(ctx context.Context) {
	logger.Info("Image scanning: Trivy " + s.opts.Image)
	// Out of the way of startup
	select {
	case <-ctx.Done():
		return
	case <-time.After(30 * time.Second):
	}
	t := time.NewTicker(s.opts.Interval)
	defer t.Stop()
	for {
		s.Pass(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-s.wake:
		}
	}
}

// Pass updates the database if it is due, builds the SBOMs of images that
// have none, and scans those not scanned with the current database.
func (s *Scanner) Pass(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Busy before asked is cleared, so that Status never sees neither
	s.busy.Store(true)
	defer s.busy.Store(false)
	asked := s.asked.Swap(false)
	if n, err := s.db.PruneImageScans(); err != nil {
		logger.Error(err, "Image scanning: pruning the scans of deleted images")
	} else if n > 0 {
		logger.Info(fmt.Sprintf("Image scanning: forgot %d deleted images", n))
	}

	state, err := s.db.GetImageScanner()
	if err != nil {
		logger.Error(err, "Image scanning: reading the database's state")
		return
	}
	if asked || s.dbDue(state) {
		s.updateDB(ctx)
		if state, err = s.db.GetImageScanner(); err != nil {
			logger.Error(err, "Image scanning: reading the database's state")
			return
		}
	}

	targets, err := s.db.ListImageScanTargets()
	if err != nil {
		logger.Error(err, "Image scanning: listing the registry's images")
		return
	}
	for _, t := range targets {
		if ctx.Err() != nil {
			return
		}
		failedLately := !asked && t.Error != "" && t.AttemptedAt != nil && s.now().Sub(*t.AttemptedAt) < s.opts.Retry
		if !t.HasSBOM {
			if failedLately {
				continue
			}
			if err := s.buildSBOM(ctx, t); err != nil {
				s.fail(t, err)
				continue
			}
			failedLately = false
		} else if failedLately {
			continue
		}
		if state == nil || state.DBUpdatedAt == nil {
			// Scanned once a database arrives
			continue
		}
		if t.HasSBOM && t.ScannedAt != nil && t.DBUpdatedAt != nil && !t.DBUpdatedAt.Before(*state.DBUpdatedAt) {
			continue
		}
		if err := s.scan(ctx, t, *state.DBUpdatedAt); err != nil {
			s.fail(t, err)
		}
	}
}

func (s *Scanner) fail(t database.ImageScanTarget, err error) {
	logger.Warn(fmt.Sprintf("Image scanning: %s@%s: %s", t.Repo, t.Digest, err))
	if err := s.db.FailImageScan(t.Digest, t.Repo, t.Platform, s.now(), err.Error()); err != nil {
		logger.Error(err, "Image scanning: recording a failure")
	}
}

func (s *Scanner) dbDue(state *database.ImageScanner) bool {
	if state == nil {
		return true
	}
	since := s.now().Sub(state.AttemptedAt)
	if state.Error != "" {
		return since >= s.opts.Retry
	}
	return since >= s.opts.Every
}

// metadata is Trivy's db/metadata.json.
type metadata struct {
	UpdatedAt    time.Time `json:"UpdatedAt"`
	DownloadedAt time.Time `json:"DownloadedAt"`
}

func (s *Scanner) updateDB(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, s.opts.Timeout)
	defer cancel()
	start := s.now()
	meta := CacheDir + "/db/metadata.json"
	out, err := s.run.Run(ctx, []string{"image", "--cache-dir", CacheDir, "--download-db-only", "--no-progress", "--quiet"}, nil, []string{meta})
	var m metadata
	if err == nil {
		if err = json.Unmarshal(out[meta], &m); err == nil && m.UpdatedAt.IsZero() {
			err = fmt.Errorf("no UpdatedAt in %s", meta)
		}
	}
	if err != nil {
		logger.Warn("Image scanning: updating Trivy's database: " + err.Error())
		if err := s.db.FailImageScannerDB(s.now(), err.Error()); err != nil {
			logger.Error(err, "Image scanning: recording a failure")
		}
		return
	}
	if err := s.db.SaveImageScannerDB(m.UpdatedAt, m.DownloadedAt, s.now()); err != nil {
		logger.Error(err, "Image scanning: recording the database's update")
		return
	}
	logger.Info(fmt.Sprintf("Image scanning: Trivy's database of %s, updated in %s",
		m.UpdatedAt.UTC().Format(time.RFC3339), s.now().Sub(start).Round(time.Second)))
}

const sbomPath = "/scan/sbom.json"

// buildSBOM has Trivy read the image and list what is in it.
func (s *Scanner) buildSBOM(ctx context.Context, t database.ImageScanTarget) error {
	ctx, cancel := context.WithTimeout(ctx, s.opts.Timeout)
	defer cancel()
	start := s.now()
	out, err := s.run.Run(ctx, []string{"image", "--cache-dir", CacheDir, "--cache-backend", "memory",
		"--skip-db-update", "--no-progress", "--quiet",
		"--format", "cyclonedx", "--output", sbomPath, "--input", "/scan/image"},
		func(tw *tar.Writer) error { return s.src.WriteOCILayout(t.Repo, t.Digest, tw, "scan/image") },
		[]string{sbomPath})
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	zw.Write(out[sbomPath])
	if err := zw.Close(); err != nil {
		return err
	}
	if err := s.db.SaveImageSBOM(t.Digest, t.Repo, t.Platform, buf.Bytes(), s.now()); err != nil {
		return err
	}
	logger.Info(fmt.Sprintf("Image scanning: SBOM of %s@%s (%s) in %s", t.Repo, t.Digest, t.Platform,
		s.now().Sub(start).Round(100*time.Millisecond)))
	return nil
}

// report is the part of Trivy's JSON report kept.
type report struct {
	Metadata struct {
		OS *struct {
			Family string `json:"Family"`
			Name   string `json:"Name"`
		} `json:"OS"`
	} `json:"Metadata"`
	Results []struct {
		Target          string `json:"Target"`
		Class           string `json:"Class"`
		Type            string `json:"Type"`
		Vulnerabilities []struct {
			VulnerabilityID  string `json:"VulnerabilityID"`
			PkgName          string `json:"PkgName"`
			InstalledVersion string `json:"InstalledVersion"`
			FixedVersion     string `json:"FixedVersion"`
			Status           string `json:"Status"`
			Severity         string `json:"Severity"`
			Title            string `json:"Title"`
			PrimaryURL       string `json:"PrimaryURL"`
		} `json:"Vulnerabilities"`
	} `json:"Results"`
}

// scan finds the vulnerabilities in an image's stored SBOM.
func (s *Scanner) scan(ctx context.Context, t database.ImageScanTarget, dbUpdatedAt time.Time) error {
	gz, err := s.db.ImageSBOM(t.Digest)
	if err != nil {
		return err
	}
	if gz == nil {
		return fmt.Errorf("no SBOM")
	}
	zr, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil {
		return err
	}
	sbom, err := io.ReadAll(zr)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, s.opts.Timeout)
	defer cancel()
	start := s.now()
	const reportPath = "/scan/report.json"
	out, err := s.run.Run(ctx, []string{"sbom", "--cache-dir", CacheDir,
		"--skip-db-update", "--skip-java-db-update", "--offline-scan", "--no-progress", "--quiet",
		"--format", "json", "--output", reportPath, sbomPath},
		func(tw *tar.Writer) error {
			if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: "scan/", Mode: 0755}); err != nil {
				return err
			}
			if err := tw.WriteHeader(&tar.Header{Name: "scan/sbom.json", Mode: 0644, Size: int64(len(sbom))}); err != nil {
				return err
			}
			_, err := tw.Write(sbom)
			return err
		},
		[]string{reportPath})
	if err != nil {
		return err
	}
	osName, findings, err := parseReport(out[reportPath])
	if err != nil {
		return err
	}
	if err := s.db.SaveImageScan(t.Digest, osName, findings, dbUpdatedAt, s.now()); err != nil {
		return err
	}
	logger.Info(fmt.Sprintf("Image scanning: %s@%s: %d vulnerabilities, scanned in %s", t.Repo, t.Digest,
		len(findings), s.now().Sub(start).Round(100*time.Millisecond)))
	return nil
}

// parseReport turns Trivy's report into findings, each once.
func parseReport(data []byte) (string, []database.ImageFinding, error) {
	var r report
	if err := json.Unmarshal(data, &r); err != nil {
		return "", nil, fmt.Errorf("reading Trivy's report: %w", err)
	}
	osName := ""
	if r.Metadata.OS != nil && r.Metadata.OS.Family != "" {
		osName = strings.TrimSpace(r.Metadata.OS.Family + " " + r.Metadata.OS.Name)
	}
	findings := []database.ImageFinding{}
	seen := map[string]bool{}
	for _, res := range r.Results {
		target := res.Target
		if res.Class == "os-pkgs" {
			// The SBOM's path means nothing to anyone
			target = osName
		}
		for _, v := range res.Vulnerabilities {
			key := strings.Join([]string{v.VulnerabilityID, v.PkgName, v.InstalledVersion, target}, "\x00")
			if seen[key] {
				continue
			}
			seen[key] = true
			sev := strings.ToUpper(v.Severity)
			switch sev {
			case "CRITICAL", "HIGH", "MEDIUM", "LOW":
			default:
				sev = "UNKNOWN"
			}
			findings = append(findings, database.ImageFinding{
				VulnID: v.VulnerabilityID, PkgName: v.PkgName, PkgType: res.Type, Target: target,
				InstalledVersion: v.InstalledVersion, FixedVersion: v.FixedVersion, Status: v.Status,
				Severity: sev, Title: v.Title, URL: v.PrimaryURL,
			})
		}
	}
	return osName, findings, nil
}
