package managed

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"sync"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/logger"
)

// Every minute each running database is measured: its size, its connections
// and the room on its disk. Every 5 minutes that is kept, for the charts, with
// how far its replicas were behind and what its queries took since. From it
// come the alerts that it doesn't answer, that its disk is about to be full
// and that its connections are.

const (
	monitorEvery   = time.Minute
	monitorTimeout = 20 * time.Second
	keepEvery      = 5 * time.Minute
	monitorKeep    = 30 * 24 * time.Hour

	// It has this long to answer again before anyone is told
	downFor = 3 * time.Minute
	// So many looks in a row at too many connections
	busyLooks = 2
	// Within this the disk is a critical matter
	diskCritical = 3
	// A disk that is full later than this isn't worth a date
	diskHorizon = 365

	// How many queries are kept of each look, and shown
	keptQueries  = 50
	shownQueries = 20
	// Of a chart
	chartPoints = 96
)

// monitorWatch is what the watch remembers.
type monitorWatch struct {
	mu     sync.Mutex
	seen   map[int64]*monitored
	pruned time.Time
}

// monitored is what is known of one database.
type monitored struct {
	last *Measured
	at   time.Time
	// Where that was: a promotion moves the primary to another disk
	server string
	// The most since it was last kept: the connections, and by how many
	// seconds each replica was behind, by its number
	connections int
	lag         map[int]float64
	kept        time.Time

	// Since when it doesn't answer, and why
	away time.Time
	why  string
	// Something is being done to it, so its alerts stay as they are
	busy bool
	// Looks in a row at too many connections
	over int

	// By how many bytes its disk's use and its size grow in a day, if that
	// is known yet
	diskGrows, grows *int64

	// What its queries had taken, on which instance
	counts   *QueryCounts
	countsOf int
	// Why they can't be counted, when that was last logged
	trouble string

	// These alerts are open
	diskSoon, connectionsHigh bool
}

func newMonitorWatch() *monitorWatch { return &monitorWatch{seen: map[int64]*monitored{}} }

// of returns what is known of a database, for the caller that holds mu.
func (w *monitorWatch) of(id int64) *monitored {
	if w.seen[id] == nil {
		w.seen[id] = &monitored{lag: map[int]float64{}}
	}
	return w.seen[id]
}

