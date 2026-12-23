package database

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Keys are stored as a SHA-256 hash; the key itself is only shown once, when
// it is created. The prefix identifies a key in listings.
const (
	apiKeyPrefix     = "dkt_"
	apiKeyShownChars = 12
)

var (
	ErrAPIKeyNameTaken = errors.New("an API key with this name already exists")
	ErrLastAPIKey      = errors.New("can't revoke the last working API key while nobody can sign in with a password")
	ErrAPIKeyHasOwner  = errors.New("this API key already has an owner; make a new key for someone else")
	ErrKeyOwnerNeeded  = errors.New("people use this Docktrine, so a new API key needs an owner")
)

type APIKey struct {
	ID         int64      `json:"id"`
	Name       string     `json:"name"`
	Prefix     string     `json:"prefix"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
	// Keys act with their owner's role; keys without an owner (made before
	// there were users) act as admin
	UserID *int64 `json:"user_id"`
	Owner  string `json:"owner"`
	// nil: it doesn't expire
	ExpiresAt *time.Time `json:"expires_at"`
	// Addresses and networks (CIDR) it works from; empty: any
	AllowedAddresses []string `json:"allowed_addresses"`
	// Sensitive actions don't wait for the owner's approval: for CI. Always
	// so for a key without an owner, who'd have to give it
	Unattended bool `json:"unattended"`
}

// NewAPIKey is returned on creation only, with the key in clear.
type NewAPIKey struct {
	APIKey
	Key string `json:"key"`
}

func randomToken(prefix string) (string, error) {
	bytes := make([]byte, 32)
	if _, err := rand.Read(bytes); err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(bytes), nil
}

// hashToken is for high-entropy secrets (keys, sessions, invites), which
// don't need a slow hash.
func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func generateAPIKey() (string, error) {
	return randomToken(apiKeyPrefix)
}

func hashAPIKey(key string) string {
	return hashToken(key)
}

func displayPrefix(key string) string {
	if len(key) > apiKeyShownChars {
		return key[:apiKeyShownChars]
	}
	return key
}

const apiKeySelect = `SELECT k.id, k.name, k.prefix, k.created_at, k.last_used_at, k.user_id,
	COALESCE(u.username, ''), k.expires_at, k.allowed_addresses, k.unattended FROM api_keys k LEFT JOIN users u ON u.id = k.user_id`

func scanAPIKey(row interface{ Scan(...any) error }) (*APIKey, error) {
	var k APIKey
	var lastUsed sql.NullTime
	var userID sql.NullInt64
	var expires sql.NullTime
	var allowed string
	if err := row.Scan(&k.ID, &k.Name, &k.Prefix, &k.CreatedAt, &lastUsed, &userID, &k.Owner, &expires, &allowed, &k.Unattended); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(allowed), &k.AllowedAddresses); err != nil {
		return nil, fmt.Errorf("the allowed addresses of API key %d: %w", k.ID, err)
	}
	if expires.Valid {
		k.ExpiresAt = &expires.Time
	}
	if lastUsed.Valid {
		k.LastUsedAt = &lastUsed.Time
	}
	if userID.Valid {
		k.UserID = &userID.Int64
	}
	return &k, nil
}

func (db *DB) GetAPIKey(id int64) (*APIKey, error) {
	k, err := scanAPIKey(db.QueryRow(apiKeySelect+` WHERE k.id = ?`, id))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return k, err
}

// AuthenticateAPIKey returns the key matching a presented secret, or nil.
// It only looks the key up: middleware.CheckKey also applies its expiry,
// its addresses and its owner's suspension, and is what requests go through.
func (db *DB) AuthenticateAPIKey(key string) (*APIKey, error) {
	k, err := scanAPIKey(db.QueryRow(apiKeySelect+` WHERE k.key_hash = ?`, hashAPIKey(key)))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return k, err
}

// ListAPIKeys returns every key, or only a user's keys when userID is set.
func (db *DB) ListAPIKeys(userID *int64) ([]APIKey, error) {
	query, args := apiKeySelect, []any{}
	if userID != nil {
		query += ` WHERE k.user_id = ?`
		args = append(args, *userID)
	}
	rows, err := db.Query(query+` ORDER BY k.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	keys := []APIKey{}
	for rows.Next() {
		k, err := scanAPIKey(rows)
		if err != nil {
			return nil, err
		}
		keys = append(keys, *k)
	}
	return keys, rows.Err()
}

