package database

import (
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const (
	InviteLifetime   = 7 * 24 * time.Hour
	SessionLifetime  = 30 * 24 * time.Hour
	MinPasswordChars = 10
)

var (
	ErrUsernameTaken   = errors.New("a user with this username already exists")
	ErrInvalidUsername = errors.New("usernames use lowercase letters, digits, dots, dashes and underscores, up to 32 characters")
	ErrLastAdmin       = errors.New("there must always be at least one active user who can manage access everywhere")
	ErrSuspendSelf     = errors.New("you can't suspend yourself")
	ErrWeakPassword    = fmt.Errorf("passwords need at least %d characters", MinPasswordChars)
	ErrWrongPassword   = errors.New("the current password is wrong")
)

var usernamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,31}$`)

type User struct {
	ID          int64      `json:"id"`
	Username    string     `json:"username"`
	DisplayName string     `json:"display_name"`
	CreatedAt   time.Time  `json:"created_at"`
	LastSeenAt  *time.Time `json:"last_seen_at"`
	// Invited users haven't chosen a password yet
	Invited         bool       `json:"invited"`
	InviteExpiresAt *time.Time `json:"invite_expires_at,omitempty"`
	// Suspended users can't sign in, and their sessions and keys are refused
	SuspendedAt   *time.Time `json:"suspended_at,omitempty"`
	SuspendedBy   string     `json:"suspended_by,omitempty"`
	SuspendReason string     `json:"suspend_reason,omitempty"`

	// Has authenticator codes or a passkey: the password alone isn't enough
	SecondFactor bool `json:"second_factor"`

	passwordHash string
}

// Name is how the user appears in deploy history and the UI.
func (u *User) Name() string {
	if u.DisplayName != "" {
		return u.DisplayName
	}
	return u.Username
}

const userColumns = `id, username, display_name, created_at, last_seen_at,
	COALESCE(password_hash, ''), invite_expires_at, suspended_at,
	COALESCE(suspended_by, ''), COALESCE(suspend_reason, ''),
	` + hasFactorSQL

func scanUser(row interface{ Scan(...any) error }) (*User, error) {
	var u User
	var lastSeen, inviteExpires, suspended sql.NullTime
	if err := row.Scan(&u.ID, &u.Username, &u.DisplayName, &u.CreatedAt, &lastSeen,
		&u.passwordHash, &inviteExpires, &suspended, &u.SuspendedBy, &u.SuspendReason, &u.SecondFactor); err != nil {
		return nil, err
	}
	if suspended.Valid {
		u.SuspendedAt = &suspended.Time
	}
	if lastSeen.Valid {
		u.LastSeenAt = &lastSeen.Time
	}
	u.Invited = u.passwordHash == ""
	if u.Invited && inviteExpires.Valid {
		u.InviteExpiresAt = &inviteExpires.Time
	}
	return &u, nil
}

func (db *DB) queryUser(where string, args ...any) (*User, error) {
	u, err := scanUser(db.QueryRow(`SELECT `+userColumns+` FROM users WHERE `+where, args...))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return u, err
}

func (db *DB) GetUser(id int64) (*User, error) {
	return db.queryUser(`id = ?`, id)
}

func (db *DB) GetUserByUsername(username string) (*User, error) {
	return db.queryUser(`username = ?`, strings.ToLower(strings.TrimSpace(username)))
}

func (db *DB) ListUsers() ([]User, error) {
	rows, err := db.Query(`SELECT ` + userColumns + ` FROM users ORDER BY username`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	users := []User{}
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		users = append(users, *u)
	}
	return users, rows.Err()
}

func (db *DB) CountUsers() (int, error) {
	var n int
	err := db.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&n)
	return n, err
}

// NewGrant is a role to give on a scope, by role name.
type NewGrant struct {
	Role  string `json:"role"`
	Scope string `json:"scope"`
}

// CreateUser adds a user who signs in once they open the returned invite
// token and choose a password, with their initial grants and teams.
func (db *DB) CreateUser(username, displayName string, grants []NewGrant, teams []int64, by string) (*User, string, error) {
	username = strings.ToLower(strings.TrimSpace(username))
	if !usernamePattern.MatchString(username) {
		return nil, "", ErrInvalidUsername
	}
	token, err := randomToken("")
	if err != nil {
		return nil, "", err
	}

	tx, err := db.Begin()
	if err != nil {
		return nil, "", err
	}
	defer tx.Rollback()

	result, err := tx.Exec(`
		INSERT INTO users (username, display_name, role, invite_hash, invite_expires_at)
		VALUES (?, ?, '', ?, ?)`,
		username, strings.TrimSpace(displayName), hashToken(token), time.Now().Add(InviteLifetime))
	if isUniqueViolation(err, "users.username") {
		return nil, "", ErrUsernameTaken
	}
	if err != nil {
		return nil, "", err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return nil, "", err
	}
	err = announceAccess(tx, by, func() ([]gain, error) {
		for _, g := range grants {
			if _, err := addGrant(tx, &id, nil, g, by); err != nil {
				return nil, err
			}
		}
		// All of a new user's access is one event
		all := gain{subject: username}
		if len(grants) > 0 {
			g, err := grantGain(tx, &id, nil, grants)
			if err != nil {
				return nil, err
			}
			all.message = g.message
		}
		for _, team := range teams {
			if err := addTeamMember(tx, team, id); err != nil {
				return nil, err
			}
			g, ok, err := teamGain(tx, team, id)
			if err != nil {
				return nil, err
			}
			if ok && all.message != "" {
				all.message += "; "
			}
			if ok {
				all.message += g.message
			}
		}
		if all.message == "" {
			return nil, nil
		}
		return []gain{all}, nil
	})
	if err != nil {
		return nil, "", err
	}
	if err := tx.Commit(); err != nil {
		return nil, "", err
	}
	u, err := db.GetUser(id)
	return u, token, err
}

// ResetUserPassword clears a user's password, signs them out everywhere and
// returns a new invite token for choosing another one.
func (db *DB) ResetUserPassword(id int64) (string, error) {
	token, err := randomToken("")
	if err != nil {
		return "", err
	}
	tx, err := db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()

	result, err := tx.Exec(`
		UPDATE users SET password_hash = NULL, invite_hash = ?, invite_expires_at = ? WHERE id = ?`,
		hashToken(token), time.Now().Add(InviteLifetime), id)
	if err != nil {
		return "", err
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return "", sql.ErrNoRows
	}
	if err := endSessions(tx, id, 0); err != nil {
		return "", err
	}
	return token, tx.Commit()
}

// GetUserByInvite returns the user an unexpired invite token belongs to.
func (db *DB) GetUserByInvite(token string) (*User, error) {
	return db.queryUser(`invite_hash = ? AND invite_expires_at > ?`, hashToken(token), time.Now())
}

// AcceptInvite sets the password of the invite's user and consumes the invite.
func (db *DB) AcceptInvite(token, password string) (*User, error) {
	u, err := db.GetUserByInvite(token)
	if err != nil || u == nil {
		return nil, err
	}
	hash, err := hashPassword(password)
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec(`
		UPDATE users SET password_hash = ?, invite_hash = NULL, invite_expires_at = NULL WHERE id = ?`,
		hash, u.ID); err != nil {
		return nil, err
	}
	return db.GetUser(u.ID)
}

func hashPassword(password string) (string, error) {
	if len([]rune(password)) < MinPasswordChars {
		return "", ErrWeakPassword
	}
	// bcrypt ignores everything past 72 bytes
	if len(password) > 72 {
		return "", errors.New("passwords can be at most 72 bytes")
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	return string(hash), err
}

// A hash of a random password, compared against when the username doesn't
// exist so the response takes as long as for a real user.
var dummyHash, _ = bcrypt.GenerateFromPassword([]byte("docktrine-no-such-user"), bcrypt.DefaultCost)

// CheckPassword returns the user if username and password match.
func (db *DB) CheckPassword(username, password string) (*User, error) {
	u, err := db.GetUserByUsername(username)
	if err != nil {
		return nil, err
	}
	if u == nil || u.passwordHash == "" {
		bcrypt.CompareHashAndPassword(dummyHash, []byte(password))
		return nil, nil
	}
	if bcrypt.CompareHashAndPassword([]byte(u.passwordHash), []byte(password)) != nil {
		return nil, nil
	}
	// Right password: the caller tells a suspended user why they can't sign in
	return u, nil
}

// ChangePassword sets a new password after checking the current one, and
// signs out every other session.
func (db *DB) ChangePassword(id int64, current, next string, keepSession int64) error {
	u, err := db.GetUser(id)
	if err != nil {
		return err
	}
	if u == nil || bcrypt.CompareHashAndPassword([]byte(u.passwordHash), []byte(current)) != nil {
		return ErrWrongPassword
	}
	hash, err := hashPassword(next)
	if err != nil {
		return err
	}
	if _, err := db.Exec(`UPDATE users SET password_hash = ? WHERE id = ?`, hash, id); err != nil {
		return err
	}
	return endSessions(db, id, keepSession)
}

// UpdateUser changes a user's display name. Returns false if no user has
// this ID.
func (db *DB) UpdateUser(id int64, displayName string) (bool, error) {
	result, err := db.Exec(`UPDATE users SET display_name = ? WHERE id = ?`, strings.TrimSpace(displayName), id)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n > 0, err
}

// SuspendUser stops a user from signing in and signs them out everywhere;
// their API keys are refused while suspended. Grants, teams and history
// are kept. Returns false if no user has this ID.
func (db *DB) SuspendUser(id int64, by, reason string) (bool, error) {
	found := false
	err := db.guardManagers(func(tx *sql.Tx) error {
		result, err := tx.Exec(`
			UPDATE users SET suspended_at = CURRENT_TIMESTAMP, suspended_by = ?, suspend_reason = ?
			WHERE id = ? AND suspended_at IS NULL`, by, strings.TrimSpace(reason), id)
		if err != nil {
			return err
		}
		if n, _ := result.RowsAffected(); n == 0 {
			var exists int
			tx.QueryRow(`SELECT COUNT(*) FROM users WHERE id = ?`, id).Scan(&exists)
			found = exists > 0
			return nil
		}
		found = true
		return endSessions(tx, id, 0)
	})
	return found, err
}

// ReinstateUser lifts a suspension.
func (db *DB) ReinstateUser(id int64) (bool, error) {
	result, err := db.Exec(`
		UPDATE users SET suspended_at = NULL, suspended_by = NULL, suspend_reason = NULL WHERE id = ?`, id)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n > 0, err
}

// DeleteUser removes a user along with their sessions, grants, team
// memberships and API keys.
func (db *DB) DeleteUser(id int64) (bool, error) {
	found := false
	err := db.guardManagers(func(tx *sql.Tx) error {
		result, err := tx.Exec(`DELETE FROM users WHERE id = ?`, id)
		if err != nil {
			return err
		}
		n, _ := result.RowsAffected()
		found = n > 0
		return nil
	})
	return found, err
}

// TouchUser records activity, at most once a minute.
func (db *DB) TouchUser(id int64) error {
	_, err := db.Exec(`
		UPDATE users SET last_seen_at = CURRENT_TIMESTAMP
		WHERE id = ? AND (last_seen_at IS NULL OR last_seen_at < datetime('now', '-1 minute'))`, id)
	return err
}

type Session struct {
	ID        int64     `json:"id"`
	UserID    int64     `json:"-"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
	UserAgent string    `json:"user_agent"`
	// When the person last proved that it's them, by signing in or
	// confirming; nil for sessions from before that was recorded
	ConfirmedAt *time.Time `json:"confirmed_at,omitempty"`
}

