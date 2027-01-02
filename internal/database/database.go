package database

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/Zeptile/docktrine/internal/version"
)

type DB struct {
	*sql.DB
}

// DataPath is the directory holding the database and other server state.
func DataPath() string {
	if dataPath := os.Getenv("CONFIG_PATH"); dataPath != "" {
		return dataPath
	}
	return "data"
}

func NewDatabaseConnection() (*DB, error) {
	dataPath := DataPath()

	if err := os.MkdirAll(dataPath, 0755); err != nil {
		return nil, err
	}

	dbPath := filepath.Join(dataPath, "docktrine.db")
	// Transactions take the write lock when they begin. A deferred one that
	// reads before writing gets "database is locked" at once, without waiting
	// out the busy timeout, when another connection writes in between; the
	// audit log lost entries that way during deploys.
	db, err := sql.Open("sqlite3", dbPath+"?_foreign_keys=on&_busy_timeout=5000&_txlock=immediate")
	if err != nil {
		return nil, err
	}

	if err := db.Ping(); err != nil {
		return nil, err
	}

	database := &DB{db}

	// Refuse to run an older release on a database a newer one migrated,
	// before this one's tables and migrations touch it
	warning, err := database.CheckVersion(version.Version, version.IsRelease(),
		os.Getenv("DOCKTRINE_ALLOW_DOWNGRADE") == "true")
	if err != nil {
		db.Close()
		return nil, err
	}
	if warning != "" {
		logger.Warn(warning)
	}

	if err := database.createTables(); err != nil {
		return nil, err
	}

	var count int
	err = database.QueryRow("SELECT COUNT(*) FROM servers").Scan(&count)
	if err != nil {
		return nil, err
	}

	if count == 0 {
		defaultServer := &Server{
			Name:        LocalServerName,
			Host:        "unix://" + LocalDockerSocket,
			Description: "Local Docker daemon",
			IsDefault:   true,
		}
		if err := database.CreateServer(defaultServer); err != nil {
			return nil, err
		}
	}

	var keyCount int
	err = database.QueryRow("SELECT COUNT(*) FROM api_keys").Scan(&keyCount)
	if err != nil {
		return nil, err
	}

	users, err := database.CountUsers()
	if err != nil {
		return nil, err
	}

	// Once there are users they make their own keys, and "invite" on the
	// server lets one back in
	if keyCount == 0 && users == 0 {
		// Not news on a new install; it is when every key was revoked
		var used bool
		if err := database.QueryRow("SELECT EXISTS (SELECT 1 FROM audit_events)").Scan(&used); err != nil {
			return nil, err
		}
		announce := announceKey
		if !used {
			announce = nil
		}
		apiKey, err := database.createAPIKey("Default API key", nil, KeyLimits{}, announce)
		if err != nil {
			return nil, err
		}
		keyPath := filepath.Join(dataPath, "initial-api-key")
		if err := os.WriteFile(keyPath, []byte(apiKey.Key+"\n"), 0600); err != nil {
			return nil, err
		}
		logger.Info("Created default API key, saved to " + keyPath + " (delete the file once you have it)" + expiresNote(apiKey.ExpiresAt))
	}

	return database, nil
}

func (db *DB) createTables() error {
	queries := []string{
		`CREATE TABLE IF NOT EXISTS servers (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			name TEXT UNIQUE NOT NULL,
			host TEXT NOT NULL,
			description TEXT,
			is_default BOOLEAN DEFAULT 0,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)`,
		usersTables,
		secondFactorTables,
		apiKeysTable,
		approvalsTable,
		`CREATE TABLE IF NOT EXISTS docktrine_meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)`,
		accessTables,
		auditTable,
		`CREATE TABLE IF NOT EXISTS apps (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			name TEXT UNIQUE NOT NULL,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE TABLE IF NOT EXISTS environments (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			app_id INTEGER NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
			name TEXT NOT NULL,
			server TEXT NOT NULL,
			is_preview BOOLEAN DEFAULT 0,
			branch TEXT,
			expires_at DATETIME,
			current_deployment_id INTEGER,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(app_id, name)
		)`,
		`CREATE TABLE IF NOT EXISTS deployments (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			environment_id INTEGER NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
			image TEXT,
			spec TEXT NOT NULL,
			status TEXT NOT NULL,
			message TEXT,
			log TEXT DEFAULT '',
			created_by TEXT,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			finished_at DATETIME
		)`,
		`CREATE TABLE IF NOT EXISTS secrets (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			app TEXT NOT NULL,
			environment TEXT NOT NULL,
			key TEXT NOT NULL,
			value BLOB NOT NULL,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(app, environment, key)
		)`,
		`CREATE TABLE IF NOT EXISTS proxy_hosts (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			environment_id INTEGER NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
			domain TEXT UNIQUE NOT NULL,
			npm_id INTEGER NOT NULL
		)`,
		updateChecksTable,
		backupsTable,
		backupsIndex,
		nodeJoinsTable,
		registryTables,
		storageKeyTables,
		storageDestinationTables,
		backupCopyTables,
		storageUseTables,
		samplesTable,
		samplesIndex,
		routeTrafficTable,
		lbTables,
		alertDeliveryTables,
		heartbeatTable,
		wafEventTables,
		banTables,
		wafCandidateTables,
		wafPutAwayTables,
		patchSetsTable,
		localPatchesTable,
		patchRolloutsTable,
		imageScanTables,
		envFindingTables,
		deployHoldTables,
		networkTables,
		privateTables,
		replicasTable,
		managedDatabaseTables,
		managedSnapshotTables,
		managedLinkTables,
		managedMonitoringTables,
		quarantineTables,
		securityTrialTable,
		acceptedContainersTable,
	}

	for _, query := range queries {
		if _, err := db.Exec(query); err != nil {
			return err
		}
	}

	return db.migrate()
}

