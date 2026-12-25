package database

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// ImportParams are where an import copies from, and what came of it. Never a
// password: the API returns them.
type ImportParams struct {
	// An app's own server, by its service if it's a stack
	App         string `json:"app,omitempty"`
	Environment string `json:"environment,omitempty"`
	Service     string `json:"service,omitempty"`
	// Or a server's host and port
	Address string `json:"address,omitempty"`
	// The database there, and the one it becomes here
	Source   string `json:"source"`
	Database string `json:"database"`

	// Once it's copied: the moment that the copy is of, what is in it, and
	// whether the source was written to meanwhile
	Version string     `json:"version,omitempty"`
	Moment  *time.Time `json:"moment,omitempty"`
	Tables  int        `json:"tables,omitempty"`
	Rows    int64      `json:"rows,omitempty"`
	Written bool       `json:"written,omitempty"`
}

// From says in a few words where it's from.
func (p *ImportParams) From() string {
	if p.Address != "" {
		return p.Address + "/" + p.Source
	}
	return p.App + "/" + p.Environment
}

// BeginManagedImport starts copying a database into a server. The secret is
// how to sign in to its source, encrypted. It's gone once that's finished.
func (db *DB) BeginManagedImport(databaseID int64, p ImportParams, secret []byte, by string) (*ManagedOperation, error) {
	op, err := db.BeginManagedOperation(databaseID, OperationImport, ManagedRunning, []string{ManagedRunning}, OperationParams{Import: &p}, by)
	if err != nil || secret == nil {
		return op, err
	}
	_, err = db.Exec(`UPDATE managed_database_operations SET secret = ? WHERE id = ?`, secret, op.ID)
	if err != nil {
		err = errors.Join(err, db.FinishManagedOperation(op, OperationFailed, "it couldn't be saved", ManagedRunning))
	}
	return op, err
}

// ManagedOperationSecret is what BeginManagedImport was given, or nil.
func (db *DB) ManagedOperationSecret(id int64) ([]byte, error) {
	var secret []byte
	err := db.QueryRow(`SELECT secret FROM managed_database_operations WHERE id = ?`, id).Scan(&secret)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return secret, err
}

// SetManagedOperationParams records what an operation found out.
func (db *DB) SetManagedOperationParams(op *ManagedOperation) error {
	data, err := json.Marshal(op.Params)
	if err != nil {
		return err
	}
	_, err = db.Exec(`UPDATE managed_database_operations SET params = ? WHERE id = ?`, string(data), op.ID)
	return err
}

// ManagedImports returns a server's imports that succeeded, by operation.
func (db *DB) ManagedImports(databaseID int64) (map[int64]ManagedOperation, error) {
	list, err := db.queryOperations(`WHERE database_id = ? AND kind = ? AND status = ?`, databaseID, OperationImport, OperationSucceeded)
	if err != nil {
		return nil, err
	}
	all := map[int64]ManagedOperation{}
	for _, op := range list {
		all[op.ID] = op
	}
	return all, nil
}
