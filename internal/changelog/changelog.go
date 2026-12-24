// Package changelog reads CHANGELOG.md, the release notes people read: in
// the web UI, on the GitHub release and on Discord. How to write an entry is
// in docs/releasing.md.
package changelog

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Sections an entry can have, in the order they're written.
var Sections = []string{"New", "Changed", "Fixed", UpgradeNotes}

// UpgradeNotes is what someone has to know or do when they upgrade.
const UpgradeNotes = "Upgrade notes"

// Release is one version's notes.
type Release struct {
	Version  string    `json:"version"`
	Title    string    `json:"title,omitempty"`
	Date     string    `json:"date"`
	Sections []Section `json:"sections"`
}

// Section is a list of changes of one kind.
type Section struct {
	Title string `json:"title"`
	// Each is one line of text, with only **bold**, `code` and [links](url)
	Items []string `json:"items"`
}

// ## v0.4.8: Security (2026-12-23), the title being optional
var heading = regexp.MustCompile(`^## (v\d+\.\d+\.\d+)(?:: (.+?))? \((\d{4}-\d{2}-\d{2})\)$`)

// Parse reads the entries, newest first as they're written. It's strict, so
// a mistake fails the tests instead of going missing from the notes.
func Parse(md string) ([]Release, error) {
	var releases []Release
	for i, line := range strings.Split(md, "\n") {
		line = strings.TrimRight(line, " \t\r")
		fail := func(why string) ([]Release, error) {
			return nil, fmt.Errorf("change log line %d: %s: %q", i+1, why, line)
		}
		if strings.HasPrefix(line, "## ") {
			m := heading.FindStringSubmatch(line)
			if m == nil {
				return fail("expected ## v1.2.3: Title (2026-01-31)")
			}
			if slices.ContainsFunc(releases, func(r Release) bool { return r.Version == m[1] }) {
				return fail("this version is already listed")
			}
			releases = append(releases, Release{Version: m[1], Title: m[2], Date: m[3]})
			continue
		}
		if line == "" || len(releases) == 0 {
			continue // the introduction
		}
		r := &releases[len(releases)-1]
		if title, ok := strings.CutPrefix(line, "### "); ok {
			at := slices.Index(Sections, title)
			if at < 0 {
				return fail("the sections are " + strings.Join(Sections, ", "))
			}
			if n := len(r.Sections); n > 0 && slices.Index(Sections, r.Sections[n-1].Title) >= at {
				return fail("sections go in this order, once each: " + strings.Join(Sections, ", "))
			}
			r.Sections = append(r.Sections, Section{Title: title})
			continue
		}
		if len(r.Sections) == 0 {
			return fail("expected a ### section")
		}
		s := &r.Sections[len(r.Sections)-1]
		if item, ok := strings.CutPrefix(line, "- "); ok {
			s.Items = append(s.Items, item)
		} else if rest, ok := strings.CutPrefix(line, "  "); ok && len(s.Items) > 0 {
			s.Items[len(s.Items)-1] += " " + strings.TrimSpace(rest)
		} else {
			return fail("expected a - list item")
		}
	}
	for _, r := range releases {
		if len(r.Sections) == 0 {
			return nil, fmt.Errorf("change log: %s has no notes", r.Version)
		}
		for _, s := range r.Sections {
			if len(s.Items) == 0 {
				return nil, fmt.Errorf("change log: %s has nothing under %s", r.Version, s.Title)
			}
		}
	}
	return releases, nil
}

// Find is the notes of one version.
func Find(releases []Release, version string) (Release, bool) {
	for _, r := range releases {
		if r.Version == version {
			return r, true
		}
	}
	return Release{}, false
}

// Name is the version with its title: "v0.4.8: Security".
func (r Release) Name() string {
	if r.Title == "" {
		return r.Version
	}
	return r.Version + ": " + r.Title
}

// Markdown is the notes without the version, as the GitHub release has them.
func (r Release) Markdown() string {
	var b strings.Builder
	for i, s := range r.Sections {
		if i > 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "### %s\n\n", s.Title)
		for _, item := range s.Items {
			fmt.Fprintf(&b, "- %s\n", item)
		}
	}
	return b.String()
}
