package handlers

import (
	"cmp"
	"slices"
	"strings"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/imagescan"
	"github.com/Zeptile/docktrine/lb/patches"
	"github.com/gofiber/fiber/v2"
)

// CVE findings per environment: the image scans' findings for the images
// each environment runs, with CISA KEV, EPSS and the virtual patch that
// covers each (internal/deploy/findings.go records the images).

// FindingCounts counts findings, each package's vulnerability once.
type FindingCounts struct {
	Critical int `json:"critical"`
	High     int `json:"high"`
	Medium   int `json:"medium"`
	Low      int `json:"low"`
	Unknown  int `json:"unknown"`
	// In CISA's catalog: exploited in the wild
	Exploited int `json:"exploited"`
	// With a fixed version
	Fixable int `json:"fixable"`
	// Critical or exploited, with a fix: what the image-cve alert is about
	Alerting int `json:"alerting"`
	// That a virtual patch covers
	Patched int `json:"patched"`
}

func countFindings(list []database.EnvFinding) FindingCounts {
	var c FindingCounts
	for _, f := range list {
		switch f.Severity {
		case "CRITICAL":
			c.Critical++
		case "HIGH":
			c.High++
		case "MEDIUM":
			c.Medium++
		case "LOW":
			c.Low++
		default:
			c.Unknown++
		}
		if f.KEV != nil {
			c.Exploited++
		}
		if f.FixedVersion != "" {
			c.Fixable++
		}
		if f.Alerting() {
			c.Alerting++
		}
		if f.Patch != "" {
			c.Patched++
		}
	}
	return c
}

// FindingsFeeds says whether findings are scanned and scored at all.
type FindingsFeeds struct {
	// False when image scanning is off, or there's no built-in registry
	Scanning bool `json:"scanning"`
	// KEV and EPSS; absent before the first fetch, and on offline installs
	Feeds *database.VulnFeeds `json:"feeds,omitempty"`
	// Where the scanner stands: its database, what failed and when it's
	// tried again; absent when scanning is off
	Scanner *imagescan.Status `json:"scanner,omitempty"`
}

// SetScanner gives the handler the registry's image scanner; nil when
// scanning is off.
func (h *Handler) SetScanner(s *imagescan.Scanner) { h.scanner = s }

// ScanImages godoc
// @Summary Scan the registry's images now
// @Description Asks the scanner to update Trivy's database and to scan what isn't scanned or failed, without the 3 hours it waits after a failure. Returns at once; the scanner's state is in the findings.
// @Tags findings
// @Produce json
// @Success 202 {object} imagescan.Status
// @Router /firewall/scan [post]
func (h *Handler) ScanImages(c *fiber.Ctx) error {
	if h.scanner == nil {
		return c.Status(409).JSON(fiber.Map{"error": "image scanning is off on this install"})
	}
	h.scanner.ScanNow()
	st, err := h.scanner.Status()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.Status(202).JSON(st)
}

// EnvFindingsView is an environment's findings as the API returns them.
type EnvFindingsView struct {
	FindingsFeeds
	App    string                  `json:"app"`
	Env    string                  `json:"env"`
	Images []database.RunningImage `json:"images"`
	Counts FindingCounts           `json:"counts"`
	// Those that matched, sorted: exploited first, then by EPSS, then severity
	Findings []database.EnvFinding `json:"findings"`
	// Matched, but past the limit
	More int `json:"more"`
	// The environment's deploy hold and its accepted risks
	Hold *HoldView `json:"hold"`
}

// coveringPatches maps each CVE to the virtual patch that covers it: the
// set the gateway runs (fetched or bundled) and this install's local ones.
func (h *Handler) coveringPatches() map[string]string {
	running := patches.List()
	if s := patches.Current(); s != nil {
		running = s.List()
	}
	if local, err := h.db.ListLocalPatches(); err == nil {
		for _, p := range local {
			running = append(running, p.File.SetPatch().Patch)
		}
	}
	covered := map[string]string{}
	for _, p := range running {
		for _, cve := range p.CVEs {
			covered[cve] = p.ID
		}
	}
	return covered
}

