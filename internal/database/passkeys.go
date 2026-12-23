package database

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	MaxPasskeys         = 20
	maxPasskeyNameChars = 64
)

var (
	ErrPasskeyName    = fmt.Errorf("give the passkey a name of up to %d characters", maxPasskeyNameChars)
	ErrPasskeyExists  = errors.New("this passkey was already added")
	ErrPasskeyLimit   = fmt.Errorf("you have %d passkeys, the most there can be; remove one first", MaxPasskeys)
	ErrPasskeyChanged = errors.New("this passkey was used or removed at the same moment; try again")
)

// Passkey signs its owner in without a password: the device that holds it
// checks a fingerprint, face or PIN first.
type Passkey struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	// It only works where Docktrine is opened at this hostname
	Hostname   string     `json:"hostname"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`

	UserID       int64  `json:"-"`
	CredentialID []byte `json:"-"`
	// The library's record, as JSON; the database doesn't look inside
	Credential []byte `json:"-"`
}

// Challenge is what a passkey signed. Each is taken once, by the change it
// was made for.
type Challenge struct {
	Value   string
	Expires time.Time
}

const passkeyColumns = `id, name, hostname, created_at, last_used_at, user_id, credential_id, credential`

func scanPasskey(row interface{ Scan(...any) error }) (*Passkey, error) {
	var p Passkey
	var used sql.NullTime
	if err := row.Scan(&p.ID, &p.Name, &p.Hostname, &p.CreatedAt, &used, &p.UserID, &p.CredentialID, &p.Credential); err != nil {
		return nil, err
	}
	if used.Valid {
		p.LastUsedAt = &used.Time
	}
	return &p, nil
}

// Passkeys returns someone's passkeys, oldest first.
func (db *DB) Passkeys(userID int64) ([]Passkey, error) {
	rows, err := db.Query(`SELECT `+passkeyColumns+` FROM passkeys WHERE user_id = ? ORDER BY id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []Passkey{}
	for rows.Next() {
		p, err := scanPasskey(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, *p)
	}
	return list, rows.Err()
}

// PasskeyByCredential returns the passkey a browser answered with, or nil.
func (db *DB) PasskeyByCredential(credentialID []byte) (*Passkey, error) {
	p, err := scanPasskey(db.QueryRow(`SELECT `+passkeyColumns+` FROM passkeys WHERE credential_id = ?`, credentialID))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return p, err
}

// AddPasskey gives someone another passkey, and ends their other sessions.
// It returns recovery codes when it's their first second factor.
func (db *DB) AddPasskey(p *Passkey, ch Challenge, keepSession int64) ([]string, error) {
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	had, err := hasFactor(tx, p.UserID)
	if err != nil {
		return nil, err
	}
	if err := addPasskey(tx, p, ch); err != nil {
		return nil, err
	}
	codes := []string{}
	if !had {
		if codes, err = newRecoveryCodes(tx, p.UserID); err != nil {
			return nil, err
		}
	}
	if err := endSessions(tx, p.UserID, keepSession); err != nil {
		return nil, err
	}
	return codes, tx.Commit()
}

// EnrolPasskey is AddPasskey for someone who has to set up a second factor
// to sign in; see EnrolTOTP.
func (db *DB) EnrolPasskey(token string, p *Passkey, ch Challenge, userAgent string) (session string, codes []string, err error) {
	return db.enrol(token, p.UserID, userAgent, func(tx *sql.Tx) error { return addPasskey(tx, p, ch) })
}

func addPasskey(tx *sql.Tx, p *Passkey, ch Challenge) error {
	p.Name = strings.TrimSpace(p.Name)
	if p.Name == "" || len([]rune(p.Name)) > maxPasskeyNameChars {
		return ErrPasskeyName
	}
	var n int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM passkeys WHERE user_id = ?`, p.UserID).Scan(&n); err != nil {
		return err
	}
	if n >= MaxPasskeys {
		return ErrPasskeyLimit
	}
	if err := takeChallenge(tx, ch); err != nil {
		return err
	}
	_, err := tx.Exec(`INSERT INTO passkeys (user_id, name, hostname, credential_id, credential) VALUES (?, ?, ?, ?, ?)`,
		p.UserID, p.Name, p.Hostname, p.CredentialID, p.Credential)
	if isUniqueViolation(err, "passkeys.credential_id") {
		return ErrPasskeyExists
	}
	return err
}

// takeChallenge uses up a challenge: an answer that was seen on the way
// can't be sent again.
func takeChallenge(tx *sql.Tx, ch Challenge) error {
	if _, err := tx.Exec(`DELETE FROM used_challenges WHERE expires_at <= ?`, time.Now().UTC()); err != nil {
		return err
	}
	_, err := tx.Exec(`INSERT INTO used_challenges (challenge, expires_at) VALUES (?, ?)`, ch.Value, ch.Expires.UTC())
	if isUniqueViolation(err, "used_challenges.challenge") {
		return ErrPasskeyChanged
	}
	return err
}

// usePasskey records that a passkey answered a challenge, with its record
// after that. ErrPasskeyChanged when either was used meanwhile.
func usePasskey(tx *sql.Tx, p *Passkey, after []byte, ch Challenge) error {
	if err := takeChallenge(tx, ch); err != nil {
		return err
	}
	result, err := tx.Exec(`UPDATE passkeys SET credential = ?, last_used_at = CURRENT_TIMESTAMP WHERE id = ? AND credential = ?`,
		after, p.ID, p.Credential)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return errors.Join(ErrPasskeyChanged, err)
	}
	return nil
}

// UsePasskey is for a passkey that confirmed something.
func (db *DB) UsePasskey(p *Passkey, after []byte, ch Challenge) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := usePasskey(tx, p, after, ch); err != nil {
		return err
	}
	return tx.Commit()
}

// SignInWithPasskey starts a session for a passkey's owner, and returns its
// token. A sign-in of theirs that waited for this (pending, or empty) ends.
func (db *DB) SignInWithPasskey(p *Passkey, after []byte, ch Challenge, pending, userAgent string) (string, error) {
	tx, err := db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	if err := usePasskey(tx, p, after, ch); err != nil {
		return "", err
	}
	if pending != "" {
		if _, err := takePendingSignIn(tx, pending, p.UserID); err != nil {
			return "", err
		}
	}
	session, err := createSession(tx, p.UserID, userAgent)
	if err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return session, db.TouchUser(p.UserID)
}

// RemovePasskey removes one of someone's passkeys, and ends their other
// sessions. False when it isn't theirs; ErrFactorRequired as RemoveTOTP.
func (db *DB) RemovePasskey(p *Passkey, keepSession int64, by string) (bool, error) {
	return db.removeFactor(p.UserID, keepSession, true, fmt.Sprintf("the passkey %q", p.Name), by,
		fmt.Sprintf(`DELETE FROM passkeys WHERE user_id = ? AND id = %d`, p.ID))
}
