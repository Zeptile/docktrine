package database

import (
	"encoding/json"
	"slices"
	"time"
)

// Firewall suggestions somebody put away as not their app's (suggest.Route),
// until it's undone. Not a foreign key: a deploy deletes an app's routes and
// adds them again with the same IDs.
const wafPutAwayTables = `CREATE TABLE IF NOT EXISTS waf_put_away (
	route_id INTEGER NOT NULL,
	rule INTEGER NOT NULL,
	-- The suggestion's
	path TEXT NOT NULL,
	-- What it covered then, as JSON: another place brings it back
	places TEXT NOT NULL,
	reason TEXT NOT NULL,
	put_away_by TEXT NOT NULL,
	put_away_at DATETIME NOT NULL,
	PRIMARY KEY (route_id, rule, path)
)`

// WAFPutAway is a suggestion that was put away.
type WAFPutAway struct {
	RouteID int64  `json:"-"`
	Rule    int    `json:"rule"`
	Path    string `json:"path"`
	// The paths it covered then, without their IDs
	Places    []string  `json:"places"`
	Reason    string    `json:"reason"`
	PutAwayBy string    `json:"put_away_by"`
	PutAwayAt time.Time `json:"put_away_at"`
}

// ListWAFPutAway returns what was put away on a route, newest first.
func (db *DB) ListWAFPutAway(routeID int64) ([]WAFPutAway, error) {
	rows, err := db.Query(`SELECT route_id, rule, path, places, reason, put_away_by, put_away_at FROM waf_put_away
		WHERE route_id = ? ORDER BY put_away_at DESC, rule, path`, routeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []WAFPutAway{}
	for rows.Next() {
		var p WAFPutAway
		var places string
		if err := rows.Scan(&p.RouteID, &p.Rule, &p.Path, &places, &p.Reason, &p.PutAwayBy, &p.PutAwayAt); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(places), &p.Places); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// PutAwayWAF puts a suggestion away. One that already was gets the new
// reason, and covers the places of both. What's left of deleted routes goes.
func (db *DB) PutAwayWAF(p *WAFPutAway) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.Query(`SELECT j.value FROM waf_put_away p, json_each(p.places) j WHERE p.route_id = ? AND p.rule = ? AND p.path = ?`,
		p.RouteID, p.Rule, p.Path)
	if err != nil {
		return err
	}
	defer rows.Close()
	places := append([]string{}, p.Places...)
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return err
		}
		places = append(places, s)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	slices.Sort(places)
	p.Places, p.PutAwayAt = slices.Compact(places), p.PutAwayAt.UTC()
	j, err := json.Marshal(p.Places)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT OR REPLACE INTO waf_put_away (route_id, rule, path, places, reason, put_away_by, put_away_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, p.RouteID, p.Rule, p.Path, string(j), p.Reason, p.PutAwayBy, p.PutAwayAt); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM waf_put_away WHERE route_id NOT IN (SELECT id FROM lb_routes)`); err != nil {
		return err
	}
	return tx.Commit()
}

// UndoWAFPutAway shows a suggestion again, reporting whether it was put away.
func (db *DB) UndoWAFPutAway(routeID int64, rule int, path string) (bool, error) {
	res, err := db.Exec(`DELETE FROM waf_put_away WHERE route_id = ? AND rule = ? AND path = ?`, routeID, rule, path)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// WAFCustomers counts the addresses with a session and at least minUse
// ordinary requests that one of these rules refused on a route, or would
// have: a cheap look before all its events are read.
func (db *DB) WAFCustomers(routeID int64, since time.Time, rules []int, minUse int) (int, error) {
	j, err := json.Marshal(rules)
	if err != nil {
		return 0, err
	}
	var n int
	err = db.QueryRow(`SELECT COUNT(DISTINCT client) FROM waf_events WHERE route_id = ? AND at >= ? AND credentials
		AND client_ok >= ? AND action != 'logged' AND rule_id IN (SELECT value FROM json_each(?))`,
		routeID, since.UnixMilli(), minUse, string(j)).Scan(&n)
	return n, err
}

// NewestWAFEvent is the ID of a route's newest event, 0 without any.
func (db *DB) NewestWAFEvent(routeID int64) (int64, error) {
	var id int64
	err := db.QueryRow(`SELECT COALESCE(MAX(id), 0) FROM waf_events WHERE route_id = ?`, routeID).Scan(&id)
	return id, err
}
