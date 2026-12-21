package commands

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

// docktrine waf findings: the CVEs in the images environments run
// (GET /firewall/findings, GET /apps/:app/:env/findings).

var (
	findSeverity  string
	findExploited bool
	findFixable   bool
	findAlerting  bool
	findLimit     int
)

func wafFindingsCmd() *cobra.Command {
	c := &cobra.Command{Use: "findings [app env]", Short: "CVEs in the images environments run", Args: cobra.MatchAll(cobra.MaximumNArgs(2), func(_ *cobra.Command, args []string) error {
		if len(args) == 1 {
			return fmt.Errorf("give both the app and the environment, or neither")
		}
		return nil
	}), RunE: wafFindingsRun,
		Long: `Lists the vulnerabilities in the images environments run, from the scans
of Docktrine's registry: severity, the package and its fixed version when
there is one, whether it is exploited in the wild (CISA KEV), its EPSS
score, and the virtual patch that covers it. Exploited ones first, then by
EPSS. Images that aren't in Docktrine's registry aren't scanned.

Without an environment, each one you can see with its counts, then the
findings the alert is about across them: critical or exploited, with a fix.

  docktrine waf findings
  docktrine waf findings shop production
  docktrine waf findings shop production --exploited
  docktrine waf findings shop production --severity high --fixable --json`}
	c.Flags().StringVar(&findSeverity, "severity", "", "At least this severity: critical, high, medium or low")
	c.Flags().BoolVar(&findExploited, "exploited", false, "Only those exploited in the wild")
	c.Flags().BoolVar(&findFixable, "fixable", false, "Only those with a fix")
	c.Flags().BoolVar(&findAlerting, "alerting", false, "Only critical or exploited ones with a fix")
	c.Flags().IntVar(&findLimit, "limit", 30, "At most this many findings (0: all)")
	return c
}

type findingView struct {
	App              string `json:"app"`
	Env              string `json:"env"`
	VulnID           string `json:"vuln_id"`
	Severity         string `json:"severity"`
	PkgName          string `json:"pkg_name"`
	InstalledVersion string `json:"installed_version"`
	FixedVersion     string `json:"fixed_version"`
	Title            string `json:"title"`
	KEV              *struct {
		Added      string `json:"added"`
		Ransomware bool   `json:"ransomware"`
	} `json:"kev"`
	EPSS     float64  `json:"epss"`
	Services []string `json:"services"`
	Images   []string `json:"images"`
	Patch    string   `json:"patch"`
}

type findingCounts struct {
	Critical, High, Medium, Low, Unknown  int
	Exploited, Fixable, Alerting, Patched int
}

type findingsHead struct {
	Scanning bool `json:"scanning"`
	Feeds    *struct {
		KEVVersion string     `json:"kev_version"`
		EPSSDate   string     `json:"epss_date"`
		FetchedAt  *time.Time `json:"fetched_at"`
		Error      string     `json:"error"`
	} `json:"feeds"`
	Scanner *scannerView `json:"scanner"`
}

type scannerView struct {
	Running     bool       `json:"running"`
	DBUpdatedAt *time.Time `json:"db_updated_at"`
	DBError     string     `json:"db_error"`
	Images      int        `json:"images"`
	Scanned     int        `json:"scanned"`
	Failed      int        `json:"failed"`
	RetryAt     *time.Time `json:"retry_at"`
}

// describeScanner is what's wrong with the scanner, "" when nothing is.
func describeScanner(s *scannerView) string {
	if s == nil {
		return ""
	}
	var out string
	switch {
	case s.DBError != "":
		out = "Trivy's vulnerability database couldn't be updated: " + s.DBError
	case s.Failed > 0:
		out = fmt.Sprintf("The last scan of %d of %d images failed", s.Failed, s.Images)
	default:
		return ""
	}
	if s.Running {
		return out + ". Trying again now."
	}
	if s.RetryAt != nil {
		out += ". Tried again at " + s.RetryAt.Local().Format("15:04") + ", or now with: docktrine waf scan"
	}
	return out
}

