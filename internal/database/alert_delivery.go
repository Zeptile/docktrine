package database

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
)

// Alert delivery: channels, and the queue of what to tell each. A change to
// an alert is queued in the alert's own transaction, one row per channel
// that wants it. The deliverer (internal/alerts) turns the rows into
// deliveries, each one message with an ID that stays the same when it's
// sent again. Design: docs/roadmap/security.md, "Alerts".

const alertDeliveryTables = `CREATE TABLE IF NOT EXISTS alert_channels (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL UNIQUE,
	type TEXT NOT NULL,
	-- JSON object, shown to admins
	settings TEXT NOT NULL DEFAULT '{}',
	-- JSON object, encrypted, never returned
	secrets BLOB,
	-- JSON list of alert kinds; empty is all of them
	kinds TEXT NOT NULL DEFAULT '[]',
	min_severity TEXT NOT NULL DEFAULT 'info',
	enabled BOOLEAN NOT NULL DEFAULT 1,
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);
CREATE TABLE IF NOT EXISTS alert_deliveries (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	message_id TEXT NOT NULL UNIQUE,
	channel_id INTEGER NOT NULL REFERENCES alert_channels(id) ON DELETE CASCADE,
	kind TEXT NOT NULL,
	status TEXT NOT NULL,
	attempts INTEGER NOT NULL DEFAULT 0,
	-- Attempts that ended in an error; one cut short by a restart doesn't
	failures INTEGER NOT NULL DEFAULT 0,
	last_error TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL,
	next_attempt DATETIME NOT NULL,
	finished_at DATETIME
);
CREATE INDEX IF NOT EXISTS alert_deliveries_channel ON alert_deliveries (channel_id, kind, created_at);
CREATE INDEX IF NOT EXISTS alert_deliveries_pending ON alert_deliveries (channel_id) WHERE status = 'pending';
CREATE TABLE IF NOT EXISTS alert_queue (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	channel_id INTEGER NOT NULL REFERENCES alert_channels(id) ON DELETE CASCADE,
	alert_id INTEGER NOT NULL REFERENCES alerts(id) ON DELETE CASCADE,
	-- As they were when it changed
	change TEXT NOT NULL,
	kind TEXT NOT NULL,
	subject TEXT NOT NULL,
	severity TEXT NOT NULL,
	message TEXT NOT NULL,
	at DATETIME NOT NULL,
	-- The message that carries it; NULL while it waits
	delivery_id INTEGER REFERENCES alert_deliveries(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS alert_queue_waiting ON alert_queue (channel_id, kind) WHERE delivery_id IS NULL;
CREATE INDEX IF NOT EXISTS alert_queue_delivery ON alert_queue (delivery_id);
CREATE INDEX IF NOT EXISTS alert_queue_alert ON alert_queue (alert_id)`

// AlertChannelFailing is the kind of the alert about a channel whose
// messages don't get through; the subject is the channel's name. It's never
// queued for that channel.
const AlertChannelFailing = "alert-channel"

// What happened to an alert.
const (
	AlertOpened   = "opened"
	AlertWorsened = "worsened"
	AlertResolved = "resolved"
	// Something that happened once (RecordEvent)
	AlertHappened = "event"
)

// Delivery statuses.
const (
	DeliveryPending = "pending"
	DeliverySent    = "sent"
	// Given up on
	DeliveryFailed = "failed"
	// Its channel was turned off first
	DeliveryCancelled = "cancelled"
)

// AlertTest is the kind of a channel's test message. It's about no alert,
// and a failed one opens none: whoever asked for it sees the answer.
const AlertTest = "test"

// AlertChannelChanged is the kind of the last message to where a channel
// went, when someone removes it or changes what it's sent.
const AlertChannelChanged = "channel-changed"

// AlertRank orders severities; an unknown one counts as critical, so
// that no filter hides it.
func AlertRank(s string) int {
	switch s {
	case AlertInfo:
		return 0
	case AlertWarning:
		return 1
	}
	return 2
}

