package database

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"
)

// Audit outcomes
const (
	AuditOK     = "ok"
	AuditDenied = "denied"
	AuditFailed = "failed"
)

// AuditEvent is one entry of the access audit log. Entries are only ever
// appended (and pruned past the retention period). Each one carries a hash
// over its contents and the previous entry's hash, so editing or deleting
// an entry in the database breaks the chain that VerifyAudit checks.
type AuditEvent struct {
	ID int64     `json:"id"`
	At time.Time `json:"at"`
	// Who: the user, or the ownerless key's name, or the username tried
	ActorID *int64 `json:"actor_id,omitempty"`
	Actor   string `json:"actor"`
	// "session", "key", "mcp", "anonymous" or "system"
	Via       string `json:"via"`
	KeyName   string `json:"key_name,omitempty"`
	IP        string `json:"ip"`
	UserAgent string `json:"user_agent,omitempty"`
	// Like "env.deploy" or "auth.login"
	Action  string         `json:"action"`
	Target  string         `json:"target"`
	Outcome string         `json:"outcome"`
	Status  int            `json:"status"`
	Detail  map[string]any `json:"detail,omitempty"`

	PrevHash string `json:"-"`
	Hash     string `json:"-"`
	// Detail as the JSON text stored in the database. The hash covers this
	// text: decoding it into a map and encoding it again would sort the keys
	// of any struct it held, and the hash would no longer match.
	rawDetail string
}

const auditTable = `CREATE TABLE IF NOT EXISTS audit_events (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	at DATETIME NOT NULL,
	actor_id INTEGER,
	actor TEXT NOT NULL DEFAULT '',
	via TEXT NOT NULL DEFAULT '',
	key_name TEXT NOT NULL DEFAULT '',
	ip TEXT NOT NULL DEFAULT '',
	user_agent TEXT NOT NULL DEFAULT '',
	action TEXT NOT NULL,
	target TEXT NOT NULL DEFAULT '',
	outcome TEXT NOT NULL,
	status INTEGER NOT NULL DEFAULT 0,
	detail TEXT NOT NULL DEFAULT '',
	prev_hash TEXT NOT NULL DEFAULT '',
	hash TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS audit_events_at ON audit_events (at);
CREATE INDEX IF NOT EXISTS audit_events_actor ON audit_events (actor_id, id);
CREATE INDEX IF NOT EXISTS audit_events_action ON audit_events (action, id)`

// Appends are serialized so each entry chains onto the one before it.
var auditMu sync.Mutex

