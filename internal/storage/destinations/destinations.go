// Package destinations keeps the places that Docktrine stores things in, in
// its database, and opens them. Keys are encrypted with secret.key. It's apart
// from internal/storage, which also runs where there is no database.
package destinations

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/secrets"
	"github.com/Zeptile/docktrine/internal/storage"
)

const (
	// Several Docktrines can share it
	defaultPrefix = "docktrine"
	defaultRegion = "us-east-1"
	// A trial takes seconds, and longer when links run out late or the
	// server has to be asked again
	tryTimeout = 3 * time.Minute
)

// InvalidError is about what someone typed.
type InvalidError struct{ error }

func (e *InvalidError) Unwrap() error { return e.error }

func invalid(format string, args ...any) error { return &InvalidError{fmt.Errorf(format, args...)} }

var namePattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// CheckName refuses names that a destination can't have.
func CheckName(name string) error {
	if !namePattern.MatchString(name) {
		return invalid("a name has lowercase letters, digits and dashes, and at most 63 of them")
	}
	if name == OwnNode {
		return invalid("%s stands for each app's own node: choose another name", OwnNode)
	}
	return nil
}

// Invalid is an error about what someone typed.
func Invalid(format string, args ...any) error { return invalid(format, args...) }

// OwnNode stands for an app's own node where a destination's name would, so none
// can be called that.
const OwnNode = "own-node"

// ready completes and checks what someone typed.
func ready(place *storage.S3Place, keys *storage.S3Keys) (*storage.S3, error) {
	place.Endpoint = strings.ToLower(strings.TrimRight(strings.TrimSpace(place.Endpoint), "/"))
	place.Bucket = strings.TrimSpace(place.Bucket)
	place.Region = cmp.Or(strings.TrimSpace(place.Region), defaultRegion)
	place.Prefix = cmp.Or(strings.Trim(strings.TrimSpace(place.Prefix), "/"), defaultPrefix)
	place.CACert = strings.TrimSpace(place.CACert)
	keys.AccessKey, keys.SecretKey = strings.TrimSpace(keys.AccessKey), strings.TrimSpace(keys.SecretKey)
	// Not everything is encrypted, and names never are
	if !strings.HasPrefix(place.Endpoint, "https://") {
		return nil, invalid("the address has to be HTTPS, like https://s3.example.com. A private certificate will do")
	}
	if place.CACert != "" {
		var err error
		if place.CACert, err = storage.CheckCA(place.CACert); err != nil {
			return nil, &InvalidError{err}
		}
	}
	s, err := storage.NewS3(*place, *keys, storage.Provides{})
	if err != nil {
		return nil, &InvalidError{err}
	}
	return s, nil
}

// sameFolder refuses a folder that another destination is already: two copies
// there would be one. except is the uid of one that may be.
func sameFolder(db *database.DB, place storage.S3Place, except string) error {
	all, err := db.ListStorageDestinations()
	if err != nil {
		return err
	}
	for _, d := range all {
		if d.Kind != database.DestinationS3 || d.UID == except {
			continue
		}
		var other storage.S3Place
		if err := json.Unmarshal(d.Settings, &other); err != nil {
			return fmt.Errorf("reading where %s is: %w", d.Name, err)
		}
		if samePlace(other, place) {
			return invalid("%s is that folder already", d.Name)
		}
	}
	return nil
}

func samePlace(a, b storage.S3Place) bool {
	return a.Endpoint == b.Endpoint && a.Bucket == b.Bucket && a.Prefix == b.Prefix
}

// fill sets what is saved of outside S3 that was just tried.
func fill(d *database.StorageDestination, box *secrets.Box, place storage.S3Place, keys storage.S3Keys, can storage.Provides) error {
	now := time.Now()
	d.State, d.Message, d.CheckedAt = database.DestinationOK, "", &now
	secret, err := json.Marshal(keys)
	if err != nil {
		return err
	}
	if d.Settings, err = json.Marshal(place); err != nil {
		return err
	}
	if d.Provides, err = json.Marshal(can); err != nil {
		return err
	}
	d.Credentials, err = box.Encrypt(string(secret))
	return err
}

// AddS3 tries a bucket and saves it with what it can do. Nothing is saved when
// it can't be used.
func AddS3(ctx context.Context, db *database.DB, box *secrets.Box, name string, place storage.S3Place, keys storage.S3Keys, by string) (*database.StorageDestination, error) {
	if err := CheckName(name); err != nil {
		return nil, err
	}
	s, err := ready(&place, &keys)
	if err != nil {
		return nil, err
	}
	if _, err := db.GetStorageDestination(name); err == nil {
		return nil, database.ErrDestinationExists
	} else if !errors.Is(err, database.ErrNoDestination) {
		return nil, err
	}
	if err := sameFolder(db, place, ""); err != nil {
		return nil, err
	}
	can, err := try(ctx, s)
	if err != nil {
		return nil, err
	}
	d := &database.StorageDestination{UID: database.NewUID(), Name: name, Kind: database.DestinationS3, CreatedBy: by}
	if err := fill(d, box, place, keys, can); err != nil {
		return nil, err
	}
	return d, db.AddStorageDestination(d)
}

// S3Change is what to change of outside S3; nil leaves it as it is.
type S3Change struct {
	Endpoint, Bucket, Prefix, Region, CACert *string
	AccessKey, SecretKey                     *string
}