func (h *Handler) findingsFeeds() (FindingsFeeds, error) {
	out := FindingsFeeds{Scanning: h.registry != nil && imagescan.Enabled()}
	if !out.Scanning {
		return out, nil
	}
	feeds, err := h.db.GetVulnFeeds()
	out.Feeds = feeds
	if err == nil && h.scanner != nil {
		out.Scanner, err = h.scanner.Status()
	}
	return out, err
}

// findingFilter is the query's filter.
type findingFilter struct {
	minRank   int
	exploited bool
	fixable   bool
	alerting  bool
}

func readFindingFilter(c *fiber.Ctx) findingFilter {
	f := findingFilter{minRank: 4}
	if s := strings.ToUpper(strings.TrimSpace(c.Query("severity"))); s != "" {
		f.minRank = database.SeverityRank(s)
	}
	f.exploited, f.fixable, f.alerting = c.QueryBool("exploited"), c.QueryBool("fixable"), c.QueryBool("alerting")
	return f
}

func (f findingFilter) match(e database.EnvFinding) bool {
	return database.SeverityRank(e.Severity) <= f.minRank && (!f.exploited || e.KEV != nil) &&
		(!f.fixable || e.FixedVersion != "") && (!f.alerting || e.Alerting())
}

// GetEnvironmentFindings godoc
// @Summary An environment's CVE findings
// @Description The images an environment runs (read from its containers once a deployment settles), their scans, and the vulnerabilities in them: each package's once, with its fixed version when there is one, whether CISA lists it as exploited in the wild (KEV), its EPSS score, and the virtual patch that covers it. Sorted exploited first, then by EPSS, then by severity. Only images in Docktrine's registry are scanned. KEV and EPSS are fetched daily; offline installs go without.
// @Tags findings
// @Produce json
// @Param app path string true "App"
// @Param env path string true "Environment"
// @Param severity query string false "At least this severity (CRITICAL, HIGH, MEDIUM, LOW)"
// @Param exploited query bool false "Only those exploited in the wild"
// @Param fixable query bool false "Only those with a fix"
// @Param alerting query bool false "Only those the alert is about: critical or exploited, with a fix"
// @Param limit query int false "At most this many (default 200, 0: all)"
// @Success 200 {object} EnvFindingsView
// @Router /apps/{app}/{env}/findings [get]
func (h *Handler) GetEnvironmentFindings(c *fiber.Ctx) error {
	env, err := h.environmentParam(c)
	if env == nil {
		return err
	}
	head, err := h.findingsFeeds()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	out := EnvFindingsView{FindingsFeeds: head, App: env.App, Env: env.Name, Images: []database.RunningImage{}, Findings: []database.EnvFinding{}}
	if out.Images, err = h.db.ListEnvironmentImages(env.ID); err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	all, err := h.db.EnvironmentFindings(env.ID)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if out.Hold, err = h.holdView(env.ID, false); err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	accepted := map[string]*database.RiskAcceptance{}
	for i := range out.Hold.Acceptances {
		if a := &out.Hold.Acceptances[i]; accepted[a.VulnID] == nil {
			accepted[a.VulnID] = a
		}
	}
	covered := h.coveringPatches()
	filter := readFindingFilter(c)
	for i := range all {
		all[i].Patch = covered[all[i].VulnID]
		all[i].Accepted = accepted[all[i].VulnID]
		if filter.match(all[i]) {
			out.Findings = append(out.Findings, all[i])
		}
	}
	out.Counts = countFindings(all)
	limit := c.QueryInt("limit", 200)
	if limit > 0 && len(out.Findings) > limit {
		out.More = len(out.Findings) - limit
		out.Findings = out.Findings[:limit]
	}
	return c.JSON(out)
}

// EnvFindingsSummary is one environment in the overview.
type EnvFindingsSummary struct {
	App    string `json:"app"`
	Env    string `json:"env"`
	Images int    `json:"images"`
	// Of those, how many the registry has and were scanned
	Scanned int           `json:"scanned"`
	Counts  FindingCounts `json:"counts"`
}

