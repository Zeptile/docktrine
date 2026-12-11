// Package version identifies the build. The API server and the CLI are
// stamped from the same git tag, so a server and the CLI it hands out
// always agree.
//
// Builds set these with -ldflags, from `git describe --tags --dirty`:
//
//	go build -ldflags "-X github.com/Zeptile/docktrine/internal/version.Version=v0.1.0 \
//	  -X github.com/Zeptile/docktrine/internal/version.Commit=abc1234 \
//	  -X github.com/Zeptile/docktrine/internal/version.Date=2026-01-31"
//
// build.sh and the Dockerfile do this. A plain `go build` or `go run`
// reports "dev".
package version

import (
	"runtime/debug"
	"strconv"
	"strings"
)

// MinCLI is the oldest CLI release this API still works with. A CLI older
// than this refuses to run against the server and asks to be updated.
//
// Raise it, to the release that adapted, when the API drops a route or
// changes a request or response in a way older CLIs rely on. Adding routes
// or fields doesn't need it: an older CLI only warns that it's behind.
const MinCLI = "v0.1.0"

// Header carries the server's version on every API response.
const Header = "X-Docktrine-Version"

var (
	// Version is the release tag, e.g. "v0.4.0", or a `git describe`
	// string like "v0.4.0-3-gabc1234-dirty" between releases.
	Version = "dev"
	// Commit is the short commit hash the build came from.
	Commit = ""
	// Date is the day of that commit, as YYYY-MM-DD.
	Date = ""
)

// A build without -ldflags (go build in a checkout) still knows its commit
// and when it was made, from what Go stamps into the binary. `go run`
// stamps nothing, so those stay empty there.
func init() {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return
	}
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			if Commit == "" && len(s.Value) >= 7 {
				Commit = s.Value[:7]
			}
		case "vcs.time":
			if Date == "" && len(s.Value) >= 10 {
				Date = s.Value[:10]
			}
		}
	}
}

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

// Compare compares two release versions like "v0.4.0", returning -1, 0 or
// +1. ok is false when either isn't a plain vMAJOR.MINOR.PATCH release
// (a dev build, or one past its tag), which can't be ordered.
func Compare(a, b string) (cmp int, ok bool) {
	pa, okA := parse(a)
	pb, okB := parse(b)
	if !okA || !okB {
		return 0, false
	}
	for i := range pa {
		switch {
		case pa[i] < pb[i]:
			return -1, true
		case pa[i] > pb[i]:
			return 1, true
		}
	}
	return 0, true
}

func parse(v string) ([3]int, bool) {
	var out [3]int
	parts := strings.Split(strings.TrimPrefix(v, "v"), ".")
	if len(parts) != 3 {
		return out, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 || strings.HasPrefix(p, "+") || (len(p) > 1 && p[0] == '0') {
			return out, false
		}
		out[i] = n
	}
	return out, true
}
