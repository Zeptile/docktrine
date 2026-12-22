package database

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/wgnet"
)

// Devices: members of the network that belong to a user (design:
// docs/roadmap/private-network.md#devices). Docktrine only has their
// public key.

// DeviceWarnBefore is how long before a device expires its owner is warned.
const DeviceWarnBefore = 7 * 24 * time.Hour

// TemporaryLease is how long a temporary device (docktrine connect) lasts
// unless its CLI renews it: the CLI renews it every 30 s, and the hub
// removes it once its lease is up, so a CLI that crashed or lost its
// machine leaves nothing behind for long.
const TemporaryLease = 2 * time.Minute

// NetworkDevice is a device with its member.
type NetworkDevice struct {
	wgnet.Member
	OwnerID int64  `json:"owner_id"`
	Owner   string `json:"owner"`
	Name    string `json:"name"`
	// nil: it doesn't expire
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	Temporary bool       `json:"temporary"`
}

// ErrDeviceExists is returned for a second device of a user by one name.
var ErrDeviceExists = errors.New("you already have a device by that name")

const deviceColumns = `d.owner_id, d.username, d.name, d.expires_at, d.temporary`

func scanDevice(row interface{ Scan(...any) error }) (*NetworkDevice, error) {
	var d NetworkDevice
	var expires, rotation, handshake sql.NullTime
	m := &d.Member
	if err := row.Scan(&m.ID, &m.Kind, &m.ServerID, &m.Address, &m.PublicKey, &m.PendingPublicKey, &rotation,
		&m.MTU, &m.Intermittent, &m.Status, &handshake, &m.Endpoint, &m.RxBytes, &m.TxBytes,
		&m.ConfigHash, &m.MovedFrom, &m.RotationError, &m.CreatedAt, &m.UpdatedAt,
		&d.OwnerID, &d.Owner, &d.Name, &expires, &d.Temporary); err != nil {
		return nil, err
	}
	if handshake.Valid {
		t := handshake.Time
		m.LastHandshakeAt = &t
	}
	if expires.Valid {
		t := expires.Time
		d.ExpiresAt = &t
	}
	return &d, nil
}

// Joined as a subquery: users' columns would make the members' ambiguous
const deviceQuery = `SELECT ` + memberColumns + `, ` + deviceColumns + ` FROM network_members
	JOIN (SELECT nd.member_id, nd.owner_id, u.username, nd.name, nd.expires_at, nd.temporary
		FROM network_devices nd JOIN users u ON u.id = nd.owner_id) d ON d.member_id = network_members.id`

