package registry

import (
	"archive/tar"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/opencontainers/go-digest"
)

// WriteOCILayout writes one manifest of a repository, and every blob it
// refers to, as an OCI image layout under dir in the tar: what a scanner
// such as Trivy reads with --input, with no registry or credentials.
// Garbage collection waits until it is done.
func (s *Store) WriteOCILayout(repo, ref string, tw *tar.Writer, dir string) error {
	d, err := parseDigest(ref)
	if err != nil {
		return err
	}
	s.gc.RLock()
	defer s.gc.RUnlock()
	m, err := s.db.GetRegistryManifest(repo, d.String())
	if err != nil {
		return err
	}
	if m == nil {
		return errManifestUnknown(ref)
	}
	refs, err := s.db.RegistryRefs(repo, d.String())
	if err != nil {
		return err
	}
	for _, r := range refs {
		if r.Kind == database.RegistryRefManifest {
			return fmt.Errorf("%s is an index: scan its manifests one by one", ref)
		}
	}

	index, _ := json.Marshal(map[string]any{
		"schemaVersion": 2,
		"mediaType":     MediaTypeOCIIndex,
		"manifests": []map[string]any{{
			"mediaType": m.MediaType, "digest": m.Digest, "size": m.Size,
		}},
	})
	files := []struct {
		name string
		data []byte
	}{
		{"oci-layout", []byte(`{"imageLayoutVersion":"1.0.0"}`)},
		{"index.json", index},
	}
	for _, dirName := range []string{"", "blobs", "blobs/sha256"} {
		if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: path.Join(dir, dirName) + "/", Mode: 0755}); err != nil {
			return err
		}
	}
	for _, f := range files {
		if err := tw.WriteHeader(&tar.Header{Name: path.Join(dir, f.name), Mode: 0644, Size: int64(len(f.data))}); err != nil {
			return err
		}
		if _, err := tw.Write(f.data); err != nil {
			return err
		}
	}
	blobs := []digest.Digest{d}
	for _, r := range refs {
		blobs = append(blobs, digest.Digest(r.Digest))
	}
	seen := map[digest.Digest]bool{}
	for _, b := range blobs {
		if seen[b] {
			continue
		}
		seen[b] = true
		if err := s.writeBlob(tw, path.Join(dir, "blobs", string(b.Algorithm()), b.Encoded()), b); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) writeBlob(tw *tar.Writer, name string, d digest.Digest) error {
	f, err := os.Open(s.blobPath(d))
	if err != nil {
		return errBlobUnknown(d.String())
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0644, Size: info.Size()}); err != nil {
		return err
	}
	_, err = io.Copy(tw, f)
	return err
}
