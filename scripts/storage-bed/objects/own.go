package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"io/fs"
	"strings"

	"github.com/Zeptile/docktrine/internal/storage"
)

// ownStore is Docktrine's own way to keep objects.
type ownStore struct {
	store storage.Store
	// Before every name
	install string
}

func newDisk(path, passphrase string) (store, error) {
	disk, err := storage.NewDisk(path)
	if err != nil {
		return nil, err
	}
	return own(disk, passphrase)
}

func newOutside(address, passphrase string) (store, error) {
	plain, err := newS3(address)
	if err != nil {
		return nil, err
	}
	at := strings.LastIndexByte(plain.base, '/')
	s3, err := storage.NewS3(storage.S3Place{Endpoint: plain.base[:at], Bucket: plain.base[at+1:], Region: plain.region},
		storage.S3Keys{AccessKey: plain.access, SecretKey: plain.secret}, storage.Provides{})
	if err != nil {
		return nil, err
	}
	return own(s3, passphrase)
}

// own encrypts when there is a passphrase. The key is made from it, so put and
// check get the same. That's for tests: real keys are random.
func own(s storage.Store, passphrase string) (store, error) {
	if passphrase == "" {
		return ownStore{store: s}, nil
	}
	const install = "00000000000000000000000000000000"
	key := storage.Key{ID: storage.KeyID{1}, Secret: sha256.Sum256([]byte(passphrase))}
	e, err := storage.NewEncrypted(s, install, storage.Keys{All: map[storage.KeyID]storage.Key{key.ID: key}, Write: key.ID})
	return ownStore{store: e, install: install + "/"}, err
}

func (d ownStore) put(ctx context.Context, key, _ string, size int64, body io.Reader) error {
	return d.store.Put(ctx, d.install+key, size, body)
}

func (d ownStore) get(ctx context.Context, key string) (io.ReadCloser, error) {
	body, _, err := d.store.Get(ctx, d.install+key, 0, storage.End)
	if errors.Is(err, storage.ErrNotFound) {
		return nil, fs.ErrNotExist
	}
	return body, err
}
