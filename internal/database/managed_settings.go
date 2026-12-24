package database

import (
	"database/sql"
	"encoding/json"
)

// ManagedConfig is what a database runs with, that can be changed.
type ManagedConfig struct {
	MemoryMB int     `json:"memory_mb"`
	CPUs     float64 `json:"cpus"`
	// The engine's own that differ from the preset for its memory
	Settings map[string]string `json:"settings"`
}

// Config is what the database runs with now.
func (d *ManagedDatabase) Config() ManagedConfig {
	return ManagedConfig{MemoryMB: d.MemoryMB, CPUs: d.CPUs, Settings: d.Settings}
}

func setManagedConfig(tx *sql.Tx, id int64, c *ManagedConfig) error {
	settings, err := json.Marshal(c.Settings)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`UPDATE managed_databases SET memory_mb = ?, cpus = ?, settings = ? WHERE id = ?`, c.MemoryMB, c.CPUs, string(settings), id)
	return err
}

// ManagedAddress is where a database answers on the private network.
type ManagedAddress struct {
	Database string
	// The primary's node
	Server  string
	Address string
	Port    int
}

// ListManagedAddresses returns those of every database that has one.
func (db *DB) ListManagedAddresses() ([]ManagedAddress, error) {
	rows, err := db.Query(`SELECT d.name, i.server, e.address, e.port FROM managed_database_endpoints e
		JOIN managed_databases d ON d.id = e.database_id
		JOIN managed_database_instances i ON i.database_id = d.id AND i.role = ?
		WHERE e.kind = ? ORDER BY d.name`, RolePrimary, EndpointPrimary)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []ManagedAddress{}
	for rows.Next() {
		var a ManagedAddress
		if err := rows.Scan(&a.Database, &a.Server, &a.Address, &a.Port); err != nil {
			return nil, err
		}
		list = append(list, a)
	}
	return list, rows.Err()
}
