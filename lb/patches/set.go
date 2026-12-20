package patches

// A patch set is every patch in one file, published between releases: the
// patches workflow builds it from lb/patches when a change is merged, signs
// it, and attaches both to a patches-<date> GitHub release. Docktrine
// fetches the newest, checks the signature against TrustedKeys and pushes
// it in the gateway's config (docktrine_patches), where it replaces the
// patches bundled in the image. docs/releasing.md has the flow.

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

// Format is the set format this build reads. A set with a higher one needs
// a newer Docktrine (and gateway), and is refused.
const Format = 1

// SetFile and SigFile are the names of a release's assets.
const (
	SetFile = "patches.json"
	SigFile = "patches.json.sig"
)

// BundledVersion is the version of the set in the image.
const BundledVersion = "bundled"

// Set is a published patch set.
type Set struct {
	Format int `json:"format"`
	// The date it was published, and .N for the Nth of the day:
	// 2026-12-19, 2026-12-19.2
	Version string     `json:"version"`
	Patches []SetPatch `json:"patches"`
}

// SetPatch is one patch, with its rules.
type SetPatch struct {
	Patch
	Rules string `json:"rules"`
}

var (
	patchID    = regexp.MustCompile(`^(VP|LP)-(\d{4})$`)
	cveID      = regexp.MustCompile(`^CVE-\d{4}-\d{4,}$`)
	ruleID     = regexp.MustCompile(`\bid:(\d+)`)
	setVersion = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2})(?:\.([1-9]\d{0,3}))?$`)
	// A rule's first line; what follows a backslash continues it
	ruleStart = regexp.MustCompile(`^(?:SecRule|SecAction|SecMarker)\s`)
)

// Rule IDs: patch VP-N has 3000000+100N to 3000000+100N+99, and a local
// patch LP-N (local.go) 4000000+100N to +99, as the gateway's handler
// checks.
const (
	ruleBase      = 3000000
	localRuleBase = 4000000
	ruleSpan      = 100
)

// RuleRange is the first and last rule ID patch id may use; ok is false
// when id isn't VP-<4 digits> or LP-<4 digits>.
func RuleRange(id string) (first, last int, ok bool) {
	m := patchID.FindStringSubmatch(id)
	if m == nil {
		return 0, 0, false
	}
	n, _ := strconv.Atoi(m[2])
	base := ruleBase
	if m[1] == "LP" {
		base = localRuleBase
	}
	first = base + n*ruleSpan
	return first, first + ruleSpan - 1, true
}

// IsLocal reports whether id is a local patch's (LP-0001).
func IsLocal(id string) bool { return strings.HasPrefix(id, "LP-") }

// Build reads every VP-* directory in fsys into a set of that version.
func Build(fsys fs.FS, version string) (*Set, error) {
	dirs, err := fs.Glob(fsys, "VP-*")
	if err != nil {
		return nil, err
	}
	if _, err := ReadWithdrawn(fsys); err != nil {
		return nil, err
	}
	s := &Set{Format: Format, Version: version}
	for _, d := range dirs {
		b, err := fs.ReadFile(fsys, path.Join(d, "patch.json"))
		if err != nil {
			return nil, err
		}
		var p struct {
			Patch
			Sources []struct {
				Kind string `json:"kind"`
				URL  string `json:"url"`
			} `json:"sources"`
		}
		if err := json.Unmarshal(b, &p); err != nil {
			return nil, fmt.Errorf("%s: %w", d, err)
		}
		for _, src := range p.Sources {
			if src.Kind == "advisory" {
				p.Advisory = src.URL
				break
			}
		}
		rules, err := fs.ReadFile(fsys, path.Join(d, "rules.conf"))
		if err != nil {
			return nil, err
		}
		if p.ID != d {
			return nil, fmt.Errorf("%s: patch.json says id %q", d, p.ID)
		}
		s.Patches = append(s.Patches, SetPatch{Patch: p.Patch, Rules: string(rules)})
	}
	return s, s.Validate()
}

// Bundled is the set in this build, which the gateway's image has too.
var Bundled = sync.OnceValue(func() *Set {
	s, err := Build(files, BundledVersion)
	if err != nil {
		panic(err)
	}
	return s
})

// Validate checks what the gateway's handler checks, so a set it would
// refuse is refused before it's pushed: IDs, CVEs, and rules that are only
// SecRule, SecAction and SecMarker, with IDs in their patch's range.
func (s *Set) Validate() error {
	if s.Format < 1 || s.Format > Format {
		return fmt.Errorf("set format %d: this Docktrine reads %d", s.Format, Format)
	}
	if s.Version != BundledVersion && !setVersion.MatchString(s.Version) {
		return fmt.Errorf("version %q isn't a date (2026-12-19 or 2026-12-19.2)", s.Version)
	}
	if len(s.Patches) == 0 {
		return errors.New("the set has no patches")
	}
	seen := map[int]string{}
	for i, p := range s.Patches {
		if !patchID.MatchString(p.ID) || IsLocal(p.ID) {
			return fmt.Errorf("patch %d: id %q isn't VP-<4 digits>", i, p.ID)
		}
		if i > 0 && s.Patches[i-1].ID >= p.ID {
			return fmt.Errorf("%s: patches must be in order, each once", p.ID)
		}
		ids, err := checkPatch(p)
		if err != nil {
			return err
		}
		for _, id := range ids {
			if other, ok := seen[id]; ok {
				return fmt.Errorf("%s: rule %d is %s's too", p.ID, id, other)
			}
			seen[id] = p.ID
		}
	}
	return nil
}

// checkPatch checks one patch's identity and rules, and returns its rule IDs.
func checkPatch(p SetPatch) ([]int, error) {
	lo, hi, ok := RuleRange(p.ID)
	if !ok {
		return nil, fmt.Errorf("id %q isn't VP-<4 digits> or LP-<4 digits>", p.ID)
	}
	if len(p.CVEs) == 0 || p.Title == "" {
		return nil, fmt.Errorf("%s: cves and title are required", p.ID)
	}
	for _, c := range p.CVEs {
		if !cveID.MatchString(c) {
			return nil, fmt.Errorf("%s: %q isn't a CVE ID", p.ID, c)
		}
	}
	if err := checkRules(p.Rules); err != nil {
		return nil, fmt.Errorf("%s: %w", p.ID, err)
	}
	m := ruleID.FindAllStringSubmatch(p.Rules, -1)
	if len(m) == 0 {
		return nil, fmt.Errorf("%s: no rules", p.ID)
	}
	var ids []int
	for _, m := range m {
		id, _ := strconv.Atoi(m[1])
		if id < lo || id > hi {
			return nil, fmt.Errorf("%s: rule %d: its rules are %d to %d", p.ID, id, lo, hi)
		}
		if slices.Contains(ids, id) {
			return nil, fmt.Errorf("%s: rule %d is there twice", p.ID, id)
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// checkRules lets through rules and comments only: a patch can't include
// files, change the engine or remove other rules.
func checkRules(rules string) error {
	cont := false
	for i, line := range strings.Split(rules, "\n") {
		t := strings.TrimSpace(line)
		next := strings.HasSuffix(t, `\`)
		switch {
		case cont:
		case t == "" || strings.HasPrefix(t, "#"):
			next = false
		case !ruleStart.MatchString(t):
			return fmt.Errorf("line %d: only SecRule, SecAction and SecMarker", i+1)
		}
		cont = next
	}
	return nil
}

// Marshal is the set as published: indented, so a diff of two reads.
func (s *Set) Marshal() ([]byte, error) {
	b, err := json.MarshalIndent(s, "", "  ")
	return append(b, '\n'), err
}

// Sign signs a set file's bytes; the signature file is its base64.
func Sign(data []byte, key ed25519.PrivateKey) []byte {
	return []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(key, data)) + "\n")
}

// ErrSignature is a set whose signature no trusted key made.
var ErrSignature = errors.New("the signature doesn't match a trusted key")

// Verify checks sig against keys, then reads and validates the set. Nothing
// in data is read before the signature is checked.
func Verify(data, sig []byte, keys []ed25519.PublicKey) (*Set, error) {
	raw, err := base64.StdEncoding.DecodeString(string(bytes.TrimSpace(sig)))
	if err != nil || len(raw) != ed25519.SignatureSize {
		return nil, ErrSignature
	}
	if !slices.ContainsFunc(keys, func(k ed25519.PublicKey) bool { return ed25519.Verify(k, data, raw) }) {
		return nil, ErrSignature
	}
	var s Set
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		// A newer format may have fields this one doesn't know
		var f struct {
			Format int `json:"format"`
		}
		if json.Unmarshal(data, &f) == nil && f.Format > Format {
			return nil, fmt.Errorf("set format %d: this Docktrine reads %d", f.Format, Format)
		}
		return nil, fmt.Errorf("reading the set: %w", err)
	}
	if s.Version == BundledVersion {
		return nil, errors.New("a published set needs a date as its version")
	}
	return &s, s.Validate()
}

// CompareVersions orders two sets' versions: the bundled set comes before
// every published one. ok is false when one isn't a version.
func CompareVersions(a, b string) (cmp int, ok bool) {
	ka, oka := versionKey(a)
	kb, okb := versionKey(b)
	if !oka || !okb {
		return 0, false
	}
	return strings.Compare(ka, kb), true
}

func versionKey(v string) (string, bool) {
	if v == BundledVersion {
		return "", true
	}
	m := setVersion.FindStringSubmatch(v)
	if m == nil {
		return "", false
	}
	n := 1
	if m[2] != "" {
		n, _ = strconv.Atoi(m[2])
	}
	return fmt.Sprintf("%s.%04d", m[1], n), true
}

// Changes are what a set changes from the one before it, by patch ID.
type Changes struct {
	Added   []string `json:"added"`
	Removed []string `json:"removed"`
	// Rules or description changed
	Changed []string `json:"changed"`
}

// Empty reports whether nothing changed.
func (c Changes) Empty() bool { return len(c.Added)+len(c.Removed)+len(c.Changed) == 0 }

// Diff is what to changes from from.
func Diff(from, to *Set) Changes {
	c := Changes{Added: []string{}, Removed: []string{}, Changed: []string{}}
	old := map[string]SetPatch{}
	for _, p := range from.Patches {
		old[p.ID] = p
	}
	for _, p := range to.Patches {
		o, ok := old[p.ID]
		switch {
		case !ok:
			c.Added = append(c.Added, p.ID)
		case !samePatch(o, p):
			c.Changed = append(c.Changed, p.ID)
		}
		delete(old, p.ID)
	}
	for id := range old {
		c.Removed = append(c.Removed, id)
	}
	slices.Sort(c.Removed)
	return c
}

func samePatch(a, b SetPatch) bool {
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	return bytes.Equal(ja, jb)
}

// List is the set's patches as Docktrine shows them.
func (s *Set) List() []Patch {
	out := make([]Patch, len(s.Patches))
	for i, p := range s.Patches {
		out[i] = p.Patch
	}
	return out
}

var current atomic.Pointer[Set]

// SetCurrent records the set the gateway is given, so Known accepts its
// patches; nil goes back to the bundled one.
func SetCurrent(s *Set) { current.Store(s) }

// Current is the set given to the gateway, or nil for the bundled one.
func Current() *Set { return current.Load() }
