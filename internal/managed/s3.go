package managed

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/logger"
)

// S3 is a second place for snapshots and the log, which outlives the node.
// It's tested from the node before anything is saved, and used once someone
// has shown that they saved its encryption key.

const (
	defaultS3KeepDays = 30
	defaultS3Region   = "us-east-1"
	// Getting the tools may be part of it
	tryTimeout = 90 * time.Second
	// The checks each minute
	joinTimeout = 60 * time.Second
	// How long after S3 is out of the way the disk may still be short: the
	// log goes with PostgreSQL's next checkpoint
	drainFor = 10 * time.Minute
)

// S3Request is where a bucket is and what opens it. What is left out stays
// as it is.
type S3Request struct {
	// https://s3.example.com, or with a port
	Endpoint string `json:"endpoint"`
	Region   string `json:"region"`
	Bucket   string `json:"bucket"`
	// The folder in it, the database's name by default
	Path      string `json:"path"`
	AccessKey string `json:"access_key"`
	SecretKey string `json:"secret_key"`
	// A private certificate authority, as PEM; "none" for the public ones
	CACert string `json:"ca_cert"`
	// The encryption key of snapshots that are there already
	Key      string `json:"key"`
	KeepDays int    `json:"keep_days"`
	// HH:MM, UTC
	DailyAt string `json:"daily_at"`
}

// NewS3Key is the encryption key of a new target, in the only answer that
// has it.
type NewS3Key struct {
	Key string `json:"key"`
	// A text to save, with the key and what else it takes to restore
	// without Docktrine, but for the keys of the bucket
	Recovery string `json:"recovery"`
}

