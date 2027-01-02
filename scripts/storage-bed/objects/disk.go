package main

import (
	"context"
	"errors"
	"io"
	"io/fs"

	"github.com/Zeptile/docktrine/internal/storage"
)

// diskStore is Docktrine's own way to keep objects on a disk.
type diskStore struct{ disk *storage.Disk }

func newDisk(path string) (store, error) {
	disk, err := storage.NewDisk(path)
	return diskStore{disk}, err
}

func (d diskStore) put(ctx context.Context, key, _ string, size int64, body io.Reader) error {
	return d.disk.Put(ctx, key, size, body)
}

func (d diskStore) get(ctx context.Context, key string) (io.ReadCloser, error) {
	body, _, err := d.disk.Get(ctx, key, 0, storage.End)
	if errors.Is(err, storage.ErrNotFound) {
		return nil, fs.ErrNotExist
	}
	return body, err
}
