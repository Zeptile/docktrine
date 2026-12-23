package database

import (
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"time"
)

// Approvals: a sensitive request made with an API key waits for the key's
// owner to approve that exact request in the browser (design:
// docs/roadmap/security.md#approvals-for-keys). Keys that are unattended,
// for CI, don't wait.

const (
	// ApprovalLifetime is how long a request can be approved and then sent
	// again, from when it was first made.
	ApprovalLifetime = 10 * time.Minute
	// maxWaitingApprovals is how many a key can have at a time, so one that
	// leaked can't bury the request its owner expects.
	maxWaitingApprovals = 10
)

var (
	ErrApprovalDenied   = errors.New("the key's owner denied this request")
	ErrTooManyApprovals = errors.New("too many requests of this API key wait for approval")
	ErrApprovalGone     = errors.New("this request doesn't wait for approval any more")
)

// Approval states.
const (
	ApprovalWaiting  = "waiting"
	ApprovalApproved = "approved"
	ApprovalDenied   = "denied"
	ApprovalUsed     = "used"
	ApprovalExpired  = "expired"
)

// ApprovalRequest is a request as it was sent: what an approval is for.
type ApprovalRequest struct {
	KeyID       int64
	Method      string
	URL         string // path and query
	ContentType string
	Body        []byte
}

