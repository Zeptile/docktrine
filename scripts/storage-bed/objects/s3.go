package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// s3Store reads and writes whole objects over S3, with the bucket in the
// path. It never tries again: a failure is what the test wants to see.
type s3Store struct {
	base           string // http://host:port/bucket
	region         string
	access, secret string
	client         *http.Client
}

func newS3(address string) (*s3Store, error) {
	u, err := url.Parse(address)
	if err != nil {
		return nil, err
	}
	if u.Host == "" || strings.Trim(u.Path, "/") == "" {
		return nil, fmt.Errorf("-s3 needs an address and a bucket, like http://host:port/bucket, not %q", address)
	}
	s := &s3Store{
		base:   strings.TrimRight(address, "/"),
		region: os.Getenv("AWS_REGION"),
		access: os.Getenv("AWS_ACCESS_KEY_ID"),
		secret: os.Getenv("AWS_SECRET_ACCESS_KEY"),
		client: &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: 64}},
	}
	if s.region == "" {
		s.region = "us-east-1"
	}
	if s.access == "" || s.secret == "" {
		return nil, errors.New("AWS_ACCESS_KEY_ID and AWS_SECRET_ACCESS_KEY are not set")
	}
	return s, nil
}

func (s *s3Store) put(ctx context.Context, key, sum string, size int64, body io.Reader) error {
	resp, err := s.do(ctx, http.MethodPut, key, sum, size, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	// A confirmation that breaks off is none
	_, err = io.Copy(io.Discard, resp.Body)
	return err
}

func (s *s3Store) get(ctx context.Context, key string) (io.ReadCloser, error) {
	empty := sha256.Sum256(nil)
	resp, err := s.do(ctx, http.MethodGet, key, hex.EncodeToString(empty[:]), 0, nil)
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

func (s *s3Store) do(ctx context.Context, method, key, sum string, size int64, body io.Reader) (*http.Response, error) {
	if size == 0 {
		body = nil // or Go sends it in chunks, without a length
	}
	req, err := http.NewRequestWithContext(ctx, method, s.base+"/"+key, body)
	if err != nil {
		return nil, err
	}
	req.ContentLength = size
	s.sign(req, sum, time.Now().UTC())
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusOK {
		return resp, nil
	}
	defer resp.Body.Close()
	text, _ := io.ReadAll(io.LimitReader(resp.Body, 500))
	err = fmt.Errorf("%s: %s", resp.Status, strings.Join(strings.Fields(string(text)), " "))
	// A bucket that is gone is also a 404, but says nothing about the object
	if resp.StatusCode == http.StatusNotFound && strings.Contains(string(text), "NoSuchKey") {
		err = fmt.Errorf("%w: %w", fs.ErrNotExist, err)
	}
	return nil, err
}

// sign adds an AWS signature, version 4. The path and the query need no
// escaping here: keys are ours, and there is no query.
func (s *s3Store) sign(req *http.Request, sum string, now time.Time) {
	stamp := now.Format("20060102T150405Z")
	scope := stamp[:8] + "/" + s.region + "/s3/aws4_request"
	req.Header.Set("X-Amz-Date", stamp)
	req.Header.Set("X-Amz-Content-Sha256", sum)
	const signed = "host;x-amz-content-sha256;x-amz-date"
	canonical := strings.Join([]string{req.Method, req.URL.EscapedPath(), "",
		"host:" + req.URL.Host, "x-amz-content-sha256:" + sum, "x-amz-date:" + stamp, "", signed, sum}, "\n")
	hash := sha256.Sum256([]byte(canonical))
	toSign := strings.Join([]string{"AWS4-HMAC-SHA256", stamp, scope, hex.EncodeToString(hash[:])}, "\n")
	key := []byte("AWS4" + s.secret)
	for _, part := range []string{stamp[:8], s.region, "s3", "aws4_request", toSign} {
		mac := hmac.New(sha256.New, key)
		mac.Write([]byte(part))
		key = mac.Sum(nil)
	}
	req.Header.Set("Authorization", fmt.Sprintf("AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%x",
		s.access, scope, signed, key))
}
