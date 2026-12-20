package database

import (
	"database/sql"
	"errors"
	"time"
)

// Image scanning (internal/imagescan): Trivy builds an SBOM of each image
// in the built-in registry when it is pushed, then finds the
// vulnerabilities in it, again every day with a fresh database. Kept per
// image digest, not per repository: the same digest is the same content
// wherever it was pushed. Rows go when no repository has the digest.

const imageScanTables = `CREATE TABLE IF NOT EXISTS image_scans (
	-- A platform's image manifest, never an index
	digest TEXT PRIMARY KEY,
	-- Where it was first found, to read it from the registry
	repo TEXT NOT NULL,
	platform TEXT NOT NULL DEFAULT '',
	-- CycloneDX from Trivy, gzipped; NULL until one is built
	sbom BLOB,
	sbom_at DATETIME,
	-- The last vulnerability scan, and the Trivy database it used
	scanned_at DATETIME,
	db_updated_at DATETIME,
	os TEXT NOT NULL DEFAULT '',
	critical INTEGER NOT NULL DEFAULT 0,
	high INTEGER NOT NULL DEFAULT 0,
	medium INTEGER NOT NULL DEFAULT 0,
	low INTEGER NOT NULL DEFAULT 0,
	unknown INTEGER NOT NULL DEFAULT 0,
	-- The last attempt (SBOM or scan), and its error when it failed
	attempted_at DATETIME,
	error TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS image_findings (
	digest TEXT NOT NULL REFERENCES image_scans (digest) ON DELETE CASCADE,
	vuln_id TEXT NOT NULL,
	pkg_name TEXT NOT NULL,
	-- Trivy's result type (debian, alpine, npm, gobinary, jar...)
	pkg_type TEXT NOT NULL DEFAULT '',
	-- The file or OS the package was found in
	target TEXT NOT NULL DEFAULT '',
	installed_version TEXT NOT NULL DEFAULT '',
	-- Empty when there is no fix
	fixed_version TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT '',
	severity TEXT NOT NULL,
	title TEXT NOT NULL DEFAULT '',
	url TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS image_findings_digest ON image_findings (digest);
CREATE INDEX IF NOT EXISTS image_findings_vuln ON image_findings (vuln_id);
CREATE TABLE IF NOT EXISTS image_scanner (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	-- The Trivy database in the cache: when Aqua built it, when it was fetched
	db_updated_at DATETIME,
	db_downloaded_at DATETIME,
	-- The last attempt to update it, and its error when it failed
	attempted_at DATETIME NOT NULL,
	error TEXT NOT NULL DEFAULT ''
)`

// ImageScanTarget is an image in the registry the scanner looks after,
// with where its scan stands.
type ImageScanTarget struct {
	Digest   string
	Repo     string
	Platform string
	HasSBOM  bool
	// Nil before any scan
	ScannedAt   *time.Time
	DBUpdatedAt *time.Time
	AttemptedAt *time.Time
	Error       string
}

