package database

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

func openTestDB(t *testing.T) (*DB, string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("CONFIG_PATH", dir)
	db, err := NewDatabaseConnection()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db, dir
}

func TestInitialKeyIsHashed(t *testing.T) {
	db, dir := openTestDB(t)

	data, err := os.ReadFile(filepath.Join(dir, "initial-api-key"))
	if err != nil {
		t.Fatal(err)
	}
	key := strings.TrimSpace(string(data))
	if !strings.HasPrefix(key, apiKeyPrefix) {
		t.Errorf("key %q lacks the %s prefix", key, apiKeyPrefix)
	}

	var stored int
	db.QueryRow(`SELECT COUNT(*) FROM api_keys WHERE key_hash = ? OR prefix = ?`, key, key).Scan(&stored)
	if stored != 0 {
		t.Error("key is stored in clear")
	}

	k, err := db.AuthenticateAPIKey(key)
	if err != nil || k == nil || k.Name != "Default API key" {
		t.Fatalf("authenticate initial key: %+v, %v", k, err)
	}
	if k, _ := db.AuthenticateAPIKey(key + "x"); k != nil {
		t.Error("wrong key authenticated")
	}
}

func TestCreateRenameRevoke(t *testing.T) {
	db, _ := openTestDB(t)

	ci, err := db.CreateAPIKey("ci", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(ci.Key, ci.Prefix) || len(ci.Prefix) != apiKeyShownChars {
		t.Errorf("prefix %q doesn't match key %q", ci.Prefix, ci.Key)
	}
	if _, err := db.CreateAPIKey("ci", nil); !errors.Is(err, ErrAPIKeyNameTaken) {
		t.Errorf("duplicate name: got %v", err)
	}
	if _, err := db.CreateAPIKey("  ", nil); err == nil {
		t.Error("blank name accepted")
	}

	taken, free := "Default API key", "github-actions"
	if _, err := db.UpdateAPIKey(ci.ID, KeyChange{Name: &taken}, "test"); !errors.Is(err, ErrAPIKeyNameTaken) {
		t.Errorf("rename onto taken name: got %v", err)
	}
	if k, err := db.UpdateAPIKey(ci.ID, KeyChange{Name: &free}, "test"); k == nil || err != nil {
		t.Fatalf("rename: %v %v", k, err)
	}
	if k, _ := db.AuthenticateAPIKey(ci.Key); k == nil || k.Name != "github-actions" {
		t.Errorf("renamed key: %+v", k)
	}

	keys, _ := db.ListAPIKeys(nil)
	if len(keys) != 2 {
		t.Fatalf("want 2 keys, got %d", len(keys))
	}
	if ok, err := db.RevokeAPIKey(keys[0].ID); !ok || err != nil {
		t.Fatalf("revoke: %v %v", ok, err)
	}
	if _, err := db.RevokeAPIKey(ci.ID); !errors.Is(err, ErrLastAPIKey) {
		t.Errorf("revoking the last key: got %v", err)
	}
	if ok, _ := db.RevokeAPIKey(9999); ok {
		t.Error("revoked a missing key")
	}
}

func TestTouchIsThrottled(t *testing.T) {
	db, _ := openTestDB(t)
	k, _ := db.CreateAPIKey("laptop", nil)

	if err := db.TouchAPIKey(k.ID); err != nil {
		t.Fatal(err)
	}
	db.Exec(`UPDATE api_keys SET last_used_at = '2000-01-01 00:00:00' WHERE id = ?`, k.ID)
	db.TouchAPIKey(k.ID)
	got, _ := db.AuthenticateAPIKey(k.Key)
	if got.LastUsedAt == nil || got.LastUsedAt.Year() == 2000 {
		t.Errorf("stale last_used_at not refreshed: %v", got.LastUsedAt)
	}

	db.Exec(`UPDATE api_keys SET last_used_at = datetime('now', '-10 seconds') WHERE id = ?`, k.ID)
	before, _ := db.AuthenticateAPIKey(k.Key)
	db.TouchAPIKey(k.ID)
	after, _ := db.AuthenticateAPIKey(k.Key)
	if !after.LastUsedAt.Equal(*before.LastUsedAt) {
		t.Error("recent last_used_at was rewritten")
	}
}

// Databases from before hashing stored keys in clear, in a "key" column.
func TestMigratePlaintextKeys(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CONFIG_PATH", dir)

	raw, err := sql.Open("sqlite3", filepath.Join(dir, "docktrine.db"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = raw.Exec(`
		CREATE TABLE api_keys (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			key TEXT UNIQUE NOT NULL,
			description TEXT,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			last_used_at DATETIME
		);
		INSERT INTO api_keys (key, description, last_used_at) VALUES
			('aaaa1111bbbb2222', 'Default API key', '2026-11-01 10:00:00'),
			('cccc3333dddd4444', 'Default API key', NULL),
			('eeee5555ffff6666', NULL, NULL);`)
	raw.Close()
	if err != nil {
		t.Fatal(err)
	}

	db, err := NewDatabaseConnection()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	for key, name := range map[string]string{
		"aaaa1111bbbb2222": "Default API key",
		"cccc3333dddd4444": "Default API key (2)",
		"eeee5555ffff6666": "key",
	} {
		k, err := db.AuthenticateAPIKey(key)
		if err != nil || k == nil {
			t.Fatalf("old key %s no longer works: %v", key, err)
		}
		if k.Name != name || k.Prefix != displayPrefix(key) {
			t.Errorf("old key %s: name %q prefix %q", key, k.Name, k.Prefix)
		}
	}
	if k, _ := db.AuthenticateAPIKey("aaaa1111bbbb2222"); k.LastUsedAt == nil {
		t.Error("last_used_at lost in migration")
	}

	var leftovers int
	db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name = 'api_keys_plaintext'`).Scan(&leftovers)
	if leftovers != 0 {
		t.Error("plaintext table left behind")
	}
	if _, err := os.Stat(filepath.Join(dir, "initial-api-key")); err == nil {
		t.Error("migration created a new initial key although keys existed")
	}

	// Running again is a no-op
	db.Close()
	db2, err := NewDatabaseConnection()
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	keys, _ := db2.ListAPIKeys(nil)
	if len(keys) != 3 {
		t.Errorf("want 3 keys after reopening, got %d", len(keys))
	}
}

func TestAllowedFrom(t *testing.T) {
	for _, c := range []struct {
		allowed string
		address string
		want    bool
	}{
		{"", "203.0.113.9", true},
		{"", "not an address", true},
		{"203.0.113.9", "203.0.113.9", true},
		{"203.0.113.9", "::ffff:203.0.113.9", true},
		{"203.0.113.9", "203.0.113.90", false},
		{"203.0.113.0/24,2001:db8::/32", "2001:db8:1::1", true},
		{"203.0.113.0/24,2001:db8::/32", "2001:db9::1", false},
		{"203.0.113.0/24", "", false},
		{"0.0.0.0/0", "2001:db8::1", false},
	} {
		k := &APIKey{}
		if c.allowed != "" {
			k.AllowedAddresses = strings.Split(c.allowed, ",")
		}
		if got := k.AllowedFrom(c.address); got != c.want {
			t.Errorf("%q from %q: %v", c.allowed, c.address, got)
		}
	}
	for _, c := range []struct {
		before, after string
		want          bool
	}{
		{"", "203.0.113.9", false}, {"203.0.113.9", "", true},
		{"203.0.113.0/24", "203.0.113.9", false}, {"203.0.113.9", "203.0.113.0/24", true},
		{"203.0.113.0/24", "203.0.113.9,192.0.2.1", true},
	} {
		split := func(s string) []string { return strings.FieldsFunc(s, func(r rune) bool { return r == ',' }) }
		if got := allowsMore(split(c.before), split(c.after)); got != c.want {
			t.Errorf("%q to %q: %v", c.before, c.after, got)
		}
	}
}

// An expired key doesn't count as a way in, and can always go.
func TestRevokeCountsWorkingKeys(t *testing.T) {
	db, _ := openTestDB(t)
	day := 1
	old, err := db.CreateLimitedAPIKey("old", nil, KeyLimits{ExpiresInDays: &day})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE api_keys SET expires_at = ? WHERE id = ?`, time.Now().UTC().Add(-time.Minute), old.ID); err != nil {
		t.Fatal(err)
	}
	keys, _ := db.ListAPIKeys(nil)
	if _, err := db.RevokeAPIKey(keys[0].ID); !errors.Is(err, ErrLastAPIKey) {
		t.Errorf("revoking the last working key: %v", err)
	}
	if ok, err := db.RevokeAPIKey(old.ID); !ok || err != nil {
		t.Errorf("revoking the expired one: %v %v", ok, err)
	}
}

// Keys from before limits existed keep working, without end, from anywhere.
func TestUpgradeLeavesKeysAlone(t *testing.T) {
	db, _ := openTestDB(t)
	for _, q := range []string{`ALTER TABLE api_keys DROP COLUMN expires_at`, `ALTER TABLE api_keys DROP COLUMN allowed_addresses`, `ALTER TABLE api_keys DROP COLUMN unattended`, `DROP TABLE approvals`} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	again, err := NewDatabaseConnection()
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	keys, err := again.ListAPIKeys(nil)
	if err != nil || len(keys) != 1 || keys[0].ExpiresAt != nil || len(keys[0].AllowedAddresses) != 0 || !keys[0].Unattended || !keys[0].AllowedFrom("203.0.113.9") {
		t.Errorf("%+v, %v", keys, err)
	}
}

// Keys from before there were users, in the table of then: they keep
// working without an owner, and can be given one, once.
func TestUpgradedKeysGetOwners(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CONFIG_PATH", dir)
	raw, err := sql.Open("sqlite3", filepath.Join(dir, "docktrine.db"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = raw.Exec(`
		CREATE TABLE api_keys (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			name TEXT UNIQUE NOT NULL,
			key_hash TEXT UNIQUE NOT NULL,
			prefix TEXT NOT NULL,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			last_used_at DATETIME
		);
		INSERT INTO api_keys (name, key_hash, prefix) VALUES ('ci', ?, 'dkt_old1'), ('laptop', ?, 'dkt_old2')`,
		hashAPIKey("dkt_old1"), hashAPIKey("dkt_old2"))
	raw.Close()
	if err != nil {
		t.Fatal(err)
	}
	db, err := NewDatabaseConnection()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { db.Close() }()

	// No users yet: create-key needs no owner
	if _, err := db.CreateKeyOnServer("spare", "", false); err != nil {
		t.Error(err)
	}
	alex, _, err := db.CreateUser("alex", "", []NewGrant{{Role: "deployer", Scope: "app:shop"}}, nil, "test")
	if err != nil {
		t.Fatal(err)
	}
	sam, _, err := db.CreateUser("sam", "", nil, nil, "test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE users SET suspended_at = CURRENT_TIMESTAMP WHERE id = ?`, sam.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateKeyOnServer("more", " ", false); !errors.Is(err, ErrKeyOwnerNeeded) {
		t.Errorf("a key without an owner although there are users: %v", err)
	}
	for _, owner := range []string{"nobody", "sam"} {
		if _, err := db.CreateKeyOnServer("more", owner, false); err == nil {
			t.Errorf("made a key for %s", owner)
		}
	}
	if k, err := db.CreateKeyOnServer("more", "Alex", false); err != nil || k.Owner != "alex" || k.Unattended {
		t.Errorf("%+v %v", k, err)
	}

	ci, err := db.AuthenticateAPIKey("dkt_old1")
	if err != nil || ci == nil || ci.UserID != nil {
		t.Fatalf("upgraded key: %+v %v", ci, err)
	}
	assign := func(owner string) error {
		_, err := db.UpdateAPIKey(ci.ID, KeyChange{Owner: &owner}, "test")
		return err
	}
	for _, owner := range []string{"", "nobody", "sam"} {
		if assign(owner) == nil {
			t.Errorf("gave the key to %q", owner)
		}
	}
	if err := assign("ALEX "); err != nil {
		t.Fatal(err)
	}
	for _, owner := range []string{"alex", "sam"} {
		if err := assign(owner); !errors.Is(err, ErrAPIKeyHasOwner) {
			t.Errorf("gave the key again, to %s: %v", owner, err)
		}
	}

	// Still so after a restart, and the other key is as it was
	db.Close()
	if db, err = NewDatabaseConnection(); err != nil {
		t.Fatal(err)
	}
	if k, _ := db.AuthenticateAPIKey("dkt_old1"); k == nil || k.UserID == nil || *k.UserID != alex.ID || k.Owner != "alex" || k.ExpiresAt != nil {
		t.Errorf("assigned key: %+v", k)
	}
	if k, _ := db.AuthenticateAPIKey("dkt_old2"); k == nil || k.UserID != nil {
		t.Errorf("the other key: %+v", k)
	}

	// With every key revoked and users there, a restart makes no new
	// ownerless one
	if _, err := db.Exec(`DELETE FROM api_keys`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if db, err = NewDatabaseConnection(); err != nil {
		t.Fatal(err)
	}
	if keys, err := db.ListAPIKeys(nil); err != nil || len(keys) != 0 {
		t.Errorf("%+v %v", keys, err)
	}
}
