package database

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/Zeptile/docktrine/internal/runchecks"
)

// What the checks of running containers work from: what each deployment gave
// its containers, and the containers Docktrine didn't start that someone
// accepted.

const acceptedContainersTable = `CREATE TABLE IF NOT EXISTS accepted_containers (
	server_id INTEGER NOT NULL REFERENCES servers(id) ON DELETE CASCADE,
	container TEXT NOT NULL,
	image TEXT NOT NULL,
	reaches TEXT NOT NULL,
	reason TEXT NOT NULL,
	accepted_by TEXT NOT NULL,
	accepted_at DATETIME NOT NULL,
	PRIMARY KEY (server_id, container)
)`

// SetDeploymentGives records what a stack's deployment gives each service.
func (db *DB) SetDeploymentGives(id int64, gives map[string]runchecks.Gives) error {
	data, err := json.Marshal(gives)
	if err != nil {
		return err
	}
	_, err = db.Exec(`UPDATE deployments SET gives = ? WHERE id = ?`, string(data), id)
	return err
}

// GetDeploymentGives is what SetDeploymentGives recorded; nil when it
// didn't, as for a deployment from before this.
func (db *DB) GetDeploymentGives(id int64) (map[string]runchecks.Gives, error) {
	var data string
	err := db.QueryRow(`SELECT gives FROM deployments WHERE id = ?`, id).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) || err == nil && data == "" {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var gives map[string]runchecks.Gives
	return gives, json.Unmarshal([]byte(data), &gives)
}

// AcceptContainer replaces what was accepted under that name on the node.
func (db *DB) AcceptContainer(server *Server, a *runchecks.Acceptance) error {
	reaches, err := json.Marshal(a.Reaches)
	if err != nil {
		return err
	}
	_, err = db.Exec(`INSERT OR REPLACE INTO accepted_containers (server_id, container, image, reaches, reason, accepted_by, accepted_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, server.ID, a.Container, a.Image, string(reaches), a.Reason, a.By, a.At)
	return err
}

// UnacceptContainer says whether there was something to withdraw.
func (db *DB) UnacceptContainer(server *Server, container string) (bool, error) {
	res, err := db.Exec(`DELETE FROM accepted_containers WHERE server_id = ? AND container = ?`, server.ID, container)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// AcceptedContainers are a node's, by the container's name.
func (db *DB) AcceptedContainers(server *Server) (map[string]*runchecks.Acceptance, error) {
	rows, err := db.Query(`SELECT container, image, reaches, reason, accepted_by, accepted_at FROM accepted_containers WHERE server_id = ?`, server.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]*runchecks.Acceptance{}
	for rows.Next() {
		var a runchecks.Acceptance
		var reaches string
		var at time.Time
		if err := rows.Scan(&a.Container, &a.Image, &reaches, &a.Reason, &a.By, &at); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(reaches), &a.Reaches); err != nil {
			return nil, err
		}
		a.At = at.UTC()
		out[a.Container] = &a
	}
	return out, rows.Err()
}
