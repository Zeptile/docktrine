package commands

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

// docktrine waf candidates: CVEs a virtual patch could be written for
// (GET /firewall/candidates), and skipping them.

var (
	candLimit  int
	candReason string
)

func wafCandidatesCmd() *cobra.Command {
	list := &cobra.Command{Use: "candidates [CVE]", Short: "CVEs a virtual patch could be written for, from open data", Args: cobra.MaximumNArgs(1), RunE: wafCandidatesListCmd,
		Long: `Lists the CVEs a virtual patch could be written for, built once a day from
open data: exploited in the wild (CISA KEV) or likely to be soon (EPSS),
reachable over HTTP in self-hosted software (a nuclei template or an
Emerging Threats rule for its request), not covered by a bundled patch
and not skipped. With a CVE, everything known of it: advisories, affected
packages and versions, the templates and rules found, and their licences.
Empty on an install that can't reach the feeds.

  docktrine waf candidates
  docktrine waf candidates CVE-2025-3248 --json
  docktrine waf candidates skip CVE-2025-3248 --reason "no Langflow here"`}
	list.Flags().IntVar(&candLimit, "limit", 20, "At most this many (0: all)")

	skip := &cobra.Command{Use: "skip <CVE>", Short: "Leave a CVE out of the candidates, for everyone", Args: cobra.ExactArgs(1), RunE: wafCandidatesSkipCmd}
	skip.Flags().StringVar(&candReason, "reason", "", "Why (required)")
	unskip := &cobra.Command{Use: "unskip <CVE>", Short: "Put a skipped CVE back among the candidates", Args: cobra.ExactArgs(1), RunE: wafCandidatesUnskipCmd}
	list.AddCommand(skip, unskip)
	return list
}

type candidateView struct {
	CVE         string  `json:"cve"`
	Title       string  `json:"title"`
	Vendor      string  `json:"vendor"`
	Product     string  `json:"product"`
	Description string  `json:"description"`
	EPSS        float64 `json:"epss"`
	Percentile  float64 `json:"percentile"`
	KEV         *struct {
		Added      string `json:"added"`
		Ransomware bool   `json:"ransomware"`
		URL        string `json:"url"`
	} `json:"kev"`
	Advisories []string `json:"advisories"`
	CWEs       []string `json:"cwes"`
	Packages   []struct {
		Ecosystem string   `json:"ecosystem"`
		Name      string   `json:"name"`
		Versions  []string `json:"versions"`
		Fixed     []string `json:"fixed"`
	} `json:"packages"`
	Templates []struct {
		Name    string `json:"name"`
		URL     string `json:"url"`
		Raw     string `json:"raw"`
		Licence string `json:"licence"`
	} `json:"templates"`
	Rules []struct {
		SID     int    `json:"sid"`
		Msg     string `json:"msg"`
		Rule    string `json:"rule"`
		Enabled bool   `json:"enabled"`
		Licence string `json:"licence"`
	} `json:"rules"`
	Why []string `json:"why"`
}

type candidatesReply struct {
	Enabled     bool       `json:"enabled"`
	BuiltAt     *time.Time `json:"built_at"`
	AttemptedAt *time.Time `json:"attempted_at"`
	Error       string     `json:"error"`
	Sources     []struct {
		Name    string `json:"name"`
		Version string `json:"version"`
		Count   int    `json:"count"`
		Error   string `json:"error"`
	} `json:"sources"`
	Candidates []candidateView `json:"candidates"`
	More       int             `json:"more"`
	Covered    int             `json:"covered"`
	Skipped    []struct {
		CVE       string    `json:"cve"`
		Reason    string    `json:"reason"`
		SkippedBy string    `json:"skipped_by"`
		SkippedAt time.Time `json:"skipped_at"`
	} `json:"skipped"`
}