var (
	bucketPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{1,62}$`)
	hostPattern   = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]*[A-Za-z0-9])?$`)
	regionPattern = regexp.MustCompile(`^[A-Za-z0-9-]{1,40}$`)
	pathPattern   = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9._-]*(/[A-Za-z0-9_-][A-Za-z0-9._-]*)*$`)
	// They go in a config file, as they are
	accessPattern = regexp.MustCompile(`^[\x21-\x7e]{1,256}$`)
	s3KeyPattern  = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

func invalid(format string, args ...any) error { return &InvalidError{fmt.Errorf(format, args...)} }

func checkS3(s *S3) error {
	u, err := url.Parse(s.Endpoint)
	if err == nil && u.Scheme == "http" {
		return invalid("the address has to be HTTPS: the tool for snapshots has no plain HTTP. A private certificate will do")
	}
	if err != nil || u.Scheme != "https" || !hostPattern.MatchString(u.Hostname()) || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.Trim(u.Path, "/") != "" {
		return invalid("the address has to be like https://s3.example.com, without the bucket")
	}
	s.Endpoint = "https://" + strings.ToLower(u.Host)
	switch {
	case !bucketPattern.MatchString(s.Bucket):
		return invalid("give the bucket's name, as the storage has it")
	case !regionPattern.MatchString(s.Region):
		return invalid("the region has to be like us-east-1")
	case len(s.Path) > 200 || !pathPattern.MatchString(s.Path):
		return invalid("the folder can have letters, digits, dots, dashes and slashes")
	case !accessPattern.MatchString(s.AccessKey) || !accessPattern.MatchString(s.SecretKey):
		return invalid("give the access key and the secret key, without spaces")
	case !s3KeyPattern.MatchString(s.Key):
		return invalid("the encryption key has 64 digits and letters from a to f")
	}
	if s.CACert != "" {
		block, rest := pem.Decode([]byte(s.CACert))
		if block == nil || block.Type != "CERTIFICATE" || len(s.CACert) > 64<<10 {
			return invalid("the certificate has to be PEM, beginning with -----BEGIN CERTIFICATE-----")
		}
		clean := ""
		for ; block != nil; block, rest = pem.Decode(rest) {
			// No private key that came along
			if block.Type != "CERTIFICATE" {
				return invalid("the certificate's file has more than certificates in it: %s", strings.ToLower(block.Type))
			}
			if _, err := x509.ParseCertificate(block.Bytes); err != nil {
				return invalid("the certificate can't be read: %w", err)
			}
			clean += string(pem.EncodeToMemory(&pem.Block{Type: block.Type, Bytes: block.Bytes}))
		}
		s.CACert = clean
	}
	return checkSchedule(s.KeepDays, "")
}

// openS3 is a target with its keys decrypted.
func (m *Manager) openS3(t *database.ManagedTarget) (*S3, error) {
	if m.net.Decrypt == nil {
		return nil, errors.New("there is nothing to decrypt the keys of S3 with")
	}
	data, err := m.net.Decrypt(t.Credentials)
	if err != nil {
		return nil, errors.New("the keys of S3 can't be decrypted: Docktrine's own secret key isn't the one they were saved with")
	}
	s := &S3{S3Settings: *t.S3, KeepDays: t.KeepDays}
	if err := json.Unmarshal([]byte(data), &s.S3Keys); err != nil {
		return nil, errors.New("the keys of S3 can't be read")
	}
	return s, nil
}

// SetS3 adds S3 to a database, or changes it, after a test from its node. A
// new one gets an encryption key, which is in this answer only; it's used
// once ConfirmS3 got that key back.
func (m *Manager) SetS3(ctx context.Context, d *database.ManagedDatabase, req S3Request) (*NewS3Key, error) {
	had, err := m.db.GetManagedS3(d.ID)
	if err != nil {
		return nil, err
	}
	s, t := S3{KeepDays: defaultS3KeepDays}, &database.ManagedTarget{DatabaseID: d.ID, DailyAt: "03:00", Unconfirmed: true}
	if had != nil {
		old, err := m.openS3(had)
		// With all of them given again it doesn't matter
		if err != nil && (req.AccessKey == "" || req.SecretKey == "" || req.Key == "") {
			return nil, err
		}
		if old != nil {
			s = *old
		} else {
			s.S3Settings, s.KeepDays = *had.S3, had.KeepDays
		}
		t.DailyAt, t.Unconfirmed = had.DailyAt, had.Unconfirmed
	}
	s.Endpoint = cmp.Or(strings.TrimSpace(req.Endpoint), s.Endpoint)
	s.Region = cmp.Or(strings.TrimSpace(req.Region), s.Region, defaultS3Region)
	s.Bucket = cmp.Or(strings.TrimSpace(req.Bucket), s.Bucket)
	s.Path = cmp.Or(strings.Trim(strings.TrimSpace(req.Path), "/"), s.Path, d.Name)
	s.AccessKey = cmp.Or(strings.TrimSpace(req.AccessKey), s.AccessKey)
	s.SecretKey = cmp.Or(strings.TrimSpace(req.SecretKey), s.SecretKey)
	s.CACert = cmp.Or(strings.TrimSpace(req.CACert), s.CACert)
	if req.CACert == "none" {
		s.CACert = ""
	}
	s.KeepDays, t.DailyAt = cmp.Or(req.KeepDays, s.KeepDays), cmp.Or(req.DailyAt, t.DailyAt)
	given := strings.ToLower(strings.Join(strings.Fields(req.Key), ""))
	switch {
	case !t.Unconfirmed && given != "" && given != s.Key:
		return nil, invalid("the key of snapshots can't be changed. Remove S3 from the database and add it again")
	case given != "":
		s.Key = given
	case t.Unconfirmed:
		// Nobody showed that they have the last one
		random := make([]byte, 32)
		if _, err := rand.Read(random); err != nil {
			return nil, err
		}
		s.Key = hex.EncodeToString(random)
	}
	if err := checkS3(&s); err != nil {
		return nil, err
	}
	if err := checkSchedule(s.KeepDays, t.DailyAt); err != nil {
		return nil, err
	}

	found, err := m.tryS3(ctx, d, s)
	where := s.Endpoint + "/" + s.Bucket + "/" + s.Path
	switch {
	case errors.Is(err, ErrWrongKey) && given != "":
		return nil, invalid("that key doesn't open the snapshots of %s that are in %s already", d.Name, where)
	case errors.Is(err, ErrWrongKey) && t.Unconfirmed:
		return nil, invalid("%s has snapshots of %s already, from before. Give their encryption key, or another folder", where, d.Name)
	case err != nil:
		return nil, err
	case had != nil && had.UsedBytes > 0 && !found:
		return nil, invalid("the snapshots of %s aren't in %s. To begin anew there, remove S3 from the database and add it again", d.Name, where)
	}

	t.KeepDays, t.S3 = s.KeepDays, &s.S3Settings
	if given != "" {
		t.Unconfirmed = false
	}
	data, err := json.Marshal(s.S3Keys)
	if err != nil {
		return nil, err
	}
	if m.net.Encrypt == nil {
		return nil, errors.New("there is nothing to encrypt the keys of S3 with")
	}
	if t.Credentials, err = m.net.Encrypt(string(data)); err != nil {
		return nil, err
	}
	if err := m.db.SaveManagedS3(t); err != nil {
		return nil, err
	}
	if t.Unconfirmed {
		return &NewS3Key{Key: s.Key, Recovery: recovery(d, s, time.Now())}, nil
	}
	m.lookSoon(d.ID)
	return nil, nil
}

func recovery(d *database.ManagedDatabase, s S3, now time.Time) string {
	return fmt.Sprintf(`Snapshots of the database %s in S3
Saved %s. Without the encryption key nobody can read them.
Keep this where your passwords are, and not on the server.

Encryption key: %s

Address:        %s
Region:         %s
Bucket:         %s
Folder:         %s
Stanza:         %s
PostgreSQL:     %s

