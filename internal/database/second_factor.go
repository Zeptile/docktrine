package database

import (
	"crypto/rand"
	"database/sql"
	"encoding/base32"
	"errors"
	"strconv"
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

var (
	ErrNoTOTPSetup    = errors.New("this setup has expired; start again")
	ErrNoSecondFactor = errors.New("there is no second factor to have recovery codes for")
	ErrFactorRequired = errors.New("everyone needs a second factor here: add another one before you remove this")
	// Finished, cancelled, expired, or something else about the person
	// changed meanwhile
	ErrSignInEnded = errors.New("this sign-in has ended; start again")
)

// hasFactorSQL says whether a row of users has a second factor.
const hasFactorSQL = `(EXISTS (SELECT 1 FROM totp WHERE totp.user_id = users.id AND totp.secret IS NOT NULL)
	OR EXISTS (SELECT 1 FROM passkeys WHERE passkeys.user_id = users.id))`

// SecondFactorState is what someone needs besides their password.
type SecondFactorState struct {
	// Whether they have any: codes, a passkey or both
	Enabled bool `json:"enabled"`
	// Authenticator codes
	Codes bool `json:"codes"`
	// When those were turned on, or moved to another app
	Since             *time.Time `json:"since,omitempty"`
	Passkeys          []Passkey  `json:"passkeys"`
	RecoveryCodesLeft int        `json:"recovery_codes_left"`
	// Whether everyone needs one here
	Required bool `json:"required"`
}

func (db *DB) SecondFactor(userID int64) (*SecondFactorState, error) {
	var s SecondFactorState
	var err error
	if s.Required, err = db.SecondFactorRequired(); err != nil {
		return nil, err
	}
	if s.Passkeys, err = db.Passkeys(userID); err != nil {
		return nil, err
	}
	var since sql.NullTime
	err = db.QueryRow(`SELECT enabled_at FROM totp WHERE user_id = ? AND secret IS NOT NULL`, userID).Scan(&since)
	if err != nil && err != sql.ErrNoRows {
		return nil, err
	}
	s.Codes = err == nil
	if since.Valid {
		s.Since = &since.Time
	}
	s.Enabled = s.Codes || len(s.Passkeys) > 0
	err = db.QueryRow(`SELECT COUNT(*) FROM recovery_codes WHERE user_id = ? AND used_at IS NULL`, userID).Scan(&s.RecoveryCodesLeft)
	return &s, err
}

const metaFactorRequired = "second_factor_required"

// SecondFactorRequired says whether everyone needs a second factor. Who has
// none sets one up at their next sign-in; sessions go on.
func (db *DB) SecondFactorRequired() (bool, error) { return factorRequired(db) }

func factorRequired(q querier) (required bool, err error) {
	err = q.QueryRow(`SELECT EXISTS (SELECT 1 FROM docktrine_meta WHERE key = ? AND value = 'true')`, metaFactorRequired).Scan(&required)
	return required, err
}

// SetSecondFactorRequired changes that. Not requiring one any more is
// recorded as an event.
func (db *DB) SetSecondFactorRequired(required bool, by string) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	before, err := factorRequired(tx)
	if err != nil || before == required {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO docktrine_meta (key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, metaFactorRequired, strconv.FormatBool(required)); err != nil {
		return err
	}
	if !required {
		if err := recordEvent(tx, AlertFactorRemoved, "everyone", AlertWarning,
			"A second factor isn't required any more: new sign-ins can do with only a password. Changed by "+by); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func hasFactor(q querier, userID int64) (has bool, err error) {
	err = q.QueryRow(`SELECT `+hasFactorSQL+` FROM users WHERE id = ?`, userID).Scan(&has)
	return has, err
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
		return enableTOTP(tx, userID, pending, step)
	})
}

func enableTOTP(tx *sql.Tx, userID int64, pending []byte, step int64) error {
	result, err := tx.Exec(`UPDATE totp SET secret = pending, enabled_at = CURRENT_TIMESTAMP, last_step = ?,
		pending = NULL, pending_expires_at = NULL WHERE user_id = ? AND pending = ?`, step, userID, pending)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return errors.Join(ErrNoTOTPSetup, err)
	}
	return nil
}

// RenewRecoveryCodes replaces someone's recovery codes, and ends their
// other sessions.
func (db *DB) RenewRecoveryCodes(userID, keepSession int64) ([]string, error) {
	return db.changeFactor(userID, keepSession, func(tx *sql.Tx) error {
		if has, err := hasFactor(tx, userID); err != nil || !has {
			return errors.Join(ErrNoSecondFactor, err)
		}
		return nil
	})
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
	codes, err := newRecoveryCodes(tx, userID)
	if err != nil {
		return nil, err
	}
	if err := endSessions(tx, userID, keepSession); err != nil {
		return nil, err
	}
	return codes, tx.Commit()
}

// newRecoveryCodes replaces someone's recovery codes.
func newRecoveryCodes(tx *sql.Tx, userID int64) ([]string, error) {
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
	return codes, nil
}

// EnrolTOTP is EnableTOTP for someone who has to set up a second factor to
// sign in: it finishes their pending sign-in, and returns the session's
// token as well.
func (db *DB) EnrolTOTP(token string, userID int64, pending []byte, step int64, userAgent string) (session string, codes []string, err error) {
	return db.enrol(token, userID, userAgent, func(tx *sql.Tx) error {
		return enableTOTP(tx, userID, pending, step)
	})
}

