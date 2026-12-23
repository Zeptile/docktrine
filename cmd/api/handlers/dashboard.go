package handlers

import (
	"context"
	"fmt"
	"math"
	"sort"
	"sync"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/gofiber/fiber/v2"
)

const (
	sampleEvery  = 5 * time.Minute
	sampleKeep   = 30 * 24 * time.Hour
	staleBackups = 7 * 24 * time.Hour
	// Disk use is projected from this much history
	growthWindow = 7 * 24 * time.Hour
)

// serverReading is the last time a server was measured, or tried to be.
type serverReading struct {
	usage *deploy.Usage
	err   string
	at    time.Time
}

type samplerState struct {
	mu       sync.Mutex
	readings map[string]serverReading
	// Readings in a row that got no answer; only sample uses it
	failures map[string]int
}

// StartSampler measures every server, the registry and the backups every
// five minutes for the dashboard, and forgets readings after 30 days. It
// also raises the alert about nodes that don't answer.
func (h *Handler) StartSampler(ctx context.Context) {
	h.InitSampler()
	go func() {
		t := time.NewTicker(sampleEvery)
		defer t.Stop()
		for {
			h.Sample(ctx)
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
}

// InitSampler readies the sampler without starting it.
func (h *Handler) InitSampler() {
	h.sampler = &samplerState{readings: map[string]serverReading{}}
}

// Sample takes one round of measurements.
func (h *Handler) Sample(ctx context.Context) {
	now := time.Now().UTC()
	samples := []database.Sample{}
	add := func(subject, metric string, v float64) {
		samples = append(samples, database.Sample{At: now, Subject: subject, Metric: metric, Value: v})
	}

	servers, listErr := h.db.GetServers()
	if listErr != nil {
		logger.Error(listErr, "Sampler: listing nodes")
	}
	errs := map[string]error{}
	var wg sync.WaitGroup
	var mu sync.Mutex
	for i := range servers {
		server := &servers[i]
		wg.Add(1)
		go func() {
			defer wg.Done()
			mctx, cancel := context.WithTimeout(ctx, time.Minute)
			defer cancel()
			u, err := deploy.MeasureServer(mctx, server)
			reading := serverReading{usage: u, at: now}
			if err != nil {
				reading.err = err.Error()
			}
			h.sampler.mu.Lock()
			h.sampler.readings[server.Name] = reading
			h.sampler.mu.Unlock()
			mu.Lock()
			defer mu.Unlock()
			errs[server.Name] = err
			if u == nil {
				return
			}
			add(server.Name, database.MetricCPU, u.CPUPercent)
			add(server.Name, database.MetricMemory, u.MemPercent())
			add(server.Name, database.MetricDisk, u.DiskPercent())
			add(server.Name, database.MetricDiskUsed, float64(u.DiskUsed))
		}()
	}
	wg.Wait()
	if listErr == nil && ctx.Err() == nil {
		if err := h.watchNodes(servers, errs); err != nil {
			logger.Error(err, "Alerts: nodes")
		}
	}

	if h.registry != nil {
		if u, err := h.registry.Store().Usage(); err == nil {
			add(database.SubjectDocktrine, database.MetricRegistry, float64(u.Bytes))
			add(database.SubjectDocktrine, database.MetricRegUnused, float64(u.Unused))
		}
	}
	if kept, err := h.keptBackupBytes(); err == nil {
		add(database.SubjectDocktrine, database.MetricBackupKept, float64(kept))
	}

	if err := h.db.RecordSamples(samples); err != nil {
		logger.Error(err, "Sampler: recording")
	}
	if err := h.db.PruneSamples(now.Add(-sampleKeep)); err != nil {
		logger.Error(err, "Sampler: pruning")
	}
}

func (h *Handler) keptBackupBytes() (int64, error) {
	envs, err := h.db.ListEnvironments()
	if err != nil {
		return 0, err
	}
	var total int64
	for _, e := range envs {
		backups, err := h.db.ListBackups(e.App, e.Name)
		if err != nil {
			return 0, err
		}
		for _, b := range backups {
			if b.Status == database.BackupSucceeded {
				total += b.Size
			}
		}
	}
	return total, nil
}

// DashboardServer is a server's usage now and over time.
type DashboardServer struct {
	Name      string        `json:"name"`
	IsDefault bool          `json:"is_default"`
	Usage     *deploy.Usage `json:"usage,omitempty"`
	// Why it couldn't be measured last time
	Error      string    `json:"error,omitempty"`
	MeasuredAt time.Time `json:"measured_at,omitempty"`
	// The last 24 hours, every sample, in percent
	CPU    []database.Point `json:"cpu"`
	Memory []database.Point `json:"memory"`
	Disk   []database.Point `json:"disk"`
	// The last 30 days of disk use in percent, six-hourly averages
	Disk30 []database.Point `json:"disk_30d"`
	// Disk growth over the last week, and when the disk fills at that rate
	GrowthPerDay float64    `json:"disk_growth_per_day,omitempty"`
	FillsAt      *time.Time `json:"disk_fills_at,omitempty"`
}

// DashboardDeploy is a deploy in the last two weeks.
type DashboardDeploy struct {
	ID        int64     `json:"id"`
	App       string    `json:"app"`
	Env       string    `json:"environment"`
	Image     string    `json:"image"`
	Status    string    `json:"status"`
	Message   string    `json:"message,omitempty"`
	By        string    `json:"created_by"`
	CreatedAt time.Time `json:"created_at"`
}

// DashboardBackup is an environment's backups at a glance.
type DashboardBackup struct {
	App      string     `json:"app"`
	Env      string     `json:"environment"`
	LastGood *time.Time `json:"last_good,omitempty"`
	Size     int64      `json:"size"`
	// The newest attempt's failure, when it failed
	LastError string     `json:"last_error,omitempty"`
	FailedAt  *time.Time `json:"failed_at,omitempty"`
}

// DashboardAccess is the audit log's last 24 hours.
type DashboardAccess struct {
	// 24 hourly buckets, oldest first; the last is the current hour
	Hours      []AccessHour     `json:"hours"`
	Actions    int              `json:"actions"`
	Actors     int              `json:"actors"`
	Denied     int              `json:"denied"`
	DeniedBy   []string         `json:"denied_by"`
	BadSignIns int              `json:"bad_sign_ins"`
	Sources    []SignInFailures `json:"bad_sign_in_sources"`
}

type AccessHour struct {
	At         time.Time `json:"at"`
	Actions    int       `json:"actions"`
	Denied     int       `json:"denied"`
	BadSignIns int       `json:"bad_sign_ins"`
}

// SignInFailures is failed sign-ins from one address.
type SignInFailures struct {
	IP    string    `json:"ip"`
	Count int       `json:"count"`
	Names []string  `json:"usernames"`
	Last  time.Time `json:"last"`
}

// Attention is something on the dashboard that needs a person.
type Attention struct {
	// "failed" or "warning"
	Severity string `json:"severity"`
	Kind     string `json:"kind"`
	Subject  string `json:"subject"`
	Title    string `json:"title"`
	Detail   string `json:"detail"`
	Link     string `json:"link"`
}

type Dashboard struct {
	At        time.Time         `json:"at"`
	Attention []Attention       `json:"attention"`
	Servers   []DashboardServer `json:"servers"`
	Deploys   []DashboardDeploy `json:"deploys"`
	Backups   []DashboardBackup `json:"backups"`
	// Bytes of every kept backup, and over 30 days, daily
	BackupBytes int64            `json:"backup_bytes"`
	Backups30   []database.Point `json:"backups_30d"`
	Registry30  []database.Point `json:"registry_30d"`
	RegUnused30 []database.Point `json:"registry_unused_30d"`
	Access      DashboardAccess  `json:"access"`
	// Left out while the load balancer is off
	LoadBalancer *DashboardLB `json:"load_balancer,omitempty"`
}

// GetDashboard godoc
// @Summary The admin dashboard
// @Description Servers' usage now and over 30 days with disk projections, two weeks of deploys, backups, the audit log's last day, registry and backup storage over time, the load balancer's state and traffic, and what needs attention, worst first
// @Tags dashboard
// @Produce json
// @Success 200 {object} Dashboard
// @Router /dashboard [get]
func (h *Handler) GetDashboard(c *fiber.Ctx) error {
	d, err := h.dashboard(c.UserContext(), time.Now().UTC())
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(d)
}

func (h *Handler) dashboard(ctx context.Context, now time.Time) (*Dashboard, error) {
	d := &Dashboard{At: now, Attention: []Attention{}, Servers: []DashboardServer{}, Deploys: []DashboardDeploy{}, Backups: []DashboardBackup{}}

	servers, err := h.db.GetServers()
	if err != nil {
		return nil, err
	}
	for _, s := range servers {
		ds := DashboardServer{Name: s.Name, IsDefault: s.IsDefault}
		if h.sampler != nil {
			h.sampler.mu.Lock()
			r, ok := h.sampler.readings[s.Name]
			h.sampler.mu.Unlock()
			if ok {
				ds.Usage, ds.Error, ds.MeasuredAt = r.usage, r.err, r.at
			}
		}
		day, err := h.db.Series(s.Name, now.Add(-24*time.Hour), database.MetricCPU, database.MetricMemory, database.MetricDisk)
		if err != nil {
			return nil, err
		}
		ds.CPU, ds.Memory, ds.Disk = day[database.MetricCPU], day[database.MetricMemory], day[database.MetricDisk]
		month, err := h.db.Series(s.Name, now.Add(-sampleKeep), database.MetricDisk, database.MetricDiskUsed)
		if err != nil {
			return nil, err
		}
		ds.Disk30 = average(month[database.MetricDisk], 6*time.Hour)
		if ds.Usage != nil {
			ds.GrowthPerDay, ds.FillsAt = projectDisk(month[database.MetricDiskUsed], ds.Usage, now)
		}
		d.Servers = append(d.Servers, ds)
	}

	deploys, err := h.db.ListDeployments(0, 2000)
	if err != nil {
		return nil, err
	}
	for _, dep := range deploys {
		if dep.CreatedAt.Before(now.AddDate(0, 0, -14)) {
			break
		}
		d.Deploys = append(d.Deploys, DashboardDeploy{dep.ID, dep.App, dep.Environment, dep.Image, dep.Status, dep.Message, dep.CreatedBy, dep.CreatedAt})
	}

	envs, err := h.db.ListEnvironments()
	if err != nil {
		return nil, err
	}
	for _, e := range envs {
		backups, err := h.db.ListBackups(e.App, e.Name)
		if err != nil {
			return nil, err
		}
		if len(backups) == 0 {
			continue
		}
		b := DashboardBackup{App: e.App, Env: e.Name}
		if backups[0].Status == database.BackupFailed {
			b.LastError, b.FailedAt = backups[0].Message, &backups[0].CreatedAt
		}
		for _, bk := range backups {
			if bk.Status != database.BackupSucceeded {
				continue
			}
			d.BackupBytes += bk.Size
			if b.LastGood == nil {
				at := bk.CreatedAt
				b.LastGood, b.Size = &at, bk.Size
			}
		}
		d.Backups = append(d.Backups, b)
	}
	// Stalest first
	sort.SliceStable(d.Backups, func(i, j int) bool {
		a, b := d.Backups[i].LastGood, d.Backups[j].LastGood
		return a == nil && b != nil || a != nil && b != nil && a.Before(*b)
	})

	docktrine, err := h.db.Series(database.SubjectDocktrine, now.Add(-sampleKeep), database.MetricBackupKept, database.MetricRegistry, database.MetricRegUnused)
	if err != nil {
		return nil, err
	}
	d.Backups30 = average(docktrine[database.MetricBackupKept], 24*time.Hour)
	d.Registry30 = average(docktrine[database.MetricRegistry], 24*time.Hour)
	d.RegUnused30 = average(docktrine[database.MetricRegUnused], 24*time.Hour)

	events, err := h.db.ListAudit(database.AuditFilter{Since: now.Add(-24 * time.Hour), Limit: 100000})
	if err != nil {
		return nil, err
	}
	d.Access = accessDay(events, now)

	latest := h.latestDeployments(envs)
	var routes []Attention
	if d.LoadBalancer, routes, err = h.dashboardLB(ctx, envs, latest, now); err != nil {
		return nil, err
	}
	d.Attention = attention(d, envs, latest, routes, now)
	return d, nil
}

func (h *Handler) latestDeployments(envs []database.Environment) map[int64]*database.Deployment {
	latest := map[int64]*database.Deployment{}
	for _, e := range envs {
		if recent, err := h.db.ListDeployments(e.ID, 1); err == nil && len(recent) > 0 {
			latest[e.ID] = &recent[0]
		}
	}
	return latest
}

// average buckets a series into steps, averaging each.
func average(points []database.Point, step time.Duration) []database.Point {
	out := []database.Point{}
	var sum float64
	var n int
	var bucket time.Time
	for _, p := range points {
		b := p.At.Truncate(step)
		if n > 0 && !b.Equal(bucket) {
			out = append(out, database.Point{At: bucket, Value: sum / float64(n)})
			sum, n = 0, 0
		}
		bucket = b
		sum += p.Value
		n++
	}
	if n > 0 {
		out = append(out, database.Point{At: bucket, Value: sum / float64(n)})
	}
	return out
}

// projectDisk fits a line to the last week of disk use and says how fast it
// grows and, if it does, when the disk fills. It needs a day of history.
func projectDisk(used []database.Point, u *deploy.Usage, now time.Time) (float64, *time.Time) {
	var xs, ys []float64
	for _, p := range used {
		if p.At.After(now.Add(-growthWindow)) {
			xs = append(xs, p.At.Sub(now).Hours()/24)
			ys = append(ys, p.Value)
		}
	}
	if len(xs) < 2 || xs[len(xs)-1]-xs[0] < 1 {
		return 0, nil
	}
	var mx, my float64
	for i := range xs {
		mx += xs[i]
		my += ys[i]
	}
	mx /= float64(len(xs))
	my /= float64(len(ys))
	var num, den float64
	for i := range xs {
		num += (xs[i] - mx) * (ys[i] - my)
		den += (xs[i] - mx) * (xs[i] - mx)
	}
	if den == 0 {
		return 0, nil
	}
	perDay := num / den
	if perDay <= 0 || u.DiskTotal <= u.DiskUsed {
		return perDay, nil
	}
	days := float64(u.DiskTotal-u.DiskUsed) / perDay
	if days > 365 {
		return perDay, nil
	}
	at := now.Add(time.Duration(days * 24 * float64(time.Hour)))
	return perDay, &at
}

func accessDay(events []database.AuditEvent, now time.Time) DashboardAccess {
	a := DashboardAccess{Hours: make([]AccessHour, 24), DeniedBy: []string{}, Sources: []SignInFailures{}}
	start := now.Truncate(time.Hour).Add(-23 * time.Hour)
	for i := range a.Hours {
		a.Hours[i].At = start.Add(time.Duration(i) * time.Hour)
	}
	actors, denied := map[string]bool{}, map[string]bool{}
	sources := map[string]*SignInFailures{}
	for _, e := range events {
		i := int(e.At.Sub(start).Hours())
		if e.At.Before(start) {
			i = 0
		}
		if i < 0 || i > 23 {
			continue
		}
		switch {
		// What database.FailedSignIns counts for the alert
		case e.Action == "auth.login_failed", e.Action == "auth.login_blocked", e.Action == "auth.confirm_failed":
			a.BadSignIns++
			a.Hours[i].BadSignIns++
			s := sources[e.IP]
			if s == nil {
				s = &SignInFailures{IP: e.IP, Names: []string{}}
				sources[e.IP] = s
			}
			s.Count++
			if !contains(s.Names, e.Actor) {
				s.Names = append(s.Names, e.Actor)
			}
			if e.At.After(s.Last) {
				s.Last = e.At
			}
		case e.Outcome == database.AuditDenied:
			a.Denied++
			a.Hours[i].Denied++
			denied[e.Actor] = true
		default:
			a.Actions++
			a.Hours[i].Actions++
			if e.Actor != "" && e.Via != "anonymous" && e.Via != "system" {
				actors[e.Actor] = true
			}
		}
	}
	a.Actors = len(actors)
	for name := range denied {
		a.DeniedBy = append(a.DeniedBy, name)
	}
	sort.Strings(a.DeniedBy)
	for _, s := range sources {
		a.Sources = append(a.Sources, *s)
	}
	sort.Slice(a.Sources, func(i, j int) bool { return a.Sources[i].Count > a.Sources[j].Count })
	return a
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// attention lists what needs a person, worst first: failed deploys and
// servers out of reach or disk, then routes (see routeAttention), then
// stale backups, memory and sign-ins. A backup backend that's down while the
// main ones work comes last: nobody notices it yet.
func attention(d *Dashboard, envs []database.Environment, latest map[int64]*database.Deployment, routes []Attention, now time.Time) []Attention {
	failed, warn, later := []Attention{}, []Attention{}, []Attention{}
	for _, e := range envs {
		dep := latest[e.ID]
		if dep == nil || dep.Status != database.DeploymentFailed {
			continue
		}
		name := e.App + "/" + e.Name
		detail := dep.Message
		if e.CurrentDeploymentID != nil && *e.CurrentDeploymentID != dep.ID {
			detail += fmt.Sprintf(" #%d is still serving.", *e.CurrentDeploymentID)
		}
		failed = append(failed, Attention{"failed", "deploy", name, fmt.Sprintf("deploy #%d failed", dep.ID), detail, "#/apps/" + e.App + "/" + e.Name})
	}
	for _, s := range d.Servers {
		switch {
		case s.Usage == nil && s.Error != "":
			failed = append(failed, Attention{"failed", "server", s.Name, "can't be reached", s.Error, "#/nodes"})
		case s.Usage == nil:
		case s.Usage.DiskPercent() >= 90 || s.FillsAt != nil && s.FillsAt.Before(now.Add(14*24*time.Hour)):
			sev := "warning"
			if s.Usage.DiskPercent() >= 90 || s.FillsAt.Before(now.Add(7*24*time.Hour)) {
				sev = "failed"
			}
			detail := ""
			if s.FillsAt != nil {
				detail = fmt.Sprintf("Growing about %s a day, so it fills in roughly %d days.", bytesText(s.GrowthPerDay), int(math.Ceil(s.FillsAt.Sub(now).Hours()/24)))
			}
			a := Attention{sev, "disk", s.Name, fmt.Sprintf("disk %.0f%% full", s.Usage.DiskPercent()), detail, "#/nodes"}
			if sev == "failed" {
				failed = append(failed, a)
			} else {
				warn = append(warn, a)
			}
		case s.Usage.MemPercent() >= 95:
			warn = append(warn, Attention{"warning", "memory", s.Name, fmt.Sprintf("memory %.0f%% used", s.Usage.MemPercent()), "", "#/nodes"})
		}
	}
	for _, a := range routes {
		switch {
		case a.Severity == "failed":
			failed = append(failed, a)
		case a.Kind == attentionBackupDown:
			later = append(later, a)
		default:
			warn = append(warn, a)
		}
	}
	for _, b := range d.Backups {
		if b.LastGood != nil && now.Sub(*b.LastGood) < staleBackups {
			continue
		}
		title := "no backup has succeeded"
		if b.LastGood != nil {
			title = fmt.Sprintf("no backup for %d days", int(now.Sub(*b.LastGood).Hours()/24))
		}
		detail := ""
		if b.LastError != "" {
			detail = "The last attempt failed: " + b.LastError
		}
		warn = append(warn, Attention{"warning", "backup", b.App + "/" + b.Env, title, detail, "#/apps/" + b.App + "/" + b.Env + "/backups"})
	}
	for _, s := range d.Access.Sources {
		if s.Count < 5 {
			continue
		}
		warn = append(warn, Attention{"warning", "sign-in", s.IP, fmt.Sprintf("%d failed sign-ins", s.Count),
			fmt.Sprintf("From %s, for %s.", s.IP, joinNames(s.Names)), "#/access/audit"})
	}
	return append(append(failed, warn...), later...)
}

func joinNames(names []string) string {
	switch len(names) {
	case 0:
		return "no username"
	case 1:
		return names[0]
	}
	if len(names) > 3 {
		return fmt.Sprintf("%s, %s and %d others", names[0], names[1], len(names)-2)
	}
	out := names[0]
	for i, n := range names[1:] {
		if i == len(names)-2 {
			out += " and " + n
		} else {
			out += ", " + n
		}
	}
	return out
}

func bytesText(b float64) string {
	units := []string{"B", "KiB", "MiB", "GiB", "TiB"}
	i := 0
	for b >= 1024 && i < len(units)-1 {
		b /= 1024
		i++
	}
	if b >= 10 || i == 0 {
		return fmt.Sprintf("%.0f %s", b, units[i])
	}
	return fmt.Sprintf("%.1f %s", b, units[i])
}
