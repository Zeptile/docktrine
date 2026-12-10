package database

import (
	"database/sql"
	"encoding/json"
	"strings"
	"time"
)

// The built-in registry keeps image content as files (see internal/registry)
// and what's in each repository here: which blobs a repository may use,
// its manifests, what they refer to, and its tags.
const registryTables = `
CREATE TABLE IF NOT EXISTS registry_blobs (
	repo TEXT NOT NULL,
	digest TEXT NOT NULL,
	size INTEGER NOT NULL,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY (repo, digest)
);
CREATE TABLE IF NOT EXISTS registry_manifests (
	repo TEXT NOT NULL,
	digest TEXT NOT NULL,
	media_type TEXT NOT NULL,
	size INTEGER NOT NULL,
	total_size INTEGER NOT NULL DEFAULT 0,
	platforms TEXT NOT NULL DEFAULT '[]',
	pushed_by TEXT NOT NULL DEFAULT '',
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY (repo, digest)
);
CREATE TABLE IF NOT EXISTS registry_refs (
	repo TEXT NOT NULL,
	manifest TEXT NOT NULL,
	digest TEXT NOT NULL,
	kind TEXT NOT NULL,
	PRIMARY KEY (repo, manifest, digest),
	FOREIGN KEY (repo, manifest) REFERENCES registry_manifests (repo, digest) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS registry_refs_digest ON registry_refs (digest);
CREATE TABLE IF NOT EXISTS registry_tags (
	repo TEXT NOT NULL,
	tag TEXT NOT NULL,
	digest TEXT NOT NULL,
	pushed_by TEXT NOT NULL DEFAULT '',
	updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY (repo, tag),
	FOREIGN KEY (repo, digest) REFERENCES registry_manifests (repo, digest) ON DELETE CASCADE
)`

// RegistryManifest is a manifest or index pushed to a repository.
type RegistryManifest struct {
	Repo      string `json:"repo"`
	Digest    string `json:"digest"`
	MediaType string `json:"media_type"`
	Size      int64  `json:"size"`
	// The manifest and everything it refers to, counting shared layers once
	TotalSize int64     `json:"total_size"`
	Platforms []string  `json:"platforms"`
	PushedBy  string    `json:"pushed_by"`
	CreatedAt time.Time `json:"created_at"`
}

// RegistryRef is something a manifest refers to: a blob (layer or config)
// or, from an index, another manifest.
type RegistryRef struct {
	Digest string
	// "blob" or "manifest"
	Kind string
}

const (
	RegistryRefBlob     = "blob"
	RegistryRefManifest = "manifest"
)

// RegistryTag is a tag and the manifest it points to.
type RegistryTag struct {
	Repo      string    `json:"repo"`
	Tag       string    `json:"tag"`
	Digest    string    `json:"digest"`
	PushedBy  string    `json:"pushed_by"`
	UpdatedAt time.Time `json:"updated_at"`
}

// LinkRegistryBlob records that a repository may use a blob.
func (db *DB) LinkRegistryBlob(repo, digest string, size int64) error {
	_, err := db.Exec(`INSERT INTO registry_blobs (repo, digest, size) VALUES (?, ?, ?)
		ON CONFLICT (repo, digest) DO UPDATE SET created_at = CURRENT_TIMESTAMP`, repo, digest, size)
	return err
}

// RegistryBlobSize returns the size of a blob the repository may use, and
// whether it may.
func (db *DB) RegistryBlobSize(repo, digest string) (int64, bool, error) {
	var size int64
	err := db.QueryRow(`SELECT size FROM registry_blobs WHERE repo = ? AND digest = ?`, repo, digest).Scan(&size)
	if err == sql.ErrNoRows {
		return 0, false, nil
	}
	return size, err == nil, err
}