// CreateAPIKey makes a key for a user, or an admin key without an owner
// when userID is nil. It lasts the default lifetime.
func (db *DB) CreateAPIKey(name string, userID *int64) (*NewAPIKey, error) {
	return db.CreateLimitedAPIKey(name, userID, KeyLimits{})
}

// CreateLimitedAPIKey is CreateAPIKey with limits of the key's own.
func (db *DB) CreateLimitedAPIKey(name string, userID *int64, limits KeyLimits) (*NewAPIKey, error) {
	return db.createAPIKey(name, userID, limits, announceKey)
}

// CreateKeyOnServer makes a key from the server's command line, for the
// user with this username. Without one it's an admin key without an owner,
// which can only be made while there are no users: ErrKeyOwnerNeeded. An
// unattended key doesn't wait for its owner's approval.
func (db *DB) CreateKeyOnServer(name, owner string, unattended bool) (*NewAPIKey, error) {
	if strings.TrimSpace(owner) == "" {
		if n, err := db.CountUsers(); err != nil {
			return nil, err
		} else if n > 0 {
			return nil, ErrKeyOwnerNeeded
		}
		return db.CreateAPIKey(name, nil)
	}
	u, err := keyOwner(db, owner)
	if err != nil {
		return nil, err
	}
	return db.createAPIKey(name, &u.ID, KeyLimits{Unattended: &unattended}, announceServerKey)
}

// keyOwner is the user to give a key to. A suspended one's keys are refused.
func keyOwner(q interface {
	QueryRow(string, ...any) *sql.Row
}, username string) (*User, error) {
	username = strings.ToLower(strings.TrimSpace(username))
	u, err := scanUser(q.QueryRow(`SELECT `+userColumns+` FROM users WHERE username = ?`, username))
	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("no user is called %q", username)
	}
	if err != nil {
		return nil, err
	}
	if u.SuspendedAt != nil {
		return nil, fmt.Errorf("%s is suspended, so the key wouldn't work", u.Username)
	}
	return u, nil
}

// createAPIKey makes a key; announce, unless nil, records the event.
func (db *DB) createAPIKey(name string, userID *int64, limits KeyLimits, announce func(tx *sql.Tx, name string, userID *int64) error) (*NewAPIKey, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, fmt.Errorf("name is required")
	}
	key, err := generateAPIKey()
	if err != nil {
		return nil, err
	}
	allowed := []string{}
	if limits.AllowedAddresses != nil {
		if allowed, err = ParseAllowedAddresses(*limits.AllowedAddresses); err != nil {
			return nil, err
		}
	}
	allowedJSON, err := json.Marshal(allowed)
	if err != nil {
		return nil, err
	}

	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	days := limits.ExpiresInDays
	if days == nil {
		d, err := keyExpiryDays(tx)
		if err != nil {
			return nil, err
		}
		days = &d
	}
	expires, err := keyExpiry(*days, time.Now())
	if err != nil {
		return nil, err
	}
	unattended := userID == nil || limits.Unattended != nil && *limits.Unattended
	result, err := tx.Exec(`
		INSERT INTO api_keys (name, key_hash, prefix, user_id, expires_at, allowed_addresses, unattended) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		name, hashAPIKey(key), displayPrefix(key), userID, expires, string(allowedJSON), unattended)
	if isUniqueViolation(err, "api_keys.name") {
		return nil, ErrAPIKeyNameTaken
	}
	if err != nil {
		return nil, err
	}

	id, err := result.LastInsertId()
	if err != nil {
		return nil, err
	}
	if announce != nil {
		if err := announce(tx, name, userID); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	created, err := db.GetAPIKey(id)
	if err != nil {
		return nil, err
	}
	return &NewAPIKey{APIKey: *created, Key: key}, nil
}

// RevokeAPIKey deletes a key. While nobody can sign in with a password it
// refuses to delete the last one that works, so the API can't lock everyone
// out. Returns false if no key has this ID.
func (db *DB) RevokeAPIKey(id int64) (bool, error) {
	tx, err := db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()

	now := time.Now().UTC()
	var working bool
	err = tx.QueryRow(`SELECT expires_at IS NULL OR expires_at > ? FROM api_keys WHERE id = ?`, now, id).Scan(&working)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var others, passwords int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM api_keys WHERE id != ? AND (expires_at IS NULL OR expires_at > ?)`, id, now).Scan(&others); err != nil {
		return false, err
	}
	if err := tx.QueryRow(`SELECT COUNT(*) FROM users WHERE password_hash IS NOT NULL`).Scan(&passwords); err != nil {
		return false, err
	}
	if working && others == 0 && passwords == 0 {
		return false, ErrLastAPIKey
	}
	if _, err := tx.Exec(`DELETE FROM api_keys WHERE id = ?`, id); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// TouchAPIKey records use of a key, at most once a minute to spare the
