package database

import (
	"cmp"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"
)

// CVE findings per environment: the images each environment runs, as
// recorded from its containers after a deploy, joined to the image scans
// (image_scans.go) and to CISA's Known Exploited Vulnerabilities and EPSS
// scores, which Docktrine fetches once a day. Offline installs have no
// scores: findings show without them.

const envFindingTables = `CREATE TABLE IF NOT EXISTS environment_images (
	environment_id INTEGER NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
	-- The deployment whose containers were read
	deployment_id INTEGER NOT NULL,
	service TEXT NOT NULL DEFAULT '',
	image TEXT NOT NULL,
	-- os/arch[/variant] of the image on its node
	platform TEXT NOT NULL DEFAULT '',
	-- The platform's image manifest in the built-in registry, the digest
	-- scans are kept by; '' when the registry doesn't have it
	digest TEXT NOT NULL DEFAULT '',
	recorded_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS environment_images_env ON environment_images (environment_id);
CREATE TABLE IF NOT EXISTS vuln_intel (
	cve TEXT PRIMARY KEY,
	-- When CISA added it to KEV, '' when it isn't there
	kev_added TEXT NOT NULL DEFAULT '',
	ransomware INTEGER NOT NULL DEFAULT 0,
	epss REAL NOT NULL DEFAULT 0,
	percentile REAL NOT NULL DEFAULT 0
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS vuln_feeds (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	kev_version TEXT NOT NULL DEFAULT '',
	kev_count INTEGER NOT NULL DEFAULT 0,
	epss_date TEXT NOT NULL DEFAULT '',
	epss_count INTEGER NOT NULL DEFAULT 0,
	fetched_at DATETIME,
	attempted_at DATETIME NOT NULL,
	error TEXT NOT NULL DEFAULT ''
)`

// RunningImage is an image an environment runs, read from its containers.
type RunningImage struct {
	DeploymentID int64  `json:"deployment_id"`
	Service      string `json:"service,omitempty"`
	Image        string `json:"image"`
	Platform     string `json:"platform,omitempty"`
	// Empty when the built-in registry doesn't have it: not scanned
	Digest     string    `json:"digest,omitempty"`
	RecordedAt time.Time `json:"recorded_at"`
	// Its scan; nil before one, or when it isn't in the registry
	Scan *ImageScan `json:"scan,omitempty"`
}

// SetEnvironmentImages replaces what an environment is recorded to run.
func (db *DB) SetEnvironmentImages(envID, deploymentID int64, images []RunningImage, at time.Time) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM environment_images WHERE environment_id = ?`, envID); err != nil {
		return err
	}
	// None runs: a row without an image says it was read
	if len(images) == 0 {
		images = []RunningImage{{}}
	}
	for _, img := range images {
		if _, err := tx.Exec(`INSERT INTO environment_images (environment_id, deployment_id, service, image, platform, digest, recorded_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)`, envID, deploymentID, img.Service, img.Image, img.Platform, img.Digest, at.UTC()); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// RecordedDeployments returns, per environment, the deployment its images
// were read from.
func (db *DB) RecordedDeployments() (map[int64]int64, error) {
	rows, err := db.Query(`SELECT environment_id, MAX(deployment_id) FROM environment_images GROUP BY environment_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]int64{}
	for rows.Next() {
		var env, dep int64
		if err := rows.Scan(&env, &dep); err != nil {
			return nil, err
		}
		out[env] = dep
	}
	return out, rows.Err()
}

// ListEnvironmentImages returns an environment's images with their scans.
func (db *DB) ListEnvironmentImages(envID int64) ([]RunningImage, error) {
	rows, err := db.Query(`SELECT deployment_id, service, image, platform, digest, recorded_at
		FROM environment_images WHERE environment_id = ? AND image != '' ORDER BY service, image`, envID)
	if err != nil {
		return nil, err
	}
	out := []RunningImage{}
	for rows.Next() {
		var img RunningImage
		if err := rows.Scan(&img.DeploymentID, &img.Service, &img.Image, &img.Platform, &img.Digest, &img.RecordedAt); err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, img)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		if out[i].Digest == "" {
			continue
		}
		if out[i].Scan, err = db.GetImageScan(out[i].Digest); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// ScanDigest finds the image the registry scans for an image on a node:
// one of digests (its repo digests) that is an image manifest, or the
// child of an index among them for platform. "" when there's none.
func (db *DB) ScanDigest(digests []string, platform string) (string, error) {
	for _, d := range digests {
		var platforms string
		var isIndex bool
		err := db.QueryRow(`SELECT m.platforms, EXISTS (SELECT 1 FROM registry_refs r WHERE r.repo = m.repo
				AND r.manifest = m.digest AND r.kind = 'manifest')
			FROM registry_manifests m WHERE m.digest = ? LIMIT 1`, d).Scan(&platforms, &isIndex)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return "", err
		}
		if !isIndex {
			if platforms != "[]" && !strings.Contains(platforms, "unknown/") {
				return d, nil
			}
			continue
		}
		rows, err := db.Query(`SELECT DISTINCT r.digest, COALESCE(json_extract(m.platforms, '$[0]'), '')
			FROM registry_refs r JOIN registry_manifests m ON m.repo = r.repo AND m.digest = r.digest
			WHERE r.manifest = ? AND r.kind = 'manifest'`, d)
		if err != nil {
			return "", err
		}
		best, bestScore := "", 0
		for rows.Next() {
			var child, p string
			if err := rows.Scan(&child, &p); err != nil {
				rows.Close()
				return "", err
			}
			if s := platformMatch(platform, p); s > bestScore {
				best, bestScore = child, s
			}
		}
		rows.Close()
		if best != "" {
			return best, nil
		}
	}
	return "", nil
}

