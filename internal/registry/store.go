// Package registry is Docktrine's built-in container registry: image
// content kept as files under the data directory, what each repository
// holds kept in the database, and the tokens Docker logs in with. The
// HTTP side, the distribution spec's /v2 API, is in cmd/api/registry.
package registry

import (
	"crypto/sha256"
	_ "crypto/sha512"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/google/uuid"
	"github.com/opencontainers/go-digest"
)

// Manifest media types.
const (
	MediaTypeOCIIndex     = "application/vnd.oci.image.index.v1+json"
	MediaTypeOCIManifest  = "application/vnd.oci.image.manifest.v1+json"
	MediaTypeDockerList   = "application/vnd.docker.distribution.manifest.list.v2+json"
	MediaTypeDockerV2     = "application/vnd.docker.distribution.manifest.v2+json"
	mediaTypeDockerV1     = "application/vnd.docker.distribution.manifest.v1+json"
	mediaTypeDockerV1Sign = "application/vnd.docker.distribution.manifest.v1+prettyjws"
)

// MaxManifestSize is the largest manifest accepted, as the spec suggests.
const MaxManifestSize = 4 << 20

// Store holds the registry's content.
type Store struct {
	db     *database.DB
	root   string
	signer *Signer

	// Garbage collection holds this exclusively. Finishing an upload,
	// mounting a blob and pushing a manifest share it, so a sweep never
	// sees half of one.
	gc sync.RWMutex

	mu      sync.Mutex
	uploads map[string]*upload

	// Blobs uploaded, and manifests pushed, more recently than this are
	// never collected: a push in progress has its layers before the
	// manifest that refers to them, and an index's manifests before it.
	Grace time.Duration
	// Uploads idle for longer than this are abandoned
	UploadExpiry time.Duration

	now func() time.Time

	// Called after a manifest is stored, with its repository and digest;
	// the image scanner sets it to scan pushes at once. It must not block.
	OnPush func(repo, digest string)
}

type upload struct {
	mu   sync.Mutex
	repo string
	// SHA-256 of the data so far, or nil when not known (after a restart,
	// or a failed write), when finishing reads the data again
	hash   hash.Hash
	hashed int64
}

// Open opens the store at root, creating it if needed.
func Open(db *database.DB, root string, signer *Signer) (*Store, error) {
	for _, dir := range []string{"blobs", "uploads"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0755); err != nil {
			return nil, err
		}
	}
	return &Store{
		db:           db,
		root:         root,
		signer:       signer,
		uploads:      map[string]*upload{},
		Grace:        time.Hour,
		UploadExpiry: 24 * time.Hour,
		now:          time.Now,
	}, nil
}

// Signer issues the store's tokens.
func (s *Store) Signer() *Signer { return s.signer }

func (s *Store) blobPath(d digest.Digest) string {
	enc := d.Encoded()
	return filepath.Join(s.root, "blobs", string(d.Algorithm()), enc[:2], enc)
}

func (s *Store) uploadDir(id string) string {
	return filepath.Join(s.root, "uploads", id)
}

// StatBlob returns the size of a blob the repository may use.
func (s *Store) StatBlob(repo, ref string) (int64, error) {
	d, err := parseDigest(ref)
	if err != nil {
		return 0, err
	}
	size, ok, err := s.db.RegistryBlobSize(repo, d.String())
	if err != nil {
		return 0, err
	}
	if !ok {
		// Manifests can be fetched as blobs too
		m, err := s.db.GetRegistryManifest(repo, d.String())
		if err != nil {
			return 0, err
		}
		if m == nil {
			return 0, errBlobUnknown(ref)
		}
		size = m.Size
	}
	if _, err := os.Stat(s.blobPath(d)); err != nil {
		return 0, errBlobUnknown(ref)
	}
	return size, nil
}

// OpenBlob opens a blob the repository may use.
func (s *Store) OpenBlob(repo, ref string) (*os.File, int64, error) {
	size, err := s.StatBlob(repo, ref)
	if err != nil {
		return nil, 0, err
	}
	f, err := os.Open(s.blobPath(digest.Digest(ref)))
	if err != nil {
		return nil, 0, errBlobUnknown(ref)
	}
	return f, size, nil
}

