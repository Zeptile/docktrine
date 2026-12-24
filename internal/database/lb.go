package database

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/Zeptile/docktrine/internal/lb"
)

// The load balancer's tables (docs/roadmap/load-balancer.md, "Data
// model"). Routes and settings have their functions here; certificates,
// instances and config versions get theirs with the steps that use them.
const lbTables = `
CREATE TABLE IF NOT EXISTS lb_routes (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL,
	kind TEXT NOT NULL,
	hostnames TEXT NOT NULL DEFAULT '[]',
	listen_port INTEGER,
	match TEXT NOT NULL DEFAULT '{}',
	backends TEXT NOT NULL DEFAULT '[]',
	tls TEXT NOT NULL,
	options TEXT NOT NULL DEFAULT '{}',
	priority INTEGER NOT NULL DEFAULT 0,
	source TEXT NOT NULL,
	environment_id INTEGER REFERENCES environments(id) ON DELETE CASCADE,
	enabled BOOLEAN NOT NULL DEFAULT 1,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	-- JSON; NULL follows lb_settings.firewall
	firewall TEXT,
	-- Of source database
	managed_database_id INTEGER REFERENCES managed_databases(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS lb_routes_environment ON lb_routes (environment_id);

CREATE TABLE IF NOT EXISTS lb_certificates (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL,
	domains TEXT NOT NULL DEFAULT '[]',
	cert_pem TEXT NOT NULL,
	-- Encrypted like secrets
	key_pem BLOB NOT NULL,
	expires_at DATETIME,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP
);

-- server_id NULL is the gateway Docktrine runs on
CREATE TABLE IF NOT EXISTS lb_instances (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT UNIQUE NOT NULL,
	server_id INTEGER REFERENCES servers(id) ON DELETE CASCADE,
	admin_address TEXT NOT NULL,
	status TEXT NOT NULL DEFAULT 'unknown',
	config_hash TEXT,
	pinned_version TEXT,
	last_seen_at DATETIME
);

-- cause: deploy:<id>, route:<id>, import, revert or safe-mode
CREATE TABLE IF NOT EXISTS lb_config_versions (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	instance_id INTEGER NOT NULL REFERENCES lb_instances(id) ON DELETE CASCADE,
	config_json TEXT NOT NULL,
	hash TEXT NOT NULL,
	cause TEXT NOT NULL,
	accepted BOOLEAN,
	error TEXT,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS lb_config_versions_instance ON lb_config_versions (instance_id, id);

-- One row. dns_token is encrypted like secrets.
CREATE TABLE IF NOT EXISTS lb_settings (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	router TEXT NOT NULL DEFAULT 'npm',
	default_certificate_id INTEGER REFERENCES lb_certificates(id) ON DELETE SET NULL,
	acme_email TEXT NOT NULL DEFAULT '',
	acme_ca TEXT NOT NULL DEFAULT 'production',
	dns_provider TEXT NOT NULL DEFAULT '',
	dns_token BLOB,
	unknown_host TEXT NOT NULL DEFAULT '404',
	http3 BOOLEAN NOT NULL DEFAULT 0,
	nosni_default TEXT NOT NULL DEFAULT 'reject',
	-- NPM behind the load balancer during the migration; '' once it's gone
	npm_http TEXT NOT NULL DEFAULT '',
	npm_https TEXT NOT NULL DEFAULT '',
	-- JSON list of wildcards Caddy gets by DNS-01
	dns_wildcards TEXT NOT NULL DEFAULT '[]',
	-- Gateway ports apps may take for tcp and udp routes: "5432,27000-27100"
	app_ports TEXT NOT NULL DEFAULT '',
	-- JSON: the firewall's default for HTTP routes. Off on a row saved
	-- before it existed; DefaultSettings (detect) on a new install.
	firewall TEXT NOT NULL DEFAULT '{"mode":"off"}',
	-- JSON: how long the firewall's events are kept; {} is the defaults
	firewall_events TEXT NOT NULL DEFAULT '{}',
	-- JSON list of addresses and CIDRs whose X-Forwarded-For counts
	trusted_proxies TEXT NOT NULL DEFAULT '[]',
	-- JSON (lb.BanSettings): when visitors are banned; {} is off
	bans TEXT NOT NULL DEFAULT '{}'
);

-- An alert opens once per kind and subject, updates while it lasts, and
-- resolves by itself; later ones for the same thing are new rows.
CREATE TABLE IF NOT EXISTS alerts (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	kind TEXT NOT NULL,
	subject TEXT NOT NULL,
	severity TEXT NOT NULL,
	message TEXT NOT NULL,
	first_seen DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	last_seen DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	resolved_at DATETIME,
	-- Happened once: resolved from the start
	event BOOLEAN NOT NULL DEFAULT 0
);
CREATE UNIQUE INDEX IF NOT EXISTS alerts_open ON alerts (kind, subject) WHERE resolved_at IS NULL;
`

