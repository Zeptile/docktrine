package docktrine

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// Virtual patches (lb/patches/README.md): targeted rules for known CVEs,
// bundled in the image. Every WAF runs them before the Core Rule Set,
// following its mode, but those a route turns off (patches_off). A config
// with the docktrine_patches app (patchset.go) brings a newer set, which
// replaces the bundled one.

// PatchesDir is where the image keeps them; DOCKTRINE_LB_PATCHES overrides
// it. No directory means no patches.
const PatchesDir = "/usr/share/docktrine-lb/patches"

// Patch is one virtual patch, as the handler needs it: patch.json's
// identity, and the rules in rules.conf.
type Patch struct {
	ID    string   `json:"id"`
	CVEs  []string `json:"cves"`
	Title string   `json:"title"`

	rules   string
	ruleIDs []int
	// A local patch in its first days: logged, never refused, whatever
	// the route's mode
	detect bool
}

// Rule IDs: patch VP-N has 3000000+100N to 3000000+100N+99, and a local
// patch LP-N (added on one install) 4000000+100N to +99.
const (
	patchRuleBase      = 3000000
	localPatchRuleBase = 4000000
	patchRuleSpan      = 100
)

var (
	patchID     = regexp.MustCompile(`^VP-(\d{4})$`)
	localID     = regexp.MustCompile(`^LP-(\d{4})$`)
	patchRuleID = regexp.MustCompile(`\bid:(\d+)`)
	cveID       = regexp.MustCompile(`^CVE-\d{4}-\d{4,}$`)
	// A rule's first line; what follows a backslash continues it
	patchRuleStart = regexp.MustCompile(`^(?:SecRule|SecAction|SecMarker)\s`)
)

// patchSet is the patches loaded once, by ID, and which patch each of
// their rules belongs to.
type patchSet struct {
	// "bundled", or the version of the set the config brought
	version string
	list    []*Patch
	byRule  map[int]*Patch
	// Tells sets apart in a WAF's key: a hash of the rules
	key string
}

// newPatchSet indexes the patches' rules, which no two may share.
func newPatchSet(version string, list []*Patch) (*patchSet, error) {
	set := &patchSet{version: version, list: list, byRule: map[int]*Patch{}}
	h := sha256.New()
	for _, p := range list {
		for _, id := range p.ruleIDs {
			if other, ok := set.byRule[id]; ok {
				return nil, fmt.Errorf("patch %s: rule %d is %s's too", p.ID, id, other.ID)
			}
			set.byRule[id] = p
		}
		fmt.Fprintf(h, "%s\x00%q\x00%s\x00%s\x00%v\x00", p.ID, p.CVEs, p.Title, p.rules, p.detect)
	}
	set.key = version + ":" + hex.EncodeToString(h.Sum(nil))[:16]
	return set, nil
}

var (
	patchesOnce   sync.Once
	loadedPatches *patchSet
	patchesErr    error
)

// patches loads the bundled patches the first time a WAF needs them.
func patches() (*patchSet, error) {
	patchesOnce.Do(func() {
		dir := os.Getenv("DOCKTRINE_LB_PATCHES")
		if dir == "" {
			dir = PatchesDir
		}
		loadedPatches, patchesErr = LoadPatches(dir)
	})
	return loadedPatches, patchesErr
}

// LoadPatches reads every <ID>/patch.json and rules.conf under dir, and
// checks that each rule's ID is in its patch's range.
func LoadPatches(dir string) (*patchSet, error) {
	var list []*Patch
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return newPatchSet(bundledVersion, nil)
	}
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if !e.IsDir() || !patchID.MatchString(e.Name()) {
			continue
		}
		p, err := loadPatch(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, fmt.Errorf("patch %s: %w", e.Name(), err)
		}
		if p.ID != e.Name() {
			return nil, fmt.Errorf("patch %s: patch.json says id %q", e.Name(), p.ID)
		}
		list = append(list, p)
	}
	return newPatchSet(bundledVersion, list)
}

// bundledVersion is the version of the image's set.
const bundledVersion = "bundled"

func loadPatch(dir string) (*Patch, error) {
	b, err := os.ReadFile(filepath.Join(dir, "patch.json"))
	if err != nil {
		return nil, err
	}
	var p Patch
	if err := json.Unmarshal(b, &p); err != nil {
		return nil, fmt.Errorf("patch.json: %w", err)
	}
	rules, err := os.ReadFile(filepath.Join(dir, "rules.conf"))
	if err != nil {
		return nil, err
	}
	p.rules = string(rules)
	return &p, p.check()
}

// check checks the patch and finds its rules' IDs.
func (p *Patch) check() error {
	base := patchRuleBase
	m := patchID.FindStringSubmatch(p.ID)
	if m == nil {
		if m = localID.FindStringSubmatch(p.ID); m == nil {
			return fmt.Errorf("id %q isn't VP-<4 digits> or LP-<4 digits>", p.ID)
		}
		base = localPatchRuleBase
	}
	if len(p.CVEs) == 0 || p.Title == "" {
		return fmt.Errorf("cves and title are required")
	}
	for _, c := range p.CVEs {
		if !cveID.MatchString(c) {
			return fmt.Errorf("%q isn't a CVE ID", c)
		}
	}
	// Rules and comments only: a patch can't include files, change the
	// engine or remove other rules
	cont := false
	for i, line := range strings.Split(p.rules, "\n") {
		t := strings.TrimSpace(line)
		next := strings.HasSuffix(t, `\`)
		switch {
		case cont:
		case t == "" || strings.HasPrefix(t, "#"):
			next = false
		case !patchRuleStart.MatchString(t):
			return fmt.Errorf("rules.conf line %d: only SecRule, SecAction and SecMarker", i+1)
		}
		cont = next
	}
	p.ruleIDs = nil
	n, _ := strconv.Atoi(m[1])
	lo := base + n*patchRuleSpan
	for _, m := range patchRuleID.FindAllStringSubmatch(p.rules, -1) {
		id, _ := strconv.Atoi(m[1])
		if id < lo || id >= lo+patchRuleSpan {
			return fmt.Errorf("rule %d: %s's rules are %d to %d", id, p.ID, lo, lo+patchRuleSpan-1)
		}
		if slices.Contains(p.ruleIDs, id) {
			return fmt.Errorf("rule %d is there twice", id)
		}
		p.ruleIDs = append(p.ruleIDs, id)
	}
	if len(p.ruleIDs) == 0 {
		return fmt.Errorf("rules.conf has no rules")
	}
	return nil
}

// directives are the rules of the patches not turned off.
func (s *patchSet) directives(off []string) string {
	if s == nil {
		return ""
	}
	var b strings.Builder
	for _, p := range s.list {
		if slices.Contains(off, p.ID) {
			continue
		}
		fmt.Fprintf(&b, "# %s (%s): %s\n%s\n", p.ID, strings.Join(p.CVEs, ", "), p.Title, strings.TrimSpace(p.rules))
		if p.detect {
			// Its rules log, and pass: in block mode too
			lo := p.ruleIDs[0] / patchRuleSpan * patchRuleSpan
			fmt.Fprintf(&b, "SecRuleUpdateActionById %d-%d \"pass\"\n", lo, lo+patchRuleSpan-1)
		}
	}
	return b.String()
}

// forRule is the patch a rule belongs to, or nil.
func (s *patchSet) forRule(id int) *Patch {
	if s == nil || id < patchRuleBase {
		return nil
	}
	return s.byRule[id]
}
