package main

// promote turns a local patch that proved itself on the maintainer's
// install into an official one in lb/patches (lb/patches/README.md,
// "Promoting a local patch"):
//
//	docktrine waf patch list --json > list.json
//	lb/patches/promote list.json record.json [LP-0003]
//
// record.json is what the patch did there, which Docktrine doesn't count
// for it: requests the routes running it saw, its events, and the false
// positives among them, each cleared or not. It refuses a patch that
// logged for less than -min-detect, is switched off, or has a false
// positive still open; otherwise it writes VP-<next>/ with the rules
// renumbered and the evidence in patch.json, and prints the pull
// request's summary.

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/lb/patches"
)

// MinDetect is how long a local patch must have only logged.
const MinDetect = 7 * 24 * time.Hour

// localList is `docktrine waf patch list --json`.
type localList struct {
	Patches []localRecord `json:"patches"`
}

type localRecord struct {
	ID          string          `json:"id"`
	File        patches.File    `json:"file"`
	Enabled     bool            `json:"enabled"`
	DetectUntil time.Time       `json:"detect_until"`
	PromotedAt  *time.Time      `json:"promoted_at"`
	AddedAt     time.Time       `json:"added_at"`
	Test        json.RawMessage `json:"test"`
}

// record is what the maintainer counted on their install.
type record struct {
	Install        string                  `json:"install"`
	Requests       int64                   `json:"requests"`
	Matches        int                     `json:"matches"`
	FalsePositives []patches.FalsePositive `json:"false_positives"`
}

type promotion struct {
	dir       string
	list      []byte
	record    []byte
	id        string
	minDetect time.Duration
	now       time.Time
}

func promote(args []string) error {
	fs := flag.NewFlagSet("promote", flag.ExitOnError)
	dir := fs.String("dir", "lb/patches", "the patches' directory")
	minDetect := fs.Duration("min-detect", MinDetect, "how long it must have only logged")
	_ = fs.Parse(args)
	if fs.NArg() < 2 || fs.NArg() > 3 {
		return errors.New("usage: patchset promote [-dir lb/patches] LIST.json RECORD.json [LP-0001]")
	}
	p := promotion{dir: *dir, minDetect: *minDetect, now: time.Now().UTC()}
	var err error
	if p.list, err = os.ReadFile(fs.Arg(0)); err != nil {
		return err
	}
	if p.record, err = os.ReadFile(fs.Arg(1)); err != nil {
		return err
	}
	p.id = strings.ToUpper(fs.Arg(2))
	f, err := p.run()
	if err != nil {
		return err
	}
	return summary(os.Stdout, f)
}

