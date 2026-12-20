package wafcandidates

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Feeds is where the open data comes from.
type Feeds struct {
	KEVURL    string
	EPSSURL   string
	NucleiURL string
	// Raw template files: NucleiRaw + the template's path
	NucleiRaw  string
	NucleiBlob string
	ETURL      string
	// OSV's API: OSVURL + "/v1/vulns/<id>"
	OSVURL string
	Client *http.Client
}

// Public is the feeds on the internet.
func Public() *Feeds {
	return &Feeds{
		KEVURL:     "https://www.cisa.gov/sites/default/files/feeds/known_exploited_vulnerabilities.json",
		EPSSURL:    "https://epss.empiricalsecurity.com/epss_scores-current.csv.gz",
		NucleiURL:  "https://raw.githubusercontent.com/projectdiscovery/nuclei-templates/main/cves.json",
		NucleiRaw:  "https://raw.githubusercontent.com/projectdiscovery/nuclei-templates/main/",
		NucleiBlob: "https://github.com/projectdiscovery/nuclei-templates/blob/main/",
		ETURL:      "https://rules.emergingthreats.net/open/suricata-7.0.3/emerging.rules.tar.gz",
		OSVURL:     "https://api.osv.dev",
		Client:     &http.Client{Timeout: 5 * time.Minute},
	}
}

// The largest feed is ET's rules, about 6 MB packed and 50 MB unpacked
const maxFeed = 256 << 20

func (f *Feeds) get(ctx context.Context, url string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "docktrine")
	resp, err := f.Client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("%s: %s", url, resp.Status)
	}
	return struct {
		io.Reader
		io.Closer
	}{io.LimitReader(resp.Body, maxFeed), resp.Body}, nil
}

type kevEntry struct {
	Vendor      string   `json:"vendorProject"`
	Product     string   `json:"product"`
	Name        string   `json:"vulnerabilityName"`
	Added       string   `json:"dateAdded"`
	Description string   `json:"shortDescription"`
	Ransomware  string   `json:"knownRansomwareCampaignUse"`
	CWEs        []string `json:"cwes"`
}

func (f *Feeds) kev(ctx context.Context) (map[string]kevEntry, string, error) {
	body, err := f.get(ctx, f.KEVURL)
	if err != nil {
		return nil, "", err
	}
	defer body.Close()
	var doc struct {
		Version string `json:"catalogVersion"`
		Vulns   []struct {
			CVE string `json:"cveID"`
			kevEntry
		} `json:"vulnerabilities"`
	}
	if err := json.NewDecoder(body).Decode(&doc); err != nil {
		return nil, "", fmt.Errorf("reading the catalog: %w", err)
	}
	if len(doc.Vulns) == 0 {
		return nil, "", errors.New("the catalog is empty")
	}
	out := make(map[string]kevEntry, len(doc.Vulns))
	for _, v := range doc.Vulns {
		out[v.CVE] = v.kevEntry
	}
	return out, doc.Version, nil
}

// Ransomware reports whether CISA knows of ransomware using it.
func (e kevEntry) ransomware() bool { return strings.EqualFold(e.Ransomware, "Known") }

type epssScore struct{ Score, Percentile float64 }

// epss reads the daily CSV: a "#model_version:...,score_date:..." line,
// a header, then cve,epss,percentile.
func (f *Feeds) epss(ctx context.Context) (map[string]epssScore, string, error) {
	body, err := f.get(ctx, f.EPSSURL)
	if err != nil {
		return nil, "", err
	}
	defer body.Close()
	gz, err := gzip.NewReader(body)
	if err != nil {
		return nil, "", fmt.Errorf("reading the scores: %w", err)
	}
	br := bufio.NewReader(gz)
	version := ""
	if first, _ := br.Peek(1); len(first) == 1 && first[0] == '#' {
		line, _ := br.ReadString('\n')
		for _, part := range strings.Split(strings.TrimSpace(line[1:]), ",") {
			if v, ok := strings.CutPrefix(part, "score_date:"); ok {
				version = v
			}
		}
	}
	r := csv.NewReader(br)
	r.ReuseRecord = true
	r.FieldsPerRecord = 3
	out := map[string]epssScore{}
	for {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, "", fmt.Errorf("reading the scores: %w", err)
		}
		if !strings.HasPrefix(rec[0], "CVE-") {
			continue
		}
		s, err1 := strconv.ParseFloat(rec[1], 64)
		p, err2 := strconv.ParseFloat(rec[2], 64)
		if err1 != nil || err2 != nil {
			return nil, "", fmt.Errorf("reading the scores: %s: bad numbers", rec[0])
		}
		out[strings.Clone(rec[0])] = epssScore{s, p}
	}
	if len(out) == 0 {
		return nil, "", errors.New("no scores")
	}
	return out, version, nil
}