// ConfirmationLifetime is how long signing in, or confirming, is enough for
// sensitive actions.
const ConfirmationLifetime = 5 * time.Minute

// Confirmed says whether the person proved that it's them lately.
func (s *Session) Confirmed(now time.Time) bool {
	return s.ConfirmedAt != nil && now.Sub(*s.ConfirmedAt) < ConfirmationLifetime
}

// ConfirmSession records that a session's person just proved that it's them.
func (db *DB) ConfirmSession(id int64) error {
	_, err := db.Exec(`UPDATE sessions SET confirmed_at = ? WHERE id = ?`, time.Now().UTC(), id)
	return err
}

// CreateSession signs a user in and returns the session token for the cookie.
func (db *DB) CreateSession(userID int64, userAgent string) (string, error) {
	token, err := createSession(db, userID, userAgent)
	if err != nil {
		return "", err
	}
	return token, db.TouchUser(userID)
}

func createSession(db execer, userID int64, userAgent string) (string, error) {
	token, err := randomToken("")
	if err != nil {
		return "", err
	}
	if len(userAgent) > 200 {
		userAgent = userAgent[:200]
	}
	_, err = db.Exec(`
		INSERT INTO sessions (user_id, token_hash, expires_at, user_agent, confirmed_at) VALUES (?, ?, ?, ?, ?)`,
		userID, hashToken(token), time.Now().Add(SessionLifetime), userAgent, time.Now().UTC())
	return token, err
}

