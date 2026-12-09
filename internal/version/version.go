// Package version identifies the build. The API server and the CLI are
// stamped from the same git tag, so a server and the CLI it hands out
// always agree.
//
// Builds set these with -ldflags, from `git describe --tags --dirty`:
//
//	go build -ldflags "-X github.com/Zeptile/docktrine/internal/version.Version=v0.1.0 \
//	  -X github.com/Zeptile/docktrine/internal/version.Commit=abc1234"
//
// build.sh and the Dockerfile do this. A plain `go build` or `go run`
// reports "dev".
package version

import "strings"

var (
	// Version is the release tag, e.g. "v0.4.0", or a `git describe`
	// string like "v0.4.0-3-gabc1234-dirty" between releases.
	Version = "dev"
	// Commit is the short commit hash the build came from.
	Commit = ""
)

// String is the version with its commit, for display.
func String() string {
	if Commit == "" || strings.Contains(Version, Commit) {
		return Version
	}
	return Version + " (" + Commit + ")"
}

// IsRelease reports whether this is a tagged release build, as opposed to
// a development build or one with commits past its tag.
func IsRelease() bool {
	v := strings.TrimPrefix(Version, "v")
	if v == "" || v == "dev" || strings.Contains(v, "-") {
		return false
	}
	return strings.Count(v, ".") == 2
}