// TopFinding is a finding with the environment it is in.
type TopFinding struct {
	App string `json:"app"`
	Env string `json:"env"`
	database.EnvFinding
}

// FindingsOverview is every environment's findings, as far as one sees.
type FindingsOverview struct {
	FindingsFeeds
	Environments []EnvFindingsSummary `json:"environments"`
	// Those that matched across environments, sorted as an environment's
	Findings []TopFinding `json:"findings"`
	More     int          `json:"more"`
}

// ListFindings godoc
// @Summary CVE findings of every environment
// @Description Each environment one may see with what it runs: how many images, how many scanned, and its findings counted by severity, exploited in the wild, with a fix, alerting and covered by a virtual patch. Then the findings across them that match the filter (by default those the alert is about: critical or exploited, with a fix), exploited first, then by EPSS, then by severity.
// @Tags findings
// @Produce json
// @Param severity query string false "At least this severity (CRITICAL, HIGH, MEDIUM, LOW)"
// @Param exploited query bool false "Only those exploited in the wild"
// @Param fixable query bool false "Only those with a fix"
// @Param alerting query bool false "Only those the alert is about (the default when no filter is given)"
// @Param limit query int false "At most this many findings (default 100, 0: all)"
// @Success 200 {object} FindingsOverview
// @Router /firewall/findings [get]
func (h *Handler) ListFindings(c *fiber.Ctx) error {
	head, err := h.findingsFeeds()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	out := FindingsOverview{FindingsFeeds: head, Environments: []EnvFindingsSummary{}, Findings: []TopFinding{}}
	envs, err := h.db.ListEnvironments()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	filter := readFindingFilter(c)
	if c.Query("severity") == "" && c.Query("exploited") == "" && c.Query("fixable") == "" && c.Query("alerting") == "" {
		filter.alerting = true
	}
	p := middleware.GetPrincipal(c)
	covered := h.coveringPatches()
	for _, env := range envs {
		if env.CurrentDeploymentID == nil || !p.Can(access.AppsView, access.Resource{App: env.App, Env: env.Name, Server: env.Server}) {
			continue
		}
		images, err := h.db.ListEnvironmentImages(env.ID)
		if err != nil {
			return c.Status(500).JSON(fiber.Map{"error": err.Error()})
		}
		if len(images) == 0 {
			continue
		}
		all, err := h.db.EnvironmentFindings(env.ID)
		if err != nil {
			return c.Status(500).JSON(fiber.Map{"error": err.Error()})
		}
		sum := EnvFindingsSummary{App: env.App, Env: env.Name, Images: len(images)}
		for _, img := range images {
			if img.Scan != nil && img.Scan.ScannedAt != nil {
				sum.Scanned++
			}
		}
		for i := range all {
			all[i].Patch = covered[all[i].VulnID]
			if filter.match(all[i]) {
				out.Findings = append(out.Findings, TopFinding{App: env.App, Env: env.Name, EnvFinding: all[i]})
			}
		}
		sum.Counts = countFindings(all)
		out.Environments = append(out.Environments, sum)
	}
	slices.SortStableFunc(out.Findings, func(a, b TopFinding) int { return database.CompareFindings(a.EnvFinding, b.EnvFinding) })
	limit := c.QueryInt("limit", 100)
	if limit > 0 && len(out.Findings) > limit {
		out.More = len(out.Findings) - limit
		out.Findings = out.Findings[:limit]
	}
	// The worst off first
	slices.SortStableFunc(out.Environments, func(a, b EnvFindingsSummary) int {
		if c := cmp.Compare(b.Counts.Exploited, a.Counts.Exploited); c != 0 {
			return c
		}
		if c := cmp.Compare(b.Counts.Alerting, a.Counts.Alerting); c != 0 {
			return c
		}
		return cmp.Compare(b.Counts.Critical, a.Counts.Critical)
	})
	return c.JSON(out)
}
