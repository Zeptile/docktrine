package handlers

import (
	"context"
	"fmt"
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/lb/gateway"
)

// A few errors on a quiet route aren't a problem: it takes this many 5xx
// answers in the gateway's window (5 minutes), and this share of the
// requests. The Routes page has the same rule (manyErrors in util.ts).
const (
	manyErrorsMin   = 5
	manyErrorsShare = 0.05
	// From this share on, the route is as good as down
	mostErrorsShare = 0.5

	busiestRoutes = 5
	// How long the dashboard waits for the gateway
	lbStatusTimeout = 5 * time.Second
)

// DashboardLB is the load balancer at a glance.
type DashboardLB struct {
	// live, paused, reverted or safe
	Mode   string `json:"mode"`
	InSync bool   `json:"in_sync"`
	Error  string `json:"error,omitempty"`
	// Enabled routes
	Routes int `json:"routes"`
	// Their backends; null when the gateway can't be asked
	Backends *DashboardBackends `json:"backends"`
	// Replicated routes with fewer replicas serving than wanted; null when
	// the gateway can't be asked
	Short []DashboardShort `json:"short"`
	// The certificate that expires first, and hostnames with none yet, as
	// last checked; null and 0 before the first check
	NextCertificate     *DashboardCertificate `json:"next_certificate"`
	MissingCertificates int                   `json:"missing_certificates"`
	Traffic             DashboardTraffic      `json:"traffic"`
}

// DashboardBackends counts every enabled route's backends: one that two
// routes share counts twice, since each route checks it for itself.
type DashboardBackends struct {
	Healthy int `json:"healthy"`
	// Healthy or not, of those something checks
	Checked    int `json:"checked"`
	NotChecked int `json:"not_checked"`
}

// DashboardShort is a replicated route short of replicas.
type DashboardShort struct {
	RouteID int64  `json:"route_id"`
	App     string `json:"app"`
	Env     string `json:"environment"`
	Serving int    `json:"serving"`
	Wanted  int    `json:"wanted"`
}

type DashboardCertificate struct {
	Hostname  string    `json:"hostname"`
	ExpiresAt time.Time `json:"expires_at"`
	// Close enough to its expiry for an alert
	Expiring bool `json:"expiring"`
}

// DashboardTraffic is every http route's last 24 hours together.
type DashboardTraffic struct {
	// 24 hourly steps, oldest first; the last is the current hour. null is
	// an hour the gateway wasn't measured in
	Hours []TrafficPoint `json:"hours"`
	Total TrafficPoint   `json:"total"`
	// The http routes with the most requests, at most five
	Busiest []DashboardRoute `json:"busiest"`
	// Requests the firewall blocked, in the same 24 steps, and together
	Blocked      []int `json:"blocked"`
	BlockedTotal int   `json:"blocked_total"`
}

type DashboardRoute struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Requests uint64 `json:"requests"`
	Err5xx   uint64 `json:"errors_5xx"`
	// Requests the firewall blocked
	Blocked int `json:"blocked"`
}

// dashboardLB is nil while the load balancer is off. The second value is
// what needs attention on its routes.
func (h *Handler) dashboardLB(ctx context.Context, envs []database.Environment, latest map[int64]*database.Deployment, now time.Time) (*DashboardLB, []Attention, error) {
	if h.lb == nil {
		return nil, nil, nil
	}
	s, err := h.db.GetLBSettings()
	if err != nil || !s.Active() {
		return nil, nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, lbStatusTimeout)
	defer cancel()
	st, err := h.lb.Status(ctx)
	if err != nil {
		return nil, nil, err
	}
	if st.Mode == gateway.ModeOff {
		return nil, nil, nil
	}
	out := &DashboardLB{Mode: st.Mode, InSync: st.InSync, Error: st.Error}
	out.NextCertificate, out.MissingCertificates = nextCertificate(h.lb.Served(), now)

	routes, err := h.db.ListLBRoutes()
	if err != nil {
		return nil, nil, err
	}
	for _, r := range routes {
		if r.Enabled {
			out.Routes++
		}
	}
	if out.Traffic, err = h.dashboardTraffic(routes, now); err != nil {
		return nil, nil, err
	}

	alerts, err := h.db.ListAlerts(false, 0)
	if err != nil {
		return nil, nil, err
	}
	firewall := wafAttention(alerts, routes)
	live := h.lb.Live(ctx)
	if live.State == nil {
		// Nothing is known about the backends; the load balancer's own
		// alert says why
		return out, firewall, nil
	}
	states, err := h.deployer.RouteStates(live)
	if err != nil {
		return nil, nil, err
	}
	byRoute := routeEnvironments(routes, envs)
	out.Backends = countBackends(states)
	out.Short = shortRoutes(states, byRoute)
	return out, append(routeAttention(states, byRoute, latest, alerts), firewall...), nil
}

