package database

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"time"

	"github.com/Zeptile/docktrine/internal/links"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/Zeptile/docktrine/internal/wgnet"
)

// Private services and the links to them. What docktrine.yaml says isn't
// copied here: it's read from the environments' current deployments
// (ListLinkEnvironments), so it can't differ from what runs. Nor are node
// ports, which differ by replica (replicas.node_ports).
//
// A provider's links go with it. A consumer is kept by name: a revocation
// has to outlive it, or destroying and deploying it again would undo it.
const privateTables = `
CREATE TABLE IF NOT EXISTS private_services (
	environment_id INTEGER PRIMARY KEY REFERENCES environments(id) ON DELETE CASCADE,
	address TEXT UNIQUE NOT NULL,
	created_at DATETIME NOT NULL
);
CREATE TABLE IF NOT EXISTS private_service_ports (
	environment_id INTEGER NOT NULL REFERENCES private_services(environment_id) ON DELETE CASCADE,
	port INTEGER NOT NULL,
	protocol TEXT NOT NULL,
	-- Where the load balancer listens for it
	gateway_port INTEGER UNIQUE NOT NULL,
	PRIMARY KEY (environment_id, port, protocol)
);
-- As network_members_release
CREATE TRIGGER IF NOT EXISTS private_services_release AFTER DELETE ON private_services
BEGIN
	UPDATE network_addresses SET last_used_at = CURRENT_TIMESTAMP WHERE address = OLD.address;
END;
CREATE TABLE IF NOT EXISTS app_links (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	consumer_app TEXT NOT NULL,
	-- Or preview (every preview), or * (every environment)
	consumer_environment TEXT NOT NULL,
	provider_id INTEGER NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
	-- Revoked, or granted
	revoked BOOLEAN NOT NULL,
	decided_by TEXT NOT NULL DEFAULT '',
	decided_at DATETIME NOT NULL,
	UNIQUE (consumer_app, consumer_environment, provider_id)
);
CREATE INDEX IF NOT EXISTS app_links_provider ON app_links (provider_id);
-- The bridge of an environment's own network on a node, which the agent's
-- rules match its containers by. Kept by deploys; only rows with a replica
-- on the node count
CREATE TABLE IF NOT EXISTS environment_bridges (
	environment_id INTEGER NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
	server TEXT NOT NULL,
	bridge TEXT NOT NULL,
	PRIMARY KEY (environment_id, server)
);
`

// PrivateService is an environment's address on the network and its ports.
type PrivateService struct {
	EnvironmentID int64         `json:"environment_id"`
	App           string        `json:"app"`
	Environment   string        `json:"environment"`
	Address       string        `json:"address"`
	Ports         []PrivatePort `json:"ports"`
}

// PrivatePort is a port of a private service.
type PrivatePort struct {
	Port     int    `json:"port"`
	Protocol string `json:"protocol"`
	// The gateway's, that the address is redirected to
	GatewayPort int `json:"gateway_port"`
}

// SetPrivateService gives an environment its address, once, and each of
// its ports a port on the gateway. Ports it already had keep theirs, and
// ones no longer listed give it up. The address stays until the
// environment is destroyed, even with no services left: consumers have it
// in their host entries. It returns nil for an environment that has none
// and needs none.
func (db *DB) SetPrivateService(envID int64, services []manifest.PrivateService) (*PrivateService, error) {
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	var address string
	err = tx.QueryRow(`SELECT address FROM private_services WHERE environment_id = ?`, envID).Scan(&address)
	if errors.Is(err, sql.ErrNoRows) {
		if len(services) == 0 {
			return nil, nil
		}
		err = addPrivateAddress(tx, envID)
	}
	if err != nil {
		return nil, err
	}
	if err := setPrivatePorts(tx, envID, services); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return db.GetPrivateService(envID)
}

// nextPrivateAddress picks an address for a service or a database.
func nextPrivateAddress(tx *sql.Tx) (addr netip.Addr, err error) {
	var cidr string
	if err := tx.QueryRow(`SELECT cidr FROM network WHERE id = 1`).Scan(&cidr); errors.Is(err, sql.ErrNoRows) {
		return addr, ErrNoNetwork
	} else if err != nil {
		return addr, err
	}
	prefix, err := wgnet.ParseCIDR(cidr)
	if err != nil {
		return addr, err
	}
	given, held, err := networkAddresses(tx)
	if err != nil {
		return addr, err
	}
	return wgnet.TopAddress(prefix, given, held)
}

func addPrivateAddress(tx *sql.Tx, envID int64) error {
	addr, err := nextPrivateAddress(tx)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	if _, err := tx.Exec(`INSERT INTO private_services (environment_id, address, created_at) VALUES (?, ?, ?)`,
		envID, addr.String(), now); err != nil {
		return err
	}
	return recordAddress(tx, addr, now)
}