// ListNetworkDevices returns the devices of owner, or everyone's with nil,
// by owner and name.
func (db *DB) ListNetworkDevices(owner *int64) ([]NetworkDevice, error) {
	q, args := deviceQuery, []any{}
	if owner != nil {
		q += ` WHERE d.owner_id = ?`
		args = append(args, *owner)
	}
	rows, err := db.Query(q+` ORDER BY d.username, d.name`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []NetworkDevice{}
	for rows.Next() {
		d, err := scanDevice(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *d)
	}
	return out, rows.Err()
}

// GetNetworkDevice returns a device by its member's id, or nil.
func (db *DB) GetNetworkDevice(id int64) (*NetworkDevice, error) {
	d, err := scanDevice(db.QueryRow(deviceQuery+` WHERE network_members.id = ?`, id))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return d, err
}

// deviceExpiry is when a device added or renewed now expires, with the
// network's setting; nil when devices don't expire.
func deviceExpiry(tx *sql.Tx, now time.Time) (*time.Time, error) {
	var days int
	if err := tx.QueryRow(`SELECT device_expiry_days FROM network WHERE id = 1`).Scan(&days); err == sql.ErrNoRows {
		return nil, ErrNoNetwork
	} else if err != nil {
		return nil, err
	}
	if days <= 0 {
		return nil, nil
	}
	t := now.UTC().Add(time.Duration(days) * 24 * time.Hour)
	return &t, nil
}

// AddNetworkDevice stores a device of owner with its public key, at the
// next address from the top of the range (as private services), expiring
// after the network's setting. Devices are intermittent: away isn't down.
func (db *DB) AddNetworkDevice(ownerID int64, name, publicKey string, temporary bool, now time.Time) (*NetworkDevice, error) {
	if err := wgnet.CheckDeviceName(name); err != nil {
		return nil, err
	}
	if err := wgnet.CheckKey(publicKey); err != nil {
		return nil, err
	}
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var cidr string
	if err := tx.QueryRow(`SELECT cidr FROM network WHERE id = 1`).Scan(&cidr); err == sql.ErrNoRows {
		return nil, ErrNoNetwork
	} else if err != nil {
		return nil, err
	}
	prefix, err := wgnet.ParseCIDR(cidr)
	if err != nil {
		return nil, err
	}
	var taken int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM network_devices WHERE owner_id = ? AND name = ?`, ownerID, name).Scan(&taken); err != nil {
		return nil, err
	}
	if taken > 0 {
		return nil, ErrDeviceExists
	}
	given, held, err := networkAddresses(tx)
	if err != nil {
		return nil, err
	}
	addr, err := wgnet.TopAddress(prefix, given, held)
	if err != nil {
		return nil, err
	}
	expires, err := deviceExpiry(tx, now)
	if err != nil {
		return nil, err
	}
	if temporary {
		t := now.UTC().Add(TemporaryLease)
		expires = &t
	}
	now = now.UTC()
	m := &wgnet.Member{Kind: wgnet.KindDevice, PublicKey: publicKey, Intermittent: true}
	res, err := tx.Exec(`INSERT INTO network_members (kind, address, public_key, intermittent, status, created_at, updated_at)
		VALUES (?, ?, ?, 1, ?, ?, ?)`, wgnet.KindDevice, addr.String(), publicKey, wgnet.StatusJoining, now, now)
	if err != nil {
		return nil, memberConflict(err, m, addr)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`INSERT INTO network_devices (member_id, owner_id, name, expires_at, temporary) VALUES (?, ?, ?, ?, ?)`,
		id, ownerID, name, expires, temporary); err != nil {
		if strings.Contains(err.Error(), "FOREIGN KEY") {
			return nil, fmt.Errorf("user %d doesn't exist", ownerID)
		}
		return nil, err
	}
	if err := recordAddress(tx, addr, now); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return db.GetNetworkDevice(id)
}

// RenewNetworkDevice makes a device's key last the network's setting again
// from now, or a temporary device's another TemporaryLease. An expired
// device comes back as it was: same address and key, so the config its
// owner has works again.
func (db *DB) RenewNetworkDevice(id int64, now time.Time) (*NetworkDevice, error) {
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	expires, err := deviceExpiry(tx, now)
	if err != nil {
		return nil, err
	}
	var temporary bool
	if err := tx.QueryRow(`SELECT temporary FROM network_devices WHERE member_id = ?`, id).Scan(&temporary); err == sql.ErrNoRows {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	if temporary {
		t := now.UTC().Add(TemporaryLease)
		expires = &t
	}
	res, err := tx.Exec(`UPDATE network_devices SET expires_at = ? WHERE member_id = ?`, expires, id)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, nil
	}
	// Back from expired: like a member that was away
	if _, err := tx.Exec(`UPDATE network_members SET status = ?, config_hash = NULL, updated_at = ? WHERE id = ? AND status = ?`,
		wgnet.StatusAsleep, now.UTC(), id, wgnet.StatusExpired); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return db.GetNetworkDevice(id)
}

// ExpireNetworkDevices marks the devices whose expiry has passed as
// expired, so the gateway drops their peers, and returns them. Temporary
// devices aren't kept expired: their lease is up, so they're removed
// (RemoveLapsedDevices).
func (db *DB) ExpireNetworkDevices(now time.Time) ([]NetworkDevice, error) {
	devices, err := db.ListNetworkDevices(nil)
	if err != nil {
		return nil, err
	}
	expired := []NetworkDevice{}
	for _, d := range devices {
		if d.Temporary || d.ExpiresAt == nil || d.ExpiresAt.After(now) || d.Status == wgnet.StatusExpired || d.Status == wgnet.StatusLeaving {
			continue
		}
		if _, err := db.Exec(`UPDATE network_members SET status = ?, updated_at = ? WHERE id = ?`,
			wgnet.StatusExpired, now.UTC(), d.ID); err != nil {
			return expired, err
		}
		d.Status = wgnet.StatusExpired
		expired = append(expired, d)
	}
	return expired, nil
}

// RemoveLapsedDevices removes the temporary devices whose lease is up: their
// CLI stopped renewing them (it crashed, or its machine went away), and
// returns them.
func (db *DB) RemoveLapsedDevices(now time.Time) ([]NetworkDevice, error) {
	devices, err := db.ListNetworkDevices(nil)
	if err != nil {
		return nil, err
	}
	removed := []NetworkDevice{}
	for _, d := range devices {
		if !d.Temporary || d.ExpiresAt == nil || d.ExpiresAt.After(now) {
			continue
		}
		if _, err := db.RemoveNetworkMember(d.ID); err != nil {
			return removed, err
		}
		removed = append(removed, d)
	}
	return removed, nil
}

// SetDeviceExpiry sets how long devices' keys last, in days; 0 turns
// expiry off, and the devices that haven't expired then no longer do. A
// new length applies from each device's next renewal.
func (db *DB) SetDeviceExpiry(days int) error {
	if days < 0 || days > 3650 {
		return fmt.Errorf("device expiry %d: 0 (off) to 3650 days", days)
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE network SET device_expiry_days = ?, updated_at = ? WHERE id = 1`, days, time.Now().UTC())
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNoNetwork
	}
	if days == 0 {
		if _, err := tx.Exec(`UPDATE network_devices SET expires_at = NULL WHERE NOT temporary AND member_id IN
			(SELECT id FROM network_members WHERE status != ?)`, wgnet.StatusExpired); err != nil {
			return err
		}
	}
	return tx.Commit()
}