// run checks the patch and its record, and writes it as VP-<next>.
func (p promotion) run() (*patches.File, error) {
	var list localList
	if err := json.Unmarshal(p.list, &list); err != nil {
		return nil, fmt.Errorf("the list (docktrine waf patch list --json): %w", err)
	}
	var lp *localRecord
	for i, r := range list.Patches {
		if r.ID == p.id || (p.id == "" && len(list.Patches) == 1) {
			lp = &list.Patches[i]
		}
	}
	if lp == nil {
		if p.id == "" {
			return nil, fmt.Errorf("the list has %d patches: say which (LP-0001)", len(list.Patches))
		}
		return nil, fmt.Errorf("%s isn't in the list", p.id)
	}
	var rec record
	dec := json.NewDecoder(strings.NewReader(string(p.record)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&rec); err != nil {
		return nil, fmt.Errorf("the record: %w", err)
	}
	ev, err := p.evidence(lp, rec)
	if err != nil {
		return nil, err
	}

	id, err := nextID(p.dir)
	if err != nil {
		return nil, err
	}
	f := lp.File
	if f.Rules, err = renumber(f.Rules, lp.ID, id); err != nil {
		return nil, err
	}
	f.ID, f.Evidence = id, ev
	if err := f.Check(); err != nil {
		return nil, err
	}
	return &f, write(filepath.Join(p.dir, id), &f)
}

// evidence checks the local patch's record: switched on, tested, long
// enough in detect, every false positive cleared.
func (p promotion) evidence(lp *localRecord, rec record) (*patches.Evidence, error) {
	if !patches.IsLocal(lp.ID) || lp.File.ID != lp.ID {
		return nil, fmt.Errorf("%s isn't a local patch's record", lp.ID)
	}
	if !lp.Enabled {
		return nil, fmt.Errorf("%s is switched off on your install: what it logged doesn't say how it behaves", lp.ID)
	}
	var test struct {
		Passed *bool `json:"passed"`
	}
	if json.Unmarshal(lp.Test, &test) != nil || test.Passed == nil || !*test.Passed {
		return nil, fmt.Errorf("%s has no passed test in its record", lp.ID)
	}
	end := p.now
	if lp.PromotedAt != nil {
		// It follows the routes' modes since: blocking isn't logging
		end = *lp.PromotedAt
	}
	detect := end.Sub(lp.AddedAt)
	if detect < p.minDetect {
		return nil, fmt.Errorf("%s only logged for %.1f days: it needs %.0f (add it with --detect-for %s or longer, and wait)",
			lp.ID, detect.Hours()/24, p.minDetect.Hours()/24, p.minDetect)
	}
	if rec.Install == "" {
		return nil, errors.New("the record: install is required: say what your install runs")
	}
	if rec.Requests <= 0 {
		return nil, errors.New("the record: requests is required: the requests the routes running it saw while it logged")
	}
	if rec.Matches < len(rec.FalsePositives) {
		return nil, fmt.Errorf("the record: %d false positives, but %d matches", len(rec.FalsePositives), rec.Matches)
	}
	var open []string
	for _, fp := range rec.FalsePositives {
		if fp.Event == 0 || fp.Note == "" {
			return nil, errors.New("the record: each false positive needs its event and a note")
		}
		if !fp.Cleared {
			open = append(open, strconv.FormatInt(fp.Event, 10))
		}
	}
	if len(open) > 0 {
		return nil, fmt.Errorf("%s has false positives still open (events %s): fix the patch, test it, and clear them first", lp.ID, strings.Join(open, ", "))
	}
	fps := rec.FalsePositives
	if fps == nil {
		fps = []patches.FalsePositive{}
	}
	return &patches.Evidence{From: lp.ID, AddedAt: lp.AddedAt.UTC(), DetectDays: float64(int(detect.Hours()/24*10)) / 10,
		Requests: rec.Requests, Matches: rec.Matches, FalsePositives: fps, Install: rec.Install,
		PromotedAt: p.now.Format(time.DateOnly)}, nil
}

// nextID is the first VP- number after every patch's and every withdrawn
// one's: IDs are never given twice.
func nextID(dir string) (string, error) {
	fsys := os.DirFS(dir)
	withdrawn, err := patches.ReadWithdrawn(fsys)
	if err != nil {
		return "", err
	}
	dirs, err := filepath.Glob(filepath.Join(dir, "VP-*"))
	if err != nil {
		return "", err
	}
	n := 0
	ids := []string{}
	for _, d := range dirs {
		ids = append(ids, filepath.Base(d))
	}
	for _, w := range withdrawn {
		ids = append(ids, w.ID)
	}
	for _, id := range ids {
		if k, err := strconv.Atoi(strings.TrimPrefix(id, "VP-")); err == nil && k > n {
			n = k
		}
	}
	if n == 0 {
		return "", fmt.Errorf("no patches in %s: is it lb/patches?", dir)
	}
	return fmt.Sprintf("VP-%04d", n+1), nil
}

var ruleIDs = regexp.MustCompile(`\bid:(\d+)`)

// renumber moves rules from patch from's range to patch to's.
func renumber(rules, from, to string) (string, error) {
	lo, hi, _ := patches.RuleRange(from)
	nlo, _, ok := patches.RuleRange(to)
	if !ok {
		return "", fmt.Errorf("%q isn't a patch ID", to)
	}
	var bad error
	out := ruleIDs.ReplaceAllStringFunc(rules, func(m string) string {
		id, _ := strconv.Atoi(m[len("id:"):])
		if id < lo || id > hi {
			bad = fmt.Errorf("%s: rule %d isn't in its range, %d to %d", from, id, lo, hi)
			return m
		}
		return "id:" + strconv.Itoa(nlo+id-lo)
	})
	return out, bad
}

// write puts f in dir as patch.json and rules.conf.
func write(dir string, f *patches.File) error {
	if _, err := os.Stat(dir); err == nil {
		return fmt.Errorf("%s is already there", dir)
	}
	meta := *f
	meta.Rules = ""
	b, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	// rules is patch.json's only when the patch is one file
	b = []byte(strings.Replace(string(b), ",\n  \"rules\": \"\"", "", 1))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "patch.json"), append(b, '\n'), 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "rules.conf"), []byte(strings.TrimRight(f.Rules, "\n")+"\n"), 0o644)
}

// summary is the pull request's description, to start from.
func summary(w io.Writer, f *patches.File) error {
	e := f.Evidence
	fmt.Fprintf(w, "Wrote lb/patches/%s. Next: lb/patches/test %s, then open the pull request.\n\n", f.ID, f.ID)
	fmt.Fprintf(w, "## %s: %s\n\n", f.ID, f.Title)
	fmt.Fprintf(w, "%s, in %s. Promoted from local patch %s.\n\n", strings.Join(f.CVEs, ", "), f.Software, e.From)
	fmt.Fprintf(w, "| | |\n|---|---|\n")
	fmt.Fprintf(w, "| Install | %s |\n| In detect | %.1f days, from %s |\n| Requests seen | %d |\n| Matches | %d |\n| False positives | %d, all cleared |\n\n",
		e.Install, e.DetectDays, e.AddedAt.Format(time.DateOnly), e.Requests, e.Matches, len(e.FalsePositives))
	for _, fp := range e.FalsePositives {
		fmt.Fprintf(w, "- Event %d: %s\n", fp.Event, fp.Note)
	}
	fmt.Fprintln(w, "\nSources:")
	for _, s := range f.Sources {
		line := "- " + s.Kind + ": " + s.URL
		if s.Licence != "" {
			line += " (" + s.Licence + ")"
		}
		fmt.Fprintln(w, line)
	}
	fmt.Fprintf(w, "\nTests: %d requests it catches, %d look-alikes it passes, and the corpus.\n", len(f.Tests.Caught), len(f.Tests.Pass))
	return nil
}
