package postgres

import (
	"fmt"
	"regexp"
	"strconv"
)

// Since version 10 a version is two numbers, major and minor. Minor ones keep
// how the files are laid out, so one goes on with the data of another, and
// back.

const repository = "postgres"

// The official images on Debian with a minor version: postgres:18.7-trixie,
// with or without a digest. Not alpine, whose C library sorts differently, nor
// betas.
var imagePattern = regexp.MustCompile(`^` + repository + `:(\d+)\.(\d+)-([a-z]+)(@sha256:[0-9a-f]{64})?$`)

type release struct {
	major, minor int
	debian       string
}

func parseImage(image string) (release, bool) {
	m := imagePattern.FindStringSubmatch(image)
	if m == nil || m[3] == "alpine" {
		return release{}, false
	}
	major, err := strconv.Atoi(m[1])
	if err != nil {
		return release{}, false
	}
	minor, err := strconv.Atoi(m[2])
	return release{major, minor, m[3]}, err == nil
}

func (r release) String() string { return fmt.Sprintf("%d.%d", r.major, r.minor) }

func (Driver) Repository() string { return repository }

func (Driver) Minor(image string) string {
	r, ok := parseImage(image)
	if !ok {
		return ""
	}
	return r.String()
}

func (Driver) Newest(image string, images []string) (same, elsewhere string) {
	from, ok := parseImage(image)
	if !ok {
		return "", ""
	}
	newest, other := from.minor, from.minor
	for _, x := range images {
		r, ok := parseImage(x)
		if !ok || r.major != from.major {
			continue
		}
		if r.debian == from.debian && r.minor > newest {
			same, newest = x, r.minor
		}
		if r.debian != from.debian && r.minor > other {
			elsewhere, other = x, r.minor
		}
	}
	if other <= newest {
		elsewhere = ""
	}
	return same, elsewhere
}

var versionPattern = regexp.MustCompile(`^(\d{1,4})(?:\.(\d{1,4}))?$`)

func (Driver) CheckMinor(image, version string) error {
	from, ok := parseImage(image)
	if !ok {
		return fmt.Errorf("its image %s isn't one that can be upgraded", image)
	}
	m := versionPattern.FindStringSubmatch(version)
	if m == nil {
		return fmt.Errorf("%q isn't a version like %d.%d", version, from.major, from.minor+1)
	}
	major, _ := strconv.Atoi(m[1])
	switch {
	case major > from.major:
		return fmt.Errorf("%s is another major version than %d: PostgreSQL changes how its files are laid out between those, so it doesn't start on this data, and there would be no way back. "+
			"Create a new database with %d and copy the data there", version, from.major, major)
	case major < from.major:
		return fmt.Errorf("%s is an older major version than %d, which can't read this data", version, from.major)
	case m[2] == "":
		return nil // Its newest
	}
	if minor, _ := strconv.Atoi(m[2]); minor < from.minor {
		return fmt.Errorf("%s is older than the %s it has: that would bring back what was fixed since", version, from)
	}
	return nil
}

func (Driver) ReleaseNotes(version string) string {
	return "https://www.postgresql.org/docs/release/" + version + "/"
}
