package database

import (
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/lb"
)

// The firewall's events, polled from each gateway's ring
// (gateway.Manager.pollEvents) and kept for lb.EventRetention: the fewer
// of so many days and so many rows. A cursor per gateway says how far its
// ring was read; the ring's start time tells a restarted gateway, whose
// seq starts again from 1.

const wafEventTables = `CREATE TABLE IF NOT EXISTS waf_events (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	gateway TEXT NOT NULL,
	-- The gateway's ring: when it started (unix ns) and the event's seq in it
	started INTEGER NOT NULL,
	seq INTEGER NOT NULL,
	-- Unix ms
	at INTEGER NOT NULL,
	request_id TEXT NOT NULL,
	-- NULL when the gateway named no route Docktrine knows the form of;
	-- not a foreign key: events outlive their route
	route_id INTEGER,
	-- The route's environment when the event was stored
	environment_id INTEGER,
	client TEXT NOT NULL,
	method TEXT NOT NULL,
	host TEXT NOT NULL,
	path TEXT NOT NULL,
	rule_id INTEGER NOT NULL,
	message TEXT NOT NULL,
	severity TEXT NOT NULL,
	variable TEXT NOT NULL,
	value TEXT NOT NULL,
	-- lb.ActionBlocked, ActionWouldBlock or ActionLogged
	action TEXT NOT NULL,
	-- pass or refuse: the body was over the limit
	over_limit TEXT NOT NULL,
	-- The evidence, NULL when unknown (lb.WAFEvent)
	status INTEGER,
	client_ok INTEGER,
	credentials BOOLEAN,
	UNIQUE (gateway, started, seq)
);
CREATE INDEX IF NOT EXISTS waf_events_at ON waf_events (at);
CREATE INDEX IF NOT EXISTS waf_events_route ON waf_events (route_id, at);
CREATE INDEX IF NOT EXISTS waf_events_rule ON waf_events (rule_id, at);
CREATE INDEX IF NOT EXISTS waf_events_client ON waf_events (client, at);
CREATE TABLE IF NOT EXISTS waf_event_cursors (
	gateway TEXT PRIMARY KEY,
	started INTEGER NOT NULL,
	seq INTEGER NOT NULL
)`

// WAFEvent is a stored event.
type WAFEvent struct {
	ID        int64     `json:"id"`
	Gateway   string    `json:"gateway"`
	Time      time.Time `json:"time"`
	RequestID string    `json:"request_id"`
	// Null when the gateway named no route Docktrine knows
	RouteID *int64 `json:"route_id"`
	// The route's environment when the event was stored
	EnvironmentID *int64 `json:"environment_id,omitempty"`
	Client        string `json:"client"`
	Method        string `json:"method"`
	Host          string `json:"host"`
	Path          string `json:"path"`
	// 0 for a body over the limit, 429 for a rate limit
	RuleID   int    `json:"rule_id"`
	Message  string `json:"message"`
	Severity string `json:"severity,omitempty"`
	// What matched: the variable ("ARGS:id") and the start of its value
	Variable string `json:"variable,omitempty"`
	Value    string `json:"value,omitempty"`
	// blocked, would_block (logged; block mode would refuse it) or logged
	Action string `json:"action" enums:"blocked,would_block,logged"`
	// pass or refuse: the body was over the limit
	OverLimit string `json:"over_limit,omitempty"`
	// How the request was answered; 0 when the firewall refused it. This and
	// the next two are null when unknown: a rate limit's or a ban's event, or
	// one from a gateway image before they existed
	Status *int `json:"status"`
	// The visitor's requests on this route in the last hour, before this
	// one, that matched nothing and were answered 2xx or 304; at most 1000
	ClientOK *int `json:"client_ok"`
	// The request had a cookie or Authorization, never which
	Credentials *bool `json:"credentials"`
}

// WAFEventCursor is how far a gateway's ring was read.
type WAFEventCursor struct {
	Started time.Time
	Seq     uint64
}

// GetWAFEventCursor returns a gateway's cursor; zero when it was never read.
func (db *DB) GetWAFEventCursor(gateway string) (WAFEventCursor, error) {
	var started int64
	var seq uint64
	err := db.QueryRow(`SELECT started, seq FROM waf_event_cursors WHERE gateway = ?`, gateway).Scan(&started, &seq)
	if err == sql.ErrNoRows {
		return WAFEventCursor{}, nil
	} else if err != nil {
		return WAFEventCursor{}, err
	}
	return WAFEventCursor{time.Unix(0, started).UTC(), seq}, nil
}

