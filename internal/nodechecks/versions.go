package nodechecks

import (
	"cmp"
	_ "embed"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

//go:embed versions.yaml
var versionsYAML []byte

// advisory is a way out of a container, and the versions that closed it: one
// for each branch that got the fix.
type advisory struct {
	IDs   []string `yaml:"ids"`
	Fixed []string `yaml:"fixed"`
}

type versionTable struct {
	// As in 2026-12-25
	Date   string     `yaml:"date"`
	Docker []advisory `yaml:"docker"`
	Runc   []advisory `yaml:"runc"`
}

var known = func() versionTable {
	var t versionTable
	if err := yaml.Unmarshal(versionsYAML, &t); err != nil {
		panic("versions.yaml: " + err.Error())
	}
	return t
}()

// VersionsDate is the day the table of versions was last looked over.
func VersionsDate() string { return known.Date }

// staleAfter is when the table is too old to say that a version is fine.
const staleAfter = 180 * 24 * time.Hour

func (t versionTable) stale(now time.Time) bool {
	date, err := time.Parse(time.DateOnly, t.Date)
	return err != nil || now.Sub(date) > staleAfter
}

// release is a version number. pre is the number of a release candidate or
// beta, 0 for a final release.
type release struct {
	major, minor, patch int
	stage               string
	pre                 int
	// What a distribution, or whoever built it, put after the number
	suffix string
}

var releasePattern = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)(?:-(alpha|beta|rc)\.?(\d+))?(.*)$`)

func parseRelease(s string) (release, bool) {
	m := releasePattern.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return release{}, false
	}
	n := func(i int) int { v, _ := strconv.Atoi(m[i]); return v }
	return release{major: n(1), minor: n(2), patch: n(3), stage: m[4], pre: n(5), suffix: m[6]}, true
}

func (r release) compare(o release) int {
	stage := func(r release) string { return cmp.Or(r.stage, "~") } // after any letter
	return cmp.Or(cmp.Compare(r.major, o.major), cmp.Compare(r.minor, o.minor), cmp.Compare(r.patch, o.patch),
		cmp.Compare(stage(r), stage(o)), cmp.Compare(r.pre, o.pre))
}

// missing are the advisories that a version doesn't have the fix for.
// byMinor says that major.minor is a branch, rather than major.
func missing(v release, all []advisory, byMinor bool) []advisory {
	branch := func(r release) release {
		if byMinor {
			return release{major: r.major, minor: r.minor}
		}
		return release{major: r.major}
	}
	out := []advisory{}
	for _, a := range all {
		newest, fixed := release{}, false
		for _, s := range a.Fixed {
			f, _ := parseRelease(s)
			if branch(f).compare(newest) > 0 {
				newest = branch(f)
			}
			fixed = fixed || branch(f) == branch(v) && v.compare(f) >= 0
		}
		if !fixed && branch(v).compare(newest) <= 0 {
			out = append(out, a)
		}
	}
	return out
}

// fixesAll are the versions, one per branch, that have every fix.
func fixesAll(all []advisory, byMinor bool) []string {
	best := []release{}
	for _, a := range all {
		for _, s := range a.Fixed {
			if v, ok := parseRelease(s); ok && len(missing(v, all, byMinor)) == 0 && !slices.Contains(best, v) {
				best = append(best, v)
			}
		}
	}
	slices.SortFunc(best, release.compare)
	out := []string{}
	for _, v := range best {
		s := fmt.Sprintf("%d.%d.%d", v.major, v.minor, v.patch)
		if v.stage != "" {
			s += fmt.Sprintf("-%s.%d", v.stage, v.pre)
		}
		out = append(out, s)
	}
	return out
}

// versionCheck judges a version of Docker or runc. distribution says that it
// comes from a distribution, which fixes things without a new number.
func (t versionTable) versionCheck(id, name, version string, all []advisory, byMinor, distribution bool, now time.Time) Check {
	c := Check{ID: id}
	v, ok := parseRelease(version)
	if !ok {
		c.Status, c.Title = Unknown, name+"'s version isn't known"
		if version != "" {
			c.Detail = fmt.Sprintf("It says %q.", version)
		}
		return c
	}
	atLeast := strings.Join(fixesAll(all, byMinor), " or ")
	if m := missing(v, all, byMinor); len(m) > 0 {
		ids := []string{}
		for _, a := range m {
			ids = append(ids, a.IDs...)
		}
		c.Detail = fmt.Sprintf("Not fixed in that version: %s. Known on %s.", strings.Join(ids, ", "), t.Date)
		if distribution || v.suffix != "" {
			c.Status = Unknown
			c.Title = fmt.Sprintf("%s %s may have known ways out of a container", name, version)
			c.Detail += " A distribution can fix them without changing the number, so this doesn't tell."
			c.Fix = "Install the distribution's updates, and look these up in its security tracker."
			return c
		}
		c.Status = Failed
		c.Title = fmt.Sprintf("%s %s has known ways out of a container", name, version)
		c.Fix = fmt.Sprintf("Update Docker's packages on the node (docker-ce and containerd.io, which has runc) to have %s %s or newer. Restarting Docker restarts the node's containers.", name, atLeast)
		return c
	}
	if t.stale(now) {
		c.Status, c.Title = Unknown, fmt.Sprintf("Whether %s %s is recent enough isn't known", name, version)
		c.Detail = fmt.Sprintf("Docktrine's list of versions is from %s, too long ago to tell.", t.Date)
		c.Fix = "Update Docktrine."
		return c
	}
	c.Status, c.Title = OK, fmt.Sprintf("%s %s has the fixes for known ways out of a container", name, version)
	c.Detail = "Known on " + t.Date + "."
	return c
}