func setPrivatePorts(tx *sql.Tx, envID int64, services []manifest.PrivateService) error {
	type key struct {
		port  int
		proto string
	}
	wanted := map[key]bool{}
	for _, s := range services {
		wanted[key{s.Port, s.Proto()}] = true
	}
	// Taken: other services', databases', and any public tcp or udp route in
	// the range
	taken := map[int]bool{}
	rows, err := tx.Query(`SELECT environment_id, port, protocol, gateway_port FROM private_service_ports
		UNION ALL SELECT 0, 0, '', gateway_port FROM managed_database_endpoints
		UNION ALL SELECT 0, 0, '', listen_port FROM lb_routes WHERE listen_port BETWEEN ? AND ?`,
		wgnet.FirstServicePort, wgnet.LastServicePort)
	if err != nil {
		return err
	}
	defer rows.Close()
	kept, dropped := map[key]bool{}, []key{}
	for rows.Next() {
		var env int64
		var k key
		var gatewayPort int
		if err := rows.Scan(&env, &k.port, &k.proto, &gatewayPort); err != nil {
			return err
		}
		if env == envID && !wanted[k] {
			dropped = append(dropped, k)
			continue
		}
		if env == envID {
			kept[k] = true
		}
		taken[gatewayPort] = true
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, k := range dropped {
		if _, err := tx.Exec(`DELETE FROM private_service_ports WHERE environment_id = ? AND port = ? AND protocol = ?`,
			envID, k.port, k.proto); err != nil {
			return err
		}
	}
	for _, s := range services {
		k := key{s.Port, s.Proto()}
		if kept[k] {
			continue
		}
		gatewayPort, err := wgnet.ServicePort(taken)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO private_service_ports (environment_id, port, protocol, gateway_port)
			VALUES (?, ?, ?, ?)`, envID, k.port, k.proto, gatewayPort); err != nil {
			return err
		}
		kept[k], taken[gatewayPort] = true, true
	}
	return nil
}

// GetPrivateService returns an environment's address and ports, or nil.
func (db *DB) GetPrivateService(envID int64) (*PrivateService, error) {
	list, err := db.queryPrivateServices(`WHERE s.environment_id = ?`, envID)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	return &list[0], nil
}

// ListPrivateServices returns every address given to an environment, with
// its ports, by app and environment.
func (db *DB) ListPrivateServices() ([]PrivateService, error) {
	return db.queryPrivateServices(``)
}

func (db *DB) queryPrivateServices(where string, args ...any) ([]PrivateService, error) {
	rows, err := db.Query(`SELECT s.environment_id, a.name, e.name, s.address, p.port, p.protocol, p.gateway_port
		FROM private_services s
		JOIN environments e ON e.id = s.environment_id JOIN apps a ON a.id = e.app_id
		LEFT JOIN private_service_ports p ON p.environment_id = s.environment_id `+where+`
		ORDER BY a.name, e.name, p.port, p.protocol`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []PrivateService{}
	for rows.Next() {
		s := PrivateService{Ports: []PrivatePort{}}
		var port, gatewayPort sql.NullInt64
		var proto sql.NullString
		if err := rows.Scan(&s.EnvironmentID, &s.App, &s.Environment, &s.Address, &port, &proto, &gatewayPort); err != nil {
			return nil, err
		}
		if n := len(list); n == 0 || list[n-1].EnvironmentID != s.EnvironmentID {
			list = append(list, s)
		}
		if port.Valid {
			last := &list[len(list)-1]
			last.Ports = append(last.Ports, PrivatePort{Port: int(port.Int64), Protocol: proto.String, GatewayPort: int(gatewayPort.Int64)})
		}
	}
	return list, rows.Err()
}

// SetLink records a live grant or revocation, replacing the one the same
// consumer had. The consumer may cover several environments, like an allow
// entry, and needn't exist yet; the provider must. It sets d.At.
func (db *DB) SetLink(d *links.Decision) error {
	if _, _, err := manifest.ParseAppRef(d.Consumer.String()); err != nil {
		return err
	}
	if d.Consumer == d.Provider {
		return fmt.Errorf("%s is the provider itself", d.Consumer)
	}
	now := time.Now().UTC()
	res, err := db.Exec(`INSERT INTO app_links (consumer_app, consumer_environment, provider_id, revoked, decided_by, decided_at)
		SELECT ?, ?, e.id, ?, ?, ? FROM environments e JOIN apps a ON a.id = e.app_id WHERE a.name = ? AND e.name = ?
		ON CONFLICT (consumer_app, consumer_environment, provider_id) DO UPDATE SET
			revoked = excluded.revoked, decided_by = excluded.decided_by, decided_at = excluded.decided_at`,
		d.Consumer.App, d.Consumer.Environment, d.Revoked, d.By, now, d.Provider.App, d.Provider.Environment)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return fmt.Errorf("no environment %s", d.Provider)
	}
	d.At = now
	return nil
}

// ClearLink takes back a live grant or revocation, leaving the link to
// what the files say. It returns false when there was none.
func (db *DB) ClearLink(consumer, provider links.Ref) (bool, error) {
	res, err := db.Exec(`DELETE FROM app_links WHERE consumer_app = ? AND consumer_environment = ? AND provider_id =
		(SELECT e.id FROM environments e JOIN apps a ON a.id = e.app_id WHERE a.name = ? AND e.name = ?)`,
		consumer.App, consumer.Environment, provider.App, provider.Environment)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// ListLinkDecisions returns every live grant and revocation, also those
// whose consumer doesn't declare the link.
func (db *DB) ListLinkDecisions() ([]links.Decision, error) {
	rows, err := db.Query(`SELECT l.consumer_app, l.consumer_environment, a.name, e.name, l.revoked, l.decided_by, l.decided_at
		FROM app_links l JOIN environments e ON e.id = l.provider_id JOIN apps a ON a.id = e.app_id
		ORDER BY a.name, e.name, l.consumer_app, l.consumer_environment`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []links.Decision{}
	for rows.Next() {
		var d links.Decision
		if err := rows.Scan(&d.Consumer.App, &d.Consumer.Environment, &d.Provider.App, &d.Provider.Environment,
			&d.Revoked, &d.By, &d.At); err != nil {
			return nil, err
		}
		list = append(list, d)
	}
	return list, rows.Err()
}

// ListLinkEnvironments returns every deployed environment with what its
// last successful deploy says about private services: links.Resolve's
// input.
func (db *DB) ListLinkEnvironments() ([]links.Environment, error) {
	rows, err := db.Query(`SELECT a.name, e.name, e.is_preview,
			COALESCE(json_extract(d.spec, '$.private'), '[]'), COALESCE(json_extract(d.spec, '$.uses'), '[]'),
			COALESCE(json_extract(d.spec, '$.host_ports'), '[]')
		FROM environments e JOIN apps a ON a.id = e.app_id JOIN deployments d ON d.id = e.current_deployment_id
		ORDER BY a.name, e.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []links.Environment{}
	for rows.Next() {
		var e links.Environment
		var private, uses, hostPorts string
		if err := rows.Scan(&e.App, &e.Environment, &e.Preview, &private, &uses, &hostPorts); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(private), &e.Private); err != nil {
			return nil, fmt.Errorf("environment %s: reading its private services: %w", e.Ref, err)
		}
		if err := json.Unmarshal([]byte(uses), &e.Uses); err != nil {
			return nil, fmt.Errorf("environment %s: reading what it uses: %w", e.Ref, err)
		}
		if err := json.Unmarshal([]byte(hostPorts), &e.HostPorts); err != nil {
			return nil, fmt.Errorf("environment %s: reading its host ports: %w", e.Ref, err)
		}
		list = append(list, e)
	}
	return list, rows.Err()
}

// ListLinks returns every declared link and whether it's allowed.
func (db *DB) ListLinks() ([]links.Link, error) {
	envs, err := db.ListLinkEnvironments()
	if err != nil {
		return nil, err
	}
	decisions, err := db.ListLinkDecisions()
	if err != nil {
		return nil, err
	}
	return links.Resolve(envs, decisions), nil
}

// dropConsumerGrants forgets the live grants of an environment that was
// destroyed, and once its app is gone, the app's: whoever deploys that
// name next must be allowed again. Revocations stay.
func dropConsumerGrants(tx *sql.Tx, app, env string) error {
	_, err := tx.Exec(`DELETE FROM app_links WHERE NOT revoked AND consumer_app = ?
		AND (consumer_environment = ? OR NOT EXISTS (SELECT 1 FROM apps WHERE name = ?))`, app, env, app)
	return err
}

// GatewayPort is the gateway's port for the service's port, 0 if it has
// none.
func (s *PrivateService) GatewayPort(port int, protocol string) int {
	for _, p := range s.Ports {
		if p.Port == port && p.Protocol == protocol {
			return p.GatewayPort
		}
	}
	return 0
}

// SetEnvironmentBridge records the bridge of an environment's own network
// on a node.
func (db *DB) SetEnvironmentBridge(envID int64, server, bridge string) error {
	_, err := db.Exec(`INSERT INTO environment_bridges (environment_id, server, bridge) VALUES (?, ?, ?)
		ON CONFLICT (environment_id, server) DO UPDATE SET bridge = excluded.bridge`, envID, server, bridge)
	return err
}

// EnvironmentBridge is where an environment runs: a node with a replica of
// it that isn't stopped, and its network's bridge there.
type EnvironmentBridge struct {
	links.Ref
	Server string
	Bridge string
}

// ListEnvironmentBridges returns, by app, environment and node, the bridges
// of environments' own networks where a replica of theirs runs, or is
// about to. Nodes where it has no network of its own yet are left out:
// its containers there can't be told apart from others'.
func (db *DB) ListEnvironmentBridges() ([]EnvironmentBridge, error) {
	rows, err := db.Query(`SELECT a.name, e.name, r.server, b.bridge
		FROM replicas r JOIN environment_bridges b ON b.environment_id = r.environment_id AND b.server = r.server
		JOIN environments e ON e.id = r.environment_id JOIN apps a ON a.id = e.app_id
		WHERE r.state != ?
		ORDER BY a.name, e.name, r.server`, ReplicaStopped)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []EnvironmentBridge{}
	for rows.Next() {
		var b EnvironmentBridge
		if err := rows.Scan(&b.App, &b.Environment, &b.Server, &b.Bridge); err != nil {
			return nil, err
		}
		list = append(list, b)
	}
	return list, rows.Err()
}
