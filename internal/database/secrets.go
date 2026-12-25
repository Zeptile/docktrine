package database

import "time"

type SecretInfo struct {
	Key       string    `json:"key"`
	UpdatedAt time.Time `json:"updated_at"`
	// The managed database whose connection string it is: it can't be
	// changed or deleted by hand
	Database string `json:"database,omitempty"`
}

// SetSecret stores an already encrypted value. ErrSecretManaged when a
// link to a managed database keeps it.
func (db *DB) SetSecret(app, env, key string, value []byte) error {
	res, err := db.Exec(`
		INSERT INTO secrets (app, environment, key, value) VALUES (?, ?, ?, ?)
		ON CONFLICT(app, environment, key) DO UPDATE SET
			value = excluded.value, updated_at = CURRENT_TIMESTAMP WHERE managed_by IS NULL`,
		app, env, key, value)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n > 0 {
		return err
	}
	return ErrSecretManaged
}

func (db *DB) DeleteSecret(app, env, key string) (bool, error) {
	result, err := db.Exec(`DELETE FROM secrets WHERE app = ? AND environment = ? AND key = ? AND managed_by IS NULL`, app, env, key)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	if err != nil || affected > 0 {
		return affected > 0, err
	}
	var managed bool
	if err := db.QueryRow(`SELECT EXISTS (SELECT 1 FROM secrets WHERE app = ? AND environment = ? AND key = ?)`, app, env, key).Scan(&managed); err != nil {
		return false, err
	}
	if managed {
		return false, ErrSecretManaged
	}
	return false, nil
}

// ListSecrets returns secret names only, never values.
func (db *DB) ListSecrets(app, env string) ([]SecretInfo, error) {
	rows, err := db.Query(`
		SELECT s.key, s.updated_at, COALESCE(d.name, '') FROM secrets s
		LEFT JOIN managed_database_links l ON l.id = s.managed_by LEFT JOIN managed_databases d ON d.id = l.database_id
		WHERE s.app = ? AND s.environment = ? ORDER BY s.key`, app, env)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	secrets := []SecretInfo{}
	for rows.Next() {
		var s SecretInfo
		if err := rows.Scan(&s.Key, &s.UpdatedAt, &s.Database); err != nil {
			return nil, err
		}
		secrets = append(secrets, s)
	}
	return secrets, rows.Err()
}

// GetSecretValues returns the encrypted values for the given keys.
func (db *DB) GetSecretValues(app, env string) (map[string][]byte, error) {
	rows, err := db.Query(`SELECT key, value FROM secrets WHERE app = ? AND environment = ?`, app, env)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	values := map[string][]byte{}
	for rows.Next() {
		var key string
		var value []byte
		if err := rows.Scan(&key, &value); err != nil {
			return nil, err
		}
		values[key] = value
	}
	return values, rows.Err()
}