// database a write on every request.
func (db *DB) TouchAPIKey(id int64) error {
	_, err := db.Exec(`
		UPDATE api_keys SET last_used_at = CURRENT_TIMESTAMP
		WHERE id = ? AND (last_used_at IS NULL OR last_used_at < datetime('now', '-1 minute'))`, id)
	return err
}

func isUniqueViolation(err error, column string) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed: "+column)
}

// migrateAPIKeys moves keys stored in clear (before hashing was introduced)
// to the hashed table layout. Existing keys keep working.
func (db *DB) migrateAPIKeys() error {
	var plaintext int
	err := db.QueryRow(
		`SELECT COUNT(*) FROM pragma_table_info('api_keys') WHERE name = 'key'`).Scan(&plaintext)
	if err != nil || plaintext == 0 {
		return err
	}

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	rows, err := tx.Query(`SELECT id, key, COALESCE(description, ''), created_at, last_used_at FROM api_keys ORDER BY id`)
	if err != nil {
		return err
	}
	type oldKey struct {
		id        int64
		key, name string
		created   time.Time
		lastUsed  sql.NullTime
	}
	var old []oldKey
	for rows.Next() {
		var k oldKey
		if err := rows.Scan(&k.id, &k.key, &k.name, &k.created, &k.lastUsed); err != nil {
			rows.Close()
			return err
		}
		old = append(old, k)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	if _, err := tx.Exec(`ALTER TABLE api_keys RENAME TO api_keys_plaintext`); err != nil {
		return err
	}
	if _, err := tx.Exec(apiKeysTable); err != nil {
		return err
	}

	used := map[string]bool{}
	for _, k := range old {
		// Names became unique; old descriptions may repeat or be empty
		base := k.name
		if base == "" {
			base = "key"
		}
		name := base
		for i := 2; used[name]; i++ {
			name = fmt.Sprintf("%s (%d)", base, i)
		}
		used[name] = true

		var lastUsed any
		if k.lastUsed.Valid {
			lastUsed = k.lastUsed.Time
		}
		if _, err := tx.Exec(`
			INSERT INTO api_keys (id, name, key_hash, prefix, created_at, last_used_at)
			VALUES (?, ?, ?, ?, ?, ?)`,
			k.id, name, hashAPIKey(k.key), displayPrefix(k.key), k.created, lastUsed); err != nil {
			return err
		}
	}

	if _, err := tx.Exec(`DROP TABLE api_keys_plaintext`); err != nil {
		return err
	}
	return tx.Commit()
}

const apiKeysTable = `CREATE TABLE IF NOT EXISTS api_keys (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT UNIQUE NOT NULL,
	key_hash TEXT UNIQUE NOT NULL,
	prefix TEXT NOT NULL,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	last_used_at DATETIME,
	user_id INTEGER REFERENCES users(id) ON DELETE CASCADE,
	-- NULL: it doesn't expire
	expires_at DATETIME,
	-- JSON: addresses and networks; empty: any
	allowed_addresses TEXT NOT NULL DEFAULT '[]',
	-- Doesn't wait for its owner to approve sensitive actions
	unattended BOOLEAN NOT NULL DEFAULT 1
)`
