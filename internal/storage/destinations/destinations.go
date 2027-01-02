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
	return nil
}

// Invalid is an error about what someone typed.
func Invalid(format string, args ...any) error { return invalid(format, args...) }

// AddS3 tries a bucket and saves it with what it can do. Nothing is saved when
// it can't be used.
func AddS3(ctx context.Context, db *database.DB, box *secrets.Box, name string, place storage.S3Place, keys storage.S3Keys, by string) (*database.StorageDestination, error) {
	if err := CheckName(name); err != nil {
		return nil, err
	}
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
	s, err := storage.NewS3(place, keys, storage.Provides{})
	if err != nil {
		return nil, &InvalidError{err}
	}

	all, err := db.ListStorageDestinations()
	if err != nil {
		return nil, err
	}
	for _, d := range all {
		if d.Name == name {
			return nil, database.ErrDestinationExists
		}
		if d.Kind != database.DestinationS3 {
			continue
		}
		var other storage.S3Place
		if err := json.Unmarshal(d.Settings, &other); err != nil {
			return nil, fmt.Errorf("reading where %s is: %w", d.Name, err)
		}
		// Two copies there would be one
		if other.Endpoint == place.Endpoint && other.Bucket == place.Bucket && other.Prefix == place.Prefix {
			return nil, invalid("%s is that folder already", d.Name)
		}
	}

	can, err := try(ctx, s)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	d := &database.StorageDestination{UID: database.NewUID(), Name: name, Kind: database.DestinationS3, State: database.DestinationOK, CheckedAt: &now, CreatedBy: by}
	if d.Settings, err = json.Marshal(place); err != nil {
		return nil, err
	}
	if d.Provides, err = json.Marshal(can); err != nil {
		return nil, err
	}
	secret, err := json.Marshal(keys)
	if err != nil {
		return nil, err
	}
	if d.Credentials, err = box.Encrypt(string(secret)); err != nil {
		return nil, err
	}
	return d, db.AddStorageDestination(d)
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
	secret, err := box.Decrypt(d.Credentials)
	if err != nil {
		return nil, fmt.Errorf("the keys of %s can't be decrypted: Docktrine's own secret key isn't the one they were saved with", d.Name)
	}
	var keys storage.S3Keys
	// Its error could quote them
	if json.Unmarshal([]byte(secret), &keys) != nil {
		return nil, fmt.Errorf("the keys of %s can't be read", d.Name)
	}
	return storage.NewS3(place, keys, can)
}