// Kinds of Attention for the firewall's alerts
const (
	attentionBlocks        = "blocks"
	attentionWAFClient     = "waf-client"
	attentionWAFSuggestion = "waf-suggestion"
)

// wafAttention is an item for each open firewall alert, linked to its
// events on the Firewall page. The dashboard shows them here rather than
// with the other alerts.
func wafAttention(alerts []database.Alert, routes []lb.Route) []Attention {
	ids := map[string]int64{}
	for _, r := range routes {
		ids[r.Name] = r.ID
	}
	out := []Attention{}
	for _, a := range alerts {
		switch a.Kind {
		case gateway.AlertWAFBlocks:
			link := "#/firewall?action=blocked&window=1h"
			if id, ok := ids[a.Subject]; ok {
				link = fmt.Sprintf("#/firewall?route=%d&action=blocked&window=1h", id)
			}
			out = append(out, Attention{"warning", attentionBlocks, a.Subject, "is blocking many more requests than usual", a.Message, link})
		case gateway.AlertWAFClient:
			out = append(out, Attention{"warning", attentionWAFClient, a.Subject, "sets off the firewall on many routes", a.Message,
				"#/firewall?client=" + url.QueryEscape(a.Subject) + "&window=1h&by=route"})
		case gateway.AlertWAFSuggestion:
			link := "#/firewall?action=blocked&window=7d&by=rule"
			if id, ok := ids[a.Subject]; ok {
				link = fmt.Sprintf("#/firewall?route=%d&action=blocked&window=7d&by=rule", id)
			}
			out = append(out, Attention{"warning", attentionWAFSuggestion, a.Subject, "refuses what looks like the app's own requests", a.Message, link})
		}
	}
	return out
}

func routeEnvironments(routes []lb.Route, envs []database.Environment) map[int64]*database.Environment {
	byID := map[int64]*database.Environment{}
	for i := range envs {
		byID[envs[i].ID] = &envs[i]
	}
	out := map[int64]*database.Environment{}
	for _, r := range routes {
		if r.EnvironmentID != nil && byID[*r.EnvironmentID] != nil {
			out[r.ID] = byID[*r.EnvironmentID]
		}
	}
	return out
}

// nextCertificate is the served certificate that expires first, and how
// many hostnames have none.
func nextCertificate(served []lb.ServedCertificate, now time.Time) (next *DashboardCertificate, missing int) {
	for _, c := range served {
		switch {
		case c.Missing:
			missing++
		case c.NotAfter.IsZero():
		case next == nil || c.NotAfter.Before(next.ExpiresAt):
			next = &DashboardCertificate{Hostname: c.Hostname, ExpiresAt: c.NotAfter, Expiring: c.Expiring(now)}
		}
	}
	return next, missing
}

func (h *Handler) dashboardTraffic(routes []lb.Route, now time.Time) (DashboardTraffic, error) {
	t := DashboardTraffic{Hours: make([]TrafficPoint, 24), Busiest: []DashboardRoute{}}
	since := now.Truncate(time.Hour).Add(-23 * time.Hour)
	for i := range t.Hours {
		t.Hours[i].At = since.Add(time.Duration(i) * time.Hour)
	}
	t.Total.At = since
	var err error
	if t.Blocked, err = h.db.WAFBlockedSteps(since, time.Hour, len(t.Hours)); err != nil {
		return t, err
	}
	for _, n := range t.Blocked {
		t.BlockedTotal += n
	}
	points, err := h.db.RouteTraffic(database.AllRoutes, since, time.Hour)
	if err != nil {
		return t, err
	}
	var total lb.Traffic
	for _, p := range points {
		if i := int(p.At.Sub(since) / time.Hour); i >= 0 && i < len(t.Hours) {
			t.Hours[i] = trafficPoint(lb.KindHTTP, p.At, p.Traffic)
		}
		total.Add(p.Traffic)
	}
	if len(points) == 0 {
		return t, nil
	}
	t.Total = trafficPoint(lb.KindHTTP, since, total)

	counts, errs, err := h.db.TrafficCounts(since, time.Hour)
	if err != nil {
		return t, err
	}
	sum := func(steps []*uint64) (n uint64) {
		for _, v := range steps {
			if v != nil {
				n += *v
			}
		}
		return n
	}
	blocked := map[string]int{}
	if t.BlockedTotal > 0 {
		byRoute, err := h.db.CountWAFEvents(database.WAFEventFilter{Action: lb.ActionBlocked, Since: since}, database.WAFByRoute, 1000)
		if err != nil {
			return t, err
		}
		for _, c := range byRoute {
			blocked[c.Key] = c.Requests
		}
	}
	for _, r := range routes {
		if r.Kind != lb.KindHTTP {
			continue
		}
		if n := sum(counts[r.ID]); n > 0 {
			t.Busiest = append(t.Busiest, DashboardRoute{ID: r.ID, Name: r.Name, Requests: n, Err5xx: sum(errs[r.ID]),
				Blocked: blocked[strconv.FormatInt(r.ID, 10)]})
		}
	}
	sort.SliceStable(t.Busiest, func(i, j int) bool { return t.Busiest[i].Requests > t.Busiest[j].Requests })
	t.Busiest = t.Busiest[:min(len(t.Busiest), busiestRoutes)]
	return t, nil
}