// nuclei reads cves.json, a line per template, and keeps HTTP ones.
func (f *Feeds) nuclei(ctx context.Context) (map[string]Template, error) {
	body, err := f.get(ctx, f.NucleiURL)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	out := map[string]Template{}
	dec := json.NewDecoder(body)
	for {
		var t struct {
			ID   string `json:"ID"`
			Info struct {
				Name     string `json:"Name"`
				Severity string `json:"Severity"`
			} `json:"Info"`
			Path string `json:"file_path"`
		}
		if err := dec.Decode(&t); err == io.EOF {
			break
		} else if err != nil {
			return nil, fmt.Errorf("reading cves.json: %w", err)
		}
		if !strings.HasPrefix(t.ID, "CVE-") || !strings.HasPrefix(t.Path, "http/") || strings.Contains(t.Path, "..") {
			continue
		}
		out[t.ID] = Template{Name: t.Info.Name, Severity: t.Info.Severity,
			URL: f.NucleiBlob + t.Path, Raw: f.NucleiRaw + t.Path, Licence: LicenceNuclei}
	}
	if len(out) == 0 {
		return nil, errors.New("no HTTP templates")
	}
	return out, nil
}

var (
	etHTTP  = regexp.MustCompile(`^#?\s*alert http `)
	etSID   = regexp.MustCompile(`\bsid:(\d+);`)
	etMsg   = regexp.MustCompile(`\bmsg:"((?:[^"\\]|\\.)*)";`)
	etCVERe = regexp.MustCompile(`reference:cve,(?:CVE-)?(\d{4}-\d{4,});`)
	// Requests: rules on responses catch exploits of clients (browsers,
	// document readers), which a gateway in front of servers never sees
	etToServer = regexp.MustCompile(`\bflow:[^;]*\b(to_server|from_client)\b`)
)

// etBSD reports whether a rule is under Emerging Threats' BSD licence:
// their LICENSE gives them sids 2000000 to 2799999, but 2100000 to 2103999
// are Snort's GPL rules (sids 1 to 3464, which the LICENSE says are GPL)
// renumbered, their messages starting "GPL", so they're left out too.
func etBSD(sid int) bool {
	return sid >= 2000000 && sid <= 2799999 && (sid < 2100000 || sid > 2103999)
}

// et reads the rules tarball and keeps Emerging Threats' own HTTP rules
// that name a CVE.
func (f *Feeds) et(ctx context.Context) (map[string][]Rule, error) {
	body, err := f.get(ctx, f.ETURL)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	gz, err := gzip.NewReader(body)
	if err != nil {
		return nil, fmt.Errorf("reading the rules: %w", err)
	}
	out := map[string][]Rule{}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("reading the rules: %w", err)
		}
		if h.Typeflag != tar.TypeReg || !strings.HasSuffix(h.Name, ".rules") {
			continue
		}
		sc := bufio.NewScanner(tr)
		sc.Buffer(make([]byte, 64<<10), 1<<20)
		for sc.Scan() {
			line := sc.Text()
			if !etHTTP.MatchString(line) || !strings.Contains(line, "reference:cve,") || !etToServer.MatchString(line) {
				continue
			}
			m := etSID.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			sid, _ := strconv.Atoi(m[1])
			if !etBSD(sid) {
				continue
			}
			rule := Rule{SID: sid, Enabled: !strings.HasPrefix(line, "#"), Licence: LicenceET,
				Rule: strings.TrimSpace(strings.TrimLeft(line, "# "))}
			if mm := etMsg.FindStringSubmatch(line); mm != nil {
				rule.Msg = mm[1]
			}
			for _, c := range etCVERe.FindAllStringSubmatch(line, -1) {
				out["CVE-"+c[1]] = append(out["CVE-"+c[1]], rule)
			}
		}
		if err := sc.Err(); err != nil {
			return nil, fmt.Errorf("reading %s: %w", h.Name, err)
		}
	}
	return out, nil
}

// Exploitation is what KEV and EPSS say of every CVE they know, for image
// scan findings (step 16 of the firewall's roadmap): fetched once a day.
type Exploitation struct {
	// CVE to the date CISA added it, and whether ransomware uses it
	KEV        map[string]KEV
	KEVVersion string
	// CVE to its score and percentile
	EPSS     map[string][2]float64
	EPSSDate string
}

// FetchExploitation reads KEV and EPSS. Both are needed: a list ranked on
// one of them alone would be misleading.
func (f *Feeds) FetchExploitation(ctx context.Context) (*Exploitation, error) {
	out := &Exploitation{}
	kev, ver, err := f.kev(ctx)
	if err != nil {
		return nil, fmt.Errorf("CISA KEV: %w", err)
	}
	out.KEV, out.KEVVersion = make(map[string]KEV, len(kev)), ver
	for id, k := range kev {
		out.KEV[id] = KEV{Added: k.Added, Ransomware: k.ransomware()}
	}
	epss, date, err := f.epss(ctx)
	if err != nil {
		return nil, fmt.Errorf("EPSS: %w", err)
	}
	out.EPSS, out.EPSSDate = make(map[string][2]float64, len(epss)), date
	for id, s := range epss {
		out.EPSS[id] = [2]float64{s.Score, s.Percentile}
	}
	return out, nil
}