func (e *AuditEvent) computeHash() string {
	detail := e.rawDetail
	actorID := ""
	if e.ActorID != nil {
		actorID = fmt.Sprint(*e.ActorID)
	}
	fields := []string{
		e.PrevHash, fmt.Sprint(e.ID), e.At.UTC().Format(time.RFC3339Nano), actorID, e.Actor, e.Via, e.KeyName,
		e.IP, e.UserAgent, e.Action, e.Target, e.Outcome, fmt.Sprint(e.Status), detail,
	}
	sum := sha256.Sum256([]byte(strings.Join(fields, "\x1f")))
	return hex.EncodeToString(sum[:])
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// RecordAudit appends an event. At is set to now when zero.
func (db *DB) RecordAudit(e *AuditEvent) error {
	if e.At.IsZero() {
		e.At = time.Now()
	}
	e.At = e.At.UTC().Truncate(time.Microsecond)
	e.UserAgent = truncate(e.UserAgent, 200)
	e.Target = truncate(e.Target, 300)
	e.Actor = truncate(e.Actor, 100)

	auditMu.Lock()
	defer auditMu.Unlock()

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	err = tx.QueryRow(`SELECT id, hash FROM audit_events ORDER BY id DESC LIMIT 1`).Scan(new(int64), &e.PrevHash)
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	e.rawDetail = ""
	if len(e.Detail) > 0 {
		b, _ := json.Marshal(e.Detail)
		e.rawDetail = string(b)
	}
	result, err := tx.Exec(`
		INSERT INTO audit_events (at, actor_id, actor, via, key_name, ip, user_agent, action, target, outcome, status, detail, prev_hash)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		e.At, e.ActorID, e.Actor, e.Via, e.KeyName, e.IP, e.UserAgent, e.Action, e.Target, e.Outcome, e.Status, e.rawDetail, e.PrevHash)
	if err != nil {
		return err
	}
	if e.ID, err = result.LastInsertId(); err != nil {
		return err
	}
	e.Hash = e.computeHash()
	if _, err := tx.Exec(`UPDATE audit_events SET hash = ? WHERE id = ?`, e.Hash, e.ID); err != nil {
		return err
	}
	return tx.Commit()
}

// AuditFilter narrows ListAudit. Zero values don't filter.
type AuditFilter struct {
	ActorID *int64
	// Matches the actor's name exactly
	Actor string
	// An action ("user.suspend") or a category prefix ("user.")
	Action  string
	Outcome string
	Target  string
	// Free text across actor, action, target, IP and key name
	Query  string
	Since  time.Time
	Until  time.Time
	Before int64
	Limit  int
}

const auditColumns = `id, at, actor_id, actor, via, key_name, ip, user_agent, action, target, outcome, status, detail, prev_hash, hash`

func scanAudit(row interface{ Scan(...any) error }) (*AuditEvent, error) {
	var e AuditEvent
	var actorID sql.NullInt64
	var detail string
	if err := row.Scan(&e.ID, &e.At, &actorID, &e.Actor, &e.Via, &e.KeyName, &e.IP, &e.UserAgent,
		&e.Action, &e.Target, &e.Outcome, &e.Status, &detail, &e.PrevHash, &e.Hash); err != nil {
		return nil, err
	}
	if actorID.Valid {
		e.ActorID = &actorID.Int64
	}
	e.rawDetail = detail
	if detail != "" {
		json.Unmarshal([]byte(detail), &e.Detail)
	}
	return &e, nil
}

func (f *AuditFilter) where() (string, []any) {
	conds, args := []string{}, []any{}
	if f.ActorID != nil {
		conds, args = append(conds, "actor_id = ?"), append(args, *f.ActorID)
	}
	if f.Actor != "" {
		conds, args = append(conds, "actor = ?"), append(args, f.Actor)
	}
	if f.Action != "" {
		if strings.HasSuffix(f.Action, ".") {
			conds, args = append(conds, "action LIKE ? ESCAPE '\\'"), append(args, escapeLike(f.Action)+"%")
		} else {
			conds, args = append(conds, "action = ?"), append(args, f.Action)
		}
	}
	if f.Outcome != "" {
		conds, args = append(conds, "outcome = ?"), append(args, f.Outcome)
	}
	if f.Target != "" {
		conds, args = append(conds, "target = ?"), append(args, f.Target)
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		like := "%" + escapeLike(strings.ToLower(q)) + "%"
		conds = append(conds, `(LOWER(actor) LIKE ? ESCAPE '\' OR LOWER(action) LIKE ? ESCAPE '\' OR LOWER(target) LIKE ? ESCAPE '\'
			OR ip LIKE ? ESCAPE '\' OR LOWER(key_name) LIKE ? ESCAPE '\' OR LOWER(detail) LIKE ? ESCAPE '\')`)
		args = append(args, like, like, like, like, like, like)
	}
	if !f.Since.IsZero() {
		conds, args = append(conds, "at >= ?"), append(args, f.Since.UTC())
	}
	if !f.Until.IsZero() {
		conds, args = append(conds, "at < ?"), append(args, f.Until.UTC())
	}
	if f.Before > 0 {
		conds, args = append(conds, "id < ?"), append(args, f.Before)
	}
	if len(conds) == 0 {
		return "", args
	}
	return " WHERE " + strings.Join(conds, " AND "), args
}

func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// ListAudit returns matching events, newest first.
func (db *DB) ListAudit(f AuditFilter) ([]AuditEvent, error) {
	if f.Limit <= 0 || f.Limit > 1000 {
		f.Limit = 100
	}
	where, args := f.where()
	return db.queryAudit(`SELECT `+auditColumns+` FROM audit_events`+where+` ORDER BY id DESC LIMIT ?`, append(args, f.Limit)...)
}

// EachAudit calls fn for every matching event, newest first, without
// holding them all in memory. Limit is ignored.
func (db *DB) EachAudit(f AuditFilter, fn func(*AuditEvent) error) error {
	where, args := f.where()
	rows, err := db.Query(`SELECT `+auditColumns+` FROM audit_events`+where+` ORDER BY id DESC`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		e, err := scanAudit(rows)
		if err != nil {
			return err
		}
		if err := fn(e); err != nil {
			return err
		}
	}
	return rows.Err()
}

func (db *DB) queryAudit(query string, args ...any) ([]AuditEvent, error) {
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AuditEvent{}
	for rows.Next() {
		e, err := scanAudit(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *e)
	}
	return out, rows.Err()
}

// AuditStats summarizes the log for the last day.
type AuditStats struct {
	Total  int        `json:"total"`
	Events int        `json:"events_24h"`
	Denied int        `json:"denied_24h"`
	Failed int        `json:"failed_signins_24h"`
	Actors int        `json:"actors_24h"`
	Oldest *time.Time `json:"oldest,omitempty"`
}

func (db *DB) AuditStats() (*AuditStats, error) {
	var s AuditStats
	since := time.Now().Add(-24 * time.Hour).UTC()
	err := db.QueryRow(`
		SELECT COUNT(*),
			COALESCE(SUM(at >= ?), 0),
			COALESCE(SUM(at >= ? AND outcome = 'denied'), 0),
			COALESCE(SUM(at >= ? AND action = 'auth.login_failed'), 0),
			COUNT(DISTINCT CASE WHEN at >= ? AND actor != '' THEN actor END)
		FROM audit_events`, since, since, since, since).Scan(&s.Total, &s.Events, &s.Denied, &s.Failed, &s.Actors)
	if err != nil {
		return nil, err
	}
	var oldest sql.NullTime
	if err := db.QueryRow(`SELECT at FROM audit_events ORDER BY id LIMIT 1`).Scan(&oldest); err != nil && err != sql.ErrNoRows {
		return nil, err
	}
	if oldest.Valid {
		s.Oldest = &oldest.Time
	}
	return &s, nil
}

// PruneAudit deletes events older than the cutoff. The chain then starts at
// the oldest remaining event.
func (db *DB) PruneAudit(before time.Time) (int64, error) {
	auditMu.Lock()
	defer auditMu.Unlock()
	result, err := db.Exec(`DELETE FROM audit_events WHERE at < ?`, before.UTC())
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

// AuditVerification is the result of checking the hash chain.
type AuditVerification struct {
	OK      bool `json:"ok"`
	Checked int  `json:"checked"`
	// The first event that doesn't match, when not OK
	BrokenAt *int64 `json:"broken_at,omitempty"`
	Reason   string `json:"reason,omitempty"`
}

// VerifyAudit recomputes every hash and checks each event links to the one
// before it.
func (db *DB) VerifyAudit() (*AuditVerification, error) {
	rows, err := db.Query(`SELECT ` + auditColumns + ` FROM audit_events ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	v := &AuditVerification{OK: true}
	prev := ""
	first := true
	for rows.Next() {
		e, err := scanAudit(rows)
		if err != nil {
			return nil, err
		}
		v.Checked++
		fail := func(reason string) {
			v.OK, v.BrokenAt, v.Reason = false, &e.ID, reason
		}
		if !first && e.PrevHash != prev {
			fail("doesn't follow the event before it: an event was deleted or changed")
			break
		}
		if e.computeHash() != e.Hash {
			fail("its contents don't match its hash: it was edited")
			break
		}
		prev, first = e.Hash, false
	}
	return v, rows.Err()
}