const lbRouteColumns = `id, name, kind, hostnames, listen_port, match, backends, tls, options,
	priority, source, environment_id, enabled, created_at, updated_at, firewall, managed_database_id`

func scanLBRoute(row interface{ Scan(...any) error }) (*lb.Route, error) {
	var r lb.Route
	var hostnames, match, backends, options string
	var listenPort sql.NullInt64
	var firewall sql.NullString
	err := row.Scan(&r.ID, &r.Name, &r.Kind, &hostnames, &listenPort, &match, &backends, &r.TLS,
		&options, &r.Priority, &r.Source, &r.EnvironmentID, &r.Enabled, &r.CreatedAt, &r.UpdatedAt, &firewall, &r.ManagedDatabaseID)
	if err != nil {
		return nil, err
	}
	if firewall.Valid && firewall.String != "" {
		if err := json.Unmarshal([]byte(firewall.String), &r.Firewall); err != nil {
			return nil, fmt.Errorf("route %d: firewall: %w", r.ID, err)
		}
	}
	r.ListenPort = int(listenPort.Int64)
	for _, f := range []struct {
		data string
		into any
	}{{hostnames, &r.Hostnames}, {match, &r.Match}, {backends, &r.Backends}, {options, &r.Options}} {
		if err := json.Unmarshal([]byte(f.data), f.into); err != nil {
			return nil, fmt.Errorf("route %d: %w", r.ID, err)
		}
	}
	return &r, nil
}

type lbRouteJSON struct {
	hostnames, match, backends, options []byte
	// NULL when the route follows the default
	firewall *string
}

func encodeLBRoute(r *lb.Route) (*lbRouteJSON, error) {
	var j lbRouteJSON
	var err error
	if r.Hostnames == nil {
		r.Hostnames = []string{}
	}
	if r.Backends == nil {
		r.Backends = []lb.Backend{}
	}
	for _, f := range []struct {
		into *[]byte
		v    any
	}{{&j.hostnames, r.Hostnames}, {&j.match, r.Match}, {&j.backends, r.Backends}, {&j.options, r.Options}} {
		if *f.into, err = json.Marshal(f.v); err != nil {
			return nil, err
		}
	}
	if !r.Firewall.IsZero() {
		data, err := json.Marshal(r.Firewall)
		if err != nil {
			return nil, err
		}
		s := string(data)
		j.firewall = &s
	}
	return &j, nil
}

