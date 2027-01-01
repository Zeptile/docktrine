package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
)

// dirStore keeps objects as files. Without sync a file counts as written
// when the kernel has it, which a power cut undoes.
type dirStore struct {
	path string
	sync bool
}

func (d dirStore) put(_ context.Context, key, _ string, _ int64, body io.Reader) error {
	path := filepath.Join(d.path, filepath.FromSlash(key))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	_, err = io.Copy(file, body)
	if err == nil && d.sync {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil || !d.sync {
		return err
	}
	// The file's name is in its directory, and the directory's in the one
	// above, up to the one that was there before
	for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
		if err := syncDir(dir); err != nil {
			return err
		}
		if dir == filepath.Clean(d.path) || dir == filepath.Dir(dir) {
			return syncDir(filepath.Dir(dir))
		}
	}
}

func syncDir(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

func (d dirStore) get(_ context.Context, key string) (io.ReadCloser, error) {
	return os.Open(filepath.Join(d.path, filepath.FromSlash(key)))
}
