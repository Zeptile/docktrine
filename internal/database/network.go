package database

import (
	"database/sql"
	"errors"
	"fmt"
	"net/netip"
	"sort"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/wgnet"
)

// The WireGuard network (phase 2 of the load balancer). No network row:
// the network is off, and nothing else here is used.
const networkTables = `
CREATE TABLE IF NOT EXISTS network (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	cidr TEXT NOT NULL,
	listen_port INTEGER NOT NULL,
	endpoint TEXT NOT NULL,
	mtu INTEGER NOT NULL,
	keepalive INTEGER NOT NULL,
	docktrine_private_key BLOB NOT NULL,
	enabled BOOLEAN NOT NULL DEFAULT 0,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE IF NOT EXISTS network_members (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	kind TEXT NOT NULL,
	server_id INTEGER UNIQUE REFERENCES servers(id) ON DELETE CASCADE,
	address TEXT UNIQUE NOT NULL,
	public_key TEXT UNIQUE NOT NULL,
	pending_public_key TEXT,
	rotation_started_at DATETIME,
	mtu INTEGER,
	intermittent BOOLEAN NOT NULL DEFAULT 0,
	status TEXT NOT NULL,
	last_handshake_at DATETIME,
	endpoint TEXT,
	rx_bytes INTEGER NOT NULL DEFAULT 0,
	tx_bytes INTEGER NOT NULL DEFAULT 0,
	config_hash TEXT,
	moved_from TEXT,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
);
-- A device: a member (kind device) that belongs to a user. Removing either
-- removes both (network_devices_gone), so a user's devices go with them.
CREATE TABLE IF NOT EXISTS network_devices (
	member_id INTEGER PRIMARY KEY REFERENCES network_members(id) ON DELETE CASCADE,
	owner_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	name TEXT NOT NULL,
	-- NULL: it doesn't expire
	expires_at DATETIME,
	-- docktrine connect's, removed when it ends
	temporary BOOLEAN NOT NULL DEFAULT 0,
	UNIQUE (owner_id, name)
);
CREATE TRIGGER IF NOT EXISTS network_devices_gone AFTER DELETE ON network_devices
BEGIN
	DELETE FROM network_members WHERE id = OLD.member_id;
END;
CREATE TABLE IF NOT EXISTS network_addresses (
	address TEXT PRIMARY KEY,
	last_used_at DATETIME NOT NULL
);
-- An address is released when its member goes, however it goes (a server
-- deleted cascades here), so allocation knows how long it's been unused.
CREATE TRIGGER IF NOT EXISTS network_members_release AFTER DELETE ON network_members
BEGIN
	UPDATE network_addresses SET last_used_at = CURRENT_TIMESTAMP WHERE address = OLD.address;
END;
`

// ErrNetworkExists is returned when creating a network that already exists.
var ErrNetworkExists = errors.New("the network already exists")

// ErrNoNetwork is returned when the network is needed but off.
var ErrNoNetwork = errors.New("the network isn't set up")

const networkColumns = `cidr, listen_port, endpoint, mtu, keepalive, device_expiry_days, enabled, created_at, updated_at`

