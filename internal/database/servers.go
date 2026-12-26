package database

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/Zeptile/docktrine/internal/manifest"
)

type Server struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Host        string `json:"host"`
	Description string `json:"description"`
	IsDefault   bool   `json:"is_default"`
	// IngressHost/IngressPort are where the gateway (NPM) forwards traffic
	// for this node, e.g. the gateway end of an SSH tunnel to the node's ingress.
	IngressHost string `json:"ingress_host"`
	IngressPort int    `json:"ingress_port"`
	// Set by admins, for placing replicas: {"zone": "east"}
	Labels map[string]string `json:"labels"`
	// Isolation (docs/roadmap/private-network.md, "Turning isolation on"):
	// apps leave the shared network and only declared links pass. Off on
	// nodes from before it, on for nodes added since.
	Isolated bool `json:"isolated"`
	// Its own ports are closed to containers, but for what apps declare
	// (docs/plans/container-security.md, "Reaching the node itself"). Only
	// on the network, as its agent does it
	PortsClosed bool `json:"ports_closed"`
	// The security profile an app needs host access to go below: docker (no
	// minimum) on nodes from before it, default for nodes added since
	MinimumProfile string    `json:"minimum_profile"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

const serverColumns = `id, name, host, COALESCE(description, ''), is_default,
	COALESCE(ingress_host, ''), COALESCE(ingress_port, 0), labels, isolated, ports_closed, minimum_profile, created_at, updated_at`

func scanServer(row interface{ Scan(...any) error }) (*Server, error) {
	var s Server
	var labels string
	err := row.Scan(&s.ID, &s.Name, &s.Host, &s.Description, &s.IsDefault,
		&s.IngressHost, &s.IngressPort, &labels, &s.Isolated, &s.PortsClosed, &s.MinimumProfile, &s.CreatedAt, &s.UpdatedAt)
	if err != nil {
		return nil, err
	}
	s.Labels = map[string]string{}
	if err := json.Unmarshal([]byte(labels), &s.Labels); err != nil {
		return nil, fmt.Errorf("node %s: reading its labels: %w", s.Name, err)
	}
	return &s, nil
}

func (db *DB) GetServers() ([]Server, error) {
	rows, err := db.Query(`SELECT ` + serverColumns + ` FROM servers`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	servers := []Server{}
	for rows.Next() {
		s, err := scanServer(rows)
		if err != nil {
			return nil, err
		}
		servers = append(servers, *s)
	}
	return servers, nil
}

func (db *DB) GetServerByName(name string) (*Server, error) {
	s, err := scanServer(db.QueryRow(`SELECT `+serverColumns+` FROM servers WHERE name = ?`, name))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return s, err
}

func (db *DB) GetDefaultServer() (*Server, error) {
	s, err := scanServer(db.QueryRow(`SELECT ` + serverColumns + ` FROM servers WHERE is_default = 1`))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return s, err
}

// ResolveServer returns the named server, or the default one when name is empty.
func (db *DB) ResolveServer(name string) (*Server, error) {
	var server *Server
	var err error
	if name != "" {
		server, err = db.GetServerByName(name)
	} else {
		server, err = db.GetDefaultServer()
	}
	if err != nil {
		return nil, err
	}
	if server == nil {
		if name == "" {
			return nil, fmt.Errorf("no default node configured")
		}
		return nil, fmt.Errorf("node %q not found", name)
	}
	return server, nil
}

func (db *DB) CreateServer(server *Server) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if server.IsDefault {
		_, err = tx.Exec(`UPDATE servers SET is_default = 0`)
		if err != nil {
			return err
		}
	} else {
		// Commands that don't name a server use the default one, so the
		// first server becomes it
		var defaults int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM servers WHERE is_default = 1`).Scan(&defaults); err != nil {
			return err
		}
		server.IsDefault = defaults == 0
	}

	result, err := tx.Exec(`
		INSERT INTO servers (name, host, description, is_default, ingress_host, ingress_port, isolated, minimum_profile)
		VALUES (?, ?, ?, ?, ?, ?, 1, ?)`,
		server.Name, server.Host, server.Description, server.IsDefault,
		server.IngressHost, server.IngressPort, manifest.ProfileDefault)
	if err != nil {
		return err
	}

	id, err := result.LastInsertId()
	if err != nil {
		return err
	}
	server.ID = id
	// New nodes start isolated
	server.Isolated = true
	// Its agent closes its ports, once there is one
	server.PortsClosed = false
	server.MinimumProfile = manifest.ProfileDefault

	return tx.Commit()
}