func (m *Manager) runMonitor(ctx context.Context) {
	t := time.NewTicker(monitorEvery)
	defer t.Stop()
	for {
		if err := m.WatchMonitor(ctx, time.Now()); err != nil {
			logger.Error(err, "Measuring the databases")
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// WatchMonitor is one look at every database.
func (m *Manager) WatchMonitor(ctx context.Context, now time.Time) error {
	all, err := m.db.ListManagedDatabases()
	if err != nil {
		return err
	}
	errs := make([]error, len(all))
	var wg sync.WaitGroup
	for i := range all {
		wg.Go(func() {
			if err := m.measure(ctx, &all[i], now); err != nil {
				errs[i] = fmt.Errorf("%s: %w", all[i].Name, err)
			}
		})
	}
	wg.Wait()
	// As they are now: one may have been stopped meanwhile
	if all, err = m.db.ListManagedDatabases(); err != nil {
		return errors.Join(append(errs, err)...)
	}
	errs = append(errs, m.monitorAlerts(all, now))
	if now.Sub(m.monitor.pruned) > time.Hour {
		m.monitor.pruned = now
		errs = append(errs, m.db.PruneManagedQueries(now.Add(-monitorKeep)))
	}
	return errors.Join(errs...)
}

func (m *Manager) measure(ctx context.Context, d *database.ManagedDatabase, now time.Time) error {
	ops, err := m.db.ListManagedOperations(d.ID, 1)
	if err != nil {
		return err
	}
	// One that goes back to what was may do so for as long as its node is away
	busy := len(ops) > 0 && ops[0].Status == database.OperationRunning && changing(&ops[0])
	running := d.State == database.ManagedRunning && d.Primary() != nil
	w := m.monitor
	w.mu.Lock()
	s := w.of(d.ID)
	s.busy = busy
	if busy || !running {
		s.away, s.over = time.Time{}, 0
	}
	w.mu.Unlock()
	if busy || !running {
		return nil
	}

	var got *Measured
	err = m.onPrimary(d, func(n *node, t target) (err error) {
		ctx, cancel := context.WithTimeout(ctx, monitorTimeout)
		defer cancel()
		got, err = m.driver.Measure(ctx, n, t.spec, t.in)
		return err
	})
	w.mu.Lock()
	if err != nil {
		if s.away.IsZero() {
			s.away = now
		}
		if s.why = err.Error(); errors.Is(err, context.DeadlineExceeded) {
			s.why = fmt.Sprintf("no answer within %d seconds", int(monitorTimeout.Seconds()))
		}
		w.mu.Unlock()
		return nil
	}
	s.last, s.at, s.away, s.why = got, now, time.Time{}, ""
	if on := d.Primary().Server; on != s.server {
		s.server, s.diskGrows, s.kept = on, nil, time.Time{}
	}
	s.connections = max(s.connections, got.Connections)
	for _, r := range d.Replicas() {
		if r.LagAt != nil && now.Sub(*r.LagAt) < 2*time.Minute && r.State != database.ManagedReplicaCopying &&
			r.State != database.ManagedReplicaOutdated && r.State != database.ManagedReplicaLost {
			s.lag[r.Number] = max(s.lag[r.Number], r.LagSeconds)
		}
	}
	due := now.Sub(s.kept) >= keepEvery
	w.mu.Unlock()
	if !due {
		return nil
	}
	return errors.Join(m.keep(d, s, now), m.countQueries(ctx, d, s, now))
}

// keep stores what was measured, and works out how fast it grows.
func (m *Manager) keep(d *database.ManagedDatabase, s *monitored, now time.Time) error {
	w, subject, disk := m.monitor, database.ManagedSubject(d.ID), database.MetricManagedDisk(d.Primary().Server)
	w.mu.Lock()
	samples := []database.Sample{
		{At: now, Subject: subject, Metric: database.MetricManagedSize, Value: float64(s.last.SizeBytes)},
		{At: now, Subject: subject, Metric: database.MetricManagedConnections, Value: float64(s.connections)},
		{At: now, Subject: subject, Metric: disk, Value: float64(s.last.Disk.Total - s.last.Disk.Free)},
	}
	for number, seconds := range s.lag {
		samples = append(samples, database.Sample{At: now, Subject: subject, Metric: database.MetricManagedLag(number), Value: seconds})
	}
	w.mu.Unlock()
	if err := m.db.RecordSamples(samples); err != nil {
		return err
	}
	series, err := m.db.Series(subject, now.Add(-7*24*time.Hour), database.MetricManagedSize, disk)
	if err != nil {
		return err
	}
	perDay := func(metric string) *int64 {
		v, ok := database.PerDay(series[metric], now)
		if !ok {
			return nil
		}
		n := int64(v)
		return &n
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	s.kept, s.connections, s.lag = now, 0, map[int]float64{}
	s.grows, s.diskGrows = perDay(database.MetricManagedSize), perDay(disk)
	return nil
}

// countQueries stores what the queries took since the last time. The first
// time there is nothing to compare with, also after a restart of Docktrine or
// when another instance is the primary.
func (m *Manager) countQueries(ctx context.Context, d *database.ManagedDatabase, s *monitored, now time.Time) error {
	number := d.Primary().Number
	var all float64
	var list []database.QueryTime
	var counts *QueryCounts
	err := m.onPrimary(d, func(n *node, t target) (err error) {
		ctx, cancel := context.WithTimeout(ctx, monitorTimeout)
		defer cancel()
		if counts, err = m.driver.QueryCounts(ctx, n, t.in); err != nil || s.counts == nil || s.countsOf != number {
			return err
		}
		var ran []QueryCount
		all, ran = ranSince(s.counts, counts)
		ids := make([]string, len(ran))
		for i := range ran {
			ids[i] = ran[i].ID
		}
		texts, err := m.driver.QueryTexts(ctx, n, t.in, ids)
		if err != nil {
			return err
		}
		for _, q := range ran {
			if text := texts[q.ID]; text != "" {
				list = append(list, database.QueryTime{Query: q.ID, Database: q.Database, Text: text, Calls: q.Calls, MS: q.MS})
			}
		}
		return nil
	})
	if err != nil {
		// The rest works without it
		if s.trouble != err.Error() {
			logger.Warn(fmt.Sprintf("Database %s: its queries can't be counted: %v", d.Name, err))
		}
		s.trouble = err.Error()
		return nil
	}
	s.trouble = ""
	if all > 0 {
		if err := m.db.AddManagedQueries(d.ID, now, all, list); err != nil {
			return err // Counted the next time
		}
	}
	s.counts, s.countsOf = counts, number
	return nil
}

// ranSince is what ran between two counts, the slowest first.
func ranSince(before, now *QueryCounts) (all float64, list []QueryCount) {
	type key struct{ id, database string }
	had := map[key]QueryCount{}
	for _, q := range before.Queries {
		had[key{q.ID, q.Database}] = q
	}
	sum := 0.0
	for _, q := range now.Queries {
		// With fewer calls than before the count began again
		if b, ok := had[key{q.ID, q.Database}]; ok && b.Calls <= q.Calls && b.MS <= q.MS {
			q.Calls -= b.Calls
			q.MS -= b.MS
		}
		if q.Calls > 0 && q.MS > 0 {
			list = append(list, q)
			sum += q.MS
		}
	}
	if all = now.All - before.All; all < 0 {
		all = now.All
	}
	// Those that were dropped for lack of room took theirs with them
	all = max(all, sum)
	slices.SortFunc(list, func(a, b QueryCount) int {
		if a.MS != b.MS {
			return int(math.Copysign(1, b.MS-a.MS))
		}
		return 0
	})
	return all, list[:min(len(list), keptQueries)]
}

// fullIn is in how many days a disk is full; false when it isn't, or that
// isn't known yet.
func (s *monitored) fullIn() (days float64, ok bool) {
	if s.last == nil || s.diskGrows == nil || *s.diskGrows <= 0 {
		return 0, false
	}
	days = float64(max(0, s.last.Disk.Free)) / float64(*s.diskGrows)
	return days, days <= diskHorizon
}

// monitorAlerts opens and resolves the alerts about what was measured. Those
// that are open stay so while nothing newer is known: after a restart of
// Docktrine, or while the database doesn't answer.
func (m *Manager) monitorAlerts(all []database.ManagedDatabase, now time.Time) error {
	kinds := []string{database.AlertDatabaseDown, database.AlertDatabaseDisk, database.AlertDatabaseConnections}
	open := map[[2]string]bool{}
	list, err := m.db.ListAlerts(false, 0)
	if err != nil {
		return err
	}
	for _, a := range list {
		open[[2]string{a.Kind, a.Subject}] = true
	}
	keep := map[string][]string{}
	for i := range all {
		d := &all[i]
		if !usable(d) || d.Primary() == nil {
			continue
		}
		limits, err := m.db.ManagedAlertLimits(d.ID)
		if err != nil {
			return err
		}
		found := map[string]alert{}
		hold := map[string]bool{}
		func() {
			m.monitor.mu.Lock()
			defer m.monitor.mu.Unlock()
			s := m.monitor.of(d.ID)
			if s.busy {
				hold[database.AlertDatabaseDown] = true
			} else if d.State == database.ManagedRunning {
				found[database.AlertDatabaseDown] = s.downAlert(d, open[[2]string{database.AlertDatabaseDown, d.Name}], now)
			}
			if d.State == database.ManagedStopped {
				s.diskSoon, s.connectionsHigh = false, false
				return // Nothing grows, and nobody connects
			}
			if s.busy || s.last == nil || !s.away.IsZero() {
				hold[database.AlertDatabaseDisk], hold[database.AlertDatabaseConnections] = true, true
				return
			}
			disk := s.diskAlert(d, limits, open[[2]string{database.AlertDatabaseDisk, d.Name}])
			connections := s.connectionsAlert(d, limits, open[[2]string{database.AlertDatabaseConnections, d.Name}])
			s.diskSoon, s.connectionsHigh = disk.message != "", connections.message != ""
			found[database.AlertDatabaseDisk], found[database.AlertDatabaseConnections] = disk, connections
		}()
		for _, kind := range kinds {
			if a := found[kind]; a.message != "" {
				if err := m.db.OpenAlert(kind, d.Name, a.severity, a.message); err != nil {
					return err
				}
			} else if !hold[kind] {
				continue
			}
			keep[kind] = append(keep[kind], d.Name)
		}
	}
	var errs []error
	for _, kind := range kinds {
		errs = append(errs, m.db.ResolveAlerts(kind, keep[kind]))
	}
	return errors.Join(errs...)
}

func (s *monitored) downAlert(d *database.ManagedDatabase, open bool, now time.Time) alert {
	if s.away.IsZero() || !open && now.Sub(s.away) < downFor {
		return alert{}
	}
	return alert{database.AlertCritical, fmt.Sprintf("The database %s on %s doesn't answer: %s", d.Name, d.Primary().Server, excerpt(s.why))}
}

func (s *monitored) diskAlert(d *database.ManagedDatabase, limits database.AlertLimits, open bool) alert {
	days, ok := s.fullIn()
	within := float64(limits.DiskDays)
	if open {
		// Not over and over when it's about as many
		within *= 1.2
	}
	if !ok || days > within {
		return alert{}
	}
	severity := database.AlertWarning
	if days <= diskCritical {
		severity = database.AlertCritical
	}
	in := fmt.Sprintf("in about %d days", int(math.Ceil(days)))
	if days <= 1 {
		in = "within a day"
	}
	return alert{severity, fmt.Sprintf("The disk of %s, which the database %s is on, is full %s: %s are free, and %s more are used each day",
		d.Primary().Server, d.Name, in, formatBytes(s.last.Disk.Free), formatBytes(*s.diskGrows))}
}

func (s *monitored) connectionsAlert(d *database.ManagedDatabase, limits database.AlertLimits, open bool) alert {
	n, most := s.last.Connections, max(s.last.MaxConnections, 1)
	percent := float64(n) * 100 / float64(most)
	if percent >= float64(limits.ConnectionsPercent) {
		s.over++
	} else {
		s.over = 0
	}
	if s.over < busyLooks && !(open && percent >= float64(limits.ConnectionsPercent)*0.9) {
		return alert{}
	}
	return alert{database.AlertWarning, fmt.Sprintf("%d of the %d connections that the database %s can have are taken. Once none is left, apps can't connect", n, most, d.Name)}
}

// MonitorSummary is what was last measured, and when that is a problem.
type MonitorSummary struct {
	Alerts database.AlertLimits `json:"alerts"`
	// Nil before the first time. The rest is of then
	MeasuredAt *time.Time `json:"measured_at,omitempty"`
	// Of the disk its data is on, for everything on it
	DiskFree  int64 `json:"disk_free_bytes,omitempty"`
	DiskTotal int64 `json:"disk_bytes,omitempty"`
	// How much more of the disk is used each day, and how much the database
	// itself grows, over the last week. Left out before there is a day of it
	DiskGrows *int64 `json:"disk_grows_bytes,omitempty"`
	Grows     *int64 `json:"grows_bytes,omitempty"`
	// When the disk is full at that rate, if that's within a year
	DiskFullAt *time.Time `json:"disk_full_at,omitempty"`
	// Their alerts are open
	DiskSoon        bool `json:"disk_soon"`
	ConnectionsHigh bool `json:"connections_high"`
}

// MonitorSummary asks nothing of the node.
func (m *Manager) MonitorSummary(d *database.ManagedDatabase) (*MonitorSummary, error) {
	limits, err := m.db.ManagedAlertLimits(d.ID)
	if err != nil {
		return nil, err
	}
	sum := &MonitorSummary{Alerts: limits}
	m.monitor.mu.Lock()
	defer m.monitor.mu.Unlock()
	s := m.monitor.seen[d.ID]
	if s == nil || s.last == nil {
		return sum, nil
	}
	at := s.at.UTC()
	sum.MeasuredAt, sum.DiskFree, sum.DiskTotal = &at, s.last.Disk.Free, s.last.Disk.Total
	sum.DiskGrows, sum.Grows, sum.DiskSoon, sum.ConnectionsHigh = s.diskGrows, s.grows, s.diskSoon, s.connectionsHigh
	if days, ok := s.fullIn(); ok {
		full := at.Add(time.Duration(days * 24 * float64(time.Hour)))
		sum.DiskFullAt = &full
	}
	return sum, nil
}

// Monitoring is how a database was over some days.
type Monitoring struct {
	*MonitorSummary
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
	// Bytes, at the end of each part of the time
	Size []database.Point `json:"size"`
	// The most in each part of it
	Connections []database.Point `json:"connections"`
	Lag         []ReplicaLag     `json:"lag"`
	// Those that took the most time together, in whole hours, on the primary
	Queries []SlowQuery `json:"queries"`
}

// ReplicaLag is by how many seconds a replica was behind, at most in each
// part of the time.
type ReplicaLag struct {
	Number int              `json:"number"`
	Node   string           `json:"node"`
	Points []database.Point `json:"points"`
}

// SlowQuery is what a query took.
type SlowQuery struct {
	database.QueryTime
	// Of what all queries took, in percent
	Share float64 `json:"share"`
}

// MonitorDays are the times there are charts of.
var MonitorDays = []int{1, 7, 30}

// Monitoring returns what was measured over the last days: 1, 7 or 30. It asks
// nothing of the node.
func (m *Manager) Monitoring(d *database.ManagedDatabase, days int, now time.Time) (*Monitoring, error) {
	if !slices.Contains(MonitorDays, days) {
		return nil, invalid("days is 1, 7 or 30")
	}
	sum, err := m.MonitorSummary(d)
	if err != nil {
		return nil, err
	}
	over := time.Duration(days) * 24 * time.Hour
	r := &Monitoring{MonitorSummary: sum, From: now.Add(-over).UTC(), To: now.UTC(), Lag: []ReplicaLag{}, Queries: []SlowQuery{}}
	metrics := []string{database.MetricManagedSize, database.MetricManagedConnections}
	for _, i := range d.Replicas() {
		metrics = append(metrics, database.MetricManagedLag(i.Number))
	}
	series, err := m.db.Series(database.ManagedSubject(d.ID), r.From, metrics...)
	if err != nil {
		return nil, err
	}
	step := over / chartPoints
	r.Size = thin(series[database.MetricManagedSize], step, false)
	r.Connections = thin(series[database.MetricManagedConnections], step, true)
	for _, i := range d.Replicas() {
		r.Lag = append(r.Lag, ReplicaLag{i.Number, i.Server, thin(series[database.MetricManagedLag(i.Number)], step, true)})
	}
	queries, all, err := m.db.SlowManagedQueries(d.ID, r.From, shownQueries)
	if err != nil {
		return nil, err
	}
	for _, q := range queries {
		r.Queries = append(r.Queries, SlowQuery{q, q.MS * 100 / max(all, q.MS)})
	}
	return r, nil
}

// thin leaves one point for each step: the highest, or else the last.
func thin(points []database.Point, step time.Duration, highest bool) []database.Point {
	out := []database.Point{}
	for _, p := range points {
		last := len(out) - 1
		if last < 0 || !p.At.Truncate(step).Equal(out[last].At.Truncate(step)) {
			out = append(out, p)
			continue
		}
		if highest {
			p.Value = max(p.Value, out[last].Value)
		}
		out[last] = p
	}
	return out
}

// AlertLimitsRequest changes when to alert; what is left out, or 0, stays.
type AlertLimitsRequest struct {
	DiskDays           int `json:"disk_days,omitempty"`
	LagMinutes         int `json:"lag_minutes,omitempty"`
	ConnectionsPercent int `json:"connections_percent,omitempty"`
}

// SetAlertLimits changes when a database's measurements become alerts. The
// next look goes by them.
func (m *Manager) SetAlertLimits(d *database.ManagedDatabase, req AlertLimitsRequest) error {
	l, err := m.db.ManagedAlertLimits(d.ID)
	if err != nil {
		return err
	}
	for _, x := range []struct {
		to          *int
		v           int
		least, most int
		what        string
	}{
		{&l.DiskDays, req.DiskDays, 1, 90, "disk_days"},
		{&l.LagMinutes, req.LagMinutes, 1, 1440, "lag_minutes"},
		{&l.ConnectionsPercent, req.ConnectionsPercent, 10, 100, "connections_percent"},
	} {
		if x.v == 0 {
			continue
		}
		if x.v < x.least || x.v > x.most {
			return invalid("%s can be from %d to %d", x.what, x.least, x.most)
		}
		*x.to = x.v
	}
	return m.db.SetManagedAlertLimits(d.ID, l)
}