// GetNetwork returns the network, or nil when there's none.
func (db *DB) GetNetwork() (*wgnet.Network, error) {
	var n wgnet.Network
	err := db.QueryRow(`SELECT `+networkColumns+` FROM network WHERE id = 1`).Scan(
		&n.CIDR, &n.ListenPort, &n.Endpoint, &n.MTU, &n.Keepalive, &n.DeviceExpiryDays, &n.Enabled, &n.CreatedAt, &n.UpdatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return &n, err
}

// CreateNetwork stores the network, validated, with Docktrine's own private
// key already encrypted.
func (db *DB) CreateNetwork(n *wgnet.Network, encryptedKey []byte) error {
	if _, err := n.Validate(); err != nil {
		return err
	}
	now := time.Now().UTC()
	res, err := db.Exec(`INSERT INTO network (id, cidr, listen_port, endpoint, mtu, keepalive, docktrine_private_key, enabled, created_at, updated_at)
		VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT(id) DO NOTHING`,
		n.CIDR, n.ListenPort, n.Endpoint, n.MTU, n.Keepalive, encryptedKey, n.Enabled, now, now)
	if err != nil {
		return err
	}
	if added, _ := res.RowsAffected(); added == 0 {
		return ErrNetworkExists
	}
	n.CreatedAt, n.UpdatedAt = now, now
	n.DeviceExpiryDays = wgnet.DefaultDeviceExpiryDays
	return nil
}

// UpdateNetwork saves the network's settings, validated. The CIDR can't
// change once a member or a private service has an address in it.
func (db *DB) UpdateNetwork(n *wgnet.Network) error {
	if _, err := n.Validate(); err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var cidr string
	if err := tx.QueryRow(`SELECT cidr FROM network WHERE id = 1`).Scan(&cidr); err == sql.ErrNoRows {
		return ErrNoNetwork
	} else if err != nil {
		return err
	}
	if cidr != n.CIDR {
		var held int
		if err := tx.QueryRow(`SELECT (SELECT COUNT(*) FROM network_members) + (SELECT COUNT(*) FROM private_services)`).Scan(&held); err != nil {
			return err
		}
		if held > 0 {
			return fmt.Errorf("the network's CIDR can't change while it has members or private services: it would re-address all of them")
		}
	}
	n.UpdatedAt = time.Now().UTC()
	if _, err := tx.Exec(`UPDATE network SET cidr = ?, listen_port = ?, endpoint = ?, mtu = ?, keepalive = ?, enabled = ?, updated_at = ?
		WHERE id = 1`, n.CIDR, n.ListenPort, n.Endpoint, n.MTU, n.Keepalive, n.Enabled, n.UpdatedAt); err != nil {
		return err
	}
	return tx.Commit()
}

// NetworkPrivateKey returns Docktrine's own private key, decrypted.
func (db *DB) NetworkPrivateKey(decrypt func([]byte) (string, error)) (string, error) {
	var key []byte
	err := db.QueryRow(`SELECT docktrine_private_key FROM network WHERE id = 1`).Scan(&key)
	if err == sql.ErrNoRows {
		return "", ErrNoNetwork
	} else if err != nil {
		return "", err
	}
	return decrypt(key)
}

const memberColumns = `id, kind, server_id, address, public_key, COALESCE(pending_public_key, ''), rotation_started_at,
	COALESCE(mtu, 0), intermittent, status, last_handshake_at, COALESCE(endpoint, ''), rx_bytes, tx_bytes,
	COALESCE(config_hash, ''), COALESCE(moved_from, ''), COALESCE(rotation_error, ''), created_at, updated_at`

func scanMember(row interface{ Scan(...any) error }) (*wgnet.Member, error) {
	var m wgnet.Member
	var rotation, handshake sql.NullTime
	if err := row.Scan(&m.ID, &m.Kind, &m.ServerID, &m.Address, &m.PublicKey, &m.PendingPublicKey, &rotation,
		&m.MTU, &m.Intermittent, &m.Status, &handshake, &m.Endpoint, &m.RxBytes, &m.TxBytes,
		&m.ConfigHash, &m.MovedFrom, &m.RotationError, &m.CreatedAt, &m.UpdatedAt); err != nil {
		return nil, err
	}
	if rotation.Valid {
		t := rotation.Time
		m.RotationStartedAt = &t
	}
	if handshake.Valid {
		t := handshake.Time
		m.LastHandshakeAt = &t
	}
	return &m, nil
}

// ListNetworkMembers returns every member, by address.
func (db *DB) ListNetworkMembers() ([]wgnet.Member, error) {
	rows, err := db.Query(`SELECT ` + memberColumns + ` FROM network_members`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	members := []wgnet.Member{}
	for rows.Next() {
		m, err := scanMember(rows)
		if err != nil {
			return nil, err
		}
		members = append(members, *m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Addresses sort as addresses, not text (.16 before .100)
	sortMembers(members)
	return members, nil
}

func sortMembers(members []wgnet.Member) {
	key := func(m wgnet.Member) netip.Addr { a, _ := netip.ParseAddr(m.Address); return a }
	sort.Slice(members, func(i, j int) bool { return key(members[i]).Less(key(members[j])) })
}

// GetNetworkMember returns a member by id, or nil.
func (db *DB) GetNetworkMember(id int64) (*wgnet.Member, error) {
	m, err := scanMember(db.QueryRow(`SELECT `+memberColumns+` FROM network_members WHERE id = ?`, id))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return m, err
}

// GetNetworkMemberByServer returns the member of a node, or nil.
func (db *DB) GetNetworkMemberByServer(serverID int64) (*wgnet.Member, error) {
	m, err := scanMember(db.QueryRow(`SELECT `+memberColumns+` FROM network_members WHERE server_id = ?`, serverID))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return m, err
}

// AddNetworkMember gives m an address and stores it as joining. The gateway
// and Docktrine take their fixed addresses; a node takes the next one (see
// wgnet.NodeAddress). It sets m.ID, m.Address and m.Status.
func (db *DB) AddNetworkMember(m *wgnet.Member) error {
	switch m.Kind {
	case wgnet.KindNode:
		if m.ServerID == nil {
			return fmt.Errorf("a node member needs its server")
		}
	case wgnet.KindGateway, wgnet.KindDocktrine:
		if m.ServerID != nil {
			return fmt.Errorf("the %s isn't a node", m.Kind)
		}
	default:
		return fmt.Errorf("unknown member kind %q", m.Kind)
	}
	if err := wgnet.CheckKey(m.PublicKey); err != nil {
		return err
	}
	if err := wgnet.CheckMemberMTU(m.MTU); err != nil {
		return err
	}

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var cidr string
	if err := tx.QueryRow(`SELECT cidr FROM network WHERE id = 1`).Scan(&cidr); err == sql.ErrNoRows {
		return ErrNoNetwork
	} else if err != nil {
		return err
	}
	prefix, err := wgnet.ParseCIDR(cidr)
	if err != nil {
		return err
	}

	var addr netip.Addr
	if m.Kind == wgnet.KindNode {
		given, held, err := networkAddresses(tx)
		if err != nil {
			return err
		}
		if addr, err = wgnet.NodeAddress(prefix, given, held); err != nil {
			return err
		}
	} else if addr, err = wgnet.ReservedAddress(prefix, m.Kind); err != nil {
		return err
	}

	now := time.Now().UTC()
	var mtu any
	if m.MTU != 0 {
		mtu = m.MTU
	}
	res, err := tx.Exec(`INSERT INTO network_members (kind, server_id, address, public_key, mtu, intermittent, status, moved_from, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		m.Kind, m.ServerID, addr.String(), m.PublicKey, mtu, m.Intermittent, wgnet.StatusJoining, nullString(m.MovedFrom), now, now)
	if err != nil {
		return memberConflict(err, m, addr)
	}
	if err := recordAddress(tx, addr, now); err != nil {
		return err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	m.ID, m.Address, m.Status, m.CreatedAt, m.UpdatedAt = id, addr.String(), wgnet.StatusJoining, now, now
	return nil
}

// networkAddresses reads what allocating an address needs: every one ever
// given out with when it was last used, and the ones held now.
func networkAddresses(tx *sql.Tx) (given map[netip.Addr]time.Time, held map[netip.Addr]bool, err error) {
	given, held = map[netip.Addr]time.Time{}, map[netip.Addr]bool{}
	rows, err := tx.Query(`SELECT address, last_used_at FROM network_addresses`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var a string
		var at time.Time
		if err := rows.Scan(&a, &at); err != nil {
			return nil, nil, err
		}
		if p, err := netip.ParseAddr(a); err == nil {
			given[p] = at
		}
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	inUse, err := tx.Query(`SELECT address FROM network_members UNION SELECT address FROM private_services
		UNION SELECT address FROM managed_database_endpoints`)
	if err != nil {
		return nil, nil, err
	}
	defer inUse.Close()
	for inUse.Next() {
		var a string
		if err := inUse.Scan(&a); err != nil {
			return nil, nil, err
		}
		if p, err := netip.ParseAddr(a); err == nil {
			held[p] = true
		}
	}
	return given, held, inUse.Err()
}

func recordAddress(tx *sql.Tx, addr netip.Addr, now time.Time) error {
	_, err := tx.Exec(`INSERT INTO network_addresses (address, last_used_at) VALUES (?, ?)
		ON CONFLICT(address) DO UPDATE SET last_used_at = excluded.last_used_at`, addr.String(), now)
	return err
}

// memberConflict turns a unique constraint failure into a message.
func memberConflict(err error, m *wgnet.Member, addr netip.Addr) error {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "network_members.address"):
		return fmt.Errorf("the network already has a %s (%s)", m.Kind, addr)
	case strings.Contains(msg, "network_members.server_id"):
		return fmt.Errorf("that node is already on the network")
	case strings.Contains(msg, "network_members.public_key"):
		return fmt.Errorf("another member already has that public key")
	}
	return err
}

// RemoveNetworkMember deletes a member; its address is released, never
// given to the next node while others are free.
func (db *DB) RemoveNetworkMember(id int64) (bool, error) {
	res, err := db.Exec(`DELETE FROM network_members WHERE id = ?`, id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// SetNetworkMemberStatus sets a member's status, e.g. leaving.
func (db *DB) SetNetworkMemberStatus(id int64, status string) error {
	_, err := db.Exec(`UPDATE network_members SET status = ?, updated_at = ? WHERE id = ?`, status, time.Now().UTC(), id)
	return err
}

// MemberSeen is what the gateway's agent reported about a peer.
type MemberSeen struct {
	LastHandshakeAt *time.Time
	Endpoint        string
	RxBytes         int64
	TxBytes         int64
}

// SetNetworkMemberSeen records what the gateway saw of a member (a node or
// Docktrine), and its status from that (wgnet.HandshakeStatus). It returns
// the new status.
func (db *DB) SetNetworkMemberSeen(id int64, seen MemberSeen, now time.Time) (string, error) {
	m, err := db.GetNetworkMember(id)
	if err != nil {
		return "", err
	}
	if m == nil {
		return "", fmt.Errorf("no network member %d", id)
	}
	// A gateway that restarted forgets handshakes: the last one known
	// still tells how long the member has been quiet
	last := m.LastHandshakeAt
	var handshake any
	if seen.LastHandshakeAt != nil && !seen.LastHandshakeAt.IsZero() {
		last = seen.LastHandshakeAt
		handshake = seen.LastHandshakeAt.UTC()
	}
	status := wgnet.HandshakeStatus(m.Status, last, m.Intermittent, now)
	_, err = db.Exec(`UPDATE network_members SET status = ?, last_handshake_at = COALESCE(?, last_handshake_at),
		endpoint = COALESCE(?, endpoint), rx_bytes = ?, tx_bytes = ?, updated_at = ? WHERE id = ?`,
		status, handshake, nullString(seen.Endpoint), seen.RxBytes, seen.TxBytes, now.UTC(), id)
	return status, err
}

// SetNetworkMemberIntermittent marks a member as intermittent (asleep, not
// down, when it's away) or not, and works its status out again from its
// last handshake, so the change shows at once.
func (db *DB) SetNetworkMemberIntermittent(id int64, intermittent bool, now time.Time) (*wgnet.Member, error) {
	m, err := db.GetNetworkMember(id)
	if err != nil || m == nil {
		return m, err
	}
	current := m.Status
	if current == wgnet.StatusAsleep && !intermittent {
		// asleep says nothing about the handshake: start from down
		current = wgnet.StatusDown
	}
	status := wgnet.HandshakeStatus(current, m.LastHandshakeAt, intermittent, now)
	if _, err := db.Exec(`UPDATE network_members SET intermittent = ?, status = ?, updated_at = ? WHERE id = ?`,
		intermittent, status, now.UTC(), id); err != nil {
		return nil, err
	}
	return db.GetNetworkMember(id)
}

// SetNetworkMemberConfigHash records the hash of the config a member applied.
func (db *DB) SetNetworkMemberConfigHash(id int64, hash string) error {
	_, err := db.Exec(`UPDATE network_members SET config_hash = ?, updated_at = ? WHERE id = ?`,
		nullString(hash), time.Now().UTC(), id)
	return err
}

// SetNetworkMemberPublicKey replaces a member's public key. Only for the
// gateway, whose agent Docktrine reaches through the local Docker socket:
// a new key there means its volume was lost, not a stranger.
func (db *DB) SetNetworkMemberPublicKey(id int64, key string) error {
	if err := wgnet.CheckKey(key); err != nil {
		return err
	}
	_, err := db.Exec(`UPDATE network_members SET public_key = ?, config_hash = NULL, updated_at = ? WHERE id = ?`,
		key, time.Now().UTC(), id)
	if err != nil && strings.Contains(err.Error(), "network_members.public_key") {
		return fmt.Errorf("another member already has that public key")
	}
	return err
}

// RequestNetworkMemberRotation asks for a key rotation of a member that
// isn't up: it waits as pending and starts after its next handshake.
func (db *DB) RequestNetworkMemberRotation(id int64, now time.Time) error {
	_, err := db.Exec(`UPDATE network_members SET rotation_started_at = ?, pending_public_key = NULL, rotation_error = NULL,
		updated_at = ? WHERE id = ? AND pending_public_key IS NULL`, now.UTC(), now.UTC(), id)
	return err
}

// StartNetworkMemberSwitch records the member's next key: from now on the
// gateway knows it by that key (wgnet.Member.GatewayKey), until a handshake
// with it commits it or the rotation fails.
func (db *DB) StartNetworkMemberSwitch(id int64, pending string, now time.Time) error {
	if err := wgnet.CheckKey(pending); err != nil {
		return err
	}
	_, err := db.Exec(`UPDATE network_members SET pending_public_key = ?, rotation_started_at = ?, rotation_error = NULL,
		updated_at = ? WHERE id = ?`, pending, now.UTC(), now.UTC(), id)
	return err
}

// CommitNetworkMemberRotation makes the pending key the member's key.
func (db *DB) CommitNetworkMemberRotation(id int64) error {
	_, err := db.Exec(`UPDATE network_members SET public_key = pending_public_key, pending_public_key = NULL,
		rotation_started_at = NULL, rotation_error = NULL, config_hash = NULL, updated_at = ?
		WHERE id = ? AND pending_public_key IS NOT NULL`, time.Now().UTC(), id)
	if err != nil && strings.Contains(err.Error(), "network_members.public_key") {
		return fmt.Errorf("another member already has that public key")
	}
	return err
}

// FailNetworkMemberRotation ends a rotation, pending or switching, keeping
// the old key, with why (empty: cancelled).
func (db *DB) FailNetworkMemberRotation(id int64, reason string) error {
	_, err := db.Exec(`UPDATE network_members SET pending_public_key = NULL, rotation_started_at = NULL,
		rotation_error = ?, updated_at = ? WHERE id = ?`, nullString(reason), time.Now().UTC(), id)
	return err
}

// DeleteNetwork turns the network off: the network, its members, the
// addresses of private services (links stay) and the record of addresses given out (a new network may have another CIDR).
func (db *DB) DeleteNetwork() error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range []string{`DELETE FROM network_members`, `DELETE FROM private_services`, `DELETE FROM network_addresses`, `DELETE FROM network`} {
		if _, err := tx.Exec(q); err != nil {
			return err
		}
	}
	return tx.Commit()
}
