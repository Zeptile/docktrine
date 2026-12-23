package database

import (
	"crypto/rand"
	"database/sql"
	"encoding/base32"
	"errors"
	"strings"
	"time"
)

const (
	// How long someone has for the second step after their password
	PendingSignInLifetime = 5 * time.Minute
	// How long someone has to scan a QR code and enter a code from it
	TOTPSetupLifetime = 15 * time.Minute

	RecoveryCodes = 10
	// 80 random bits: too many to guess, even from the stored hashes
	recoveryCodeBytes = 10
	recoveryCodeChars = 16
)

var ErrNoTOTPSetup = errors.New("this setup has expired; start again")

// SecondFactorState is what someone needs besides their password.
type SecondFactorState struct {
	Enabled bool `json:"enabled"`
	// When authenticator codes were turned on, or moved to another app
	Since             *time.Time `json:"since,omitempty"`
	RecoveryCodesLeft int        `json:"recovery_codes_left"`
}

func (db *DB) SecondFactor(userID int64) (*SecondFactorState, error) {
	var s SecondFactorState
	var since sql.NullTime
	err := db.QueryRow(`SELECT enabled_at FROM totp WHERE user_id = ? AND secret IS NOT NULL`, userID).Scan(&since)
	if err == sql.ErrNoRows {
		return &s, nil
	}
	if err != nil {
		return nil, err
	}
	s.Enabled = true
	if since.Valid {
		s.Since = &since.Time
	}
	err = db.QueryRow(`SELECT COUNT(*) FROM recovery_codes WHERE user_id = ? AND used_at IS NULL`, userID).Scan(&s.RecoveryCodesLeft)
	return &s, err
}

// TOTPSecret returns the encrypted secret that someone's codes come from,
// or nil when they have none.
func (db *DB) TOTPSecret(userID int64) ([]byte, error) {
	return db.totpColumn(`SELECT secret FROM totp WHERE user_id = ?`, userID)
}

// PendingTOTP returns the encrypted secret of a setup that isn't finished,
// or nil.
func (db *DB) PendingTOTP(userID int64) ([]byte, error) {
	return db.totpColumn(`SELECT pending FROM totp WHERE user_id = ? AND pending_expires_at > ?`, userID, time.Now().UTC())
}

func (db *DB) totpColumn(query string, args ...any) ([]byte, error) {
	var secret []byte
	err := db.QueryRow(query, args...).Scan(&secret)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return secret, err
}

// StartTOTP keeps a new encrypted secret until a code from it arrives. One
// in use keeps working until then.
func (db *DB) StartTOTP(userID int64, secret []byte) (time.Time, error) {
	expires := time.Now().UTC().Add(TOTPSetupLifetime)
	_, err := db.Exec(`INSERT INTO totp (user_id, pending, pending_expires_at) VALUES (?, ?, ?)
		ON CONFLICT(user_id) DO UPDATE SET pending = excluded.pending, pending_expires_at = excluded.pending_expires_at`,
		userID, secret, expires)
	return expires, err
}

// EnableTOTP puts a pending secret in use after a code of the given step
// from it, and returns new recovery codes. It ends the person's other
// sessions.
func (db *DB) EnableTOTP(userID int64, pending []byte, step, keepSession int64) ([]string, error) {
	return db.changeFactor(userID, keepSession, func(tx *sql.Tx) error {
		result, err := tx.Exec(`UPDATE totp SET secret = pending, enabled_at = CURRENT_TIMESTAMP, last_step = ?,
			pending = NULL, pending_expires_at = NULL WHERE user_id = ? AND pending = ?`, step, userID, pending)
		return oneRow(result, err)
	})
}

// RenewRecoveryCodes replaces someone's recovery codes, and ends their
// other sessions.
func (db *DB) RenewRecoveryCodes(userID, keepSession int64) ([]string, error) {
	return db.changeFactor(userID, keepSession, func(tx *sql.Tx) error {
		// Only for someone who still has a second factor
		result, err := tx.Exec(`UPDATE totp SET secret = secret WHERE user_id = ? AND secret IS NOT NULL`, userID)
		return oneRow(result, err)
	})
}

func oneRow(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return errors.Join(ErrNoTOTPSetup, err)
	}
	return nil
}

func (db *DB) changeFactor(userID, keepSession int64, change func(*sql.Tx) error) ([]string, error) {
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := change(tx); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`DELETE FROM recovery_codes WHERE user_id = ?`, userID); err != nil {
		return nil, err
	}
	codes := make([]string, RecoveryCodes)
	for i := range codes {
		b := make([]byte, recoveryCodeBytes)
		if _, err := rand.Read(b); err != nil {
			return nil, err
		}
		code := strings.ToLower(base32.StdEncoding.EncodeToString(b))
		if _, err := tx.Exec(`INSERT INTO recovery_codes (user_id, code_hash) VALUES (?, ?)`, userID, hashToken(code)); err != nil {
			return nil, err
		}
		codes[i] = code[:4] + "-" + code[4:8] + "-" + code[8:12] + "-" + code[12:]
	}
	if err := endSessions(tx, userID, keepSession); err != nil {
		return nil, err
	}
	return codes, tx.Commit()
}

