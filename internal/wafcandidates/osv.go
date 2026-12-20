package wafcandidates

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

// osvVuln is the part of an OSV record a candidate uses.
type osvVuln struct {
	ID       string   `json:"id"`
	Summary  string   `json:"summary"`
	Details  string   `json:"details"`
	Aliases  []string `json:"aliases"`
	Affected []struct {
		Package *struct {
			Ecosystem string `json:"ecosystem"`
			Name      string `json:"name"`
		} `json:"package"`
		Ranges []struct {
			Type   string     `json:"type"`
			Events []osvEvent `json:"events"`
			// CVE records converted from NVD: the CPE ranges they came from
			DatabaseSpecific struct {
				Extracted []struct {
					Source string     `json:"source"`
					CPE    string     `json:"cpe"`
					Range  []osvEvent `json:"range"`
				} `json:"extracted_events"`
			} `json:"database_specific"`
		} `json:"ranges"`
	} `json:"affected"`
	DatabaseSpecific struct {
		CWEs []string `json:"cwe_ids"`
	} `json:"database_specific"`
}

type osvEvent struct {
	Introduced   string `json:"introduced,omitempty"`
	Fixed        string `json:"fixed,omitempty"`
	LastAffected string `json:"last_affected,omitempty"`
}

var errNotFound = errors.New("not found")

func (f *Feeds) osv(ctx context.Context, id string) (*osvVuln, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.OSVURL+"/v1/vulns/"+id, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "docktrine")
	resp, err := f.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, errNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("OSV %s: %s", id, resp.Status)
	}
	var v osvVuln
	if err := json.NewDecoder(http.MaxBytesReader(nil, resp.Body, 16<<20)).Decode(&v); err != nil {
		return nil, fmt.Errorf("OSV %s: %w", id, err)
	}
	return &v, nil
}

// lookUpOSV fills in each candidate's packages and advisories, from old
// when it has a recent answer. It returns how many it asked about (not
// counting the advisories it follows) and how many of those failed; a failed one goes without, and is asked again on
// the next build.
func (f *Feeds) lookUpOSV(ctx context.Context, cs []Candidate, old map[string]Candidate) (asked, failed int) {
	var (
		mu   sync.Mutex
		wg   sync.WaitGroup
		jobs = make(chan int)
	)
	for range 8 {
		wg.Go(func() {
			for i := range jobs {
				err := f.fillOSV(ctx, &cs[i])
				if err != nil {
					mu.Lock()
					failed++
					mu.Unlock()
				}
			}
		})
	}
	for i := range cs {
		if o, ok := old[cs[i].CVE]; ok {
			cs[i].Packages, cs[i].Advisories, cs[i].Aliases, cs[i].OSVAt = o.Packages, o.Advisories, o.Aliases, o.OSVAt
			if cs[i].Description == "" {
				cs[i].Description = o.Description
			}
			if len(cs[i].CWEs) == 0 {
				cs[i].CWEs = o.CWEs
			}
			continue
		}
		asked++
		jobs <- i
	}
	close(jobs)
	wg.Wait()
	return asked, failed
}

func (f *Feeds) fillOSV(ctx context.Context, c *Candidate) error {
	v, err := f.osv(ctx, c.CVE)
	if errors.Is(err, errNotFound) {
		c.OSVAt = time.Now().UTC()
		return nil
	}
	if err != nil {
		return err
	}
	var ghsa []*osvVuln
	for _, a := range v.Aliases {
		if !strings.HasPrefix(a, "GHSA-") {
			continue
		}
		g, err := f.osv(ctx, a)
		if errors.Is(err, errNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		ghsa = append(ghsa, g)
	}

	c.Aliases = v.Aliases
	c.Advisories = nil
	for _, g := range ghsa {
		c.Advisories = append(c.Advisories, "https://github.com/advisories/"+g.ID)
		c.Packages = mergePackages(c.Packages, packagesOf(g))
		if len(c.CWEs) == 0 {
			c.CWEs = g.DatabaseSpecific.CWEs
		}
	}
	c.Advisories = append(c.Advisories, "https://osv.dev/vulnerability/"+c.CVE)
	if len(c.Packages) == 0 {
		c.Packages = cpePackages(v)
	}
	if len(c.CWEs) == 0 {
		c.CWEs = v.DatabaseSpecific.CWEs
	}
	if c.Description == "" {
		c.Description = clip(cmpOr(v.Details, v.Summary), 600)
	}
	c.OSVAt = time.Now().UTC()
	return nil
}

func cmpOr(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

func clip(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	cut := strings.LastIndexByte(s[:n], ' ')
	if cut < n/2 {
		cut = n
	}
	return s[:cut] + "…"
}

// packagesOf reads a GitHub advisory's affected packages.
func packagesOf(v *osvVuln) []Package {
	var out []Package
	for _, a := range v.Affected {
		if a.Package == nil {
			continue
		}
		p := Package{Ecosystem: a.Package.Ecosystem, Name: a.Package.Name}
		for _, r := range a.Ranges {
			if r.Type != "SEMVER" && r.Type != "ECOSYSTEM" {
				continue
			}
			vs, fixed := ranges(r.Events)
			p.Versions = append(p.Versions, vs...)
			p.Fixed = append(p.Fixed, fixed...)
		}
		out = mergePackages(out, []Package{p})
	}
	return out
}

// cpePackages reads the CPE ranges of a CVE record converted from NVD: a
// "package" per CPE vendor and product.
func cpePackages(v *osvVuln) []Package {
	var out []Package
	for _, a := range v.Affected {
		for _, r := range a.Ranges {
			for _, e := range r.DatabaseSpecific.Extracted {
				if e.Source != "CPE_RANGE" {
					continue
				}
				parts := strings.Split(e.CPE, ":")
				if len(parts) < 5 {
					continue
				}
				vs, fixed := ranges(e.Range)
				out = mergePackages(out, []Package{{Name: parts[3] + "/" + parts[4], Versions: vs, Fixed: fixed}})
			}
		}
	}
	return out
}

// ranges turns OSV's events into the patch format's ranges.
func ranges(events []osvEvent) (versions, fixed []string) {
	from := ""
	open := false
	for _, e := range events {
		switch {
		case e.Introduced != "":
			if open {
				versions = append(versions, lower(from))
			}
			from, open = e.Introduced, true
		case e.Fixed != "":
			versions = append(versions, join(lower(from), "< "+e.Fixed))
			fixed = append(fixed, e.Fixed)
			open = false
		case e.LastAffected != "":
			versions = append(versions, join(lower(from), "<= "+e.LastAffected))
			open = false
		}
	}
	if open {
		versions = append(versions, cmpOr(lower(from), "every version"))
	}
	return versions, fixed
}

func lower(from string) string {
	if from == "" || from == "0" {
		return ""
	}
	return ">= " + from
}

func join(a, b string) string {
	if a == "" {
		return b
	}
	return a + ", " + b
}

// mergePackages adds b's packages to a, merging the same package's ranges.
func mergePackages(a, b []Package) []Package {
	for _, p := range b {
		i := slices.IndexFunc(a, func(q Package) bool { return q.Ecosystem == p.Ecosystem && q.Name == p.Name })
		if i < 0 {
			a = append(a, p)
			continue
		}
		for _, v := range p.Versions {
			if !slices.Contains(a[i].Versions, v) {
				a[i].Versions = append(a[i].Versions, v)
			}
		}
		for _, v := range p.Fixed {
			if !slices.Contains(a[i].Fixed, v) {
				a[i].Fixed = append(a[i].Fixed, v)
			}
		}
	}
	return a
}
