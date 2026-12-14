package database

import (
	"database/sql"
	"errors"
	"time"
)

// A node join is a one-time command that turns a machine into a node: the
// install script runs on it with the join's token, prepares Docker and an
// SSH user, then calls back so Docktrine records the node.

const (
	JoinWaiting = "waiting" // created, the script hasn't called back
	JoinRunning = "joining" // the script called back; Docktrine is connecting
	JoinJoined  = "joined"
	JoinFailed  = "failed" // the last attempt failed; the token still works

	JoinLifetime = time.Hour
	joinPrefix   = "dkj_"
)

var ErrJoinBusy = errors.New("this node is already joining; wait for it to finish")

const nodeJoinsTable = `CREATE TABLE IF NOT EXISTS node_joins (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	token_hash TEXT UNIQUE NOT NULL,
	name TEXT NOT NULL DEFAULT '',
	ingress_port INTEGER NOT NULL,
	address TEXT NOT NULL DEFAULT '',
	base_url TEXT NOT NULL,
	status TEXT NOT NULL,
	server_name TEXT NOT NULL DEFAULT '',
	error TEXT NOT NULL DEFAULT '',
	created_by TEXT NOT NULL DEFAULT '',
	network BOOLEAN NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL,
	expires_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
)`

type NodeJoin struct {
	ID int64 `json:"id"`
	// Name of the node; empty takes the machine's hostname
	Name        string `json:"name"`
	IngressPort int    `json:"ingress_port"`
	// Address the gateway reaches the node at; empty means find out
	Address string `json:"address"`
	BaseURL string `json:"base_url"`
	// Joins over the WireGuard network: no inbound port on the node
	Network    bool      `json:"network"`
	Status     string    `json:"status"`
	ServerName string    `json:"server_name"`
	Error      string    `json:"error"`
	CreatedBy  string    `json:"created_by"`
	CreatedAt  time.Time `json:"created_at"`
	ExpiresAt  time.Time `json:"expires_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// Expired is true once the token no longer works. A joined node's token
// is spent, not expired.
func (j *NodeJoin) Expired() bool {
	return j.Status != JoinJoined && time.Now().After(j.ExpiresAt)
}

const joinColumns = `id, name, ingress_port, address, base_url, network, status, server_name,
	error, created_by, created_at, expires_at, updated_at`

func scanJoin(row interface{ Scan(...any) error }) (*NodeJoin, error) {
	var j NodeJoin
	err := row.Scan(&j.ID, &j.Name, &j.IngressPort, &j.Address, &j.BaseURL, &j.Network, &j.Status,
		&j.ServerName, &j.Error, &j.CreatedBy, &j.CreatedAt, &j.ExpiresAt, &j.UpdatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &j, nil
}

// CreateNodeJoin stores a join and returns its token, which is shown once.
func (db *DB) CreateNodeJoin(j *NodeJoin) (string, error) {
	token, err := randomToken(joinPrefix)
	if err != nil {
		return "", err
	}
	now := time.Now().UTC()
	j.Status = JoinWaiting
	j.CreatedAt = now
	j.UpdatedAt = now
	j.ExpiresAt = now.Add(JoinLifetime)
	res, err := db.Exec(`INSERT INTO node_joins
		(token_hash, name, ingress_port, address, base_url, network, status, created_by, created_at, expires_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		hashToken(token), j.Name, j.IngressPort, j.Address, j.BaseURL, j.Network, j.Status,
		j.CreatedBy, j.CreatedAt, j.ExpiresAt, j.UpdatedAt)
	if err != nil {
		return "", err
	}
	j.ID, _ = res.LastInsertId()
	return token, nil
}

// GetNodeJoinByToken finds the join of a token, expired or not.
func (db *DB) GetNodeJoinByToken(token string) (*NodeJoin, error) {
	return scanJoin(db.QueryRow(`SELECT `+joinColumns+` FROM node_joins WHERE token_hash = ?`, hashToken(token)))
}

func (db *DB) GetNodeJoin(id int64) (*NodeJoin, error) {
	return scanJoin(db.QueryRow(`SELECT `+joinColumns+` FROM node_joins WHERE id = ?`, id))
}

// ListNodeJoins lists joins still waiting, and those that finished in the
// last day.
func (db *DB) ListNodeJoins() ([]NodeJoin, error) {
	rows, err := db.Query(`SELECT `+joinColumns+` FROM node_joins
		WHERE (status != ? AND expires_at > ?) OR updated_at > ?
		ORDER BY created_at DESC`,
		JoinJoined, time.Now().UTC(), time.Now().UTC().Add(-24*time.Hour))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	joins := []NodeJoin{}
	for rows.Next() {
		j, err := scanJoin(rows)
		if err != nil {
			return nil, err
		}
		joins = append(joins, *j)
	}
	return joins, rows.Err()
}

// ClaimNodeJoin marks a join as running so one machine at a time uses the
// token. A join stuck running for 15 minutes (the server restarted
// mid-join) can be claimed again.
func (db *DB) ClaimNodeJoin(id int64) error {
	now := time.Now().UTC()
	res, err := db.Exec(`UPDATE node_joins SET status = ?, error = '', updated_at = ?
		WHERE id = ? AND expires_at > ?
		AND (status IN (?, ?) OR (status = ? AND updated_at < ?))`,
		JoinRunning, now, id, now, JoinWaiting, JoinFailed, JoinRunning, now.Add(-15*time.Minute))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrJoinBusy
	}
	return nil
}

// FinishNodeJoin records how a join ended: joined as serverName, or failed
// with errMsg.
func (db *DB) FinishNodeJoin(id int64, serverName, errMsg string) error {
	status := JoinJoined
	if errMsg != "" {
		status = JoinFailed
	}
	_, err := db.Exec(`UPDATE node_joins SET status = ?, server_name = ?, error = ?, updated_at = ?
		WHERE id = ?`, status, serverName, errMsg, time.Now().UTC(), id)
	return err
}

func (db *DB) DeleteNodeJoin(id int64) error {
	_, err := db.Exec(`DELETE FROM node_joins WHERE id = ?`, id)
	return err
}

// DeleteOldNodeJoins removes joins that ended or expired over a week ago.
func (db *DB) DeleteOldNodeJoins() error {
	_, err := db.Exec(`DELETE FROM node_joins WHERE updated_at < ? AND expires_at < ?`,
		time.Now().UTC().Add(-7*24*time.Hour), time.Now().UTC())
	return err
}