func listLBRoutes(q interface {
	Query(string, ...any) (*sql.Rows, error)
}) ([]lb.Route, error) {
	rows, err := q.Query(`SELECT ` + lbRouteColumns + ` FROM lb_routes ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	routes := []lb.Route{}
	for rows.Next() {
		r, err := scanLBRoute(rows)
		if err != nil {
			return nil, err
		}
		routes = append(routes, *r)
	}
	return routes, rows.Err()
}

// ListLBRoutes returns every route, oldest first.
func (db *DB) ListLBRoutes() ([]lb.Route, error) { return listLBRoutes(db) }

// GetLBRoute returns a route, or nil.
func (db *DB) GetLBRoute(id int64) (*lb.Route, error) {
	r, err := scanLBRoute(db.QueryRow(`SELECT `+lbRouteColumns+` FROM lb_routes WHERE id = ?`, id))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return r, err
}

// SaveLBRoute creates a route (ID 0) or replaces one, after lb.Validate
// (which normalises it) and lb.CheckConflicts against every other route,
// in one transaction so two saves can't both take a hostname. It returns
// the *lb.ConflictError when there's one. The backend deny list needs the
// gateway's addresses and is the caller's to check.
func (db *DB) SaveLBRoute(r *lb.Route) error {
	if err := lb.Validate(r); err != nil {
		return err
	}
	j, err := encodeLBRoute(r)
	if err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	existing, err := listLBRoutes(tx)
	if err != nil {
		return err
	}
	if err := lb.CheckConflicts(*r, existing); err != nil {
		return err
	}
	var listenPort *int
	if r.ListenPort != 0 {
		listenPort = &r.ListenPort
	}
	now := time.Now().UTC()
	if r.ID == 0 {
		res, err := tx.Exec(`INSERT INTO lb_routes (name, kind, hostnames, listen_port, match, backends,
			tls, options, priority, source, environment_id, enabled, created_at, updated_at, firewall)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			r.Name, r.Kind, j.hostnames, listenPort, j.match, j.backends, r.TLS, j.options,
			r.Priority, r.Source, r.EnvironmentID, r.Enabled, now, now, j.firewall)
		if err != nil {
			return err
		}
		if r.ID, err = res.LastInsertId(); err != nil {
			return err
		}
		r.CreatedAt = now
	} else {
		res, err := tx.Exec(`UPDATE lb_routes SET name = ?, kind = ?, hostnames = ?, listen_port = ?,
			match = ?, backends = ?, tls = ?, options = ?, priority = ?, source = ?,
			environment_id = ?, enabled = ?, updated_at = ?, firewall = ? WHERE id = ?`,
			r.Name, r.Kind, j.hostnames, listenPort, j.match, j.backends, r.TLS, j.options,
			r.Priority, r.Source, r.EnvironmentID, r.Enabled, now, j.firewall, r.ID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return fmt.Errorf("route %d doesn't exist", r.ID)
		}
	}
	r.UpdatedAt = now
	return tx.Commit()
}

// DeleteLBRoute deletes a route. System routes can't be deleted.
func (db *DB) DeleteLBRoute(id int64) error {
	res, err := db.Exec(`DELETE FROM lb_routes WHERE id = ? AND source NOT IN (?, ?)`, id, lb.SourceSystem, lb.SourceDatabase)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		r, err := db.GetLBRoute(id)
		if err != nil {
			return err
		}
		if r != nil {
			return fmt.Errorf("route %q is a system route and can't be deleted", r.Name)
		}
		return fmt.Errorf("route %d doesn't exist", id)
	}
	return nil
}