// ChangeS3 tries outside S3 with other keys, or where its bucket is now, and
// saves that. kept is an object that has to be there when it's another bucket,
// if there is any: without it, what was sent before would be lost from sight.
// Nothing is saved when it can't be used.
func ChangeS3(ctx context.Context, db *database.DB, box *secrets.Box, d *database.StorageDestination, to S3Change, kept string) (*database.StorageDestination, error) {
	if d.Kind != database.DestinationS3 {
		return nil, invalid("only outside S3 can be changed. Add another destination, and remove %s", d.Name)
	}
	var place storage.S3Place
	if err := json.Unmarshal(d.Settings, &place); err != nil {
		return nil, fmt.Errorf("the settings of %s can't be read: %w", d.Name, err)
	}
	before := place
	var keys storage.S3Keys
	if to.AccessKey == nil || to.SecretKey == nil {
		// One half of a key goes with no other
		if to.AccessKey != nil || to.SecretKey != nil {
			return nil, invalid("an access key and its secret key are changed together")
		}
		var err error
		if keys, err = readKeys(box, d); err != nil {
			return nil, err
		}
	} else {
		keys = storage.S3Keys{AccessKey: *to.AccessKey, SecretKey: *to.SecretKey}
	}
	for from, field := range map[*string]*string{to.Endpoint: &place.Endpoint, to.Bucket: &place.Bucket, to.Prefix: &place.Prefix, to.Region: &place.Region, to.CACert: &place.CACert} {
		if from != nil {
			*field = *from
		}
	}
	s, err := ready(&place, &keys)
	if err != nil {
		return nil, err
	}
	// Whoever runs another server could use what it's sent there
	if place.Endpoint != before.Endpoint && to.SecretKey == nil {
		return nil, invalid("another address needs its access key and secret key")
	}
	if err := sameFolder(db, place, d.UID); err != nil {
		return nil, err
	}
	can, err := try(ctx, s)
	if err != nil {
		return nil, err
	}
	if kept != "" && !samePlace(before, place) {
		ctx, cancel := context.WithTimeout(ctx, tryTimeout)
		defer cancel()
		if _, err := s.Stat(ctx, kept); errors.Is(err, storage.ErrNotFound) {
			return nil, invalid("what %s has isn't there. Copy the folder over first, or add it as another destination", d.Name)
		} else if err != nil {
			return nil, err
		}
	}
	changed := *d
	if err := fill(&changed, box, place, keys, can); err != nil {
		return nil, err
	}
	return &changed, db.ChangeStorageDestination(d, &changed)
}

func try(ctx context.Context, s *storage.S3) (storage.Provides, error) {
	ctx, cancel := context.WithTimeoutCause(ctx, tryTimeout, errors.New("trying it took too long"))
	defer cancel()
	can, err := s.Try(ctx)
	if errors.Is(err, context.DeadlineExceeded) {
		err = context.Cause(ctx)
	}
	return can, err
}

// Check tries outside S3 again and records how that went, in d too. What
// it could do before stays when it doesn't answer. The error is the
// destination's, or that nothing could be recorded.
func Check(ctx context.Context, db *database.DB, box *secrets.Box, d *database.StorageDestination) error {
	s, err := openS3(box, d)
	var can storage.Provides
	if err == nil {
		can, err = try(ctx, s)
	}
	return Record(ctx, db, d, can, err)
}

// Record keeps how trying a destination went. err is why it can't be used,
// if it can't.
func Record(ctx context.Context, db *database.DB, d *database.StorageDestination, can storage.Provides, err error) error {
	// Called off: nothing is known
	if ctx.Err() != nil {
		return ctx.Err()
	}
	now := time.Now()
	d.State, d.Message, d.CheckedAt = database.DestinationOK, "", &now
	if err != nil {
		d.State, d.Message = database.DestinationFailing, err.Error()
	} else if d.Provides, err = json.Marshal(can); err != nil {
		return err
	}
	return errors.Join(err, db.SetStorageDestinationCheck(d))
}

// Open is the store of outside S3. It connects to nothing yet. The disk of a
// node takes a connection to that: see internal/deploy.
func Open(box *secrets.Box, d *database.StorageDestination) (storage.Store, error) {
	// Not in one: a nil *S3 would be a Store
	s, err := openS3(box, d)
	if err != nil {
		return nil, err
	}
	return s, nil
}

func openS3(box *secrets.Box, d *database.StorageDestination) (*storage.S3, error) {
	if d.Kind != database.DestinationS3 {
		return nil, fmt.Errorf("%s: a destination of the kind %q can't be opened yet", d.Name, d.Kind)
	}
	var place storage.S3Place
	var can storage.Provides
	if err := errors.Join(json.Unmarshal(d.Settings, &place), json.Unmarshal(d.Provides, &can)); err != nil {
		return nil, fmt.Errorf("the settings of %s can't be read: %w", d.Name, err)
	}
	keys, err := readKeys(box, d)
	if err != nil {
		return nil, err
	}
	return storage.NewS3(place, keys, can)
}

func readKeys(box *secrets.Box, d *database.StorageDestination) (keys storage.S3Keys, err error) {
	secret, err := box.Decrypt(d.Credentials)
	if err != nil {
		return keys, fmt.Errorf("the keys of %s can't be decrypted: Docktrine's own secret key isn't the one they were saved with", d.Name)
	}
	// Its error could quote them
	if json.Unmarshal([]byte(secret), &keys) != nil {
		return keys, fmt.Errorf("the keys of %s can't be read", d.Name)
	}
	return keys, nil
}