func wafScanCmd() *cobra.Command {
	return &cobra.Command{Use: "scan", Short: "Scan the registry's images now", Args: cobra.NoArgs,
		Long: `Updates Trivy's vulnerability database and scans the images in Docktrine's
registry that aren't scanned yet or failed, without the wait after a
failure. It runs in the background; docktrine waf findings shows the results.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			var s scannerView
			if err := apiJSON("POST", "/firewall/scan", nil, &s); err != nil {
				return err
			}
			fmt.Printf("Scanning: %d of %d images scanned so far. See docktrine waf findings.\n", s.Scanned, s.Images)
			return nil
		}}
}

func wafFindingsRun(cmd *cobra.Command, args []string) error {
	q := url.Values{"limit": {strconv.Itoa(findLimit)}}
	if findSeverity != "" {
		q.Set("severity", strings.ToUpper(findSeverity))
	}
	for k, v := range map[string]bool{"exploited": findExploited, "fixable": findFixable, "alerting": findAlerting} {
		if v {
			q.Set(k, "true")
		}
	}
	path := "/firewall/findings?"
	if len(args) == 2 {
		path = "/apps/" + url.PathEscape(args[0]) + "/" + url.PathEscape(args[1]) + "/findings?"
	}
	if wafJSON {
		var raw any
		if err := apiJSON("GET", path+q.Encode(), nil, &raw); err != nil {
			return err
		}
		return printJSON(raw)
	}
	var r struct {
		findingsHead
		Images []struct {
			Service string `json:"service"`
			Image   string `json:"image"`
			Digest  string `json:"digest"`
			Scan    *struct {
				ScannedAt *time.Time `json:"scanned_at"`
				Error     string     `json:"error"`
			} `json:"scan"`
		} `json:"images"`
		Counts       findingCounts `json:"counts"`
		Environments []struct {
			App     string        `json:"app"`
			Env     string        `json:"env"`
			Images  int           `json:"images"`
			Scanned int           `json:"scanned"`
			Counts  findingCounts `json:"counts"`
		} `json:"environments"`
		Findings []findingView `json:"findings"`
		More     int           `json:"more"`
	}
	if err := apiJSON("GET", path+q.Encode(), nil, &r); err != nil {
		return err
	}
	if !r.Scanning {
		fmt.Println("Image scanning is off on this install (DOCKTRINE_IMAGE_SCANNING=off, or no built-in registry).")
		return nil
	}
	if s := describeScanner(r.Scanner); s != "" {
		fmt.Println(s)
	}
	switch f := r.Feeds; {
	case f == nil || f.FetchedAt == nil:
		fmt.Println("No KEV or EPSS data yet (fetched daily; an install offline goes without).")
	default:
		fmt.Printf("KEV %s, EPSS %s.", f.KEVVersion, f.EPSSDate)
		if f.Error != "" {
			fmt.Printf(" The last fetch failed: %s", f.Error)
		}
		fmt.Println()
	}
	fmt.Println()

	if len(args) == 2 {
		if len(r.Images) == 0 {
			fmt.Println("No images recorded yet: they're read a few minutes after a deploy.")
			return nil
		}
		for _, img := range r.Images {
			state := "not in Docktrine's registry: not scanned"
			switch {
			case img.Digest == "":
			case img.Scan == nil || img.Scan.ScannedAt == nil && img.Scan.Error == "":
				state = "not scanned yet"
			case img.Scan.ScannedAt == nil:
				state = "scan failed: " + img.Scan.Error
			default:
				state = "scanned " + img.Scan.ScannedAt.Local().Format("2006-01-02 15:04")
			}
			name := img.Image
			if img.Service != "" {
				name = img.Service + ": " + name
			}
			fmt.Printf("%s (%s)\n", name, state)
		}
		fmt.Printf("\n%s\n\n", describeCounts(r.Counts))
	} else {
		if len(r.Environments) == 0 {
			fmt.Println("No environments with images recorded yet.")
			return nil
		}
		for _, e := range r.Environments {
			fmt.Printf("%-28s %d/%d images scanned  %s\n", e.App+"/"+e.Env, e.Scanned, e.Images, describeCounts(e.Counts))
		}
		fmt.Println()
	}

	for _, f := range r.Findings {
		flags := []string{}
		if f.KEV != nil {
			flags = append(flags, "EXPLOITED")
		}
		if f.EPSS > 0 {
			flags = append(flags, fmt.Sprintf("EPSS %.3f", f.EPSS))
		}
		fix := "no fix"
		if f.FixedVersion != "" {
			fix = "fixed in " + f.FixedVersion
		}
		if f.Patch != "" {
			fix += ", patched by " + f.Patch
		}
		where := ""
		if f.App != "" {
			where = f.App + "/" + f.Env + "  "
		}
		fmt.Printf("%-8s %-16s %s%s %s (%s) %s\n", f.Severity, f.VulnID, where, f.PkgName, f.InstalledVersion, fix, strings.Join(flags, " "))
	}
	if len(r.Findings) == 0 {
		fmt.Println("No findings match.")
	}
	if r.More > 0 {
		fmt.Printf("\n%d more (--limit 0).\n", r.More)
	}
	return nil
}

func describeCounts(c findingCounts) string {
	s := fmt.Sprintf("%d critical, %d high, %d medium, %d low", c.Critical, c.High, c.Medium, c.Low)
	if c.Exploited > 0 {
		s += fmt.Sprintf("; %d exploited", c.Exploited)
	}
	if c.Alerting > 0 {
		s += fmt.Sprintf("; %d to fix now", c.Alerting)
	}
	return s
}
