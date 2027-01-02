package storage

import (
	"context"
	"net/http"
	"time"
)

// For the tests of this package only.

const S3Part = s3Part

// Hurry makes the pauses between tries, and what counts as stalled, shorter.
func (s *S3) Hurry(pause, stall time.Duration) { s.pause, s.stall = pause, stall }

// MakeBucket makes the store's bucket, as a person would.
func (s *S3) MakeBucket(ctx context.Context, lock bool) error {
	c := call{method: http.MethodPut, body: []byte(`<CreateBucketConfiguration xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><LocationConstraint>` +
		s.place.Region + `</LocationConstraint></CreateBucketConfiguration>`)}
	if lock {
		c.header = map[string]string{"X-Amz-Bucket-Object-Lock-Enabled": "true"}
	}
	_, _, err := s.read(ctx, c)
	return err
}

// KeepVersions turns versions on.
func (s *S3) KeepVersions(ctx context.Context) error {
	_, _, err := s.read(ctx, call{method: http.MethodPut, query: map[string][]string{"versioning": {""}},
		body: []byte(`<VersioningConfiguration xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Status>Enabled</Status></VersioningConfiguration>`)})
	return err
}

// SignAt is the headers of a request, and LinkAt a link, at a given time.
func (s *S3) SignAt(req *http.Request, sum string, now time.Time) { s.sign(req, sum, now) }
func (s *S3) LinkAt(method, key string, lasts time.Duration, now time.Time) string {
	return s.link(method, key, nil, lasts, now)
}