// AddWAFEvents stores events read from a gateway's ring and moves its
// cursor, together. An event already stored is skipped. envOf gives the
// environment of the routes that have one.
func (db *DB) AddWAFEvents(gateway string, cur WAFEventCursor, events []lb.WAFEvent, envOf map[int64]int64) (int, error) {
	tx, err := db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(`INSERT OR IGNORE INTO waf_events (gateway, started, seq, at, request_id, route_id,
		environment_id, client, method, host, path, rule_id, message, severity, variable, value, action, over_limit,
		status, client_ok, credentials)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return 0, err
	}
	defer stmt.Close()
	added := 0
	for _, e := range events {
		var route, env *int64
		if id, err := strconv.ParseInt(e.Route, 10, 64); err == nil {
			route = &id
			if v, ok := envOf[id]; ok {
				env = &v
			}
		}
		res, err := stmt.Exec(gateway, cur.Started.UnixNano(), e.Seq, e.Time.UnixMilli(), e.RequestID, route, env,
			e.Client, e.Method, e.Host, e.Path, e.RuleID, e.Message, e.Severity, e.Variable, e.Value,
			e.Action(), e.OverLimit, e.Status, e.ClientOK, e.Credentials)
		if err != nil {
			return 0, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			added++
		}
	}
	if _, err := tx.Exec(`INSERT INTO waf_event_cursors (gateway, started, seq) VALUES (?, ?, ?)
		ON CONFLICT (gateway) DO UPDATE SET started = excluded.started, seq = excluded.seq`,
		gateway, cur.Started.UnixNano(), cur.Seq); err != nil {
		return 0, err
	}
	return added, tx.Commit()
}

// PruneWAFEvents keeps the events of the last days, and at most so many of
// them, the newest. It returns how many it deleted.
func (db *DB) PruneWAFEvents(r lb.EventRetention, now time.Time) (int64, error) {
	r = r.WithDefaults()
	res, err := db.Exec(`DELETE FROM waf_events WHERE at < ?`, now.AddDate(0, 0, -r.Days).UnixMilli())
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	res, err = db.Exec(`DELETE FROM waf_events WHERE id <= (SELECT id FROM waf_events ORDER BY id DESC LIMIT 1 OFFSET ?)`,
		r.Events)
	if err != nil {
		return n, err
	}
	m, _ := res.RowsAffected()
	return n + m, nil
}

// WAFEventFilter narrows a list of events; zero values don't.
type WAFEventFilter struct {
	RouteID       *int64
	EnvironmentID *int64
	RuleID        *int
	// All but this rule's
	NotRule      *int
	Client       string
	Action       string
	Since, Until time.Time
	// Only the events of these routes, when Restrict: what the caller may see
	Restrict bool
	Routes   []int64
}

func (f WAFEventFilter) where() (string, []any) {
	var conds []string
	var args []any
	if f.RouteID != nil {
		conds, args = append(conds, "route_id = ?"), append(args, *f.RouteID)
	}
	if f.EnvironmentID != nil {
		conds, args = append(conds, "environment_id = ?"), append(args, *f.EnvironmentID)
	}
	if f.RuleID != nil {
		conds, args = append(conds, "rule_id = ?"), append(args, *f.RuleID)
	}
	if f.NotRule != nil {
		conds, args = append(conds, "rule_id != ?"), append(args, *f.NotRule)
	}
	if f.Client != "" {
		conds, args = append(conds, "client = ?"), append(args, f.Client)
	}
	if f.Action != "" {
		conds, args = append(conds, "action = ?"), append(args, f.Action)
	}
	if !f.Since.IsZero() {
		conds, args = append(conds, "at >= ?"), append(args, f.Since.UnixMilli())
	}
	if !f.Until.IsZero() {
		conds, args = append(conds, "at < ?"), append(args, f.Until.UnixMilli())
	}
	if f.Restrict {
		if len(f.Routes) == 0 {
			conds = append(conds, "0")
		} else {
			conds = append(conds, "route_id IN (?"+strings.Repeat(", ?", len(f.Routes)-1)+")")
			for _, id := range f.Routes {
				args = append(args, id)
			}
		}
	}
	if len(conds) == 0 {
		return "", nil
	}
	return " WHERE " + strings.Join(conds, " AND "), args
}

const wafEventColumns = `id, gateway, at, request_id, route_id, environment_id, client, method, host, path,
	rule_id, message, severity, variable, value, action, over_limit, status, client_ok, credentials`

// ListWAFEvents returns up to limit events, newest first, older than the
// event beforeID when it isn't 0.
func (db *DB) ListWAFEvents(f WAFEventFilter, beforeID int64, limit int) ([]WAFEvent, error) {
	where, args := f.where()
	if beforeID > 0 {
		if where == "" {
			where = " WHERE id < ?"
		} else {
			where += " AND id < ?"
		}
		args = append(args, beforeID)
	}
	rows, err := db.Query(`SELECT `+wafEventColumns+` FROM waf_events`+where+` ORDER BY id DESC LIMIT ?`,
		append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []WAFEvent{}
	for rows.Next() {
		var e WAFEvent
		var at int64
		if err := rows.Scan(&e.ID, &e.Gateway, &at, &e.RequestID, &e.RouteID, &e.EnvironmentID, &e.Client,
			&e.Method, &e.Host, &e.Path, &e.RuleID, &e.Message, &e.Severity, &e.Variable, &e.Value,
			&e.Action, &e.OverLimit, &e.Status, &e.ClientOK, &e.Credentials); err != nil {
			return nil, err
		}
		e.Time = time.UnixMilli(at).UTC()
		out = append(out, e)
	}
	return out, rows.Err()
}

// What WAF events can be counted by.
const (
	WAFByRule   = "rule"
	WAFByRoute  = "route"
	WAFByClient = "client"
)

// WAFEventCount is the events of one rule, route or client.
type WAFEventCount struct {
	// The rule's ID, the route's ID ("" for none) or the client's address
	Key     string `json:"key"`
	Events  int    `json:"events"`
	Blocked int    `json:"blocked"`
	// Requests: a request that matches several rules counts once
	Requests int       `json:"requests"`
	First    time.Time `json:"first"`
	Last     time.Time `json:"last"`
	// By rule: the rule's message, as the newest event says it
	Message string `json:"message,omitempty"`
}

// CountWAFEvents counts the events by rule, route or client, the most
// first, up to limit groups.
func (db *DB) CountWAFEvents(f WAFEventFilter, by string, limit int) ([]WAFEventCount, error) {
	col := map[string]string{WAFByRule: "rule_id", WAFByRoute: "route_id", WAFByClient: "client"}[by]
	if col == "" {
		return nil, fmt.Errorf("events are counted by rule, route or client, not %q", by)
	}
	where, args := f.where()
	rows, err := db.Query(`WITH g AS (SELECT `+col+` AS k, COUNT(*) AS n, SUM(action = 'blocked') AS blocked,
			COUNT(DISTINCT gateway || ' ' || request_id) AS requests, MIN(at) AS first, MAX(at) AS last,
			MAX(id) AS newest
		FROM waf_events`+where+` GROUP BY `+col+`)
		SELECT COALESCE(CAST(g.k AS TEXT), ''), g.n, g.blocked, g.requests, g.first, g.last, e.message
		FROM g JOIN waf_events e ON e.id = g.newest ORDER BY g.n DESC, g.last DESC LIMIT ?`,
		append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []WAFEventCount{}
	for rows.Next() {
		var c WAFEventCount
		var first, last int64
		if err := rows.Scan(&c.Key, &c.Events, &c.Blocked, &c.Requests, &first, &last, &c.Message); err != nil {
			return nil, err
		}
		if by != WAFByRule {
			c.Message = ""
		}
		c.First, c.Last = time.UnixMilli(first).UTC(), time.UnixMilli(last).UTC()
		out = append(out, c)
	}
	return out, rows.Err()
}

// A request, as events count it: one request can match several rules.
const wafRequest = `gateway || ' ' || request_id`

// WAFBlockedSteps counts the requests blocked in n steps of step from
// since, oldest first.
func (db *DB) WAFBlockedSteps(since time.Time, step time.Duration, n int) ([]int, error) {
	out := make([]int, n)
	ms := step.Milliseconds()
	rows, err := db.Query(`SELECT (at - ?) / ? AS i, COUNT(DISTINCT `+wafRequest+`) FROM waf_events
		WHERE at >= ? AND at < ? AND action = 'blocked' GROUP BY i`,
		since.UnixMilli(), ms, since.UnixMilli(), since.UnixMilli()+ms*int64(n))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var i, c int
		if err := rows.Scan(&i, &c); err != nil {
			return nil, err
		}
		if i >= 0 && i < n {
			out[i] = c
		}
	}
	return out, rows.Err()
}

// WAFClientSpread is a client whose events name several routes.
type WAFClientSpread struct {
	Client string
	Routes int
	// Requests with events, and of those the blocked ones
	Requests int
	Blocked  int
}

// WAFClientsOnRoutes lists the clients whose events since then name at
// least minRoutes routes, the most routes first, up to limit.
func (db *DB) WAFClientsOnRoutes(since time.Time, minRoutes, limit int) ([]WAFClientSpread, error) {
	rows, err := db.Query(`SELECT client, COUNT(DISTINCT route_id), COUNT(DISTINCT `+wafRequest+`),
			COUNT(DISTINCT CASE WHEN action = 'blocked' THEN `+wafRequest+` END)
		FROM waf_events WHERE at >= ? AND route_id IS NOT NULL GROUP BY client
		HAVING COUNT(DISTINCT route_id) >= ? ORDER BY 2 DESC, 3 DESC, client LIMIT ?`,
		since.UnixMilli(), minRoutes, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []WAFClientSpread{}
	for rows.Next() {
		var c WAFClientSpread
		if err := rows.Scan(&c.Client, &c.Routes, &c.Requests, &c.Blocked); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