func (db *DB) UpdateServer(server *Server) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if server.IsDefault {
		_, err = tx.Exec(`UPDATE servers SET is_default = 0`)
		if err != nil {
			return err
		}
	}

	_, err = tx.Exec(`
		UPDATE servers SET host = ?, description = ?, is_default = ?,
			ingress_host = ?, ingress_port = ?, updated_at = CURRENT_TIMESTAMP
		WHERE name = ?`,
		server.Host, server.Description, server.IsDefault,
		server.IngressHost, server.IngressPort, server.Name)
	if err != nil {
		return err
	}

	return tx.Commit()
}

// SetServerLabels replaces a node's labels.
func (db *DB) SetServerLabels(name string, labels map[string]string) error {
	if labels == nil {
		labels = map[string]string{}
	}
	data, err := json.Marshal(labels)
	if err != nil {
		return err
	}
	result, err := db.Exec(`UPDATE servers SET labels = ?, updated_at = CURRENT_TIMESTAMP WHERE name = ?`,
		string(data), name)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return fmt.Errorf("node %q not found", name)
	}
	return nil
}

// SetServerIsolated turns a node's isolation on or off.
func (db *DB) SetServerIsolated(name string, on bool) error {
	result, err := db.Exec(`UPDATE servers SET isolated = ?, updated_at = CURRENT_TIMESTAMP WHERE name = ?`, on, name)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return fmt.Errorf("node %q not found", name)
	}
	return nil
}

// SetServerPortsClosed records whether a node's own ports are closed to
// containers. The hub does it (wgnet/hub.Manager.SetNodePorts).
func (db *DB) SetServerPortsClosed(name string, closed bool) error {
	result, err := db.Exec(`UPDATE servers SET ports_closed = ?, updated_at = CURRENT_TIMESTAMP WHERE name = ?`, closed, name)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return fmt.Errorf("node %q not found", name)
	}
	return nil
}

// SetServerMinimum sets the security profile that deploys on a node need
// host access to go below.
func (db *DB) SetServerMinimum(name, profile string) error {
	result, err := db.Exec(`UPDATE servers SET minimum_profile = ?, updated_at = CURRENT_TIMESTAMP WHERE name = ?`, profile, name)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return fmt.Errorf("node %q not found", name)
	}
	return nil
}

func (db *DB) DeleteServer(name string) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// Its usage history goes with it
	if _, err := tx.Exec(`DELETE FROM metric_samples WHERE subject = ?`, name); err != nil {
		return err
	}
	result, err := tx.Exec(`DELETE FROM servers WHERE name = ?`, name)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return fmt.Errorf("node not found")
	}

	// Without the default server, the oldest one left takes over
	if _, err := tx.Exec(`UPDATE servers SET is_default = 1
		WHERE id = (SELECT id FROM servers ORDER BY id LIMIT 1)
		AND NOT EXISTS (SELECT 1 FROM servers WHERE is_default = 1)`); err != nil {
		return err
	}
	return tx.Commit()
}

// LocalServerName and LocalDockerSocket describe the server added on first
// start, for the Docker daemon on the machine Docktrine runs on.
const (
	LocalServerName   = "local"
	LocalDockerSocket = "/var/run/docker.sock"
)

// RemoveUnusableLocalServer removes the server added on first start when
// it can't work: Docktrine runs in a container without the Docker socket
// mounted, as older installers set it up. Or when it isn't wanted: the
// installer mounts the socket for the load balancer only, and sets
// DOCKTRINE_LOCAL_NODE=false. Only while it's still as added (same
// address) and no environment or database runs on it. Reports whether it did.
func (db *DB) RemoveUnusableLocalServer(socket string, unwanted bool) (bool, error) {
	if _, err := os.Stat(socket); !unwanted && (err == nil || !errors.Is(err, os.ErrNotExist)) {
		return false, nil
	}
	s, err := db.GetServerByName(LocalServerName)
	if err != nil || s == nil || s.Host != "unix://"+socket {
		return false, err
	}
	var envs int
	if err := db.QueryRow(`SELECT COUNT(*) FROM environments WHERE server = ?`, LocalServerName).Scan(&envs); err != nil {
		return false, err
	}
	var databases int
	if err := db.QueryRow(`SELECT COUNT(*) FROM managed_database_instances WHERE server = ?`, LocalServerName).Scan(&databases); err != nil {
		return false, err
	}
	if envs > 0 || databases > 0 {
		return false, nil
	}
	return true, db.DeleteServer(LocalServerName)
}