// TouchBlob restarts a blob's grace period in a repository: someone about
// to push a manifest found it there and won't upload it again.
func (s *Store) TouchBlob(repo, ref string) {
	if size, ok, err := s.db.RegistryBlobSize(repo, ref); err == nil && ok {
		s.db.LinkRegistryBlob(repo, ref, size)
	}
}

// StartUpload begins an upload to the repository and returns its ID.
func (s *Store) StartUpload(repo string) (string, error) {
	id := uuid.NewString()
	dir := s.uploadDir(id)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(dir, "repo"), []byte(repo), 0644); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(dir, "data"), nil, 0644); err != nil {
		return "", err
	}
	s.mu.Lock()
	s.uploads[id] = &upload{repo: repo, hash: sha256.New()}
	s.mu.Unlock()
	return id, nil
}

// upload finds an upload of the repository, locked.
func (s *Store) upload(repo, id string) (*upload, error) {
	if _, err := uuid.Parse(id); err != nil {
		return nil, errUploadUnknown()
	}
	s.mu.Lock()
	u := s.uploads[id]
	if u == nil {
		// Started before a restart: the data is on disk, its hash isn't
		owner, err := os.ReadFile(filepath.Join(s.uploadDir(id), "repo"))
		if err != nil {
			s.mu.Unlock()
			return nil, errUploadUnknown()
		}
		u = &upload{repo: string(owner)}
		s.uploads[id] = u
	}
	s.mu.Unlock()
	if u.repo != repo {
		return nil, errUploadUnknown()
	}
	u.mu.Lock()
	return u, nil
}

// UploadSize returns how many bytes an upload has.
func (s *Store) UploadSize(repo, id string) (int64, error) {
	u, err := s.upload(repo, id)
	if err != nil {
		return 0, err
	}
	defer u.mu.Unlock()
	info, err := os.Stat(filepath.Join(s.uploadDir(id), "data"))
	if err != nil {
		return 0, errUploadUnknown()
	}
	return info.Size(), nil
}

// AppendUpload adds a chunk to an upload and returns its new size. from is
// where the client says the chunk starts, or -1 when it didn't say.
func (s *Store) AppendUpload(repo, id string, from int64, r io.Reader) (int64, error) {
	u, err := s.upload(repo, id)
	if err != nil {
		return 0, err
	}
	defer u.mu.Unlock()
	return s.appendLocked(u, id, from, r)
}

func (s *Store) appendLocked(u *upload, id string, from int64, r io.Reader) (int64, error) {
	path := filepath.Join(s.uploadDir(id), "data")
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return 0, errUploadUnknown()
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return 0, err
	}
	size := info.Size()
	if from >= 0 && from != size {
		return size, &Error{Status: http.StatusRequestedRangeNotSatisfiable, Code: "BLOB_UPLOAD_INVALID",
			Message: fmt.Sprintf("the chunk starts at byte %d, but the upload has %d", from, size)}
	}

	var w io.Writer = f
	hashing := u.hash != nil && u.hashed == size
	if hashing {
		w = io.MultiWriter(f, u.hash)
	}
	n, err := io.Copy(w, r)
	if err != nil {
		// Part of the chunk may be written; finishing hashes the file
		u.hash = nil
		return size + n, &Error{Status: http.StatusBadRequest, Code: "BLOB_UPLOAD_INVALID", Message: "the upload was interrupted: " + err.Error()}
	}
	if hashing {
		u.hashed += n
	}
	return size + n, nil
}