// migrate adds columns introduced after a table was first created.
func (db *DB) migrate() error {
	columns := []struct{ table, column, definition string }{
		{"servers", "ingress_host", "TEXT"},
		{"servers", "ingress_port", "INTEGER"},
		{"api_keys", "user_id", "INTEGER REFERENCES users(id) ON DELETE CASCADE"},
		// Keys made before these existed don't expire, and work anywhere
		{"api_keys", "expires_at", "DATETIME"},
		{"api_keys", "allowed_addresses", "TEXT NOT NULL DEFAULT '[]'"},
		{"users", "suspended_at", "DATETIME"},
		{"users", "suspended_by", "TEXT"},
		{"users", "suspend_reason", "TEXT"},
		{"environments", "adoption", "TEXT"},
		// Backups in destinations: where an environment's go (JSON, NULL as
		// everyone's), and what a running one has stopped
		{"environments", "backup_places", "TEXT"},
		// Every day at this time (UTC), and since when that is so
		{"environments", "backup_daily_at", "TEXT NOT NULL DEFAULT ''"},
		{"environments", "backup_daily_since", "DATETIME"},
		{"backups", "stopped", "TEXT NOT NULL DEFAULT ''"},
		// Unreleased databases made before step 5 of the load balancer
		{"lb_settings", "npm_http", "TEXT NOT NULL DEFAULT ''"},
		{"lb_settings", "npm_https", "TEXT NOT NULL DEFAULT ''"},
		{"lb_settings", "dns_wildcards", "TEXT NOT NULL DEFAULT '[]'"},
		{"lb_settings", "app_ports", "TEXT NOT NULL DEFAULT ''"},
		{"node_joins", "network", "BOOLEAN NOT NULL DEFAULT 0"},
		{"network_members", "rotation_error", "TEXT"},
		// Devices on the private network: how long their keys last
		{"network", "device_expiry_days", "INTEGER NOT NULL DEFAULT 90"},
		// Replicas (load balancer phase 4)
		{"environments", "replicas", "INTEGER NOT NULL DEFAULT 1"},
		{"environments", "placement", "TEXT"},
		{"environments", "candidates", "TEXT"},
		// Load balancing changed since the last deploy
		{"environments", "balancing", "TEXT"},
		// Security profiles: Docker's settings for the environments an
		// upgrade finds; new ones say theirs (UpsertEnvironment)
		{"environments", "security", `TEXT NOT NULL DEFAULT '{"profile":"docker"}'`},
		{"replicas", "extra", "BOOLEAN NOT NULL DEFAULT 0"},
		{"servers", "labels", "TEXT NOT NULL DEFAULT '{}'"},
		// Isolation: off for the nodes an upgrade finds, on for new ones
		// (CreateServer)
		{"servers", "isolated", "BOOLEAN NOT NULL DEFAULT 0"},
		// Its own ports closed to containers: turned on node by node, and
		// for new ones once they've joined
		{"servers", "ports_closed", "BOOLEAN NOT NULL DEFAULT 0"},
		// The least security profile: none for the nodes an upgrade finds
		// (CreateServer)
		{"servers", "minimum_profile", "TEXT NOT NULL DEFAULT 'docker'"},
		// What a deployment gives its containers beyond the stricter
		// profiles, by profile; empty when it isn't known (minimum.go)
		{"deployments", "beyond", "TEXT NOT NULL DEFAULT ''"},
		// What a stack's deployment gives each service (runchecks.go);
		// empty when it isn't known
		{"deployments", "gives", "TEXT NOT NULL DEFAULT ''"},
		// The permissions that existed when a custom role was last saved,
		// separated by spaces; empty when an older release saved it
		{"roles", "known_permissions", "TEXT NOT NULL DEFAULT ''"},
		// The firewall: routes follow the default, which stays
		// off on an install that had the load balancer before it
		{"lb_routes", "firewall", "TEXT"},
		{"lb_settings", "firewall", `TEXT NOT NULL DEFAULT '{"mode":"off"}'`},
		// How long its events are kept
		{"lb_settings", "firewall_events", `TEXT NOT NULL DEFAULT '{}'`},
		// The evidence on events: null when it isn't known, as on those
		// stored before
		{"waf_events", "status", "INTEGER"},
		{"waf_events", "client_ok", "INTEGER"},
		{"waf_events", "credentials", "BOOLEAN"},
		// Proxies in front of the gateway: none, as before
		{"lb_settings", "trusted_proxies", "TEXT NOT NULL DEFAULT '[]'"},
		// Bans: off, as before
		{"lb_settings", "bans", "TEXT NOT NULL DEFAULT '{}'"},
		// Sessions from before this confirm before their first sensitive
		// action
		{"sessions", "confirmed_at", "DATETIME"},
		// Keys from before this don't wait for approval
		{"api_keys", "unattended", "BOOLEAN NOT NULL DEFAULT 1"},
		// Things that happened once, among the alerts
		{"alerts", "event", "BOOLEAN NOT NULL DEFAULT 0"},
		// Managed databases: their names' routes, and the connection
		// strings of linked apps, which go with the link
		{"managed_database_instances", "node_port", "INTEGER NOT NULL DEFAULT 0"},
		{"managed_databases", "settings", "TEXT NOT NULL DEFAULT '{}'"},
		{"managed_database_links", "password_at", "DATETIME"},
		{"managed_databases", "epoch", "INTEGER NOT NULL DEFAULT 1"},
		{"managed_database_instances", "restored_to", "DATETIME"},
		{"managed_database_instances", "retired_at", "DATETIME"},
		{"managed_database_instances", "state", "TEXT NOT NULL DEFAULT ''"},
		{"managed_database_instances", "message", "TEXT NOT NULL DEFAULT ''"},
		{"managed_database_instances", "lag_bytes", "INTEGER NOT NULL DEFAULT 0"},
		{"managed_database_instances", "lag_seconds", "REAL NOT NULL DEFAULT 0"},
		{"managed_database_instances", "lag_at", "DATETIME"},
		{"managed_database_instances", "streamed_at", "DATETIME"},
		{"managed_database_instances", "held_bytes", "INTEGER NOT NULL DEFAULT 0"},
		{"managed_database_instances", "held_limit", "INTEGER NOT NULL DEFAULT 0"},
		{"managed_database_instances", "reads", "BOOLEAN NOT NULL DEFAULT 0"},
		{"managed_database_instances", "applied", "TEXT NOT NULL DEFAULT ''"},
		{"managed_database_instances", "fence", "TEXT NOT NULL DEFAULT ''"},
		{"managed_database_links", "replicas_key", "TEXT NOT NULL DEFAULT ''"},
		{"managed_database_operations", "secret", "BLOB"},
		{"managed_database_targets", "settings", "TEXT NOT NULL DEFAULT ''"},
		{"managed_database_targets", "credentials", "BLOB"},
		{"managed_database_targets", "confirmed_at", "DATETIME"},
		{"lb_routes", "managed_database_id", "INTEGER REFERENCES managed_databases(id) ON DELETE CASCADE"},
		{"secrets", "managed_by", "INTEGER REFERENCES managed_database_links(id) ON DELETE CASCADE"},
	}

	for _, col := range columns {
		var count int
		err := db.QueryRow(
			`SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ?`,
			col.table, col.column).Scan(&count)
		if err != nil {
			return err
		}
		if count > 0 {
			continue
		}
		if _, err := db.Exec(fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s",
			col.table, col.column, col.definition)); err != nil {
			return err
		}
	}

	// Every environment runs as at least one replica, on its node
	if _, err := db.Exec(migrateReplicas); err != nil {
		return fmt.Errorf("giving environments their replica: %w", err)
	}

	if err := db.migrateAPIKeys(); err != nil {
		return err
	}
	return db.setupAccess()
}