// AlertChannel is somewhere alerts are sent.
type AlertChannel struct {
	ID       int64             `json:"id"`
	Name     string            `json:"name"`
	Type     string            `json:"type"`
	Settings map[string]string `json:"settings"`
	// Encrypted; nil in UpdateAlertChannel keeps what's saved
	Secrets []byte `json:"-"`
	// Alert kinds it wants; empty is all
	Kinds       []string  `json:"kinds"`
	MinSeverity string    `json:"min_severity"`
	Enabled     bool      `json:"enabled"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// wants is whether the channel's filter lets an alert through.
func (c AlertChannel) wants(kind, subject, severity string) bool {
	if !c.Enabled || kind == AlertChannelFailing && subject == c.Name {
		return false
	}
	return (len(c.Kinds) == 0 || slices.Contains(c.Kinds, kind)) &&
		AlertRank(severity) >= AlertRank(c.MinSeverity)
}

func (c *AlertChannel) encode() (settings, kinds string, err error) {
	if c.Settings == nil {
		c.Settings = map[string]string{}
	}
	if c.Kinds == nil {
		c.Kinds = []string{}
	}
	if c.MinSeverity == "" {
		c.MinSeverity = AlertInfo
	}
	if !slices.Contains([]string{AlertInfo, AlertWarning, AlertCritical}, c.MinSeverity) {
		return "", "", fmt.Errorf("unknown severity %q: use info, warning or critical", c.MinSeverity)
	}
	s, err := json.Marshal(c.Settings)
	if err != nil {
		return "", "", err
	}
	k, err := json.Marshal(c.Kinds)
	return string(s), string(k), err
}

// ErrAlertChannelExists means another channel has the name.
var ErrAlertChannelExists = errors.New("there's already a channel with that name")

// CreateAlertChannel saves a new channel and sets its ID. It's told about
// what happens from now on, not about alerts already open.
func (db *DB) CreateAlertChannel(c *AlertChannel) error {
	settings, kinds, err := c.encode()
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	res, err := db.Exec(`INSERT INTO alert_channels (name, type, settings, secrets, kinds, min_severity, enabled, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, c.Name, c.Type, settings, c.Secrets, kinds, c.MinSeverity, c.Enabled, now, now)
	if isUniqueViolation(err, "alert_channels.name") {
		return ErrAlertChannelExists
	}
	if err != nil {
		return err
	}
	c.CreatedAt, c.UpdatedAt = now, now
	c.ID, err = res.LastInsertId()
	return err
}