func wafCandidatesListCmd(cmd *cobra.Command, args []string) error {
	q := url.Values{}
	if len(args) == 1 {
		q.Set("cve", args[0])
	} else {
		q.Set("limit", strconv.Itoa(candLimit))
	}
	if wafJSON {
		var raw any
		if err := apiJSON("GET", "/firewall/candidates?"+q.Encode(), nil, &raw); err != nil {
			return err
		}
		return printJSON(raw)
	}
	var r candidatesReply
	if err := apiJSON("GET", "/firewall/candidates?"+q.Encode(), nil, &r); err != nil {
		return err
	}

	switch {
	case !r.Enabled:
		fmt.Println("Patch candidates are off on this install (DOCKTRINE_WAF_CANDIDATES=off).")
		return nil
	case r.BuiltAt == nil && r.Error != "":
		fmt.Printf("No candidates: the feeds couldn't be read (%s).\n", r.Error)
		return nil
	case r.BuiltAt == nil:
		fmt.Println("No candidates yet: the first list is built shortly after Docktrine starts.")
		return nil
	}

	if len(args) == 1 {
		if len(r.Candidates) == 0 {
			for _, s := range r.Skipped {
				if strings.EqualFold(s.CVE, args[0]) {
					fmt.Printf("%s was skipped by %s on %s: %s\n", s.CVE, s.SkippedBy, s.SkippedAt.Local().Format("2006-01-02"), s.Reason)
					return nil
				}
			}
			return fmt.Errorf("%s isn't among the candidates", strings.ToUpper(args[0]))
		}
		printCandidate(r.Candidates[0])
		for _, s := range r.Skipped {
			if s.CVE == r.Candidates[0].CVE {
				fmt.Printf("\nSkipped by %s on %s: %s\n", s.SkippedBy, s.SkippedAt.Local().Format("2006-01-02"), s.Reason)
			}
		}
		return nil
	}

	fmt.Printf("Built %s from", r.BuiltAt.Local().Format("2006-01-02 15:04"))
	for i, s := range r.Sources {
		sep := ","
		if i == 0 {
			sep = ""
		}
		v := ""
		if s.Version != "" {
			v = " " + s.Version
		}
		fmt.Printf("%s %s%s", sep, s.Name, v)
		if s.Error != "" {
			fmt.Printf(" (%s)", s.Error)
		}
	}
	fmt.Println(".")
	if r.Error != "" {
		fmt.Printf("The last update failed: %s\n", r.Error)
	}
	fmt.Println()
	for _, c := range r.Candidates {
		flags := fmt.Sprintf("EPSS %.3f", c.EPSS)
		if c.KEV != nil {
			flags = "exploited, " + flags
		}
		fmt.Printf("%-16s %-22s %s\n", c.CVE, flags, c.Title)
	}
	if len(r.Candidates) == 0 {
		fmt.Println("No candidates.")
	}
	var more []string
	if r.More > 0 {
		more = append(more, fmt.Sprintf("%d more (--limit 0)", r.More))
	}
	if r.Covered > 0 {
		more = append(more, fmt.Sprintf("%d covered by a patch", r.Covered))
	}
	if len(r.Skipped) > 0 {
		more = append(more, fmt.Sprintf("%d skipped", len(r.Skipped)))
	}
	if len(more) > 0 {
		fmt.Printf("\n%s. docktrine waf candidates <CVE> for one.\n", strings.Join(more, ", "))
	}
	return nil
}

func printCandidate(c candidateView) {
	fmt.Printf("%s  %s\n", c.CVE, c.Title)
	if c.Vendor != "" {
		fmt.Printf("  Software:  %s %s\n", c.Vendor, c.Product)
	}
	if c.KEV != nil {
		r := ""
		if c.KEV.Ransomware {
			r = ", used by ransomware"
		}
		fmt.Printf("  Exploited: in CISA's catalog since %s%s\n", c.KEV.Added, r)
	}
	fmt.Printf("  EPSS:      %.3f (percentile %.3f)\n", c.EPSS, c.Percentile)
	if len(c.CWEs) > 0 {
		fmt.Printf("  CWEs:      %s\n", strings.Join(c.CWEs, ", "))
	}
	if c.Description != "" {
		fmt.Printf("\n  %s\n", c.Description)
	}
	if len(c.Packages) > 0 {
		fmt.Println("\nAffected")
		for _, p := range c.Packages {
			name := p.Name
			if p.Ecosystem != "" {
				name = p.Ecosystem + " " + p.Name
			}
			fmt.Printf("  %s: %s", name, strings.Join(p.Versions, "; "))
			if len(p.Fixed) > 0 {
				fmt.Printf(" (fixed in %s)", strings.Join(p.Fixed, ", "))
			}
			fmt.Println()
		}
	}
	if len(c.Advisories) > 0 {
		fmt.Println("\nAdvisories")
		for _, a := range c.Advisories {
			fmt.Printf("  %s\n", a)
		}
	}
	if len(c.Templates) > 0 {
		fmt.Println("\nRequest templates")
		for _, t := range c.Templates {
			fmt.Printf("  nuclei (%s): %s\n    %s\n", t.Licence, t.Name, t.URL)
		}
	}
	if len(c.Rules) > 0 {
		fmt.Println("\nRules")
		for _, r := range c.Rules {
			off := ""
			if !r.Enabled {
				off = ", disabled upstream"
			}
			fmt.Printf("  Emerging Threats %d (%s%s): %s\n", r.SID, r.Licence, off, r.Msg)
		}
	}
	fmt.Printf("\nWhy: %s\n", strings.Join(c.Why, "; "))
}

func wafCandidatesSkipCmd(cmd *cobra.Command, args []string) error {
	if strings.TrimSpace(candReason) == "" {
		return fmt.Errorf("--reason is required: say why this CVE needs no patch here")
	}
	var s struct {
		CVE string `json:"cve"`
	}
	if err := apiJSON("POST", "/firewall/candidates/skips", map[string]string{"cve": args[0], "reason": candReason}, &s); err != nil {
		return err
	}
	if wafJSON {
		return printJSON(s)
	}
	fmt.Printf("Skipped %s.\n", s.CVE)
	return nil
}

func wafCandidatesUnskipCmd(cmd *cobra.Command, args []string) error {
	if err := apiJSON("DELETE", "/firewall/candidates/skips/"+url.PathEscape(args[0]), nil, nil); err != nil {
		return err
	}
	fmt.Printf("%s is a candidate again.\n", strings.ToUpper(args[0]))
	return nil
}