// PutRegistryManifest stores a manifest and what it refers to, and points
// tag at it if tag isn't empty. A manifest pushed again keeps who pushed it
// first.
func (db *DB) PutRegistryManifest(m *RegistryManifest, refs []RegistryRef, tag string) error {
	platforms, _ := json.Marshal(m.Platforms)
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	_, err = tx.Exec(`INSERT INTO registry_manifests (repo, digest, media_type, size, total_size, platforms, pushed_by)
		VALUES (?, ?, ?, ?, ?, ?, ?) ON CONFLICT (repo, digest) DO NOTHING`,
		m.Repo, m.Digest, m.MediaType, m.Size, m.TotalSize, string(platforms), m.PushedBy)
	if err != nil {
		return err
	}
	for _, ref := range refs {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO registry_refs (repo, manifest, digest, kind) VALUES (?, ?, ?, ?)`,
			m.Repo, m.Digest, ref.Digest, ref.Kind); err != nil {
			return err
		}
	}
	if tag != "" {
		_, err = tx.Exec(`INSERT INTO registry_tags (repo, tag, digest, pushed_by) VALUES (?, ?, ?, ?)
			ON CONFLICT (repo, tag) DO UPDATE SET digest = excluded.digest, pushed_by = excluded.pushed_by,
			updated_at = CURRENT_TIMESTAMP`, m.Repo, tag, m.Digest, m.PushedBy)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

const registryManifestColumns = `repo, digest, media_type, size, total_size, platforms, pushed_by, created_at`

func scanRegistryManifest(row interface{ Scan(...any) error }) (*RegistryManifest, error) {
	var m RegistryManifest
	var platforms string
	if err := row.Scan(&m.Repo, &m.Digest, &m.MediaType, &m.Size, &m.TotalSize, &platforms, &m.PushedBy, &m.CreatedAt); err != nil {
		return nil, err
	}
	m.Platforms = []string{}
	json.Unmarshal([]byte(platforms), &m.Platforms)
	return &m, nil
}

// GetRegistryManifest returns a manifest of the repository by digest, or nil.
func (db *DB) GetRegistryManifest(repo, digest string) (*RegistryManifest, error) {
	m, err := scanRegistryManifest(db.QueryRow(`SELECT `+registryManifestColumns+`
		FROM registry_manifests WHERE repo = ? AND digest = ?`, repo, digest))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return m, err
}

// ListRegistryManifests returns every manifest of a repository.
func (db *DB) ListRegistryManifests(repo string) ([]RegistryManifest, error) {
	rows, err := db.Query(`SELECT `+registryManifestColumns+` FROM registry_manifests WHERE repo = ?`, repo)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []RegistryManifest{}
	for rows.Next() {
		m, err := scanRegistryManifest(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, *m)
	}
	return list, rows.Err()
}

// RegistryRefs returns what a manifest refers to.
func (db *DB) RegistryRefs(repo, digest string) ([]RegistryRef, error) {
	rows, err := db.Query(`SELECT digest, kind FROM registry_refs WHERE repo = ? AND manifest = ?`, repo, digest)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	refs := []RegistryRef{}
	for rows.Next() {
		var r RegistryRef
		if err := rows.Scan(&r.Digest, &r.Kind); err != nil {
			return nil, err
		}
		refs = append(refs, r)
	}
	return refs, rows.Err()
}

// RegistryManifestParents returns the indexes of the repository that list
// a manifest.
func (db *DB) RegistryManifestParents(repo, digest string) ([]string, error) {
	return db.registryStrings(`SELECT manifest FROM registry_refs WHERE repo = ? AND digest = ? AND kind = ?`,
		repo, digest, RegistryRefManifest)
}

// DeleteRegistryManifest removes a manifest from a repository, with its
// tags and references. The blobs stay until garbage collection.
func (db *DB) DeleteRegistryManifest(repo, digest string) error {
	_, err := db.Exec(`DELETE FROM registry_manifests WHERE repo = ? AND digest = ?`, repo, digest)
	return err
}

// GetRegistryTag returns a tag of a repository, or nil.
func (db *DB) GetRegistryTag(repo, tag string) (*RegistryTag, error) {
	var t RegistryTag
	err := db.QueryRow(`SELECT repo, tag, digest, pushed_by, updated_at FROM registry_tags WHERE repo = ? AND tag = ?`,
		repo, tag).Scan(&t.Repo, &t.Tag, &t.Digest, &t.PushedBy, &t.UpdatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return &t, err
}

// ListRegistryTags returns the tags of a repository, or of every
// repository when repo is empty, by name.
func (db *DB) ListRegistryTags(repo string) ([]RegistryTag, error) {
	query, args := `SELECT repo, tag, digest, pushed_by, updated_at FROM registry_tags`, []any{}
	if repo != "" {
		query += ` WHERE repo = ?`
		args = append(args, repo)
	}
	rows, err := db.Query(query+` ORDER BY repo, tag`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	tags := []RegistryTag{}
	for rows.Next() {
		var t RegistryTag
		if err := rows.Scan(&t.Repo, &t.Tag, &t.Digest, &t.PushedBy, &t.UpdatedAt); err != nil {
			return nil, err
		}
		tags = append(tags, t)
	}
	return tags, rows.Err()
}

// DeleteRegistryTag removes a tag; false if there was none.
func (db *DB) DeleteRegistryTag(repo, tag string) (bool, error) {
	res, err := db.Exec(`DELETE FROM registry_tags WHERE repo = ? AND tag = ?`, repo, tag)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// RegistryTagsOf returns the tags pointing at a manifest.
func (db *DB) RegistryTagsOf(repo, digest string) ([]string, error) {
	return db.registryStrings(`SELECT tag FROM registry_tags WHERE repo = ? AND digest = ? ORDER BY tag`, repo, digest)
}

// ListRegistryRepositories returns every repository with at least one
// manifest, by name.
func (db *DB) ListRegistryRepositories() ([]string, error) {
	return db.registryStrings(`SELECT DISTINCT repo FROM registry_manifests ORDER BY repo`)
}

// UntaggedRegistryManifests returns manifests no tag points to, directly or
// through an index.
func (db *DB) UntaggedRegistryManifests() ([]RegistryManifest, error) {
	rows, err := db.Query(`SELECT ` + registryManifestColumns + ` FROM registry_manifests m
		WHERE NOT EXISTS (SELECT 1 FROM registry_tags t WHERE t.repo = m.repo AND t.digest = m.digest)
		AND NOT EXISTS (SELECT 1 FROM registry_refs r WHERE r.repo = m.repo AND r.digest = m.digest AND r.kind = 'manifest')`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []RegistryManifest{}
	for rows.Next() {
		m, err := scanRegistryManifest(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, *m)
	}
	return list, rows.Err()
}

// RegistryReferenced returns every digest some manifest is or refers to,
// in any repository: what garbage collection must keep.
func (db *DB) RegistryReferenced() (map[string]bool, error) {
	digests, err := db.registryStrings(`SELECT digest FROM registry_manifests UNION SELECT digest FROM registry_refs`)
	if err != nil {
		return nil, err
	}
	keep := make(map[string]bool, len(digests))
	for _, d := range digests {
		keep[d] = true
	}
	return keep, nil
}

// PruneRegistryBlobLinks forgets blobs repositories uploaded before the
// cutoff that no manifest refers to, and returns how many it forgot.
func (db *DB) PruneRegistryBlobLinks(keep map[string]bool, before time.Time) (int, error) {
	rows, err := db.Query(`SELECT repo, digest FROM registry_blobs WHERE created_at < ?`, before.UTC().Format("2006-01-02 15:04:05"))
	if err != nil {
		return 0, err
	}
	type link struct{ repo, digest string }
	stale := []link{}
	for rows.Next() {
		var l link
		if err := rows.Scan(&l.repo, &l.digest); err != nil {
			rows.Close()
			return 0, err
		}
		if !keep[l.digest] {
			stale = append(stale, l)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	for _, l := range stale {
		if _, err := db.Exec(`DELETE FROM registry_blobs WHERE repo = ? AND digest = ?`, l.repo, l.digest); err != nil {
			return 0, err
		}
	}
	return len(stale), nil
}

// RegistryLinkedDigests returns every blob some repository may use.
func (db *DB) RegistryLinkedDigests() (map[string]bool, error) {
	digests, err := db.registryStrings(`SELECT DISTINCT digest FROM registry_blobs`)
	if err != nil {
		return nil, err
	}
	m := make(map[string]bool, len(digests))
	for _, d := range digests {
		m[d] = true
	}
	return m, nil
}

// RegistryRepoBlobSizes returns the size of each distinct blob a
// repository's manifests are or refer to.
func (db *DB) RegistryRepoBlobSizes(repo string) (map[string]int64, error) {
	rows, err := db.Query(`
		SELECT m.digest, m.size FROM registry_manifests m WHERE m.repo = ?
		UNION
		SELECT b.digest, b.size FROM registry_refs r
		JOIN registry_blobs b ON b.repo = r.repo AND b.digest = r.digest
		WHERE r.repo = ? AND r.kind = 'blob'`, repo, repo)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	sizes := map[string]int64{}
	for rows.Next() {
		var d string
		var n int64
		if err := rows.Scan(&d, &n); err != nil {
			return nil, err
		}
		sizes[d] = n
	}
	return sizes, rows.Err()
}

// EnvironmentImage is what an environment runs now.
type EnvironmentImage struct {
	App         string
	Environment string
	Image       string
	// The compose file of compose apps, which names their images
	Compose string
}

// CurrentEnvironmentImages returns what every environment's current
// deployment runs.
func (db *DB) CurrentEnvironmentImages() ([]EnvironmentImage, error) {
	rows, err := db.Query(`SELECT a.name, e.name, COALESCE(d.image, ''), d.spec
		FROM environments e JOIN apps a ON a.id = e.app_id
		JOIN deployments d ON d.id = e.current_deployment_id
		ORDER BY a.name, e.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []EnvironmentImage{}
	for rows.Next() {
		var e EnvironmentImage
		var spec string
		if err := rows.Scan(&e.App, &e.Environment, &e.Image, &spec); err != nil {
			return nil, err
		}
		var parsed struct {
			Image   string `json:"image"`
			Compose string `json:"compose"`
		}
		if json.Unmarshal([]byte(spec), &parsed) == nil {
			if e.Image == "" {
				e.Image = parsed.Image
			}
			e.Compose = parsed.Compose
		}
		list = append(list, e)
	}
	return list, rows.Err()
}

func (db *DB) registryStrings(query string, args ...any) ([]string, error) {
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, strings.TrimSpace(s))
	}
	return out, rows.Err()
}
