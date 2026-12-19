package docktrine

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The virtual patches' harness (lb/patches/test runs it): every patch in
// lb/patches against the handler, with its own tests and the shared corpus
// of ordinary traffic. TestMain points the handler at lb/patches, so every
// other test runs with the patches too.

const testPatchesDir = "../patches"

func TestMain(m *testing.M) {
	if os.Getenv("DOCKTRINE_LB_PATCHES") == "" {
		os.Setenv("DOCKTRINE_LB_PATCHES", testPatchesDir)
	}
	os.Exit(m.Run())
}

// patchFile is patch.json in full, as lb/patches/README.md has it.
type patchFile struct {
	ID       string        `json:"id"`
	CVEs     []string      `json:"cves"`
	Title    string        `json:"title"`
	Software string        `json:"software"`
	Versions []string      `json:"versions"`
	Fixed    []string      `json:"fixed"`
	Sources  []patchSource `json:"sources"`
	Tests    struct {
		Caught []testRequest `json:"caught"`
		Pass   []testRequest `json:"pass"`
	} `json:"tests"`
}

type patchSource struct {
	Kind    string `json:"kind"`
	URL     string `json:"url"`
	Licence string `json:"licence"`
	Note    string `json:"note"`
}

// testRequest is a request as a client sends it: target is the raw
// request target, encodings and all.
type testRequest struct {
	Name    string            `json:"name"`
	Method  string            `json:"method"`
	Target  string            `json:"target"`
	Headers map[string]string `json:"headers"`
	Body    string            `json:"body"`
}

// request parses it as Go's HTTP server would: a target the server
// refuses fails here too.
func (tr testRequest) request() (*http.Request, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s HTTP/1.1\r\nHost: shop.example.com\r\n", tr.Method, tr.Target)
	for k, v := range tr.Headers {
		fmt.Fprintf(&b, "%s: %s\r\n", k, v)
	}
	if tr.Body != "" {
		fmt.Fprintf(&b, "Content-Length: %d\r\n", len(tr.Body))
	}
	b.WriteString("\r\n" + tr.Body)
	r, err := http.ReadRequest(bufio.NewReader(strings.NewReader(b.String())))
	if err != nil {
		return nil, err
	}
	r.RemoteAddr = "203.0.113.9:40000"
	return r, nil
}

func readPatchFiles(t *testing.T) []patchFile {
	t.Helper()
	dirs, err := filepath.Glob(filepath.Join(testPatchesDir, "VP-*"))
	if err != nil || len(dirs) == 0 {
		t.Fatalf("no patches in %s: %v", testPatchesDir, err)
	}
	var list []patchFile
	for _, d := range dirs {
		b, err := os.ReadFile(filepath.Join(d, "patch.json"))
		if err != nil {
			t.Fatal(err)
		}
		var p patchFile
		dec := json.NewDecoder(strings.NewReader(string(b)))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&p); err != nil {
			t.Fatalf("%s: %v", d, err)
		}
		list = append(list, p)
	}
	return list
}

func readCorpus(t *testing.T) []testRequest {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(testPatchesDir, "corpus", "ordinary.json"))
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		Requests []testRequest `json:"requests"`
	}
	if err := json.Unmarshal(b, &c); err != nil {
		t.Fatal(err)
	}
	return c.Requests
}

// patchesIn are the patches the events name.
func patchesIn(events []Event) []string {
	var ids []string
	for _, e := range events {
		if e.Patch != "" && !slices.Contains(ids, e.Patch) {
			ids = append(ids, e.Patch)
		}
	}
	return ids
}

// TestPatchFormat checks what the handler doesn't read: each patch says
// what it affects and where it comes from, and has tests both ways.
func TestPatchFormat(t *testing.T) {
	set, err := LoadPatches(testPatchesDir)
	if err != nil {
		t.Fatal(err)
	}
	files := readPatchFiles(t)
	if len(set.list) != len(files) {
		t.Fatalf("the handler loads %d patches, lb/patches has %d", len(set.list), len(files))
	}
	for _, p := range files {
		if p.Software == "" || len(p.Versions) == 0 {
			t.Errorf("%s: software and versions are required", p.ID)
		}
		advisory := false
		for _, s := range p.Sources {
			if !strings.HasPrefix(s.URL, "https://") {
				t.Errorf("%s: source %q isn't an https URL", p.ID, s.URL)
			}
			switch s.Kind {
			case "advisory":
				advisory = true
			case "request-template", "rule":
				if s.Licence == "" {
					t.Errorf("%s: %s needs its licence", p.ID, s.URL)
				}
			default:
				t.Errorf("%s: source kind %q isn't advisory, request-template or rule", p.ID, s.Kind)
			}
		}
		if !advisory {
			t.Errorf("%s: no advisory among its sources", p.ID)
		}
		if len(p.Tests.Caught) == 0 || len(p.Tests.Pass) == 0 {
			t.Errorf("%s: needs requests it catches and look-alikes it passes", p.ID)
		}
	}
}

