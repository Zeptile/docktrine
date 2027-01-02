package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"io/fs"

	"github.com/Zeptile/docktrine/internal/storage"
)

// diskStore is Docktrine's own way to keep objects on a disk.
type diskStore struct {
	store storage.Store
	// Before every name
	install string
}

// newDisk encrypts when there is a passphrase. The key is made from it, so
// put and check get the same. That's for tests: real keys are random.
func newDisk(path, passphrase string) (store, error) {
	disk, err := storage.NewDisk(path)
	if err != nil || passphrase == "" {
		return diskStore{store: disk}, err
	}
	const install = "00000000000000000000000000000000"
	key := storage.Key{ID: storage.KeyID{1}, Secret: sha256.Sum256([]byte(passphrase))}
	e, err := storage.NewEncrypted(disk, install, storage.Keys{All: map[storage.KeyID]storage.Key{key.ID: key}, Write: key.ID})
	return diskStore{store: e, install: install + "/"}, err
}

func (d diskStore) put(ctx context.Context, key, _ string, size int64, body io.Reader) error {
	return d.store.Put(ctx, d.install+key, size, body)
}

func (d diskStore) get(ctx context.Context, key string) (io.ReadCloser, error) {
	body, _, err := d.store.Get(ctx, d.install+key, 0, storage.End)
	if errors.Is(err, storage.ErrNotFound) {
		return nil, fs.ErrNotExist
	}
	return body, err
}
