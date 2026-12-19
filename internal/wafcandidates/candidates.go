// Package wafcandidates builds the list of CVEs a virtual patch could be
// written for, from open data, once a day: CISA's Known Exploited
// Vulnerabilities, FIRST's EPSS scores and OSV (which carries the GitHub
// Advisory Database), with the exploit's request shape linked from
// nuclei-templates and Emerging Threats Open. It is deterministic: no model
// reads or ranks anything, and the same feeds give the same list. Writing a
// patch from a candidate is Claude Code's job on an admin's machine,
// through the CLI or MCP (docs/roadmap/waf.md).
package wafcandidates

import (
	"cmp"
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// Licences of the sources a candidate links to
const (
	LicenceNuclei = "MIT"
	// Emerging Threats' own rules, sids 2000000 to 2799999 (their LICENSE);
	// the GPL and ET Pro ranges are left out
	LicenceET = "BSD-3-Clause"
)

// MinEPSS is the score a CVE that CISA hasn't seen exploited needs to be a
// candidate: likely to be exploited within 30 days.
const MinEPSS = 0.9

// MaxCandidates caps the list, after ranking.
const MaxCandidates = 1000

// osvReuse is how long an OSV lookup from the previous list is kept.
const osvReuse = 7 * 24 * time.Hour

// List is one build.
type List struct {
	BuiltAt    time.Time   `json:"built_at"`
	Sources    []Source    `json:"sources"`
	Candidates []Candidate `json:"candidates"`
}

// Source says what one feed gave.
type Source struct {
	Name    string `json:"name"`
	URL     string `json:"url"`
	Licence string `json:"licence,omitempty"`
	// The feed's own version or date, when it has one
	Version string `json:"version,omitempty"`
	Count   int    `json:"count"`
	// A feed that failed: required ones fail the build
	Error string `json:"error,omitempty"`
}

// Candidate is a CVE a virtual patch could be written for.
type Candidate struct {
	CVE         string `json:"cve"`
	Title       string `json:"title"`
	Vendor      string `json:"vendor,omitempty"`
	Product     string `json:"product,omitempty"`
	Description string `json:"description,omitempty"`
	// In CISA's catalog: exploited in the wild
	KEV *KEV `json:"kev,omitempty"`
	// The probability of exploitation in the next 30 days, and its
	// percentile among every CVE
	EPSS       float64 `json:"epss"`
	Percentile float64 `json:"percentile"`
	// Advisories: GitHub's when there is one, then the CVE's record
	Advisories []string `json:"advisories,omitempty"`
	Aliases    []string `json:"aliases,omitempty"`
	CWEs       []string `json:"cwes,omitempty"`
	// Affected packages and versions, from OSV
	Packages  []Package  `json:"packages,omitempty"`
	Templates []Template `json:"templates,omitempty"`
	Rules     []Rule     `json:"rules,omitempty"`
	// Why it was kept, in words
	Why []string `json:"why"`
	// When OSV was asked about it; a later build reuses the answer for a while
	OSVAt time.Time `json:"osv_at,omitzero"`
}

// KEV is what CISA's catalog says of a CVE.
type KEV struct {
	Added      string `json:"added"`
	Ransomware bool   `json:"ransomware,omitempty"`
	URL        string `json:"url"`
}

// Package is one affected package, as OSV has it.
type Package struct {
	Ecosystem string `json:"ecosystem,omitempty"`
	Name      string `json:"name"`
	// Ranges as ">= 1.2.0, < 1.2.5" (the patch format's)
	Versions []string `json:"versions,omitempty"`
	Fixed    []string `json:"fixed,omitempty"`
}

// Template is a nuclei template for the CVE: the exploit's request.
type Template struct {
	Name     string `json:"name"`
	Severity string `json:"severity,omitempty"`
	URL      string `json:"url"`
	Raw      string `json:"raw"`
	Licence  string `json:"licence"`
}

// Rule is an Emerging Threats Open HTTP rule naming the CVE.
type Rule struct {
	SID     int    `json:"sid"`
	Msg     string `json:"msg"`
	Rule    string `json:"rule"`
	Enabled bool   `json:"enabled"`
	Licence string `json:"licence"`
}

// Build fetches the feeds and builds the list. prev, the last list, lends
// its recent OSV answers. A required feed that fails fails the build: a
// list without exploitation data would rank nothing.
func Build(ctx context.Context, f *Feeds, prev *List) (*List, error) {
	list := &List{BuiltAt: time.Now().UTC()}

	var (
		kev     map[string]kevEntry
		kevVer  string
		epss    map[string]epssScore
		epssVer string
		nuclei  map[string]Template
		et      map[string][]Rule
		errs    = make([]error, 4)
		wg      sync.WaitGroup
	)
	wg.Add(4)
	go func() { defer wg.Done(); kev, kevVer, errs[0] = f.kev(ctx) }()
	go func() { defer wg.Done(); epss, epssVer, errs[1] = f.epss(ctx) }()
	go func() { defer wg.Done(); nuclei, errs[2] = f.nuclei(ctx) }()
	go func() { defer wg.Done(); et, errs[3] = f.et(ctx) }()
	wg.Wait()

	src := func(name, url, licence, version string, count int, err error) Source {
		s := Source{Name: name, URL: url, Licence: licence, Version: version, Count: count}
		if err != nil {
			s.Error = err.Error()
		}
		return s
	}
	ruleCount := 0
	for _, r := range et {
		ruleCount += len(r)
	}
	list.Sources = []Source{
		src("CISA KEV", f.KEVURL, "", kevVer, len(kev), errs[0]),
		src("EPSS", f.EPSSURL, "", epssVer, len(epss), errs[1]),
		src("nuclei-templates", f.NucleiURL, LicenceNuclei, "", len(nuclei), errs[2]),
		src("Emerging Threats Open", f.ETURL, LicenceET, "", ruleCount, errs[3]),
		{Name: "OSV", URL: f.OSVURL},
	}
	// Emerging Threats is the only optional one: the others decide the list
	for i, err := range errs[:3] {
		if err != nil {
			return list, fmt.Errorf("%s: %w", list.Sources[i].Name, err)
		}
	}

	byCVE := map[string]*Candidate{}
	consider := func(id string) *Candidate {
		if c := byCVE[id]; c != nil {
			return c
		}
		t, hasTemplate := nuclei[id]
		rules := et[id]
		if !hasTemplate && len(rules) == 0 {
			return nil
		}
		c := &Candidate{CVE: id, Rules: rules}
		if hasTemplate {
			c.Templates = []Template{t}
			c.Title = t.Name
		}
		byCVE[id] = c
		return c
	}

	for id, k := range kev {
		if excluded(k.Vendor, k.Product) {
			continue
		}
		c := consider(id)
		if c == nil {
			continue
		}
		c.Title = cmp.Or(k.Name, c.Title)
		c.Vendor, c.Product, c.Description, c.CWEs = k.Vendor, k.Product, k.Description, k.CWEs
		c.KEV = &KEV{Added: k.Added, Ransomware: k.ransomware(),
			URL: "https://www.cisa.gov/known-exploited-vulnerabilities-catalog?field_cve=" + id}
		c.Why = append(c.Why, "exploited in the wild (CISA KEV, added "+k.Added+")")
	}
	for id, t := range nuclei {
		if _, ok := kev[id]; ok {
			continue
		}
		if s := epss[id]; s.Score >= MinEPSS && !excludedName(t.Name) {
			c := consider(id)
			c.Why = append(c.Why, fmt.Sprintf("likely to be exploited soon (EPSS %.2f)", s.Score))
		}
	}

	var out []Candidate
	for id, c := range byCVE {
		s := epss[id]
		c.EPSS, c.Percentile = s.Score, s.Percentile
		if len(c.Templates) > 0 {
			c.Why = append(c.Why, "reachable over HTTP (a nuclei HTTP template)")
		} else {
			c.Why = append(c.Why, "reachable over HTTP (an Emerging Threats HTTP rule)")
		}
		if c.Title == "" && len(c.Rules) > 0 {
			c.Title = c.Rules[0].Msg
		}
		out = append(out, *c)
	}
	Rank(out)
	if len(out) > MaxCandidates {
		out = out[:MaxCandidates]
	}

	// OSV for what made the list, reusing recent answers
	old := map[string]Candidate{}
	if prev != nil {
		for _, c := range prev.Candidates {
			if !c.OSVAt.IsZero() && time.Since(c.OSVAt) < osvReuse {
				old[c.CVE] = c
			}
		}
	}
	asked, failed := f.lookUpOSV(ctx, out, old)
	// Candidates with an answer, new or reused
	for _, c := range out {
		if !c.OSVAt.IsZero() {
			list.Sources[4].Count++
		}
	}
	if failed > 0 {
		list.Sources[4].Error = fmt.Sprintf("%d of %d lookups failed", failed, asked)
	}

	list.Candidates = out
	return list, nil
}

// Rank sorts candidates: exploited in the wild first, then by EPSS, then
// the newest CVE. Step 16's image scan will put this install's own first.
func Rank(cs []Candidate) {
	slices.SortStableFunc(cs, func(a, b Candidate) int {
		if (a.KEV != nil) != (b.KEV != nil) {
			if a.KEV != nil {
				return -1
			}
			return 1
		}
		if c := cmp.Compare(b.EPSS, a.EPSS); c != 0 {
			return c
		}
		return compareCVE(b.CVE, a.CVE)
	})
}

// compareCVE orders CVE IDs by year, then number.
func compareCVE(a, b string) int {
	pa, pb := strings.Split(a, "-"), strings.Split(b, "-")
	if len(pa) == 3 && len(pb) == 3 {
		if c := cmp.Compare(pa[1], pb[1]); c != 0 {
			return c
		}
		if c := cmp.Compare(len(pa[2]), len(pb[2])); c != 0 {
			return c
		}
		return cmp.Compare(pa[2], pb[2])
	}
	return cmp.Compare(a, b)
}

// Excluded vendors: network appliances, operating systems, desktop and
// mobile software, and closed suites that don't run in a container. Their
// web interfaces are reachable over HTTP, but nobody puts them behind
// Docktrine's gateway. Matched whole, ignoring case, against KEV's
// vendorProject, and at the start of a nuclei template's name.
var excludedVendors = []string{
	"Alcatel", "AMI", "Apple", "Arcadyan", "Arm", "Array Networks", "ASUS",
	"Aviatrix", "Barracuda", "Barracuda Networks", "BeyondTrust", "Broadcom",
	"Check Point", "Cisco", "Citrix", "Commvault", "ConnectWise", "Crestron",
	"D-Link", "D-Link and TRENDnet", "Dahua", "Danfoss", "Dasan", "Digiever",
	"DrayTek", "Embedthis", "F5", "Fortinet", "FXC", "GeoVision", "Google",
	"Grandstream", "Hewlett Packard (HP)", "Hewlett Packard Enterprise (HPE)",
	"Hikvision", "Huawei", "InduSoft", "Intel", "Ivanti", "Juniper",
	"Juniper Networks", "Kaseya", "Kingsoft", "Lantronix", "Linksys",
	"Microsoft", "MikroTik", "Mitel", "Mozilla", "N-able", "NETGEAR", "Netis",
	"NUUO", "Omnissa", "Palo Alto Networks", "Paessler", "PTZOptics",
	"Pulse Secure", "QNAP", "Qualcomm", "RARLAB", "Realtek", "Reolink",
	"Ruckus Wireless", "Samsung", "Schneider Electric", "Smartbedded",
	"SolarWinds", "SonicWall", "Sophos", "Sunhillo", "Synology", "Tenda",
	"TerraMaster", "TOTOLINK", "TP-Link", "Trend Micro", "TVT", "Ubiquiti",
	"Unraid", "Veeam", "Versa", "VMware", "WatchGuard", "Yealink", "ZKTeco",
	"Zyxel", "ZTE",
}

// Excluded products of vendors that also make server software: desktop
// software, matched as a word in KEV's product, ignoring case. Their CVEs
// can have an Emerging Threats rule on the request that downloads the
// exploit.
var excludedProducts = regexp.MustCompile(`(?i)\b(acrobat|reader|flash player|java se|java runtime|jre|jdk|internet explorer|office|windows|chrome|firefox|safari)\b`)

func excluded(vendor, product string) bool {
	return excludedProducts.MatchString(product) ||
		slices.ContainsFunc(excludedVendors, func(v string) bool { return strings.EqualFold(v, vendor) })
}

func excludedName(name string) bool {
	for _, v := range excludedVendors {
		if len(name) > len(v) && strings.EqualFold(name[:len(v)], v) && name[len(v)] == ' ' {
			return true
		}
	}
	return false
}

// Visible drops the candidates a patch already covers (covered: CVE to
// patch ID) and those skipped, which can change between builds.
func Visible(cs []Candidate, covered map[string]string, skipped map[string]bool) (out []Candidate, nCovered, nSkipped int) {
	out = []Candidate{}
	for _, c := range cs {
		switch {
		case covered[c.CVE] != "":
			nCovered++
		case skipped[c.CVE]:
			nSkipped++
		default:
			out = append(out, c)
		}
	}
	return out, nCovered, nSkipped
}