// FinishUpload adds the last chunk, if any, checks the content against
// the digest the client says it has, and stores it as a blob of the
// repository.
func (s *Store) FinishUpload(repo, id, ref string, last io.Reader) (int64, error) {
	d, err := parseDigest(ref)
	if err != nil {
		return 0, err
	}
	u, err := s.upload(repo, id)
	if err != nil {
		return 0, err
	}
	defer u.mu.Unlock()
	size := int64(-1)
	if last != nil {
		if size, err = s.appendLocked(u, id, -1, last); err != nil {
			return 0, err
		}
	}
	path := filepath.Join(s.uploadDir(id), "data")
	info, err := os.Stat(path)
	if err != nil {
		return 0, errUploadUnknown()
	}
	size = info.Size()

	var got digest.Digest
	if d.Algorithm() == digest.SHA256 && u.hash != nil && u.hashed == size {
		got = digest.NewDigest(digest.SHA256, u.hash)
	} else {
		f, err := os.Open(path)
		if err != nil {
			return 0, err
		}
		got, err = d.Algorithm().FromReader(f)
		f.Close()
		if err != nil {
			return 0, err
		}
	}
	if got != d {
		s.dropUpload(id)
		return 0, &Error{Status: http.StatusBadRequest, Code: "DIGEST_INVALID",
			Message: fmt.Sprintf("the uploaded content is %s, not %s", got, d)}
	}

	if f, err := os.OpenFile(path, os.O_WRONLY, 0); err == nil {
		f.Sync()
		f.Close()
	}

	s.gc.RLock()
	defer s.gc.RUnlock()
	target := s.blobPath(d)
	if _, err := os.Stat(target); err != nil {
		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			return 0, err
		}
		if err := os.Rename(path, target); err != nil {
			return 0, err
		}
	}
	if err := s.db.LinkRegistryBlob(repo, d.String(), size); err != nil {
		return 0, err
	}
	s.dropUpload(id)
	return size, nil
}

// CancelUpload abandons an upload.
func (s *Store) CancelUpload(repo, id string) error {
	u, err := s.upload(repo, id)
	if err != nil {
		return err
	}
	u.mu.Unlock()
	s.dropUpload(id)
	return nil
}

func (s *Store) dropUpload(id string) {
	s.mu.Lock()
	delete(s.uploads, id)
	s.mu.Unlock()
	os.RemoveAll(s.uploadDir(id))
}

// Mount makes a blob of one repository usable in another without
// uploading it again, and returns its size. ok is false when the source
// repository doesn't have it.
func (s *Store) Mount(repo, from, ref string) (size int64, ok bool, err error) {
	d, err := parseDigest(ref)
	if err != nil {
		return 0, false, err
	}
	s.gc.RLock()
	defer s.gc.RUnlock()
	size, ok, err = s.db.RegistryBlobSize(from, d.String())
	if err != nil || !ok {
		return 0, false, err
	}
	if _, err := os.Stat(s.blobPath(d)); err != nil {
		return 0, false, nil
	}
	return size, true, s.db.LinkRegistryBlob(repo, d.String(), size)
}

type descriptor struct {
	MediaType string   `json:"mediaType"`
	Digest    string   `json:"digest"`
	Size      int64    `json:"size"`
	URLs      []string `json:"urls"`
	Platform  *struct {
		OS           string `json:"os"`
		Architecture string `json:"architecture"`
		Variant      string `json:"variant"`
	} `json:"platform"`
}

type manifestDoc struct {
	SchemaVersion int          `json:"schemaVersion"`
	MediaType     string       `json:"mediaType"`
	Config        *descriptor  `json:"config"`
	Layers        []descriptor `json:"layers"`
	Manifests     []descriptor `json:"manifests"`
}