The access key and the secret key of the bucket aren't in here.
Restoring without Docktrine: https://github.com/Zeptile/docktrine/blob/main/docs/databases.md#restore-from-s3-by-hand
`, d.Name, now.UTC().Format("2006-01-02"), s.Key, s.Endpoint, s.Region, s.Bucket, s.Path, d.Stanza, d.Version)
}

// ConfirmS3 begins to use S3, given its encryption key by whoever saved it.
func (m *Manager) ConfirmS3(d *database.ManagedDatabase, key string) error {
	t, err := m.needS3(d)
	if err != nil {
		return err
	}
	s, err := m.openS3(t)
	if err != nil {
		return err
	}
	key = strings.ToLower(strings.Join(strings.Fields(key), ""))
	if subtle.ConstantTimeCompare([]byte(key), []byte(s.Key)) != 1 {
		return invalid("that isn't the encryption key. If it's lost, set S3 up again for a new one: nothing was sent yet")
	}
	if !t.Unconfirmed {
		return nil
	}
	if err := m.db.ConfirmManagedS3(t); err != nil {
		return err
	}
	m.lookSoon(d.ID)
	return nil
}

// TestS3 tries the bucket as it is set up.
func (m *Manager) TestS3(ctx context.Context, d *database.ManagedDatabase) error {
	t, err := m.needS3(d)
	if err != nil {
		return err
	}
	s, err := m.openS3(t)
	if err != nil {
		return err
	}
	if _, err := m.tryS3(ctx, d, *s); err != nil {
		return err
	}
	if !t.Unconfirmed && !t.Sends() {
		m.lookSoon(d.ID)
	}
	return nil
}

// RemoveS3 stops sending to S3 and forgets its keys. What is in the bucket
// stays there.
func (m *Manager) RemoveS3(d *database.ManagedDatabase) error {
	if _, err := m.needS3(d); err != nil {
		return err
	}
	m.cancelSnapshot(d.ID, database.TargetS3, fmt.Errorf("%w removed", errS3Gone))
	if err := m.db.DeleteManagedS3(d.ID); err != nil {
		return err
	}
	m.lookSoon(d.ID)
	return nil
}

var ErrNoS3 = errors.New("this database has no S3")

func (m *Manager) needS3(d *database.ManagedDatabase) (*database.ManagedTarget, error) {
	t, err := m.db.GetManagedS3(d.ID)
	if err == nil && t == nil {
		err = ErrNoS3
	}
	return t, err
}

// S3Error is a test of S3 that failed: why, in words for people.
type S3Error struct{ error }

func (e *S3Error) Unwrap() error { return e.error }

// tryS3 tests a bucket from the database's node, which is who uses it.
func (m *Manager) tryS3(ctx context.Context, d *database.ManagedDatabase, s S3) (found bool, err error) {
	if d.State != database.ManagedRunning {
		return false, fmt.Errorf("%w: it is %s, and S3 is tested from its node", database.ErrDatabaseState, d.State)
	}
	if ops, err := m.db.ListManagedOperations(d.ID, 1); err != nil {
		return false, err
	} else if len(ops) > 0 && ops[0].FinishedAt == nil {
		return false, database.ErrDatabaseBusy
	}
	unlock, err := m.whileRunning(d.ID)
	if err != nil {
		return false, fmt.Errorf("%w: %w", database.ErrDatabaseState, err)
	}
	defer unlock()
	ctx, cancel := context.WithTimeout(ctx, tryTimeout)
	defer cancel()
	t := targetOf(d, d.Primary())
	n, err := m.node(t.inst.Server)
	if err != nil {
		return false, err
	}
	defer n.Close()
	if c, err := n.container(ctx, t); err != nil {
		return false, err
	} else if c == nil {
		// A helper would make volumes in its place
		return false, fmt.Errorf("%w: its container is gone", database.ErrDatabaseState)
	}
	if m.snaps.toolsDue(t.inst.Server) {
		if err := n.installTools(ctx); err != nil {
			return false, err
		}
		m.snaps.toolsChecked(t.inst.Server, 24*time.Hour)
	}
	found, err = m.driver.TryS3(ctx, n, t.spec, t.in, s)
	if err != nil && !errors.Is(err, ErrWrongKey) {
		if ctx.Err() != nil {
			err = fmt.Errorf("%s doesn't answer", strings.TrimPrefix(s.Endpoint, "https://"))
		}
		return false, &S3Error{err}
	}
	return found, err
}

// joinS3 begins to send to S3, or goes on with it: the first try, and again
// each minute until it answers.
func (m *Manager) joinS3(ctx context.Context, n *node, t target, s *S3) error {
	unlock, err := m.whileRunning(t.db.ID)
	if err != nil {
		return err
	}
	defer unlock()
	ctx, cancel := context.WithTimeout(ctx, joinTimeout)
	defer cancel()
	if err := m.driver.JoinS3(ctx, n, t.spec, t.in, *s); err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("%s doesn't answer", strings.TrimPrefix(s.Endpoint, "https://"))
		}
		return err
	}
	return nil
}

// lookSoon does now what the watch would within a minute.
func (m *Manager) lookSoon(id int64) {
	m.wg.Go(func() {
		d, err := m.db.GetManagedDatabaseByID(id)
		if err == nil && d != nil {
			err = m.watchDatabase(context.Background(), d, time.Now())
		}
		if err != nil {
			logger.Error(err, "Looking after a database's snapshots")
		}
	})
}
