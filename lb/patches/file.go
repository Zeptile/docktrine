package patches

// A patch file is one patch as it's written: patch.json's fields (README.md)
// with its rules. `docktrine waf patch test|add FILE` read one, as a
// directory (patch.json and rules.conf, like lb/patches/VP-0001) or as one
// JSON file with the rules in "rules". Local patches (LP-0001) are added to
// one install only; their rules are 4000000+100N to +99.

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// File is a patch with everything it says about itself.
type File struct {
	ID       string   `json:"id"`
	CVEs     []string `json:"cves"`
	Title    string   `json:"title"`
	Software string   `json:"software"`
	Versions []string `json:"versions"`
	Fixed    []string `json:"fixed,omitempty"`
	Sources  []Source `json:"sources"`
	Tests    Tests    `json:"tests"`
	// How it proved itself as a local patch, when it was promoted from
	// one (lb/patches/promote)
	Evidence *Evidence `json:"evidence,omitempty"`
	// rules.conf
	Rules string `json:"rules"`
}

// Source is where a patch comes from.
type Source struct {
	// advisory, request-template or rule
	Kind    string `json:"kind"`
	URL     string `json:"url"`
	Licence string `json:"licence,omitempty"`
	Note    string `json:"note,omitempty"`
}

// Tests are the requests a patch must catch, and look-alikes it must pass.
type Tests struct {
	Caught []Request `json:"caught"`
	Pass   []Request `json:"pass"`
}

// Request is a request as a client sends it: Target is the raw request
// target, encodings and all.
type Request struct {
	Name    string            `json:"name"`
	Method  string            `json:"method"`
	Target  string            `json:"target"`
	Headers map[string]string `json:"headers,omitempty"`
	Body    string            `json:"body,omitempty"`
}

// Bounds on a patch file
const (
	maxFile     = 1 << 20
	maxRequests = 200
)

// ReadFile reads a patch from a directory (patch.json, rules.conf) or one
// JSON file with its rules in "rules".
func ReadFile(path string) (*File, error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	var data []byte
	rules := ""
	if st.IsDir() {
		if data, err = os.ReadFile(filepath.Join(path, "patch.json")); err != nil {
			return nil, err
		}
		r, err := os.ReadFile(filepath.Join(path, "rules.conf"))
		if err != nil {
			return nil, err
		}
		rules = string(r)
	} else if data, err = os.ReadFile(path); err != nil {
		return nil, err
	}
	f, err := ParseFile(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if st.IsDir() {
		if f.Rules != "" {
			return nil, fmt.Errorf("%s: rules go in rules.conf, not patch.json", path)
		}
		f.Rules = rules
	}
	return f, nil
}

// ParseFile reads a patch file's JSON; unknown fields are refused, so a
// misspelt one isn't silently dropped.
func ParseFile(data []byte) (*File, error) {
	if len(data) > maxFile {
		return nil, fmt.Errorf("over %d bytes", maxFile)
	}
	var f File
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		return nil, err
	}
	return &f, nil
}

// Check checks what the harness checks of a patch: its identity, its
// rules (only SecRule, SecAction and SecMarker, IDs in its range), that it
// says what it affects and where it comes from, and that it has tests both
// ways. It doesn't run them: the gateway does (TestPatch).
func (f *File) Check() error {
	if _, err := checkPatch(f.SetPatch()); err != nil {
		return err
	}
	if f.Software == "" || len(f.Versions) == 0 {
		return fmt.Errorf("%s: software and versions are required", f.ID)
	}
	advisory := false
	for _, s := range f.Sources {
		if !strings.HasPrefix(s.URL, "https://") {
			return fmt.Errorf("%s: source %q isn't an https URL", f.ID, s.URL)
		}
		switch s.Kind {
		case "advisory":
			advisory = true
		case "request-template", "rule":
			if s.Licence == "" {
				return fmt.Errorf("%s: %s needs its licence", f.ID, s.URL)
			}
		default:
			return fmt.Errorf("%s: source kind %q isn't advisory, request-template or rule", f.ID, s.Kind)
		}
	}
	if !advisory {
		return fmt.Errorf("%s: no advisory among its sources", f.ID)
	}
	if len(f.Tests.Caught) == 0 || len(f.Tests.Pass) == 0 {
		return fmt.Errorf("%s: needs requests it catches (tests.caught) and look-alikes it passes (tests.pass)", f.ID)
	}
	if len(f.Tests.Caught)+len(f.Tests.Pass) > maxRequests {
		return fmt.Errorf("%s: at most %d tests", f.ID, maxRequests)
	}
	var names []string
	for _, r := range slices.Concat(f.Tests.Caught, f.Tests.Pass) {
		if r.Name == "" || r.Method == "" || r.Target == "" {
			return fmt.Errorf("%s: every test needs a name, a method and a target", f.ID)
		}
		if slices.Contains(names, r.Name) {
			return fmt.Errorf("%s: two tests are named %q", f.ID, r.Name)
		}
		names = append(names, r.Name)
	}
	return nil
}

// SetPatch is the patch as a set has it: what the gateway reads.
func (f *File) SetPatch() SetPatch {
	return SetPatch{Patch: Patch{ID: f.ID, CVEs: f.CVEs, Title: f.Title, Software: f.Software,
		Versions: f.Versions, Fixed: f.Fixed, Advisory: f.advisory()}, Rules: f.Rules}
}

func (f *File) advisory() string {
	for _, s := range f.Sources {
		if s.Kind == "advisory" {
			return s.URL
		}
	}
	return ""
}

//go:embed corpus/ordinary.json
var corpusFile []byte

// Corpus is the ordinary traffic no patch may catch.
func Corpus() []Request {
	var c struct {
		Requests []Request `json:"requests"`
	}
	if err := json.Unmarshal(corpusFile, &c); err != nil {
		panic(err)
	}
	return c.Requests
}

// ErrNotLocal is a patch added locally with an ID that isn't LP-.
var ErrNotLocal = errors.New("a local patch's ID is LP-<4 digits> (LP-0001), with rules 4000000+100N to +99")

// Evidence is what a local patch did on the maintainer's install before it
// was promoted to the official set (lb/patches/promote): written into its
// patch.json, for the pull request and later readers.
type Evidence struct {
	// The local patch it was, and when it was added there
	From    string    `json:"from"`
	AddedAt time.Time `json:"added_at"`
	// Days it only logged, before it was promoted or before now
	DetectDays float64 `json:"detect_days"`
	// Requests the routes that ran it saw over those days, and its events
	Requests int64 `json:"requests"`
	Matches  int   `json:"matches"`
	// Its events that were ordinary requests, each cleared (the patch
	// fixed and tested again, or the event shown to be an attack)
	FalsePositives []FalsePositive `json:"false_positives"`
	// The install, in words: what it runs, so a reviewer can weigh it
	Install    string `json:"install"`
	PromotedAt string `json:"promoted_at"`
}

// FalsePositive is one of a patch's events on ordinary traffic.
type FalsePositive struct {
	// The event's ID (docktrine waf events --json)
	Event   int64  `json:"event"`
	Note    string `json:"note"`
	Cleared bool   `json:"cleared"`
}
