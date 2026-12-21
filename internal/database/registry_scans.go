package database

import (
	"database/sql"
	"time"
)

// RegistryImageScan sums up the scans of what a tag points to: an image,
// or each platform's image of an index.
type RegistryImageScan struct {
	// The images to scan (one per platform), those scanned at least once,
	// and those whose last attempt failed
	Images  int `json:"images"`
	Scanned int `json:"scanned"`
	Failed  int `json:"failed"`
	// The oldest of the images' last scans
	ScannedAt *time.Time `json:"scanned_at,omitempty"`
	Error     string     `json:"error,omitempty"`
	// Vulnerabilities, each package once whatever the platforms it's in
	Critical int `json:"critical"`
	High     int `json:"high"`
	Medium   int `json:"medium"`
	Low      int `json:"low"`
	Unknown  int `json:"unknown"`
	// Those known to be exploited in the wild (CISA KEV)
	Exploited int `json:"exploited"`
}

// taggedImages pairs each tagged digest (top) with the images behind it:
// itself, or an index's children, without attestations and other artifacts.
const taggedImages = `WITH images AS (
	SELECT DISTINCT t.digest AS top, m.digest AS digest
	FROM registry_tags t
	LEFT JOIN registry_refs r ON r.repo = t.repo AND r.manifest = t.digest AND r.kind = 'manifest'
	JOIN registry_manifests m ON m.repo = t.repo AND m.digest = COALESCE(r.digest, t.digest)
	WHERE json_array_length(m.platforms) > 0 AND json_extract(m.platforms, '$[0]') NOT LIKE 'unknown/%'
) `

// RegistryImageScans returns the scans of every tagged digest that is an
// image, by the digest tags point to.
func (db *DB) RegistryImageScans() (map[string]*RegistryImageScan, error) {
	out := map[string]*RegistryImageScan{}
	rows, err := db.Query(taggedImages + `SELECT i.top, s.scanned_at, COALESCE(s.error, '')
		FROM images i LEFT JOIN image_scans s ON s.digest = i.digest ORDER BY i.top, i.digest`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var top, scanErr string
		var scanned sql.NullTime
		if err := rows.Scan(&top, &scanned, &scanErr); err != nil {
			return nil, err
		}
		s := out[top]
		if s == nil {
			s = &RegistryImageScan{}
			out[top] = s
		}
		s.Images++
		if at := nullTime(scanned); at != nil {
			s.Scanned++
			if s.ScannedAt == nil || at.Before(*s.ScannedAt) {
				s.ScannedAt = at
			}
		}
		if scanErr != "" {
			s.Failed++
			s.Error = scanErr
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	counts, err := db.Query(taggedImages + `SELECT top, severity, COUNT(*), SUM(exploited) FROM (
			SELECT DISTINCT i.top, f.vuln_id, f.pkg_name, f.installed_version, f.severity,
				COALESCE(v.kev_added, '') != '' AS exploited
			FROM images i JOIN image_findings f ON f.digest = i.digest
			LEFT JOIN vuln_intel v ON v.cve = f.vuln_id
		) GROUP BY top, severity`)
	if err != nil {
		return nil, err
	}
	defer counts.Close()
	for counts.Next() {
		var top, severity string
		var n, exploited int
		if err := counts.Scan(&top, &severity, &n, &exploited); err != nil {
			return nil, err
		}
		s := out[top]
		if s == nil {
			continue
		}
		s.Exploited += exploited
		switch severity {
		case "CRITICAL":
			s.Critical += n
		case "HIGH":
			s.High += n
		case "MEDIUM":
			s.Medium += n
		case "LOW":
			s.Low += n
		default:
			s.Unknown += n
		}
	}
	return out, counts.Err()
}