// ListImageScanTargets returns every image manifest in the registry that
// is a runnable image (it has a platform: not an index, an attestation or
// another artifact), each digest once, oldest first.
func (db *DB) ListImageScanTargets() ([]ImageScanTarget, error) {
	rows, err := db.Query(`SELECT m.digest, MIN(m.repo), MIN(json_extract(m.platforms, '$[0]')),
			s.sbom IS NOT NULL, s.scanned_at, s.db_updated_at, s.attempted_at, COALESCE(s.error, '')
		FROM registry_manifests m LEFT JOIN image_scans s ON s.digest = m.digest
		WHERE json_array_length(m.platforms) > 0
			AND json_extract(m.platforms, '$[0]') NOT LIKE 'unknown/%'
			AND NOT EXISTS (SELECT 1 FROM registry_refs r WHERE r.repo = m.repo AND r.manifest = m.digest AND r.kind = 'manifest')
		GROUP BY m.digest
		ORDER BY MIN(m.created_at)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []ImageScanTarget{}
	for rows.Next() {
		var t ImageScanTarget
		var hasSBOM sql.NullBool
		var scanned, dbAt, attempted sql.NullTime
		if err := rows.Scan(&t.Digest, &t.Repo, &t.Platform, &hasSBOM, &scanned, &dbAt, &attempted, &t.Error); err != nil {
			return nil, err
		}
		t.HasSBOM = hasSBOM.Bool
		t.ScannedAt, t.DBUpdatedAt, t.AttemptedAt = nullTime(scanned), nullTime(dbAt), nullTime(attempted)
		list = append(list, t)
	}
	return list, rows.Err()
}

func nullTime(t sql.NullTime) *time.Time {
	if !t.Valid {
		return nil
	}
	return &t.Time
}

// SaveImageSBOM stores an image's SBOM (gzipped CycloneDX).
func (db *DB) SaveImageSBOM(digest, repo, platform string, sbom []byte, at time.Time) error {
	_, err := db.Exec(`INSERT INTO image_scans (digest, repo, platform, sbom, sbom_at, attempted_at, error)
		VALUES (?, ?, ?, ?, ?, ?, '')
		ON CONFLICT(digest) DO UPDATE SET repo = excluded.repo, platform = excluded.platform, sbom = excluded.sbom,
			sbom_at = excluded.sbom_at, attempted_at = excluded.attempted_at, error = ''`,
		digest, repo, platform, sbom, at.UTC(), at.UTC())
	return err
}

// ImageSBOM returns an image's gzipped SBOM, nil when there is none.
func (db *DB) ImageSBOM(digest string) ([]byte, error) {
	var sbom []byte
	err := db.QueryRow(`SELECT sbom FROM image_scans WHERE digest = ?`, digest).Scan(&sbom)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return sbom, err
}

// ImageFinding is a vulnerability Trivy found in an image.
type ImageFinding struct {
	VulnID           string `json:"vuln_id"`
	PkgName          string `json:"pkg_name"`
	PkgType          string `json:"pkg_type"`
	Target           string `json:"target"`
	InstalledVersion string `json:"installed_version"`
	FixedVersion     string `json:"fixed_version,omitempty"`
	Status           string `json:"status,omitempty"`
	// CRITICAL, HIGH, MEDIUM, LOW or UNKNOWN
	Severity string `json:"severity"`
	Title    string `json:"title,omitempty"`
	URL      string `json:"url,omitempty"`
}

// ImageScan is the last scan of an image.
type ImageScan struct {
	Digest      string     `json:"digest"`
	Repo        string     `json:"repo"`
	Platform    string     `json:"platform"`
	SBOMAt      *time.Time `json:"sbom_at,omitempty"`
	ScannedAt   *time.Time `json:"scanned_at,omitempty"`
	DBUpdatedAt *time.Time `json:"db_updated_at,omitempty"`
	OS          string     `json:"os,omitempty"`
	Critical    int        `json:"critical"`
	High        int        `json:"high"`
	Medium      int        `json:"medium"`
	Low         int        `json:"low"`
	Unknown     int        `json:"unknown"`
	AttemptedAt *time.Time `json:"attempted_at,omitempty"`
	Error       string     `json:"error,omitempty"`
}

// SaveImageScan replaces an image's findings with a new scan's.
func (db *DB) SaveImageScan(digest, os string, findings []ImageFinding, dbUpdatedAt, at time.Time) error {
	counts := map[string]int{}
	for _, f := range findings {
		counts[f.Severity]++
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE image_scans SET scanned_at = ?, db_updated_at = ?, os = ?,
			critical = ?, high = ?, medium = ?, low = ?, unknown = ?, attempted_at = ?, error = ''
		WHERE digest = ?`, at.UTC(), dbUpdatedAt.UTC(), os,
		counts["CRITICAL"], counts["HIGH"], counts["MEDIUM"], counts["LOW"], counts["UNKNOWN"], at.UTC(), digest)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errors.New("no SBOM for " + digest)
	}
	if _, err := tx.Exec(`DELETE FROM image_findings WHERE digest = ?`, digest); err != nil {
		return err
	}
	stmt, err := tx.Prepare(`INSERT INTO image_findings (digest, vuln_id, pkg_name, pkg_type, target,
		installed_version, fixed_version, status, severity, title, url) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, f := range findings {
		if _, err := stmt.Exec(digest, f.VulnID, f.PkgName, f.PkgType, f.Target, f.InstalledVersion,
			f.FixedVersion, f.Status, f.Severity, f.Title, f.URL); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// FailImageScan records an attempt that failed, keeping what was found
// before.
func (db *DB) FailImageScan(digest, repo, platform string, at time.Time, msg string) error {
	_, err := db.Exec(`INSERT INTO image_scans (digest, repo, platform, attempted_at, error) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(digest) DO UPDATE SET attempted_at = excluded.attempted_at, error = excluded.error`,
		digest, repo, platform, at.UTC(), msg)
	return err
}

// GetImageScan returns an image's last scan, nil when it has none.
func (db *DB) GetImageScan(digest string) (*ImageScan, error) {
	var s ImageScan
	var sbomAt, scanned, dbAt, attempted sql.NullTime
	err := db.QueryRow(`SELECT digest, repo, platform, sbom_at, scanned_at, db_updated_at, os,
			critical, high, medium, low, unknown, attempted_at, error
		FROM image_scans WHERE digest = ?`, digest).Scan(&s.Digest, &s.Repo, &s.Platform, &sbomAt, &scanned, &dbAt,
		&s.OS, &s.Critical, &s.High, &s.Medium, &s.Low, &s.Unknown, &attempted, &s.Error)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	s.SBOMAt, s.ScannedAt, s.DBUpdatedAt, s.AttemptedAt = nullTime(sbomAt), nullTime(scanned), nullTime(dbAt), nullTime(attempted)
	return &s, nil
}

// ListImageFindings returns an image's findings, most severe first.
func (db *DB) ListImageFindings(digest string) ([]ImageFinding, error) {
	rows, err := db.Query(`SELECT vuln_id, pkg_name, pkg_type, target, installed_version, fixed_version,
			status, severity, title, url
		FROM image_findings WHERE digest = ?
		ORDER BY CASE severity WHEN 'CRITICAL' THEN 0 WHEN 'HIGH' THEN 1 WHEN 'MEDIUM' THEN 2 WHEN 'LOW' THEN 3 ELSE 4 END,
			vuln_id, pkg_name`, digest)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []ImageFinding{}
	for rows.Next() {
		var f ImageFinding
		if err := rows.Scan(&f.VulnID, &f.PkgName, &f.PkgType, &f.Target, &f.InstalledVersion, &f.FixedVersion,
			&f.Status, &f.Severity, &f.Title, &f.URL); err != nil {
			return nil, err
		}
		list = append(list, f)
	}
	return list, rows.Err()
}

// PruneImageScans removes the scans of images no repository has any more.
func (db *DB) PruneImageScans() (int, error) {
	res, err := db.Exec(`DELETE FROM image_scans WHERE digest NOT IN (SELECT digest FROM registry_manifests)`)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// ImageScanner is the state of Trivy's database.
type ImageScanner struct {
	// Nil until a database was fetched
	DBUpdatedAt    *time.Time
	DBDownloadedAt *time.Time
	AttemptedAt    time.Time
	Error          string
}

// GetImageScanner returns the database's state, nil before any update.
func (db *DB) GetImageScanner() (*ImageScanner, error) {
	var s ImageScanner
	var updated, downloaded sql.NullTime
	err := db.QueryRow(`SELECT db_updated_at, db_downloaded_at, attempted_at, error FROM image_scanner WHERE id = 1`).
		Scan(&updated, &downloaded, &s.AttemptedAt, &s.Error)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	s.DBUpdatedAt, s.DBDownloadedAt = nullTime(updated), nullTime(downloaded)
	return &s, nil
}

// SaveImageScannerDB records a database update that worked.
func (db *DB) SaveImageScannerDB(updatedAt, downloadedAt, at time.Time) error {
	_, err := db.Exec(`INSERT INTO image_scanner (id, db_updated_at, db_downloaded_at, attempted_at, error)
		VALUES (1, ?, ?, ?, '')
		ON CONFLICT(id) DO UPDATE SET db_updated_at = excluded.db_updated_at,
			db_downloaded_at = excluded.db_downloaded_at, attempted_at = excluded.attempted_at, error = ''`,
		updatedAt.UTC(), downloadedAt.UTC(), at.UTC())
	return err
}

// FailImageScannerDB records an update that failed, keeping the database
// there was.
func (db *DB) FailImageScannerDB(at time.Time, msg string) error {
	_, err := db.Exec(`INSERT INTO image_scanner (id, attempted_at, error) VALUES (1, ?, ?)
		ON CONFLICT(id) DO UPDATE SET attempted_at = excluded.attempted_at, error = excluded.error`, at.UTC(), msg)
	return err
}