// GetLBSettings returns the load balancer's settings, the defaults when
// none were saved. The DNS token stays encrypted in the table and isn't
// read here (LBDNSToken); DNSTokenSet says whether there's one.
func (db *DB) GetLBSettings() (lb.Settings, error) {
	s := lb.DefaultSettings()
	var wildcards, firewall, events, proxies, bans string
	err := db.QueryRow(`SELECT router, default_certificate_id, acme_email, acme_ca, dns_provider,
		dns_token IS NOT NULL, unknown_host, http3, nosni_default, npm_http, npm_https, dns_wildcards, app_ports,
		firewall, firewall_events, trusted_proxies, bans FROM lb_settings WHERE id = 1`).Scan(
		&s.Router, &s.DefaultCertificateID, &s.ACMEEmail, &s.ACMECA, &s.DNSProvider,
		&s.DNSTokenSet, &s.UnknownHost, &s.HTTP3, &s.NoSNIDefault, &s.NPMHTTP, &s.NPMHTTPS, &wildcards, &s.AppPorts,
		&firewall, &events, &proxies, &bans)
	if err == sql.ErrNoRows {
		return lb.DefaultSettings(), nil
	}
	if err == nil {
		err = json.Unmarshal([]byte(wildcards), &s.DNSWildcards)
		if len(s.DNSWildcards) == 0 {
			s.DNSWildcards = nil
		}
	}
	if err == nil {
		s.Firewall = lb.Firewall{}
		if err = json.Unmarshal([]byte(firewall), &s.Firewall); err == nil && s.Firewall.Mode == "" {
			s.Firewall.Mode = lb.FirewallOff
		}
	}
	if err == nil {
		s.FirewallEvents = lb.EventRetention{}
		err = json.Unmarshal([]byte(events), &s.FirewallEvents)
		s.FirewallEvents = s.FirewallEvents.WithDefaults()
	}
	if err == nil {
		err = json.Unmarshal([]byte(proxies), &s.TrustedProxies)
	}
	if err == nil {
		s.Bans = lb.BanSettings{}
		err = json.Unmarshal([]byte(bans), &s.Bans)
		s.Bans = s.Bans.WithDefaults()
	}
	return s, err
}

