package database

import (
	"database/sql"
	"strconv"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/lb"
)

// The gateway's temporary bans (lb.Ban), one per visitor, kept for
// lb.BanForget after they end so the next is longer. The gateway makes
// them; what someone adds or lifts here waits (pending) until it has it.
// Only gateway.Manager writes these, one change at a time.

const banTables = `CREATE TABLE IF NOT EXISTS bans (
	-- An IPv4 address, or an IPv6 /64
	address TEXT PRIMARY KEY,
	-- Unix ms
	since INTEGER NOT NULL,
	until INTEGER NOT NULL,
	count INTEGER NOT NULL,
	reason TEXT NOT NULL,
	-- Not a foreign key: a ban outlives its route
	route_id INTEGER,
	request_id TEXT NOT NULL,
	manual BOOLEAN NOT NULL,
	-- Who made a manual one
	created_by TEXT NOT NULL DEFAULT '',
	-- The gateway doesn't have this change yet
	pending BOOLEAN NOT NULL DEFAULT 0,
	-- Deleted once the gateway has lifted it
	lifted BOOLEAN NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS bans_until ON bans (until)`

// Ban is a stored ban.
type Ban struct {
	lb.Ban
	CreatedBy string
	Pending   bool
	Lifted    bool
}

// BanFilter picks bans.
type BanFilter struct {
	// Only the ones not over at this time
	ActiveAt time.Time
	// Only the ones the gateway doesn't have yet, lifted ones included
	Pending bool
	// Only an address, or the request ID the visitor was shown
	Query string
	// 0 is no limit
	Limit int
}

func (f BanFilter) where() (string, []any) {
	var conds []string
	var args []any
	if f.Pending {
		conds = append(conds, "pending")
	} else {
		conds = append(conds, "NOT lifted")
	}
	if !f.ActiveAt.IsZero() {
		conds = append(conds, "until > ?")
		args = append(args, f.ActiveAt.UnixMilli())
	}
	if f.Query != "" {
		conds = append(conds, "(address = ? OR request_id = ?)")
		args = append(args, f.Query, f.Query)
	}
	return " WHERE " + strings.Join(conds, " AND "), args
}

// ListBans returns bans, the latest first.
func (db *DB) ListBans(f BanFilter) ([]Ban, error) {
	where, args := f.where()
	q := `SELECT address, since, until, count, reason, route_id, request_id, manual, created_by, pending, lifted
		FROM bans` + where + ` ORDER BY since DESC, address`
	if f.Limit > 0 {
		q += " LIMIT " + strconv.Itoa(f.Limit)
	}
	rows, err := db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Ban{}
	for rows.Next() {
		var b Ban
		var since, until int64
		var route sql.NullInt64
		if err := rows.Scan(&b.Address, &since, &until, &b.Count, &b.Reason, &route, &b.RequestID,
			&b.Manual, &b.CreatedBy, &b.Pending, &b.Lifted); err != nil {
			return nil, err
		}
		b.Since, b.Until = time.UnixMilli(since).UTC(), time.UnixMilli(until).UTC()
		if route.Valid {
			b.Route = strconv.FormatInt(route.Int64, 10)
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// CountBans is how many ListBans has without a limit.
func (db *DB) CountBans(f BanFilter) (int, error) {
	where, args := f.where()
	var n int
	err := db.QueryRow(`SELECT COUNT(*) FROM bans`+where, args...).Scan(&n)
	return n, err
}

const saveBan = `INSERT INTO bans (address, since, until, count, reason, route_id, request_id, manual, created_by, pending)
	VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT (address) DO UPDATE SET since = excluded.since, until = excluded.until, count = excluded.count,
		reason = excluded.reason, route_id = excluded.route_id, request_id = excluded.request_id,
		manual = excluded.manual, pending = excluded.pending, lifted = 0,
		created_by = CASE WHEN excluded.created_by = '' AND excluded.request_id = bans.request_id
			THEN bans.created_by ELSE excluded.created_by END`

func banArgs(b Ban) []any {
	var route *int64
	if id, err := strconv.ParseInt(b.Route, 10, 64); err == nil {
		route = &id
	}
	return []any{b.Address, b.Since.UnixMilli(), b.Until.UnixMilli(), b.Count, b.Reason, route, b.RequestID,
		b.Manual, b.CreatedBy, b.Pending}
}

// AddBan stores a ban someone made, for the gateway to take.
func (db *DB) AddBan(b Ban) error {
	b.Pending = true
	_, err := db.Exec(saveBan, banArgs(b)...)
	return err
}

// SaveGatewayBans stores the bans the gateway has. One with a change that
// it doesn't have yet keeps that.
func (db *DB) SaveGatewayBans(bans []lb.Ban) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(saveBan + ` WHERE NOT bans.pending`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, b := range bans {
		if _, err := stmt.Exec(banArgs(Ban{Ban: b})...); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// LiftBans marks bans as lifted, for the gateway to take: an address's, or
// with "" every one that isn't over at now. It returns how many.
func (db *DB) LiftBans(address string, now time.Time) (int64, error) {
	q, arg := `UPDATE bans SET pending = 1, lifted = 1 WHERE NOT lifted AND until > ?`, []any{now.UnixMilli()}
	if address != "" {
		q += ` AND address = ?`
		arg = append(arg, address)
	}
	res, err := db.Exec(q, arg...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// BanSynced says the gateway has the change to an address's ban: a lifted
// one is gone.
func (db *DB) BanSynced(address string) error {
	if _, err := db.Exec(`DELETE FROM bans WHERE address = ? AND lifted`, address); err != nil {
		return err
	}
	_, err := db.Exec(`UPDATE bans SET pending = 0 WHERE address = ?`, address)
	return err
}

// BansSynced says the gateway has every ban that isn't lifted.
func (db *DB) BansSynced() error {
	_, err := db.Exec(`UPDATE bans SET pending = 0 WHERE pending AND NOT lifted`)
	return err
}

// PruneBans deletes the bans that no longer make the next one longer.
func (db *DB) PruneBans(now time.Time) error {
	_, err := db.Exec(`DELETE FROM bans WHERE until <= ?`, now.Add(-lb.BanForget).UnixMilli())
	return err
}