// UpdateAlertChannel saves a channel's settings. What it hasn't delivered
// is tried again at once, or dropped when it's turned off.
func (db *DB) UpdateAlertChannel(c *AlertChannel) error {
	settings, kinds, err := c.encode()
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE alert_channels SET name = ?, type = ?, settings = ?, secrets = COALESCE(?, secrets),
		kinds = ?, min_severity = ?, enabled = ?, updated_at = ? WHERE id = ?`,
		c.Name, c.Type, settings, c.Secrets, kinds, c.MinSeverity, c.Enabled, now, c.ID)
	if isUniqueViolation(err, "alert_channels.name") {
		return ErrAlertChannelExists
	}
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	if c.Enabled {
		_, err = tx.Exec(`UPDATE alert_deliveries SET next_attempt = ? WHERE channel_id = ? AND status = ?`,
			now, c.ID, DeliveryPending)
	} else {
		if _, err = tx.Exec(`DELETE FROM alert_queue WHERE channel_id = ? AND delivery_id IS NULL`, c.ID); err != nil {
			return err
		}
		_, err = tx.Exec(`UPDATE alert_deliveries SET status = ?, finished_at = ? WHERE channel_id = ? AND status = ?`,
			DeliveryCancelled, now, c.ID, DeliveryPending)
	}
	if err != nil {
		return err
	}
	c.UpdatedAt = now
	return tx.Commit()
}

// DeleteAlertChannel removes a channel and everything queued for it.
func (db *DB) DeleteAlertChannel(id int64) error {
	_, err := db.Exec(`DELETE FROM alert_channels WHERE id = ?`, id)
	return err
}

// ListAlertChannels returns the channels by name, their secrets encrypted.
func (db *DB) ListAlertChannels() ([]AlertChannel, error) {
	return listAlertChannels(db)
}

// GetAlertChannel returns a channel, or sql.ErrNoRows.
func (db *DB) GetAlertChannel(id int64) (*AlertChannel, error) {
	list, err := listAlertChannels(db)
	if err != nil {
		return nil, err
	}
	for _, c := range list {
		if c.ID == id {
			return &c, nil
		}
	}
	return nil, sql.ErrNoRows
}

func listAlertChannels(q querier) ([]AlertChannel, error) {
	rows, err := q.Query(`SELECT id, name, type, settings, secrets, kinds, min_severity, enabled, created_at, updated_at
		FROM alert_channels ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AlertChannel{}
	for rows.Next() {
		var c AlertChannel
		var settings, kinds string
		if err := rows.Scan(&c.ID, &c.Name, &c.Type, &settings, &c.Secrets, &kinds, &c.MinSeverity, &c.Enabled,
			&c.CreatedAt, &c.UpdatedAt); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(settings), &c.Settings); err != nil {
			return nil, fmt.Errorf("channel %q: settings: %w", c.Name, err)
		}
		if err := json.Unmarshal([]byte(kinds), &c.Kinds); err != nil {
			return nil, fmt.Errorf("channel %q: kinds: %w", c.Name, err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// queueAlert queues a change to a for the channels that want it. A
// resolution goes to the channels that heard of the alert instead: its
// severity may have dropped below their filter since.
func queueAlert(tx *sql.Tx, change string, a Alert) error {
	channels, err := listAlertChannels(tx)
	if err != nil || len(channels) == 0 {
		return err
	}
	for _, c := range channels {
		if change == AlertResolved {
			if !c.Enabled {
				continue
			}
			var told bool
			if err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM alert_queue WHERE alert_id = ? AND channel_id = ?)`,
				a.ID, c.ID).Scan(&told); err != nil {
				return err
			}
			if !told {
				continue
			}
		} else if !c.wants(a.Kind, a.Subject, a.Severity) {
			continue
		}
		if _, err := tx.Exec(`INSERT INTO alert_queue (channel_id, alert_id, change, kind, subject, severity, message, at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, c.ID, a.ID, change, a.Kind, a.Subject, a.Severity, a.Message, time.Now().UTC()); err != nil {
			return err
		}
	}
	return nil
}

// AlertChange is one thing a message says: what happened to an alert.
type AlertChange struct {
	AlertID  int64     `json:"alert_id"`
	Change   string    `json:"change"`
	Kind     string    `json:"kind"`
	Subject  string    `json:"subject"`
	Severity string    `json:"severity"`
	Message  string    `json:"message"`
	At       time.Time `json:"at"`
}

// AlertDelivery is one message to one channel.
type AlertDelivery struct {
	ID          int64      `json:"id"`
	MessageID   string     `json:"message_id"`
	ChannelID   int64      `json:"channel_id"`
	Kind        string     `json:"kind"`
	Status      string     `json:"status"`
	Attempts    int        `json:"attempts"`
	Failures    int        `json:"failures"`
	LastError   string     `json:"last_error,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	NextAttempt time.Time  `json:"next_attempt"`
	FinishedAt  *time.Time `json:"finished_at,omitempty"`
}

const alertDeliveryColumns = `id, message_id, channel_id, kind, status, attempts, failures, last_error, created_at, next_attempt, finished_at`

func (db *DB) alertDeliveries(where string, args ...any) ([]AlertDelivery, error) {
	rows, err := db.Query(`SELECT `+alertDeliveryColumns+` FROM alert_deliveries WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AlertDelivery{}
	for rows.Next() {
		var d AlertDelivery
		var finished sql.NullTime
		if err := rows.Scan(&d.ID, &d.MessageID, &d.ChannelID, &d.Kind, &d.Status, &d.Attempts, &d.Failures,
			&d.LastError, &d.CreatedAt, &d.NextAttempt, &finished); err != nil {
			return nil, err
		}
		if finished.Valid {
			d.FinishedAt = &finished.Time
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// ListAlertDeliveries returns a channel's deliveries, newest first.
func (db *DB) ListAlertDeliveries(channelID int64, limit int) ([]AlertDelivery, error) {
	return db.alertDeliveries(`channel_id = ? ORDER BY id DESC LIMIT ?`, channelID, limit)
}

// GroupAlerts puts what waits for a channel into deliveries, one per kind.
// A kind waits longer while a delivery of it is unfinished or was made
// within window, so a burst becomes the first message and one summary.
func (db *DB) GroupAlerts(channelID int64, now time.Time, window time.Duration) error {
	// Read first: most of the time nothing waits, and a transaction takes
	// the write lock
	var waiting bool
	if err := db.QueryRow(`SELECT EXISTS (SELECT 1 FROM alert_queue WHERE channel_id = ? AND delivery_id IS NULL)`,
		channelID).Scan(&waiting); err != nil || !waiting {
		return err
	}
	now = now.UTC()
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.Query(`SELECT DISTINCT q.kind FROM alert_queue q
		WHERE q.channel_id = ? AND q.delivery_id IS NULL AND NOT EXISTS (
			SELECT 1 FROM alert_deliveries d WHERE d.channel_id = q.channel_id AND d.kind = q.kind
				AND (d.status = ? OR d.kind <> ? AND d.created_at > ? AND d.created_at <= ?))
		ORDER BY q.kind`, channelID, DeliveryPending, AlertDocktrineUpdate, now.Add(-window), now)
	if err != nil {
		return err
	}
	defer rows.Close()
	var kinds []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return err
		}
		kinds = append(kinds, k)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, k := range kinds {
		res, err := tx.Exec(`INSERT INTO alert_deliveries (message_id, channel_id, kind, status, created_at, next_attempt)
			VALUES (?, ?, ?, ?, ?, ?)`, uuid.NewString(), channelID, k, DeliveryPending, now, now)
		if err != nil {
			return err
		}
		id, err := res.LastInsertId()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE alert_queue SET delivery_id = ? WHERE channel_id = ? AND kind = ? AND delivery_id IS NULL`,
			id, channelID, k); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// DueAlertDeliveries returns a channel's deliveries to attempt now, oldest
// first.
func (db *DB) DueAlertDeliveries(channelID int64, now time.Time) ([]AlertDelivery, error) {
	return db.alertDeliveries(`channel_id = ? AND status = ? AND next_attempt <= ? ORDER BY id`,
		channelID, DeliveryPending, now.UTC())
}

// StartAlertAttempt counts an attempt before it's made and sets when the
// next one is, in case this one's outcome is never recorded. False when the
// delivery is no longer pending.
func (db *DB) StartAlertAttempt(id int64, next time.Time) (bool, error) {
	res, err := db.Exec(`UPDATE alert_deliveries SET attempts = attempts + 1, next_attempt = ? WHERE id = ? AND status = ?`,
		next.UTC(), id, DeliveryPending)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// FinishAlertAttempt records how an attempt went: reason is empty when it
// was sent, and giveUp ends a failed one for good.
func (db *DB) FinishAlertAttempt(id int64, reason string, giveUp bool, now time.Time) error {
	if reason == "" {
		_, err := db.Exec(`UPDATE alert_deliveries SET status = ?, last_error = '', finished_at = ? WHERE id = ? AND status = ?`,
			DeliverySent, now.UTC(), id, DeliveryPending)
		return err
	}
	status, finished := DeliveryPending, sql.NullTime{}
	if giveUp {
		status, finished = DeliveryFailed, sql.NullTime{Time: now.UTC(), Valid: true}
	}
	_, err := db.Exec(`UPDATE alert_deliveries SET status = ?, failures = failures + 1, last_error = ?, finished_at = ?
		WHERE id = ? AND status = ?`, status, truncate(reason, 500), finished, id, DeliveryPending)
	return err
}

// NoteAlertDelivery says what went wrong with a message that was sent, such
// as an address the mail server refused.
func (db *DB) NoteAlertDelivery(id int64, note string) error {
	_, err := db.Exec(`UPDATE alert_deliveries SET last_error = ? WHERE id = ? AND status = ?`, truncate(note, 500), id, DeliverySent)
	return err
}

// RecordAlertTest records a test message once it was sent, or failed for
// reason. One that got through shows the channel works, so what it's still
// owed is tried again at once.
func (db *DB) RecordAlertTest(channelID int64, messageID, reason string, created, now time.Time) (*AlertDelivery, error) {
	status, failures := DeliverySent, 0
	if reason != "" {
		status, failures = DeliveryFailed, 1
	}
	created, now = created.UTC(), now.UTC()
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`INSERT INTO alert_deliveries (message_id, channel_id, kind, status, attempts, failures, last_error, created_at, next_attempt, finished_at)
		VALUES (?, ?, ?, ?, 1, ?, ?, ?, ?, ?)`, messageID, channelID, AlertTest, status, failures, truncate(reason, 500), created, created, now)
	if err != nil {
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	if reason == "" {
		if _, err := tx.Exec(`UPDATE alert_deliveries SET next_attempt = ? WHERE channel_id = ? AND status = ? AND next_attempt > ?`,
			now, channelID, DeliveryPending, now); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &AlertDelivery{ID: id, MessageID: messageID, ChannelID: channelID, Kind: AlertTest, Status: status, Attempts: 1,
		Failures: failures, LastError: truncate(reason, 500), CreatedAt: created, NextAttempt: created, FinishedAt: &now}, nil
}

// AlertDeliveryChanges returns what a delivery's message says, in order.
func (db *DB) AlertDeliveryChanges(id int64) ([]AlertChange, error) {
	rows, err := db.Query(`SELECT alert_id, change, kind, subject, severity, message, at FROM alert_queue
		WHERE delivery_id = ? ORDER BY id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AlertChange{}
	for rows.Next() {
		var c AlertChange
		if err := rows.Scan(&c.AlertID, &c.Change, &c.Kind, &c.Subject, &c.Severity, &c.Message, &c.At); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// FailingAlertChannels returns, for each enabled channel that keeps
// failing, a delivery that shows it: a pending one that failed at least
// threshold times, or the last one that finished, if it was given up on. A
// test counts when it got through.
func (db *DB) FailingAlertChannels(threshold int) (map[int64]AlertDelivery, error) {
	list, err := db.alertDeliveries(`channel_id IN (SELECT id FROM alert_channels WHERE enabled)
		AND (status = ? AND failures >= ? OR status = ? AND id = (
			SELECT f.id FROM alert_deliveries f WHERE f.channel_id = alert_deliveries.channel_id AND (f.status = ? OR f.status = ? AND f.kind != ?)
			ORDER BY f.finished_at DESC, f.id DESC LIMIT 1))
		ORDER BY id`, DeliveryPending, threshold, DeliveryFailed, DeliverySent, DeliveryFailed, AlertTest)
	if err != nil {
		return nil, err
	}
	out := map[int64]AlertDelivery{}
	for _, d := range list {
		out[d.ChannelID] = d
	}
	return out, nil
}

// PruneAlertDeliveries deletes the deliveries that finished before before,
// except those an open alert's resolution looks for, and each channel's
// last, which says whether it works.
func (db *DB) PruneAlertDeliveries(before time.Time) error {
	_, err := db.Exec(`DELETE FROM alert_deliveries WHERE status != ? AND finished_at < ?
		AND id NOT IN (SELECT q.delivery_id FROM alert_queue q JOIN alerts a ON a.id = q.alert_id
			WHERE a.resolved_at IS NULL AND q.delivery_id IS NOT NULL)
		AND id NOT IN (SELECT id FROM (SELECT id, ROW_NUMBER() OVER (
			PARTITION BY channel_id ORDER BY finished_at DESC, id DESC) AS n
			FROM alert_deliveries WHERE status = ? OR status = ? AND kind != ?) WHERE n = 1)`,
		DeliveryPending, before.UTC(), DeliverySent, DeliveryFailed, AlertTest)
	return err
}

// openAlert returns the open alert of kind and subject, or nil.
func openAlert(tx *sql.Tx, kind, subject string) (*Alert, error) {
	a := Alert{Kind: kind, Subject: subject}
	err := tx.QueryRow(`SELECT id, severity, message FROM alerts WHERE kind = ? AND subject = ? AND resolved_at IS NULL`,
		kind, subject).Scan(&a.ID, &a.Severity, &a.Message)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &a, err
}