// SeedLBSettings saves s only when no settings are saved yet, and reports
// whether it did.
func (db *DB) SeedLBSettings(s lb.Settings) (bool, error) {
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM lb_settings WHERE id = 1`).Scan(&n); err != nil || n > 0 {
		return false, err
	}
	return true, db.SaveLBSettings(s)
}

// SaveLBSettings replaces the settings, all but the DNS token.
func (db *DB) SaveLBSettings(s lb.Settings) error {
	wildcards, err := json.Marshal(append([]string{}, s.DNSWildcards...))
	if err != nil {
		return err
	}
	if s.Firewall.Mode == "" {
		s.Firewall.Mode = lb.FirewallOff
	}
	firewall, err := json.Marshal(s.Firewall)
	if err != nil {
		return err
	}
	events, err := json.Marshal(s.FirewallEvents)
	if err != nil {
		return err
	}
	proxies, err := json.Marshal(append([]string{}, s.TrustedProxies...))
	if err != nil {
		return err
	}
	bans, err := json.Marshal(s.Bans)
	if err != nil {
		return err
	}
	_, err = db.Exec(`INSERT INTO lb_settings (id, router, default_certificate_id, acme_email,
		acme_ca, dns_provider, unknown_host, http3, nosni_default, npm_http, npm_https, dns_wildcards, app_ports,
		firewall, firewall_events, trusted_proxies, bans)
		VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			router = excluded.router,
			default_certificate_id = excluded.default_certificate_id,
			acme_email = excluded.acme_email,
			acme_ca = excluded.acme_ca,
			dns_provider = excluded.dns_provider,
			unknown_host = excluded.unknown_host,
			http3 = excluded.http3,
			nosni_default = excluded.nosni_default,
			npm_http = excluded.npm_http,
			npm_https = excluded.npm_https,
			dns_wildcards = excluded.dns_wildcards,
			app_ports = excluded.app_ports,
			firewall = excluded.firewall,
			firewall_events = excluded.firewall_events,
			trusted_proxies = excluded.trusted_proxies,
			bans = excluded.bans`,
		s.Router, s.DefaultCertificateID, s.ACMEEmail, s.ACMECA, s.DNSProvider,
		s.UnknownHost, s.HTTP3, s.NoSNIDefault, s.NPMHTTP, s.NPMHTTPS, string(wildcards), s.AppPorts,
		string(firewall), string(events), string(proxies), string(bans))
	return err
}

// LBDNSToken returns the DNS provider's token, still encrypted; nil when
// there's none.
func (db *DB) LBDNSToken() ([]byte, error) {
	var token []byte
	err := db.QueryRow(`SELECT dns_token FROM lb_settings WHERE id = 1`).Scan(&token)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return token, err
}

// SetLBDNSToken stores the DNS provider's token, already encrypted; nil
// removes it.
func (db *DB) SetLBDNSToken(encrypted []byte) error {
	if _, err := db.Exec(`INSERT OR IGNORE INTO lb_settings (id) VALUES (1)`); err != nil {
		return err
	}
	var v any
	if encrypted != nil {
		v = encrypted
	}
	_, err := db.Exec(`UPDATE lb_settings SET dns_token = ? WHERE id = 1`, v)
	return err
}

// ListLBEnvironmentRoutes returns the routes an environment's deploys
// generated.
func (db *DB) ListLBEnvironmentRoutes(environmentID int64) ([]lb.Route, error) {
	all, err := db.ListLBRoutes()
	if err != nil {
		return nil, err
	}
	routes := []lb.Route{}
	for _, r := range all {
		if r.Source == lb.SourceGenerated && r.EnvironmentID != nil && *r.EnvironmentID == environmentID {
			routes = append(routes, r)
		}
	}
	return routes, nil
}

// ReplaceLBEnvironmentRoutes swaps an environment's generated routes for
// routes, in one transaction, after validating them and checking them
// against every other route. It returns the routes it replaced, so a
// deploy that fails can put them back.
func (db *DB) ReplaceLBEnvironmentRoutes(environmentID int64, routes []lb.Route) ([]lb.Route, error) {
	for i := range routes {
		if routes[i].Source != lb.SourceGenerated || routes[i].EnvironmentID == nil || *routes[i].EnvironmentID != environmentID {
			return nil, fmt.Errorf("route %q isn't generated by environment %d", routes[i].Name, environmentID)
		}
	}
	return db.replaceLBRoutes(func(r lb.Route) bool {
		return r.Source == lb.SourceGenerated && r.EnvironmentID != nil && *r.EnvironmentID == environmentID
	}, routes, nil)
}

// SetBalancingRoutes saves an environment's changed load balancing (nil
// drops it) and its generated routes as they are with it, in one
// transaction, so neither is ever saved without the other. It returns the
// routes it replaced.
func (db *DB) SetBalancingRoutes(environmentID int64, routes []lb.Route, c *BalancingChange) ([]lb.Route, error) {
	for i := range routes {
		if routes[i].Source != lb.SourceGenerated || routes[i].EnvironmentID == nil || *routes[i].EnvironmentID != environmentID {
			return nil, fmt.Errorf("route %q isn't generated by environment %d", routes[i].Name, environmentID)
		}
	}
	var v any
	if c != nil {
		data, err := json.Marshal(c)
		if err != nil {
			return nil, err
		}
		v = string(data)
	}
	return db.replaceLBRoutes(func(r lb.Route) bool {
		return r.Source == lb.SourceGenerated && r.EnvironmentID != nil && *r.EnvironmentID == environmentID
	}, routes, func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE environments SET balancing = ? WHERE id = ?`, v, environmentID)
		return err
	})
}

// ReplaceLBSystemRoutes makes the system routes exactly routes, as
// Docktrine does at startup, keeping the firewall settings and rate limits each had.
func (db *DB) ReplaceLBSystemRoutes(routes []lb.Route) error {
	for i := range routes {
		if routes[i].Source != lb.SourceSystem {
			return fmt.Errorf("route %q isn't a system route", routes[i].Name)
		}
	}
	current, err := db.ListLBSystemRoutes()
	if err != nil {
		return err
	}
	// Their firewall and rate limits are the admin's to set; they stay
	// with the route's name
	for i := range routes {
		for _, c := range current {
			if c.Name == routes[i].Name && routes[i].Firewall == nil {
				routes[i].Firewall = c.Firewall
			}
			if c.Name == routes[i].Name && routes[i].Options.RateLimits == nil {
				routes[i].Options.RateLimits = c.Options.RateLimits
			}
		}
	}
	if sameRoutes(current, routes) {
		// Left as they are, so updated_at keeps meaning something
		return nil
	}
	_, err = db.replaceLBRoutes(func(r lb.Route) bool { return r.Source == lb.SourceSystem }, routes, nil)
	return err
}

