// Package totp makes and checks the one-time codes of authenticator apps
// (RFC 6238), with the settings every app supports: SHA-1, 6 digits, 30
// seconds.
package totp

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"net/url"
	"time"
)

const (
	Digits = 6
	Period = 30 * time.Second
	// How many periods a phone's clock may be off, either way
	skew = 1
)

var encoding = base32.StdEncoding.WithPadding(base32.NoPadding)

// NewSecret returns a random secret, in the base32 that apps take.
func NewSecret() (string, error) {
	b := make([]byte, 20)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return encoding.EncodeToString(b), nil
}

// Step is the number of the period a time falls in.
func Step(t time.Time) int64 { return t.Unix() / int64(Period/time.Second) }

// Code is the code of a period.
func Code(secret string, step int64) (string, error) {
	key, err := encoding.DecodeString(secret)
	if err != nil {
		return "", fmt.Errorf("the authenticator's secret: %w", err)
	}
	m := hmac.New(sha1.New, key)
	binary.Write(m, binary.BigEndian, step)
	sum := m.Sum(nil)
	offset := sum[len(sum)-1] & 0xf
	n := binary.BigEndian.Uint32(sum[offset:]) & 0x7fffffff
	return fmt.Sprintf("%0*d", Digits, n%1_000_000), nil
}

// Match returns the period a code is of, if it's the current one or next
// to it. The caller remembers the period, so that a code works once.
func Match(secret, code string, now time.Time) (step int64, ok bool, err error) {
	current := Step(now)
	// Newest first: two periods can share a code, and the later one leaves
	// nothing to use again
	for s := current + skew; s >= current-skew; s-- {
		want, err := Code(secret, s)
		if err != nil {
			return 0, false, err
		}
		if subtle.ConstantTimeCompare([]byte(want), []byte(code)) == 1 {
			return s, true, nil
		}
	}
	return 0, false, nil
}

// URI is what an authenticator app reads from the QR code. The account is
// shown under the issuer's name.
func URI(issuer, account, secret string) string {
	q := url.Values{"secret": {secret}, "issuer": {issuer}}
	return "otpauth://totp/" + url.PathEscape(issuer) + ":" + url.PathEscape(account) + "?" + q.Encode()
}
