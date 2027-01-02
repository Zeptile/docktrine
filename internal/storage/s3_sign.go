package storage

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// AWS's signature, version 4, which every S3 provider takes:
// https://docs.aws.amazon.com/AmazonS3/latest/API/sig-v4-authenticating-requests.html
// The secret key never leaves this machine.

const (
	algorithm   = "AWS4-HMAC-SHA256"
	stampFormat = "20060102T150405Z"
	// For links: who uses one has data that isn't known yet
	unsigned = "UNSIGNED-PAYLOAD"
)

// sign signs the address, every header that is set, and the data's SHA-256.
func (s *S3) sign(req *http.Request, sum string, now time.Time) {
	stamp := now.UTC().Format(stampFormat)
	req.Header.Set("X-Amz-Date", stamp)
	req.Header.Set("X-Amz-Content-Sha256", sum)
	headers := map[string]string{"host": req.URL.Host}
	for name := range req.Header {
		headers[strings.ToLower(name)] = strings.TrimSpace(req.Header.Get(name))
	}
	names := slices.Sorted(maps.Keys(headers))
	lines := ""
	for _, name := range names {
		lines += name + ":" + headers[name] + "\n"
	}
	signed := strings.Join(names, ";")
	signature := s.signature(stamp, req.Method, req.URL, lines, signed, sum)
	req.Header.Set("Authorization", fmt.Sprintf("%s Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		algorithm, s.keys.AccessKey, s.scope(stamp), signed, signature))
}

// link is an address with the signature in it.
func (s *S3) link(method, key string, query url.Values, lasts time.Duration, now time.Time) string {
	stamp := now.UTC().Format(stampFormat)
	if query == nil {
		query = url.Values{}
	}
	query.Set("X-Amz-Algorithm", algorithm)
	query.Set("X-Amz-Credential", s.keys.AccessKey+"/"+s.scope(stamp))
	query.Set("X-Amz-Date", stamp)
	query.Set("X-Amz-Expires", strconv.Itoa(int(lasts/time.Second)))
	query.Set("X-Amz-SignedHeaders", "host")
	u := s.address(key, query)
	signature := s.signature(stamp, method, u, "host:"+u.Host+"\n", "host", unsigned)
	u.RawQuery += "&X-Amz-Signature=" + signature
	return u.String()
}

func (s *S3) scope(stamp string) string {
	return stamp[:8] + "/" + s.place.Region + "/s3/aws4_request"
}

func (s *S3) signature(stamp, method string, u *url.URL, headers, signed, sum string) string {
	canonical := strings.Join([]string{method, u.EscapedPath(), u.RawQuery, headers, signed, sum}, "\n")
	hash := sha256.Sum256([]byte(canonical))
	key := []byte("AWS4" + s.keys.SecretKey)
	for _, part := range []string{stamp[:8], s.place.Region, "s3", "aws4_request",
		strings.Join([]string{algorithm, stamp, s.scope(stamp), hex.EncodeToString(hash[:])}, "\n")} {
		mac := hmac.New(sha256.New, key)
		mac.Write([]byte(part))
		key = mac.Sum(nil)
	}
	return hex.EncodeToString(key)
}

// address is a key's, or the bucket's own without one.
func (s *S3) address(key string, query url.Values) *url.URL {
	return &url.URL{
		Scheme: s.scheme, Host: s.host, Path: s.path + "/" + key,
		// Sorted, as the signature wants it, and a space is never "+"
		RawQuery: strings.ReplaceAll(query.Encode(), "+", "%20"),
	}
}