// sameRoutes compares what a route does, not its ID or times.
func sameRoutes(a, b []lb.Route) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		x, y := a[i], b[i]
		x.ID, y.ID = 0, 0
		x.CreatedAt, y.CreatedAt = time.Time{}, time.Time{}
		x.UpdatedAt, y.UpdatedAt = time.Time{}, time.Time{}
		jx, err1 := json.Marshal(x)
		jy, err2 := json.Marshal(y)
		if err1 != nil || err2 != nil || string(jx) != string(jy) {
			return false
		}
	}
	return true
}

// replaceLBRoutes deletes the routes old matches and inserts routes in
// their place, all or nothing. The new routes are validated (and
// normalised in place) and checked against the routes that stay and each
// other. A new route keeps the ID of the old one with its name, and its
// updated_at too when nothing changed, so the rendered config (and what's
// pending) only changes with the routes. A route that already has an ID is
// one this returned before, put back as it was.
func (db *DB) replaceLBRoutes(old func(lb.Route) bool, routes []lb.Route, also func(*sql.Tx) error) ([]lb.Route, error) {
	for i := range routes {
		if err := lb.Validate(&routes[i]); err != nil {
			return nil, fmt.Errorf("route %q: %w", routes[i].Name, err)
		}
	}
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	all, err := listLBRoutes(tx)
	if err != nil {
		return nil, err
	}
	previous, kept := []lb.Route{}, []lb.Route{}
	for _, r := range all {
		if old(r) {
			previous = append(previous, r)
		} else {
			kept = append(kept, r)
		}
	}
	for _, r := range previous {
		if _, err := tx.Exec(`DELETE FROM lb_routes WHERE id = ?`, r.ID); err != nil {
			return nil, err
		}
	}
	now := time.Now().UTC()
	for i := range routes {
		r := &routes[i]
		if r.ID == 0 {
			r.CreatedAt, r.UpdatedAt = now, now
			for _, p := range previous {
				if p.Name == r.Name {
					r.ID, r.CreatedAt = p.ID, p.CreatedAt
					if sameRoutes([]lb.Route{p}, []lb.Route{*r}) {
						r.UpdatedAt = p.UpdatedAt
					}
					break
				}
			}
		}
		if err := lb.CheckConflicts(*r, kept); err != nil {
			return nil, err
		}
		j, err := encodeLBRoute(r)
		if err != nil {
			return nil, err
		}
		var listenPort *int
		if r.ListenPort != 0 {
			listenPort = &r.ListenPort
		}
		var id *int64
		if r.ID != 0 {
			id = &r.ID
		}
		res, err := tx.Exec(`INSERT INTO lb_routes (id, name, kind, hostnames, listen_port, match, backends,
			tls, options, priority, source, environment_id, enabled, created_at, updated_at, firewall, managed_database_id)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			id, r.Name, r.Kind, j.hostnames, listenPort, j.match, j.backends, r.TLS, j.options,
			r.Priority, r.Source, r.EnvironmentID, r.Enabled, r.CreatedAt, r.UpdatedAt, j.firewall, r.ManagedDatabaseID)
		if err != nil {
			return nil, err
		}
		if r.ID, err = res.LastInsertId(); err != nil {
			return nil, err
		}
		kept = append(kept, *r)
	}
	if also != nil {
		if err := also(tx); err != nil {
			return nil, err
		}
	}
	return previous, tx.Commit()
}