// PutManifest stores a manifest pushed to a repository by tag or digest,
// after checking that everything it refers to is there, and returns its
// digest.
func (s *Store) PutManifest(repo, reference, contentType string, body []byte, by string) (string, error) {
	if len(body) > MaxManifestSize {
		return "", &Error{Status: http.StatusRequestEntityTooLarge, Code: "SIZE_INVALID", Message: "manifests can be at most 4 MiB"}
	}
	d := digest.FromBytes(body)
	tag := ""
	if IsDigest(reference) {
		want, err := parseDigest(reference)
		if err != nil {
			return "", err
		}
		d = want.Algorithm().FromBytes(body)
		if d != want {
			return "", &Error{Status: http.StatusBadRequest, Code: "DIGEST_INVALID",
				Message: fmt.Sprintf("the manifest is %s, not %s", d, want)}
		}
	} else if !ValidTag(reference) {
		return "", &Error{Status: http.StatusBadRequest, Code: "TAG_INVALID", Message: fmt.Sprintf("%q is not a valid tag", reference)}
	} else {
		tag = reference
	}

	var doc manifestDoc
	if err := json.Unmarshal(body, &doc); err != nil {
		return "", errManifestInvalid("the manifest isn't valid JSON")
	}
	mediaType, _, _ := strings.Cut(contentType, ";")
	mediaType = strings.TrimSpace(mediaType)
	if mediaType == "" || mediaType == "application/json" || mediaType == "application/octet-stream" {
		mediaType = doc.MediaType
	}
	if doc.MediaType != "" && mediaType != doc.MediaType {
		return "", errManifestInvalid("the manifest says it is %s but was sent as %s", doc.MediaType, mediaType)
	}
	if mediaType == mediaTypeDockerV1 || mediaType == mediaTypeDockerV1Sign || doc.SchemaVersion == 1 {
		return "", errManifestInvalid("Docker schema 1 manifests aren't supported; push with a newer Docker")
	}
	isIndex := mediaType == MediaTypeOCIIndex || mediaType == MediaTypeDockerList ||
		(mediaType == "" && doc.Manifests != nil)
	if mediaType == "" {
		if isIndex {
			mediaType = MediaTypeOCIIndex
		} else {
			mediaType = MediaTypeOCIManifest
		}
	}
	if !isIndex && doc.Config == nil {
		return "", errManifestInvalid("the manifest has no config")
	}

	s.gc.RLock()
	defer s.gc.RUnlock()

	m := &database.RegistryManifest{
		Repo: repo, Digest: d.String(), MediaType: mediaType, Size: int64(len(body)),
		Platforms: []string{}, PushedBy: by,
	}
	refs := []database.RegistryRef{}
	sizes := map[string]int64{d.String(): int64(len(body))}

	if isIndex {
		seen := map[string]bool{}
		for _, entry := range doc.Manifests {
			child, err := s.db.GetRegistryManifest(repo, entry.Digest)
			if err != nil {
				return "", err
			}
			if child == nil {
				return "", &Error{Status: http.StatusBadRequest, Code: "MANIFEST_BLOB_UNKNOWN",
					Message: fmt.Sprintf("manifest %s, which the index lists, isn't in this repository", entry.Digest)}
			}
			refs = append(refs, database.RegistryRef{Digest: child.Digest, Kind: database.RegistryRefManifest})
			sizes[child.Digest] = child.Size
			childRefs, err := s.db.RegistryRefs(repo, child.Digest)
			if err != nil {
				return "", err
			}
			for _, ref := range childRefs {
				if ref.Kind == database.RegistryRefBlob {
					if n, ok, _ := s.db.RegistryBlobSize(repo, ref.Digest); ok {
						sizes[ref.Digest] = n
					}
				}
			}
			if p := entry.Platform; p != nil && p.OS != "" && p.OS != "unknown" {
				name := p.OS + "/" + p.Architecture
				if p.Variant != "" {
					name += "/" + p.Variant
				}
				if !seen[name] {
					seen[name] = true
					m.Platforms = append(m.Platforms, name)
				}
			}
		}
	} else {
		blobs := append([]descriptor{*doc.Config}, doc.Layers...)
		for i, b := range blobs {
			if len(b.URLs) > 0 {
				// Foreign layers are fetched from elsewhere
				continue
			}
			bd, err := digest.Parse(b.Digest)
			if err != nil {
				return "", errManifestInvalid("%q is not a valid digest", b.Digest)
			}
			size, ok, err := s.db.RegistryBlobSize(repo, bd.String())
			if err != nil {
				return "", err
			}
			if _, statErr := os.Stat(s.blobPath(bd)); !ok || statErr != nil {
				return "", &Error{Status: http.StatusBadRequest, Code: "MANIFEST_BLOB_UNKNOWN",
					Message: fmt.Sprintf("blob %s, which the manifest refers to, isn't in this repository", b.Digest)}
			}
			refs = append(refs, database.RegistryRef{Digest: bd.String(), Kind: database.RegistryRefBlob})
			sizes[bd.String()] = size
			if i == 0 {
				if p := s.platformOf(bd); p != "" {
					m.Platforms = append(m.Platforms, p)
				}
			}
		}
	}
	for _, n := range sizes {
		m.TotalSize += n
	}

	target := s.blobPath(d)
	if _, err := os.Stat(target); err != nil {
		if err := writeFileAtomic(target, body); err != nil {
			return "", err
		}
	}
	if err := s.db.PutRegistryManifest(m, refs, tag); err != nil {
		return "", err
	}
	if s.OnPush != nil {
		s.OnPush(repo, d.String())
	}
	return d.String(), nil
}

