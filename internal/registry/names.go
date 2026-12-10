package registry

import (
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/opencontainers/go-digest"
)

// Repository names as the distribution spec allows them: lowercase path
// components separated by slashes.
var (
	repoPattern = regexp.MustCompile(`^[a-z0-9]+(?:(?:\.|_|__|-+)[a-z0-9]+)*(?:/[a-z0-9]+(?:(?:\.|_|__|-+)[a-z0-9]+)*)*$`)
	tagPattern  = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9._-]{0,127}$`)
)

// ValidRepo reports whether a repository name is allowed.
func ValidRepo(name string) bool {
	return len(name) <= 255 && repoPattern.MatchString(name)
}

// ValidTag reports whether a tag is allowed.
func ValidTag(tag string) bool {
	return tagPattern.MatchString(tag)
}

// AppOf is the app a repository belongs to, for access checks: its first
// path component. "shop" and "shop/worker" both belong to app shop, so a
// grant on app:shop covers them.
func AppOf(repo string) string {
	app, _, _ := strings.Cut(repo, "/")
	return app
}

// parseDigest accepts the digests this registry can verify.
func parseDigest(s string) (digest.Digest, error) {
	d, err := digest.Parse(s)
	if err != nil {
		return "", &Error{Status: http.StatusBadRequest, Code: "DIGEST_INVALID", Message: fmt.Sprintf("%q is not a valid digest", s)}
	}
	if d.Algorithm() != digest.SHA256 && d.Algorithm() != digest.SHA512 {
		return "", &Error{Status: http.StatusBadRequest, Code: "DIGEST_INVALID", Message: "only sha256 and sha512 digests are supported"}
	}
	return d, nil
}

// IsDigest tells a manifest reference that is a digest from a tag.
func IsDigest(reference string) bool {
	return strings.Contains(reference, ":")
}

// Error is an error in the distribution spec's terms, which Docker shows
// as "<code>: <message>".
type Error struct {
	Status  int
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Message }

func errNameUnknown(repo string) *Error {
	return &Error{Status: http.StatusNotFound, Code: "NAME_UNKNOWN", Message: fmt.Sprintf("repository %s doesn't exist", repo)}
}

func errBlobUnknown(d string) *Error {
	return &Error{Status: http.StatusNotFound, Code: "BLOB_UNKNOWN", Message: fmt.Sprintf("blob %s isn't in this repository", d)}
}

func errManifestUnknown(ref string) *Error {
	return &Error{Status: http.StatusNotFound, Code: "MANIFEST_UNKNOWN", Message: fmt.Sprintf("manifest %s doesn't exist", ref)}
}

func errUploadUnknown() *Error {
	return &Error{Status: http.StatusNotFound, Code: "BLOB_UPLOAD_UNKNOWN", Message: "upload not found; it may have expired, so push again"}
}

func errManifestInvalid(format string, args ...any) *Error {
	return &Error{Status: http.StatusBadRequest, Code: "MANIFEST_INVALID", Message: fmt.Sprintf(format, args...)}
}