// UseTOTPStep records that a code of this step from this secret was used.
// False when it, or a later one, already was: a code works once.
func (db *DB) UseTOTPStep(userID int64, secret []byte, step int64) (bool, error) {
	result, err := db.Exec(`UPDATE totp SET last_step = ? WHERE user_id = ? AND secret = ? AND last_step < ?`,
		step, userID, secret, step)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

// NormalizeCode removes what people type between the parts of a code, and
// says whether it looks like a recovery code.
func NormalizeCode(code string) (normal string, recovery bool) {
	normal = strings.ToLower(strings.Map(func(r rune) rune {
		if r == '-' || r == ' ' {
			return -1
		}
		return r
	}, strings.TrimSpace(code)))
	return normal, len(normal) == recoveryCodeChars
}

// UseRecoveryCode uses up a recovery code. False when it's unknown or was
// used before.
func (db *DB) UseRecoveryCode(userID int64, code string) (bool, error) {
	code, _ = NormalizeCode(code)
	result, err := db.Exec(`UPDATE recovery_codes SET used_at = CURRENT_TIMESTAMP
		WHERE user_id = ? AND code_hash = ? AND used_at IS NULL`, userID, hashToken(code))
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

// RemoveSecondFactor makes the password enough again, ends the person's
// sessions but keepSession, and records an event. False when they had no
// second factor.
func (db *DB) RemoveSecondFactor(userID, keepSession int64, by string) (bool, error) {
	tx, err := db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var name string
	err = tx.QueryRow(`SELECT u.username FROM users u JOIN totp t ON t.user_id = u.id
		WHERE u.id = ? AND t.secret IS NOT NULL`, userID).Scan(&name)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	for _, q := range []string{`DELETE FROM totp WHERE user_id = ?`, `DELETE FROM recovery_codes WHERE user_id = ?`} {
		if _, err := tx.Exec(q, userID); err != nil {
			return false, err
		}
	}
	if err := endSessions(tx, userID, keepSession); err != nil {
		return false, err
	}
	if err := recordEvent(tx, AlertFactorRemoved, name, AlertWarning,
		name+" has no second factor any more: their password is enough to sign in. Removed by "+by); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// CreatePendingSignIn remembers that someone gave the right password, and
// returns the token to finish signing in with. It isn't a session: nothing
// but FinishSignIn and CancelSignIn takes it.
func (db *DB) CreatePendingSignIn(userID int64) (string, error) {
	token, err := randomToken("")
	if err != nil {
		return "", err
	}
	now := time.Now().UTC()
	if _, err := db.Exec(`DELETE FROM pending_sign_ins WHERE expires_at <= ?`, now); err != nil {
		return "", err
	}
	_, err = db.Exec(`INSERT INTO pending_sign_ins (user_id, token_hash, expires_at) VALUES (?, ?, ?)`,
		userID, hashToken(token), now.Add(PendingSignInLifetime))
	return token, err
}

// PendingSignIn returns who is signing in with a token, or nil when it's
// unknown or expired.
func (db *DB) PendingSignIn(token string) (*User, error) {
	return db.queryUser(`suspended_at IS NULL AND id = (SELECT user_id FROM pending_sign_ins
		WHERE token_hash = ? AND expires_at > ?)`, hashToken(token), time.Now().UTC())
}

// FinishSignIn turns a pending sign-in into a session, once the second
// step was checked, and returns the session's token. Empty when it ended
// meanwhile, for example because the password changed.
func (db *DB) FinishSignIn(token string, userID int64, userAgent string) (string, error) {
	tx, err := db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	result, err := tx.Exec(`DELETE FROM pending_sign_ins WHERE token_hash = ? AND user_id = ? AND expires_at > ?`,
		hashToken(token), userID, time.Now().UTC())
	if err != nil {
		return "", err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return "", err
	}
	session, err := createSession(tx, userID, userAgent)
	if err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return session, db.TouchUser(userID)
}

func (db *DB) CancelSignIn(token string) error {
	_, err := db.Exec(`DELETE FROM pending_sign_ins WHERE token_hash = ?`, hashToken(token))
	return err
}

type execer interface {
	Exec(query string, args ...any) (sql.Result, error)
}

// endSessions signs a person out everywhere but keep (0: everywhere), and
// ends sign-ins that wait for their second step.
func endSessions(db execer, userID, keep int64) error {
	if _, err := db.Exec(`DELETE FROM sessions WHERE user_id = ? AND id != ?`, userID, keep); err != nil {
		return err
	}
	_, err := db.Exec(`DELETE FROM pending_sign_ins WHERE user_id = ?`, userID)
	return err
}

// Secrets are encrypted with the installation's key; recovery codes and
// tokens are hashed.
const secondFactorTables = `CREATE TABLE IF NOT EXISTS totp (
	user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
	-- NULL until a code from the pending one was entered
	secret BLOB,
	enabled_at DATETIME,
	-- The period of the last code used; it and those before are refused
	last_step INTEGER NOT NULL DEFAULT 0,
	pending BLOB,
	pending_expires_at DATETIME
);
CREATE TABLE IF NOT EXISTS recovery_codes (
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	code_hash TEXT NOT NULL,
	used_at DATETIME,
	PRIMARY KEY (user_id, code_hash)
);
CREATE TABLE IF NOT EXISTS pending_sign_ins (
	token_hash TEXT PRIMARY KEY,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	expires_at DATETIME NOT NULL
)`
