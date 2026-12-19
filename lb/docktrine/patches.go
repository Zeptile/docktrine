package docktrine

import (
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
// following its mode, but those a route turns off (patches_off).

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
}

// Rule IDs: patch VP-N has 3000000+100N to 3000000+100N+99.
const (
	patchRuleBase = 3000000
	patchRuleSpan = 100
)

var (
	patchID     = regexp.MustCompile(`^VP-(\d{4})$`)
	patchRuleID = regexp.MustCompile(`\bid:(\d+)`)
	cveID       = regexp.MustCompile(`^CVE-\d{4}-\d{4,}$`)
)

// patchSet is the patches loaded once, by ID, and which patch each of
// their rules belongs to.
type patchSet struct {
	list   []*Patch
	byRule map[int]*Patch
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
	set := &patchSet{byRule: map[int]*Patch{}}
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return set, nil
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
		for _, id := range p.ruleIDs {
			if other, ok := set.byRule[id]; ok {
				return nil, fmt.Errorf("patch %s: rule %d is %s's too", p.ID, id, other.ID)
			}
			set.byRule[id] = p
		}
		set.list = append(set.list, p)
	}
	return set, nil
}

func loadPatch(dir string) (*Patch, error) {
	b, err := os.ReadFile(filepath.Join(dir, "patch.json"))
	if err != nil {
		return nil, err
	}
	var p Patch
	if err := json.Unmarshal(b, &p); err != nil {
		return nil, fmt.Errorf("patch.json: %w", err)
	}
	m := patchID.FindStringSubmatch(p.ID)
	if m == nil {
		return nil, fmt.Errorf("id %q isn't VP-<4 digits>", p.ID)
	}
	if len(p.CVEs) == 0 || p.Title == "" {
		return nil, fmt.Errorf("cves and title are required")
	}
	for _, c := range p.CVEs {
		if !cveID.MatchString(c) {
			return nil, fmt.Errorf("%q isn't a CVE ID", c)
		}
	}
	rules, err := os.ReadFile(filepath.Join(dir, "rules.conf"))
	if err != nil {
		return nil, err
	}
	p.rules = string(rules)
	n, _ := strconv.Atoi(m[1])
	lo := patchRuleBase + n*patchRuleSpan
	for _, m := range patchRuleID.FindAllStringSubmatch(p.rules, -1) {
		id, _ := strconv.Atoi(m[1])
		if id < lo || id >= lo+patchRuleSpan {
			return nil, fmt.Errorf("rule %d: %s's rules are %d to %d", id, p.ID, lo, lo+patchRuleSpan-1)
		}
		if slices.Contains(p.ruleIDs, id) {
			return nil, fmt.Errorf("rule %d is there twice", id)
		}
		p.ruleIDs = append(p.ruleIDs, id)
	}
	if len(p.ruleIDs) == 0 {
		return nil, fmt.Errorf("rules.conf has no rules")
	}
	return &p, nil
}

// directives are the rules of the patches not turned off.
func (s *patchSet) directives(off []string) string {
	var b strings.Builder
	for _, p := range s.list {
		if slices.Contains(off, p.ID) {
			continue
		}
		fmt.Fprintf(&b, "# %s (%s): %s\n%s\n", p.ID, strings.Join(p.CVEs, ", "), p.Title, strings.TrimSpace(p.rules))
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