// extra is a replica on an intermittent node. It comes on top of the
// count, and its node may be asleep, so missing it is never a problem.
func extra(b deploy.BackendState) bool { return b.Replica != nil && b.Replica.Extra }

func countBackends(states []deploy.RouteState) *DashboardBackends {
	c := &DashboardBackends{}
	for _, st := range states {
		for _, b := range st.Backends {
			switch {
			case b.State == deploy.BackendHealthy:
				c.Healthy++
				c.Checked++
			case extra(b):
			case b.State == deploy.BackendUnhealthy, b.Replica != nil && b.Replica.Lost:
				c.Checked++
			case b.State == deploy.BackendNotChecked:
				c.NotChecked++
			}
		}
	}
	return c
}

// serving is whether a replica counts towards the wanted ones, as far as
// the gateway knows.
func serving(b deploy.BackendState) bool {
	return b.Replica != nil && !extra(b) && !b.Replica.Lost && b.Address != "" &&
		b.State != deploy.BackendUnhealthy && b.State != deploy.BackendDraining
}

func shortRoutes(states []deploy.RouteState, envs map[int64]*database.Environment) []DashboardShort {
	out := []DashboardShort{}
	seen := map[int64]bool{}
	for _, st := range states {
		e := envs[st.ID]
		if e == nil || !e.Replicated() || seen[e.ID] {
			continue
		}
		n := 0
		for _, b := range st.Backends {
			if serving(b) {
				n++
			}
		}
		if n < e.Replicas {
			seen[e.ID] = true
			out = append(out, DashboardShort{RouteID: st.ID, App: e.App, Env: e.Name, Serving: n, Wanted: e.Replicas})
		}
	}
	// The worst off first
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].Serving*out[j].Wanted < out[j].Serving*out[i].Wanted
	})
	return out
}