// enrol gives someone who is signing in their first second factor, and
// then a session. Only the first: whoever has nothing but the password
// can't add one next to the owner's.
func (db *DB) enrol(token string, userID int64, userAgent string, add func(*sql.Tx) error) (session string, codes []string, err error) {
	tx, err := db.Begin()
	if err != nil {
		return "", nil, err
	}
	defer tx.Rollback()
	if ok, err := takePendingSignIn(tx, token, userID); err != nil || !ok {
		return "", nil, errors.Join(ErrSignInEnded, err)
	}
	if has, err := hasFactor(tx, userID); err != nil || has {
		return "", nil, errors.Join(ErrSignInEnded, err)
	}
	if err := add(tx); err != nil {
		return "", nil, err
	}
	if codes, err = newRecoveryCodes(tx, userID); err != nil {
		return "", nil, err
	}
	if err := endSessions(tx, userID, 0); err != nil {
		return "", nil, err
	}
	if session, err = createSession(tx, userID, userAgent); err != nil {
		return "", nil, err
	}
	if err := tx.Commit(); err != nil {
		return "", nil, err
	}
	return session, codes, db.TouchUser(userID)
}

func takePendingSignIn(tx *sql.Tx, token string, userID int64) (bool, error) {
	result, err := tx.Exec(`DELETE FROM pending_sign_ins WHERE token_hash = ? AND user_id = ? AND expires_at > ?`,
		hashToken(token), userID, time.Now().UTC())
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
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

// RemoveSecondFactor makes the password enough again: it removes codes,
// passkeys and recovery codes, ends the person's sessions and records an
// event. False when they had no second factor.
func (db *DB) RemoveSecondFactor(userID int64, by string) (bool, error) {
	return db.removeFactor(userID, 0, false, "their second factor", by, `DELETE FROM totp WHERE user_id = ?`, `DELETE FROM passkeys WHERE user_id = ?`)
}

// RemoveTOTP turns off someone's authenticator codes, and ends their other
// sessions. False when they were off; ErrFactorRequired when they have
// nothing else and need something.
func (db *DB) RemoveTOTP(userID, keepSession int64, by string) (bool, error) {
	return db.removeFactor(userID, keepSession, true, "authenticator codes", by, `DELETE FROM totp WHERE user_id = ? AND secret IS NOT NULL`)
}

// removeFactor runs the deletes, each with the user's ID, and removes the
// recovery codes too when no factor is left.
func (db *DB) removeFactor(userID, keepSession int64, keepRequired bool, what, by string, deletes ...string) (bool, error) {
	tx, err := db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var name string
	err = tx.QueryRow(`SELECT username FROM users WHERE id = ? AND `+hasFactorSQL, userID).Scan(&name)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var removed int64
	for _, q := range deletes {
		result, err := tx.Exec(q, userID)
		if err != nil {
			return false, err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return false, err
		}
		removed += n
	}
	if removed == 0 {
		return false, nil
	}
	left, err := hasFactor(tx, userID)
	if err != nil {
		return false, err
	}
	message := name + " removed " + what + " and still has a second factor"
	if !left {
		if required, err := factorRequired(tx); err != nil {
			return false, err
		} else if required && keepRequired {
			return false, ErrFactorRequired
		}
		if _, err := tx.Exec(`DELETE FROM recovery_codes WHERE user_id = ?`, userID); err != nil {
			return false, err
		}
		message = name + " has no second factor any more: their password is enough to sign in"
	}
	if err := endSessions(tx, userID, keepSession); err != nil {
		return false, err
	}
	if err := recordEvent(tx, AlertFactorRemoved, name, AlertWarning, message+". Removed by "+by); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// CreatePendingSignIn remembers that someone gave the right password, and
// returns the token to finish signing in with, within lifetime. It isn't a
// session: only what finishes or cancels a sign-in takes it.
func (db *DB) CreatePendingSignIn(userID int64, lifetime time.Duration) (string, error) {
	token, err := randomToken("")
	if err != nil {
		return "", err
	}
	now := time.Now().UTC()
	if _, err := db.Exec(`DELETE FROM pending_sign_ins WHERE expires_at <= ?`, now); err != nil {
		return "", err
	}
	_, err = db.Exec(`INSERT INTO pending_sign_ins (user_id, token_hash, expires_at) VALUES (?, ?, ?)`,
		userID, hashToken(token), now.Add(lifetime))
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
	if ok, err := takePendingSignIn(tx, token, userID); err != nil || !ok {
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
);
CREATE TABLE IF NOT EXISTS passkeys (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	name TEXT NOT NULL,
	-- The one it was made on: browsers offer it nowhere else
	hostname TEXT NOT NULL,
	credential_id BLOB UNIQUE NOT NULL,
	-- Its public key, counter and flags, as JSON
	credential BLOB NOT NULL,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	last_used_at DATETIME
);
-- Challenges that were answered, until they expire: each works once
CREATE TABLE IF NOT EXISTS used_challenges (
	challenge TEXT PRIMARY KEY,
	expires_at DATETIME NOT NULL
)`