// platformMatch scores how well an index's platform fits a node's: 2 the
// same, 1 the same OS and architecture (variants are often left out).
func platformMatch(want, have string) int {
	if want == "" || have == "" {
		return 0
	}
	if want == have {
		return 2
	}
	w, h := strings.Split(want, "/"), strings.Split(have, "/")
	if len(w) >= 2 && len(h) >= 2 && w[0] == h[0] && w[1] == h[1] {
		return 1
	}
	return 0
}

// VulnIntel is what the open feeds say of a CVE.
type VulnIntel struct {
	// When CISA added it to its catalog of exploited CVEs; "" when it isn't in it
	KEVAdded   string
	Ransomware bool
	EPSS       float64
	Percentile float64
}

// VulnFeeds is the state of the daily fetch of KEV and EPSS.
type VulnFeeds struct {
	KEVVersion  string     `json:"kev_version,omitempty"`
	KEVCount    int        `json:"kev_count"`
	EPSSDate    string     `json:"epss_date,omitempty"`
	EPSSCount   int        `json:"epss_count"`
	FetchedAt   *time.Time `json:"fetched_at,omitempty"`
	AttemptedAt time.Time  `json:"attempted_at"`
	Error       string     `json:"error,omitempty"`
}

// GetVulnFeeds returns the feeds' state, nil before any attempt.
func (db *DB) GetVulnFeeds() (*VulnFeeds, error) {
	var f VulnFeeds
	var fetched sql.NullTime
	err := db.QueryRow(`SELECT kev_version, kev_count, epss_date, epss_count, fetched_at, attempted_at, error
		FROM vuln_feeds WHERE id = 1`).Scan(&f.KEVVersion, &f.KEVCount, &f.EPSSDate, &f.EPSSCount, &fetched, &f.AttemptedAt, &f.Error)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	f.FetchedAt = nullTime(fetched)
	return &f, nil
}

// SaveVulnIntel replaces every CVE's scores with a new fetch's.
func (db *DB) SaveVulnIntel(intel map[string]VulnIntel, kevVersion, epssDate string, kevCount int, at time.Time) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM vuln_intel`); err != nil {
		return err
	}
	stmt, err := tx.Prepare(`INSERT INTO vuln_intel (cve, kev_added, ransomware, epss, percentile) VALUES (?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for cve, v := range intel {
		if _, err := stmt.Exec(cve, v.KEVAdded, v.Ransomware, v.EPSS, v.Percentile); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`INSERT INTO vuln_feeds (id, kev_version, kev_count, epss_date, epss_count, fetched_at, attempted_at, error)
		VALUES (1, ?, ?, ?, ?, ?, ?, '')
		ON CONFLICT(id) DO UPDATE SET kev_version = excluded.kev_version, kev_count = excluded.kev_count,
			epss_date = excluded.epss_date, epss_count = excluded.epss_count, fetched_at = excluded.fetched_at,
			attempted_at = excluded.attempted_at, error = ''`,
		kevVersion, kevCount, epssDate, len(intel), at.UTC(), at.UTC()); err != nil {
		return err
	}
	return tx.Commit()
}

// FailVulnFeeds records a fetch that failed, keeping the scores there were.
func (db *DB) FailVulnFeeds(at time.Time, msg string) error {
	_, err := db.Exec(`INSERT INTO vuln_feeds (id, attempted_at, error) VALUES (1, ?, ?)
		ON CONFLICT(id) DO UPDATE SET attempted_at = excluded.attempted_at, error = excluded.error`, at.UTC(), msg)
	return err
}

// KEV says a CVE is in CISA's catalog: exploited in the wild.
type KEV struct {
	Added      string `json:"added"`
	Ransomware bool   `json:"ransomware,omitempty"`
}