// platformOf reads an image config for its platform, like linux/amd64.
func (s *Store) platformOf(config digest.Digest) string {
	f, err := os.Open(s.blobPath(config))
	if err != nil {
		return ""
	}
	defer f.Close()
	var c struct {
		OS           string `json:"os"`
		Architecture string `json:"architecture"`
		Variant      string `json:"variant"`
	}
	if json.NewDecoder(io.LimitReader(f, 4<<20)).Decode(&c) != nil || c.OS == "" || c.Architecture == "" {
		return ""
	}
	if c.Variant != "" {
		return c.OS + "/" + c.Architecture + "/" + c.Variant
	}
	return c.OS + "/" + c.Architecture
}

func writeFileAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// Resolve finds a manifest of the repository by tag or digest.
func (s *Store) Resolve(repo, reference string) (*database.RegistryManifest, error) {
	d := reference
	if !IsDigest(reference) {
		if !ValidTag(reference) {
			return nil, errManifestUnknown(reference)
		}
		t, err := s.db.GetRegistryTag(repo, reference)
		if err != nil {
			return nil, err
		}
		if t == nil {
			return nil, errManifestUnknown(reference)
		}
		d = t.Digest
	} else if _, err := parseDigest(reference); err != nil {
		return nil, err
	}
	m, err := s.db.GetRegistryManifest(repo, d)
	if err != nil {
		return nil, err
	}
	if m == nil {
		return nil, errManifestUnknown(reference)
	}
	return m, nil
}

// GetManifest returns a manifest of the repository and its content.
func (s *Store) GetManifest(repo, reference string) (*database.RegistryManifest, []byte, error) {
	m, err := s.Resolve(repo, reference)
	if err != nil {
		return nil, nil, err
	}
	body, err := os.ReadFile(s.blobPath(digest.Digest(m.Digest)))
	if err != nil {
		return nil, nil, errManifestUnknown(reference)
	}
	return m, body, nil
}

// DeleteManifest removes a tag, or a manifest by digest with every tag
// pointing at it. A manifest an index lists can't be removed on its own.
func (s *Store) DeleteManifest(repo, reference string) error {
	if !IsDigest(reference) {
		found, err := s.db.DeleteRegistryTag(repo, reference)
		if err != nil {
			return err
		}
		if !found {
			return errManifestUnknown(reference)
		}
		return nil
	}
	m, err := s.Resolve(repo, reference)
	if err != nil {
		return err
	}
	parents, err := s.db.RegistryManifestParents(repo, m.Digest)
	if err != nil {
		return err
	}
	if len(parents) > 0 {
		return &Error{Status: http.StatusConflict, Code: "DENIED",
			Message: fmt.Sprintf("index %s lists this manifest; delete the index first", parents[0])}
	}
	return s.db.DeleteRegistryManifest(repo, m.Digest)
}

// Tags lists a repository's tags.
func (s *Store) Tags(repo string) ([]string, error) {
	tags, err := s.db.ListRegistryTags(repo)
	if err != nil {
		return nil, err
	}
	names := make([]string, len(tags))
	for i, t := range tags {
		names[i] = t.Tag
	}
	return names, nil
}

// Repositories lists every repository with something in it.
func (s *Store) Repositories() ([]string, error) {
	return s.db.ListRegistryRepositories()
}

// Exists reports whether a repository has anything in it.
func (s *Store) Exists(repo string) (bool, error) {
	list, err := s.db.ListRegistryManifests(repo)
	return len(list) > 0, err
}

// GCOptions says what garbage collection may remove.
type GCOptions struct {
	// Also remove manifests no tag points to
	Untagged bool
	// Manifests to keep even when untagged, by "repo@digest": what
	// environments run by digest
	Keep map[string]bool
}

// GCResult is what garbage collection removed.
type GCResult struct {
	Manifests int   `json:"manifests"`
	Blobs     int   `json:"blobs"`
	Uploads   int   `json:"uploads"`
	Bytes     int64 `json:"bytes"`
}

