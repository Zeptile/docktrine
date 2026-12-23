package database

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/Zeptile/docktrine/internal/lb"
)

// SaveLBCertificate stores an uploaded certificate, its key already
// encrypted, and sets c.ID.
func (db *DB) SaveLBCertificate(c *lb.Certificate, encryptedKey []byte) error {
	domains, err := json.Marshal(c.Domains)
	if err != nil {
		return err
	}
	res, err := db.Exec(`INSERT INTO lb_certificates (name, domains, cert_pem, key_pem, expires_at)
		VALUES (?, ?, ?, ?, ?)`, c.Name, string(domains), c.CertPEM, encryptedKey, c.ExpiresAt.UTC())
	if err != nil {
		return err
	}
	c.ID, err = res.LastInsertId()
	c.CreatedAt = time.Now().UTC()
	return err
}

// ListLBCertificates returns the uploaded certificates. With decrypt, their
// keys are decrypted into KeyPEM; without, KeyPEM stays empty.
func (db *DB) ListLBCertificates(decrypt func([]byte) (string, error)) ([]lb.Certificate, error) {
	rows, err := db.Query(`SELECT id, name, domains, cert_pem, key_pem, expires_at, created_at
		FROM lb_certificates ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []lb.Certificate
	for rows.Next() {
		var c lb.Certificate
		var domains string
		var key []byte
		var expires sql.NullTime
		if err := rows.Scan(&c.ID, &c.Name, &domains, &c.CertPEM, &key, &expires, &c.CreatedAt); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(domains), &c.Domains); err != nil {
			return nil, err
		}
		c.ExpiresAt = expires.Time
		if decrypt != nil {
			if c.KeyPEM, err = decrypt(key); err != nil {
				return nil, fmt.Errorf("certificate %q: key: %w", c.Name, err)
			}
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// DeleteLBCertificate removes an uploaded certificate. One a route is
// pinned to can't go; if it was the default, there's no default any more.
func (db *DB) DeleteLBCertificate(id int64) error {
	routes, err := db.ListLBRoutes()
	if err != nil {
		return err
	}
	for _, r := range routes {
		if r.TLS == lb.TLSCertificatePrefix+strconv.FormatInt(id, 10) {
			return fmt.Errorf("route %q uses this certificate: change its TLS first", r.Name)
		}
	}
	res, err := db.Exec(`DELETE FROM lb_certificates WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("certificate %d doesn't exist", id)
	}
	return nil
}

// Alert severities. Only events are info: an alert is something wrong.
const (
	AlertInfo     = "info"
	AlertWarning  = "warning"
	AlertCritical = "critical"
)

// Alert is a row of alerts: something wrong, from when it was first seen
// until it resolved by itself, or an event.
type Alert struct {
	ID         int64      `json:"id"`
	Kind       string     `json:"kind"`
	Subject    string     `json:"subject"`
	Severity   string     `json:"severity"`
	Message    string     `json:"message"`
	FirstSeen  time.Time  `json:"first_seen"`
	LastSeen   time.Time  `json:"last_seen"`
	ResolvedAt *time.Time `json:"resolved_at,omitempty"`
	// Something that happened once, such as a new admin: never open, and
	// listed with the resolved alerts
	Event bool `json:"event,omitempty"`
}

// OpenAlert opens an alert for kind and subject, or updates the open one:
// its severity, message and last_seen. The channels hear of it when it
// opens or gets more severe.
func (db *DB) OpenAlert(kind, subject, severity, message string) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	a, err := openAlert(tx, kind, subject)
	if err != nil {
		return err
	}
	change := ""
	if a == nil {
		change = AlertOpened
		a = &Alert{Kind: kind, Subject: subject}
		res, err := tx.Exec(`INSERT INTO alerts (kind, subject, severity, message) VALUES (?, ?, ?, ?)`,
			kind, subject, severity, message)
		if err != nil {
			return err
		}
		if a.ID, err = res.LastInsertId(); err != nil {
			return err
		}
	} else {
		if AlertRank(severity) > AlertRank(a.Severity) {
			change = AlertWorsened
		}
		if _, err := tx.Exec(`UPDATE alerts SET severity = ?, message = ?, last_seen = CURRENT_TIMESTAMP WHERE id = ?`,
			severity, message, a.ID); err != nil {
			return err
		}
	}
	if change != "" {
		a.Severity, a.Message = severity, message
		if err := queueAlert(tx, change, *a); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ResolveAlerts resolves the open alerts of kind whose subject isn't in
// keep: their condition cleared.
func (db *DB) ResolveAlerts(kind string, keep []string) error {
	keepJSON, err := json.Marshal(append([]string{}, keep...))
	if err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.Query(`UPDATE alerts SET resolved_at = CURRENT_TIMESTAMP
		WHERE kind = ? AND resolved_at IS NULL AND subject NOT IN (SELECT value FROM json_each(?))
		RETURNING id, kind, subject, severity, message`, kind, string(keepJSON))
	if err != nil {
		return err
	}
	defer rows.Close()
	var resolved []Alert
	for rows.Next() {
		var a Alert
		if err := rows.Scan(&a.ID, &a.Kind, &a.Subject, &a.Severity, &a.Message); err != nil {
			return err
		}
		resolved = append(resolved, a)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, a := range resolved {
		if err := queueAlert(tx, AlertResolved, a); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// RecordEvent records something that happened once and has nothing to
// resolve, and tells the channels.
func (db *DB) RecordEvent(kind, subject, severity, message string) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := recordEvent(tx, kind, subject, severity, message); err != nil {
		return err
	}
	return tx.Commit()
}

// recordEvent is RecordEvent in the transaction of what happened.
func recordEvent(tx *sql.Tx, kind, subject, severity, message string) error {
	res, err := tx.Exec(`INSERT INTO alerts (kind, subject, severity, message, resolved_at, event)
		VALUES (?, ?, ?, ?, CURRENT_TIMESTAMP, 1)`, kind, subject, severity, message)
	if err != nil {
		return err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return err
	}
	return queueAlert(tx, AlertHappened, Alert{ID: id, Kind: kind, Subject: subject, Severity: severity, Message: message})
}

// ListAlerts returns the open alerts, most severe and then newest first,
// and with resolved also up to limit recently resolved ones and events.
func (db *DB) ListAlerts(resolved bool, limit int) ([]Alert, error) {
	q := `SELECT id, kind, subject, severity, message, first_seen, last_seen, resolved_at, event FROM alerts
		WHERE resolved_at IS NULL ORDER BY severity = 'critical' DESC, last_seen DESC, id DESC`
	args := []any{}
	if resolved {
		q = `SELECT * FROM (` + q + `) UNION ALL SELECT * FROM (SELECT id, kind, subject, severity,
			message, first_seen, last_seen, resolved_at, event FROM alerts WHERE resolved_at IS NOT NULL
			ORDER BY resolved_at DESC, id DESC LIMIT ?)`
		args = append(args, limit)
	}
	rows, err := db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Alert{}
	for rows.Next() {
		var a Alert
		var resolvedAt sql.NullTime
		if err := rows.Scan(&a.ID, &a.Kind, &a.Subject, &a.Severity, &a.Message, &a.FirstSeen, &a.LastSeen, &resolvedAt, &a.Event); err != nil {
			return nil, err
		}
		if resolvedAt.Valid {
			t := resolvedAt.Time
			a.ResolvedAt = &t
		}
		out = append(out, a)
	}
	return out, rows.Err()
}