// EnvFinding is a vulnerability in what an environment runs: a package at
// a version, in one or more of its images.
type EnvFinding struct {
	VulnID           string `json:"vuln_id"`
	Severity         string `json:"severity"`
	PkgName          string `json:"pkg_name"`
	PkgType          string `json:"pkg_type,omitempty"`
	InstalledVersion string `json:"installed_version"`
	// Empty when there is no fix
	FixedVersion string `json:"fixed_version,omitempty"`
	Status       string `json:"status,omitempty"`
	Title        string `json:"title,omitempty"`
	URL          string `json:"url,omitempty"`
	// Exploited in the wild, from CISA's catalog
	KEV *KEV `json:"kev,omitempty"`
	// The probability of exploitation in the next 30 days, and its percentile
	EPSS       float64 `json:"epss,omitempty"`
	Percentile float64 `json:"percentile,omitempty"`
	// Where it is: the compose services, or the images
	Services []string `json:"services,omitempty"`
	Images   []string `json:"images"`
	// The virtual patch that covers it, when one does (filled by the API)
	Patch string `json:"patch,omitempty"`
	// The environment's acceptance of its risk, while one is active
	// (filled by the API): its deploy hold lets it through
	Accepted *RiskAcceptance `json:"accepted,omitempty"`
}

// Alerting is whether the finding raises an alert: a fix is out, and it is
// critical or exploited in the wild.
func (f EnvFinding) Alerting() bool {
	return f.FixedVersion != "" && (f.Severity == "CRITICAL" || f.KEV != nil)
}

// SeverityRank orders severities, most severe first.
func SeverityRank(s string) int {
	switch s {
	case "CRITICAL":
		return 0
	case "HIGH":
		return 1
	case "MEDIUM":
		return 2
	case "LOW":
		return 3
	}
	return 4
}

// EnvironmentFindings returns the vulnerabilities in what an environment
// runs, each package once: exploited ones first, then by EPSS, then by
// severity.
func (db *DB) EnvironmentFindings(envID int64) ([]EnvFinding, error) {
	return db.queryFindings(`SELECT `+findingColumns+`, ei.service, ei.image
		FROM environment_images ei JOIN image_findings f ON f.digest = ei.digest
		LEFT JOIN vuln_intel v ON v.cve = f.vuln_id
		WHERE ei.environment_id = ? AND ei.digest != ''`, envID)
}

// findingColumns are what queryFindings reads of image_findings (f) and
// vuln_intel (v), before the service and the image.
const findingColumns = `f.vuln_id, f.severity, f.pkg_name, f.pkg_type, f.installed_version, f.fixed_version,
	f.status, f.title, f.url,
	COALESCE(v.kev_added, ''), COALESCE(v.ransomware, 0), COALESCE(v.epss, 0), COALESCE(v.percentile, 0)`

// queryFindings groups the rows of a query of findingColumns, service and
// image by (CVE, package, version), and sorts them.
func (db *DB) queryFindings(query string, args ...any) ([]EnvFinding, error) {
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byKey := map[string]*EnvFinding{}
	out := []*EnvFinding{}
	for rows.Next() {
		var f EnvFinding
		var service, image, kevAdded string
		var ransomware bool
		if err := rows.Scan(&f.VulnID, &f.Severity, &f.PkgName, &f.PkgType, &f.InstalledVersion, &f.FixedVersion,
			&f.Status, &f.Title, &f.URL, &kevAdded, &ransomware, &f.EPSS, &f.Percentile, &service, &image); err != nil {
			return nil, err
		}
		key := f.VulnID + "\x00" + f.PkgName + "\x00" + f.InstalledVersion
		have := byKey[key]
		if have == nil {
			if kevAdded != "" {
				f.KEV = &KEV{Added: kevAdded, Ransomware: ransomware}
			}
			f.Images = []string{}
			have = &f
			byKey[key] = have
			out = append(out, have)
		}
		if service != "" && !slices.Contains(have.Services, service) {
			have.Services = append(have.Services, service)
		}
		if !slices.Contains(have.Images, image) {
			have.Images = append(have.Images, image)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	list := make([]EnvFinding, len(out))
	for i, f := range out {
		slices.Sort(f.Services)
		slices.Sort(f.Images)
		list[i] = *f
	}
	SortFindings(list)
	return list, nil
}

// SortFindings puts exploited findings first, then by EPSS, severity and ID.
func SortFindings(list []EnvFinding) { slices.SortStableFunc(list, CompareFindings) }

// CompareFindings orders findings as SortFindings does.
func CompareFindings(a, b EnvFinding) int {
	if (a.KEV != nil) != (b.KEV != nil) {
		if a.KEV != nil {
			return -1
		}
		return 1
	}
	if c := cmp.Compare(b.EPSS, a.EPSS); c != 0 {
		return c
	}
	if c := cmp.Compare(SeverityRank(a.Severity), SeverityRank(b.Severity)); c != 0 {
		return c
	}
	if c := cmp.Compare(b.VulnID, a.VulnID); c != 0 {
		return c
	}
	return cmp.Compare(a.PkgName, b.PkgName)
}