// GC removes content nothing refers to: blobs no manifest is or refers to,
// abandoned uploads, and with Untagged, manifests no tag points to. Nothing
// younger than the grace period goes, so pushes in progress are safe; and
// pushes wait while it runs.
func (s *Store) GC(opts GCOptions) (*GCResult, error) {
	s.gc.Lock()
	defer s.gc.Unlock()
	result := &GCResult{}
	cutoff := s.now().Add(-s.Grace)

	if opts.Untagged {
		// Removing an index can leave its manifests untagged in turn
		for {
			list, err := s.db.UntaggedRegistryManifests()
			if err != nil {
				return nil, err
			}
			removed := 0
			for _, m := range list {
				if opts.Keep[m.Repo+"@"+m.Digest] || m.CreatedAt.After(cutoff) {
					continue
				}
				if err := s.db.DeleteRegistryManifest(m.Repo, m.Digest); err != nil {
					return nil, err
				}
				removed++
			}
			result.Manifests += removed
			if removed == 0 {
				break
			}
		}
	}

	keep, err := s.db.RegistryReferenced()
	if err != nil {
		return nil, err
	}
	if _, err := s.db.PruneRegistryBlobLinks(keep, cutoff); err != nil {
		return nil, err
	}
	linked, err := s.db.RegistryLinkedDigests()
	if err != nil {
		return nil, err
	}

	err = s.walkBlobs(func(d digest.Digest, path string, info fs.FileInfo) error {
		if keep[d.String()] || linked[d.String()] || info.ModTime().After(cutoff) {
			return nil
		}
		if err := os.Remove(path); err != nil {
			return err
		}
		os.Remove(filepath.Dir(path))
		result.Blobs++
		result.Bytes += info.Size()
		return nil
	})
	if err != nil {
		return nil, err
	}

	entries, err := os.ReadDir(filepath.Join(s.root, "uploads"))
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		info, err := os.Stat(filepath.Join(s.uploadDir(e.Name()), "data"))
		if err == nil && info.ModTime().After(s.now().Add(-s.UploadExpiry)) {
			continue
		}
		if err == nil {
			result.Bytes += info.Size()
		}
		s.mu.Lock()
		delete(s.uploads, e.Name())
		s.mu.Unlock()
		os.RemoveAll(s.uploadDir(e.Name()))
		result.Uploads++
	}
	return result, nil
}

// walkBlobs calls fn for every blob file.
func (s *Store) walkBlobs(fn func(d digest.Digest, path string, info fs.FileInfo) error) error {
	base := filepath.Join(s.root, "blobs")
	return filepath.WalkDir(base, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if entry.IsDir() || strings.HasPrefix(entry.Name(), ".tmp-") {
			return nil
		}
		rel, err := filepath.Rel(base, path)
		if err != nil {
			return nil
		}
		parts := strings.Split(filepath.ToSlash(rel), "/")
		if len(parts) != 3 {
			return nil
		}
		d := digest.NewDigestFromEncoded(digest.Algorithm(parts[0]), parts[2])
		if d.Validate() != nil {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return nil
		}
		return fn(d, path, info)
	})
}

// Usage is how much space the registry takes.
type Usage struct {
	// Everything stored
	Bytes int64 `json:"bytes"`
	Blobs int   `json:"blobs"`
	// What garbage collection would free now, besides untagged images
	Unused      int64 `json:"unused"`
	UploadBytes int64 `json:"upload_bytes"`
	Uploads     int   `json:"uploads"`
}

// Usage adds up the space the registry takes.
func (s *Store) Usage() (*Usage, error) {
	keep, err := s.db.RegistryReferenced()
	if err != nil {
		return nil, err
	}
	u := &Usage{}
	err = s.walkBlobs(func(d digest.Digest, _ string, info fs.FileInfo) error {
		u.Bytes += info.Size()
		u.Blobs++
		if !keep[d.String()] {
			u.Unused += info.Size()
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	entries, _ := os.ReadDir(filepath.Join(s.root, "uploads"))
	for _, e := range entries {
		if info, err := os.Stat(filepath.Join(s.uploadDir(e.Name()), "data")); err == nil {
			u.UploadBytes += info.Size()
			u.Uploads++
		}
	}
	u.Bytes += u.UploadBytes
	return u, nil
}