func TestPatches(t *testing.T) {
	block := newWAF(t, &WAF{Mode: ModeBlock})
	detect := newWAF(t, &WAF{Mode: ModeDetect})
	for _, p := range readPatchFiles(t) {
		off := newWAF(t, &WAF{Mode: ModeBlock, PatchesOff: []string{p.ID}})
		for _, tr := range p.Tests.Caught {
			t.Run(p.ID+"/caught/"+tr.Name, func(t *testing.T) {
				r, err := tr.request()
				if err != nil {
					t.Fatal(err)
				}
				s := serve(t, block, r)
				if s.rec.Code != http.StatusForbidden || s.backend.called {
					t.Errorf("block: status %d, backend called %v; want 403, not called", s.rec.Code, s.backend.called)
				}
				if !slices.Contains(patchesIn(s.events), p.ID) {
					t.Fatalf("no event names %s: %+v", p.ID, s.events)
				}
				for _, e := range s.events {
					if e.Patch == p.ID && (e.CVE != strings.Join(p.CVEs, ", ") || !strings.HasPrefix(e.Message, "Virtual patch "+p.ID+" (") || !e.Blocked) {
						t.Errorf("event: %+v", e)
					}
				}
				r, _ = tr.request()
				s = serve(t, detect, r)
				if !s.backend.called || !slices.Contains(patchesIn(s.events), p.ID) {
					t.Errorf("detect: backend called %v, events %+v", s.backend.called, s.events)
				}
				for _, e := range s.events {
					if e.Patch == p.ID && (e.Blocked || !e.WouldBlock) {
						t.Errorf("detect event: %+v", e)
					}
				}
				r, _ = tr.request()
				s = serve(t, off, r)
				if slices.Contains(patchesIn(s.events), p.ID) {
					t.Errorf("turned off, but still: %+v", s.events)
				}
			})
		}
		for _, tr := range p.Tests.Pass {
			t.Run(p.ID+"/pass/"+tr.Name, func(t *testing.T) {
				r, err := tr.request()
				if err != nil {
					t.Fatal(err)
				}
				if got := patchesIn(serve(t, block, r).events); len(got) > 0 {
					t.Errorf("caught by %v", got)
				}
			})
		}
	}
	for _, tr := range readCorpus(t) {
		t.Run("corpus/"+tr.Name, func(t *testing.T) {
			r, err := tr.request()
			if err != nil {
				t.Fatal(err)
			}
			if got := patchesIn(serve(t, block, r).events); len(got) > 0 {
				t.Errorf("caught by %v", got)
			}
		})
	}
}

func TestLoadPatchesChecks(t *testing.T) {
	write := func(t *testing.T, id, patch, rules string) string {
		dir := t.TempDir()
		os.MkdirAll(filepath.Join(dir, id), 0o755)
		os.WriteFile(filepath.Join(dir, id, "patch.json"), []byte(patch), 0o644)
		os.WriteFile(filepath.Join(dir, id, "rules.conf"), []byte(rules), 0o644)
		return dir
	}
	ok := `{"id":"VP-0007","cves":["CVE-2024-1234"],"title":"t"}`
	rule := `SecRule ARGS "@contains x" "id:3000700,phase:1,deny,log"`
	if _, err := LoadPatches(write(t, "VP-0007", ok, rule)); err != nil {
		t.Errorf("valid patch: %v", err)
	}
	for name, dir := range map[string]string{
		"rule out of range": write(t, "VP-0007", ok, `SecRule ARGS "@contains x" "id:3000800,phase:1,deny,log"`),
		"no rules":          write(t, "VP-0007", ok, "# nothing\n"),
		"id mismatch":       write(t, "VP-0007", `{"id":"VP-0008","cves":["CVE-2024-1234"],"title":"t"}`, rule),
		"bad CVE":           write(t, "VP-0007", `{"id":"VP-0007","cves":["2024-1234"],"title":"t"}`, rule),
	} {
		if _, err := LoadPatches(dir); err == nil {
			t.Errorf("%s: loaded", name)
		}
	}
	if set, err := LoadPatches(filepath.Join(t.TempDir(), "none")); err != nil || len(set.list) != 0 {
		t.Errorf("no directory: %v, %v", set, err)
	}
}

func TestPatchesOffValidate(t *testing.T) {
	w := &WAF{Mode: ModeDetect, PatchesOff: []string{"VP-0002", "VP-0001", "VP-0002"}}
	if err := w.Validate(); err != nil || !slices.Equal(w.PatchesOff, []string{"VP-0001", "VP-0002"}) {
		t.Errorf("%v %v", err, w.PatchesOff)
	}
	if err := (&WAF{Mode: ModeDetect, PatchesOff: []string{"VP-1;"}}).Validate(); err == nil {
		t.Error("bad ID validated")
	}
}