// routeAttention lists the routes with failing backends or many errors, one
// item per route. What an open replica alert already says is left out, and
// so are the backends of an app that's being deployed: they come and go. A
// route that its backups keep up says so once, whatever failed.
func routeAttention(states []deploy.RouteState, envs map[int64]*database.Environment, latest map[int64]*database.Deployment, alerts []database.Alert) []Attention {
	alerted, down := map[string]bool{}, map[string]bool{}
	for _, a := range alerts {
		if app, env, ok := deploy.AlertEnvironment(a.Kind, a.Subject); ok && a.Kind != deploy.AlertReplaceFailed {
			alerted[app+"/"+env] = true
			// None of its replicas is left, so its errors are no news
			if a.Kind == deploy.AlertReplicasShort && a.Severity == database.AlertCritical {
				down[app+"/"+env] = true
			}
		}
	}
	out := []Attention{}
	for _, st := range states {
		name, deploying := "", false
		if e := envs[st.ID]; e != nil {
			name = e.App + "/" + e.Name
			dep := latest[e.ID]
			deploying = dep != nil && (dep.Status == database.DeploymentPending || dep.Status == database.DeploymentRunning)
		}
		link := fmt.Sprintf("#/routes/%d", st.ID)

		var a *Attention
		if !alerted[name] && !deploying {
			var failing, backups []string
			total, totalBackups := 0, 0
			for _, b := range st.Backends {
				if extra(b) || b.Replica != nil && b.Replica.State != database.ReplicaRunning {
					continue
				}
				if b.Backup {
					totalBackups++
					if b.State == deploy.BackendUnhealthy {
						backups = append(backups, backendText(b))
					}
					continue
				}
				total++
				if b.State == deploy.BackendUnhealthy {
					failing = append(failing, backendText(b))
				}
			}
			n := len(failing)
			switch {
			case n > 0 && totalBackups > 0:
				a = mainsFailing(st, failing, backups, total)
				a.Link = link
			case n == 0 && len(backups) > 0:
				title := "its backup backend is failing"
				if totalBackups > 1 {
					title = fmt.Sprintf("%d of %d backup backends failing", len(backups), totalBackups)
				}
				a = &Attention{"warning", attentionBackupDown, st.Name, title,
					joinFailing(backups) + " It only matters once its main backends are down.", link}
			case n > 0:
				a = &Attention{"warning", "backend", st.Name, fmt.Sprintf("%d of %d backends failing", n, total), joinFailing(failing), link}
				if n == total {
					a.Severity = "failed"
					if a.Title = "every backend is failing"; total == 1 {
						a.Title = "its backend is failing"
					}
				}
			}
		}
		if t := st.Traffic; !down[name] && manyErrors(t) {
			share := float64(*t.Err5xx) / float64(*t.Requests)
			detail := fmt.Sprintf("%d of %d requests in the last %s got a 5xx answer.", *t.Err5xx, *t.Requests, windowText(t.Seconds))
			if a == nil {
				a = &Attention{"warning", "errors", st.Name, fmt.Sprintf("%.0f%% of requests fail", math.Floor(share*100)), detail, link}
			} else {
				if a.Kind == attentionBackupDown {
					// The errors are what visitors see
					a.Kind, a.Title = "errors", fmt.Sprintf("%.0f%% of requests fail", math.Floor(share*100))
				}
				a.Detail += " " + detail
			}
			if share >= mostErrorsShare {
				a.Severity = "failed"
			}
		}
		if a != nil {
			out = append(out, *a)
		}
	}
	return out
}

// Kinds of Attention for routes with backup backends
const (
	attentionOnBackups  = "on-backups"
	attentionBackupDown = "backup-backend"
)

// mainsFailing is the item for a route with backups and failing main
// backends, out of total main ones. backups are the backups that fail too.
func mainsFailing(st deploy.RouteState, failing, backups []string, total int) *Attention {
	a := &Attention{Severity: "warning", Kind: "backend", Subject: st.Name, Detail: joinFailing(failing)}
	switch {
	case st.OnBackups != nil && *st.OnBackups:
		a.Kind, a.Title = attentionOnBackups, "running on its backups"
	case len(failing) < total:
		a.Title = fmt.Sprintf("%d of %d main backends failing", len(failing), total)
	case st.OnBackups == nil:
		a.Title = "every main backend is failing"
	default:
		a.Severity, a.Title = "failed", "every backend is failing"
		if st.BackupsUnused != "" {
			a.Title = "every main backend is failing"
			a.Detail += " Its backups aren't used: " + st.BackupsUnused + "."
		}
	}
	if len(backups) > 0 {
		a.Detail += " Backups " + lowerFirst(joinFailing(backups))
	}
	return a
}

func lowerFirst(s string) string { return strings.ToLower(s[:1]) + s[1:] }

func manyErrors(t deploy.RouteTraffic) bool {
	return t.Requests != nil && t.Err5xx != nil && *t.Err5xx >= manyErrorsMin &&
		float64(*t.Err5xx) >= manyErrorsShare*float64(*t.Requests)
}

func backendText(b deploy.BackendState) string {
	s := b.Address
	if b.Replica != nil {
		s = fmt.Sprintf("replica %d", b.Replica.Ordinal)
	}
	if b.Node != "" {
		s += " on " + b.Node
	}
	if b.Error != "" {
		s += " (" + b.Error + ")"
	}
	return s
}

func joinFailing(list []string) string {
	more := ""
	if len(list) > 3 {
		more = fmt.Sprintf(" and %d more", len(list)-3)
		list = list[:3]
	}
	return "Failing: " + strings.Join(list, ", ") + more + "."
}

func windowText(seconds int) string {
	if seconds >= 60 {
		if m := seconds / 60; m > 1 {
			return fmt.Sprintf("%d minutes", m)
		}
		return "minute"
	}
	return fmt.Sprintf("%d seconds", seconds)
}