// hash changes with anything about the request. Each part goes in with its
// length, so none can pass for the start of the next.
func (r ApprovalRequest) hash() string {
	h := sha256.New()
	for _, part := range [][]byte{[]byte(r.Method), []byte(r.URL), []byte(r.ContentType), r.Body} {
		binary.Write(h, binary.BigEndian, uint64(len(part)))
		h.Write(part)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Approval is a request waiting for a key's owner, or what became of it.
type Approval struct {
	ID      string
	KeyID   int64
	KeyName string
	OwnerID int64
	// The audit log's name for it, and why it's sensitive
	Action string
	Reason string
	Method string
	URL    string
	// Empty once it was used or denied
	Body      string
	IP        string
	CreatedAt time.Time
	ExpiresAt time.Time
	Status    string
}

const approvalSelect = `SELECT a.id, a.key_id, k.name, k.user_id, a.action, a.reason, a.method, a.url, a.body, a.ip,
	a.created_at, a.expires_at, a.approved_at IS NOT NULL, a.denied_at IS NOT NULL, a.used_at IS NOT NULL
	FROM approvals a JOIN api_keys k ON k.id = a.key_id`

func scanApproval(row interface{ Scan(...any) error }) (*Approval, error) {
	var a Approval
	var owner sql.NullInt64
	var approved, denied, used bool
	if err := row.Scan(&a.ID, &a.KeyID, &a.KeyName, &owner, &a.Action, &a.Reason, &a.Method, &a.URL, &a.Body, &a.IP,
		&a.CreatedAt, &a.ExpiresAt, &approved, &denied, &used); err != nil {
		return nil, err
	}
	a.OwnerID = owner.Int64
	switch {
	case used:
		a.Status = ApprovalUsed
	case denied:
		a.Status = ApprovalDenied
	case !a.ExpiresAt.After(time.Now()):
		a.Status = ApprovalExpired
	case approved:
		a.Status = ApprovalApproved
	default:
		a.Status = ApprovalWaiting
	}
	return &a, nil
}

// GetApproval returns an approval, or nil.
func (db *DB) GetApproval(id string) (*Approval, error) {
	a, err := scanApproval(db.QueryRow(approvalSelect+` WHERE a.id = ?`, id))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return a, err
}

// AskApproval records a request that waits for its key's owner. The same
// request made again while it waits is the same approval; one that was
// denied can't be asked for again until it lapses (ErrApprovalDenied, with
// the approval).
func (db *DB) AskApproval(r ApprovalRequest, action, reason, ip string) (*Approval, error) {
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	now := time.Now().UTC()
	// Kept a while after they lapse, so the page and the CLI can say so
	if _, err := tx.Exec(`DELETE FROM approvals WHERE expires_at <= ?`, now.Add(-time.Hour)); err != nil {
		return nil, err
	}
	hash := r.hash()
	a, err := scanApproval(tx.QueryRow(approvalSelect+` WHERE a.key_id = ? AND a.request_hash = ? AND a.used_at IS NULL AND a.expires_at > ?
		ORDER BY a.created_at DESC LIMIT 1`, r.KeyID, hash, now))
	if err == nil {
		if a.Status == ApprovalDenied {
			return a, ErrApprovalDenied
		}
		// What a stack reaches can differ from when it was first asked
		a.Reason = reason
		if _, err := tx.Exec(`UPDATE approvals SET reason = ? WHERE id = ?`, reason, a.ID); err != nil {
			return nil, err
		}
		return a, tx.Commit()
	}
	if err != sql.ErrNoRows {
		return nil, err
	}
	var waiting int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM approvals WHERE key_id = ? AND used_at IS NULL AND expires_at > ?`, r.KeyID, now).Scan(&waiting); err != nil {
		return nil, err
	}
	if waiting >= maxWaitingApprovals {
		return nil, ErrTooManyApprovals
	}
	id, err := randomToken("")
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`INSERT INTO approvals (id, key_id, request_hash, action, reason, method, url, body, ip, created_at, expires_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, id, r.KeyID, hash, action, reason, r.Method, r.URL, string(r.Body), ip,
		now, now.Add(ApprovalLifetime)); err != nil {
		return nil, fmt.Errorf("recording what waits for approval: %w", err)
	}
	if a, err = scanApproval(tx.QueryRow(approvalSelect+` WHERE a.id = ?`, id)); err != nil {
		return nil, err
	}
	return a, tx.Commit()
}

// DecideApproval approves or denies a request, as the owner of its key.
// ErrApprovalGone when it's not theirs, or doesn't wait any more.
func (db *DB) DecideApproval(id string, ownerID int64, approve bool) error {
	set := `denied_at = ?, body = ''`
	if approve {
		set = `approved_at = ?`
	}
	now := time.Now().UTC()
	res, err := db.Exec(`UPDATE approvals SET `+set+` WHERE id = ? AND approved_at IS NULL AND denied_at IS NULL AND used_at IS NULL
		AND expires_at > ? AND key_id IN (SELECT id FROM api_keys WHERE user_id = ?)`, now, id, now, ownerID)
	return approvalChanged(res, err)
}

func approvalChanged(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrApprovalGone
	}
	return nil
}

// HasApproval says whether the key has any approval to use, which spares
// other requests the hashing.
func (db *DB) HasApproval(keyID int64) (has bool, err error) {
	err = db.QueryRow(`SELECT EXISTS (SELECT 1 FROM approvals WHERE key_id = ? AND approved_at IS NOT NULL AND used_at IS NULL
		AND denied_at IS NULL AND expires_at > ?)`, keyID, time.Now().UTC()).Scan(&has)
	return has, err
}

// UseApproval spends the approval of exactly this request, if there is one.
// Of two requests at the same time, one gets it.
func (db *DB) UseApproval(r ApprovalRequest) (bool, error) {
	now := time.Now().UTC()
	res, err := db.Exec(`UPDATE approvals SET used_at = ?, body = '' WHERE id = (SELECT id FROM approvals WHERE key_id = ? AND request_hash = ?
		AND approved_at IS NOT NULL AND used_at IS NULL AND denied_at IS NULL AND expires_at > ? LIMIT 1)`, now, r.KeyID, r.hash(), now)
	err = approvalChanged(res, err)
	if errors.Is(err, ErrApprovalGone) {
		return false, nil
	}
	return err == nil, err
}

const approvalsTable = `CREATE TABLE IF NOT EXISTS approvals (
	id TEXT PRIMARY KEY,
	key_id INTEGER NOT NULL REFERENCES api_keys(id) ON DELETE CASCADE,
	-- Of the method, path, query, content type and body
	request_hash TEXT NOT NULL,
	action TEXT NOT NULL,
	reason TEXT NOT NULL,
	method TEXT NOT NULL,
	url TEXT NOT NULL,
	body TEXT NOT NULL,
	ip TEXT NOT NULL,
	created_at DATETIME NOT NULL,
	expires_at DATETIME NOT NULL,
	approved_at DATETIME,
	denied_at DATETIME,
	used_at DATETIME
);
CREATE INDEX IF NOT EXISTS approvals_key ON approvals (key_id, request_hash)`
