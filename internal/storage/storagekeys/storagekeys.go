// Package storagekeys keeps storage keys in Docktrine's database, encrypted
// with secret.key. It's apart from internal/storage, which also runs where
// there is no database.
package storagekeys

import (
	"encoding/hex"
	"fmt"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/secrets"
	"github.com/Zeptile/docktrine/internal/storage"
)

// Load gives all keys for reading, and the current one, if there is one, for
// writing. A key that doesn't open is an error: leaving it out would only
// show once an object needs it.
func Load(db *database.DB, box *secrets.Box) (storage.Keys, error) {
	keys := storage.Keys{All: map[storage.KeyID]storage.Key{}}
	rows, err := db.StorageKeys()
	if err != nil {
		return keys, err
	}
	for _, row := range rows {
		var key storage.Key
		id, err := hex.DecodeString(row.ID)
		if err != nil || len(id) != len(key.ID) {
			return keys, fmt.Errorf("not the ID of a storage key: %q", row.ID)
		}
		secret, err := box.Decrypt(row.Key)
		if err != nil {
			return keys, fmt.Errorf("storage key %s: %w", row.ID, err)
		}
		if len(secret) != len(key.Secret) {
			return keys, fmt.Errorf("storage key %s has %d bytes", row.ID, len(secret))
		}
		copy(key.ID[:], id)
		copy(key.Secret[:], secret)
		keys.All[key.ID] = key
		if row.State == database.StorageKeyCurrent {
			keys.Write = key.ID
		}
	}
	return keys, nil
}

// Add makes a new key, which waits until db.UseStorageKey.
func Add(db *database.DB, box *secrets.Box) (storage.KeyID, error) {
	key := storage.NewKey()
	encrypted, err := box.Encrypt(string(key.Secret[:]))
	if err != nil {
		return key.ID, err
	}
	return key.ID, db.AddStorageKey(key.ID.String(), encrypted)
}