// AuthenticateSession returns the session and user for a cookie token, or
// nils if it is unknown or expired.
func (db *DB) AuthenticateSession(token string) (*Session, *User, error) {
	var s Session
	var confirmed sql.NullTime
	err := db.QueryRow(`
		SELECT id, user_id, created_at, expires_at, COALESCE(user_agent, ''), confirmed_at FROM sessions
		WHERE token_hash = ? AND expires_at > ?`, hashToken(token), time.Now()).
		Scan(&s.ID, &s.UserID, &s.CreatedAt, &s.ExpiresAt, &s.UserAgent, &confirmed)
	if err == sql.ErrNoRows {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if confirmed.Valid {
		s.ConfirmedAt = &confirmed.Time
	}
	u, err := db.GetUser(s.UserID)
	if err != nil || u == nil || u.SuspendedAt != nil {
		return nil, nil, err
	}
	return &s, u, nil
}

func (db *DB) DeleteSession(token string) error {
	_, err := db.Exec(`DELETE FROM sessions WHERE token_hash = ?`, hashToken(token))
	return err
}

func (db *DB) DeleteExpiredSessions() error {
	_, err := db.Exec(`DELETE FROM sessions WHERE expires_at <= ?`, time.Now())
	return err
}

const usersTables = `CREATE TABLE IF NOT EXISTS users (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	username TEXT UNIQUE NOT NULL,
	display_name TEXT NOT NULL DEFAULT '',
	-- Before grants, each user had one role; kept for the upgrade only
	role TEXT NOT NULL DEFAULT '',
	password_hash TEXT,
	invite_hash TEXT UNIQUE,
	invite_expires_at DATETIME,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	last_seen_at DATETIME
);
CREATE TABLE IF NOT EXISTS sessions (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	token_hash TEXT UNIQUE NOT NULL,
	user_agent TEXT,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	expires_at DATETIME NOT NULL,
	confirmed_at DATETIME
)`
