package managed

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/docker/docker/client"
	"github.com/docker/docker/errdefs"
)

// The engine's own settings, and the memory and CPUs, whose preset they
// differ from (docs/roadmap/managed-databases.md#settings).

const (
	// After a restart for new settings it has this long to answer, before
	// the old ones go back
	configurePatience = 5 * time.Minute
	maxSettings       = 100
)

// Setting is one of the engine's own that may be changed.
type Setting struct {
	Name string `json:"name"`
	// bool, integer, real, enum or string
	Type  string `json:"type"`
	About string `json:"about"`
	// What it is unless someone changes it, by the database's memory
	Preset  string   `json:"preset"`
	Options []string `json:"options,omitempty"`
	// Changing it restarts the database
	Restart bool `json:"restart,omitempty"`
}

// SettingCheck is what the engine says of a new value.
type SettingCheck struct {
	Setting
	// Nil for back to the preset
	Value *string
	// As the engine reads it, in its own unit, and as bytes if it's a size
	Raw   string
	Bytes int64
	// Why it can't be
	Problem string
	// It can't be changed at all
	Closed bool
}

// ChangedSetting is a setting that differs from the preset.
type ChangedSetting struct {
	Setting
	Value string `json:"value"`
}

// CurrentSettings are what a database runs with.
type CurrentSettings struct {
	MemoryMB int     `json:"memory_mb"`
	CPUs     float64 `json:"cpus"`
	// Those that someone changed
	Changed []ChangedSetting `json:"changed"`
	// Every one that may be changed
	Available []Setting `json:"available,omitempty"`
}

// Settings asks a database for its settings: those that were changed, and
// with all every one that can be.
func (m *Manager) Settings(ctx context.Context, d *database.ManagedDatabase, all bool) (*CurrentSettings, error) {
	s := &CurrentSettings{MemoryMB: d.MemoryMB, CPUs: d.CPUs, Changed: []ChangedSetting{}}
	about := map[string]Setting{}
	if all || len(d.Settings) > 0 {
		err := m.inside(ctx, d, false, func(n *node, t target) error {
			list, err := m.driver.Settings(ctx, n, t.spec, t.in)
			for _, x := range list {
				about[x.Name] = x
			}
			if all {
				s.Available = list
			}
			return err
		})
		// Which ones were changed is known without it
		if err != nil && (all || !errors.Is(err, database.ErrDatabaseState)) {
			return nil, err
		}
	}
	for _, name := range slices.Sorted(maps.Keys(d.Settings)) {
		x := about[name]
		x.Name = name
		s.Changed = append(s.Changed, ChangedSetting{x, d.Settings[name]})
	}
	return s, nil
}

// ConfigureRequest is what someone wants changed; what is left out stays.
type ConfigureRequest struct {
	MemoryMB int `json:"memory_mb"`
	// 0 for no limit
	CPUs *float64 `json:"cpus"`
	// By name; null puts one back to the preset
	Settings map[string]*string `json:"settings"`
}

// ConfigurePlan is what a change of settings would do.
type ConfigurePlan struct {
	Checks []deploy.Check `json:"checks"`
	// The settings that change, by name
	Changed []string `json:"changed"`
	Restart bool     `json:"restart"`
	config  database.ManagedConfig
}

func (p *ConfigurePlan) add(id, status, title, detail string) {
	p.Checks = append(p.Checks, deploy.Check{ID: id, Status: status, Title: title, Detail: detail})
}

// PlanConfigure checks new settings against the running database and its
// node. Whether it starts with them is only tried when they're applied.
func (m *Manager) PlanConfigure(ctx context.Context, d *database.ManagedDatabase, req ConfigureRequest) (*ConfigurePlan, error) {
	p := &ConfigurePlan{Checks: []deploy.Check{}, Changed: []string{}, config: d.Config()}
	p.config.Settings = maps.Clone(d.Settings)
	if req.MemoryMB != 0 {
		p.config.MemoryMB = req.MemoryMB
	}
	if req.CPUs != nil {
		p.config.CPUs = *req.CPUs
	}
	if err := checkSize(p.config.MemoryMB, p.config.CPUs); err != nil {
		return nil, &InvalidError{err}
	}
	if len(req.Settings) > maxSettings {
		return nil, &InvalidError{fmt.Errorf("change %d settings at once at most", maxSettings)}
	}
	resized := p.config.MemoryMB != d.MemoryMB || p.config.CPUs != d.CPUs
	ask := map[string]*string{}
	for name, value := range req.Settings {
		name = strings.ToLower(strings.TrimSpace(name))
		if value != nil {
			v := strings.TrimSpace(*value)
			value = &v
		}
		was, changed := d.Settings[name]
		if value == nil && !changed || value != nil && changed && *value == was {
			continue
		}
		if value == nil {
			delete(p.config.Settings, name)
		} else {
			p.config.Settings[name] = *value
		}
		ask[name] = value
		p.Changed = append(p.Changed, name)
	}
	slices.Sort(p.Changed)
	if _, ok := p.config.Settings["shared_buffers"]; ok && resized && ask["shared_buffers"] == nil {
		// Whether it still fits
		v := p.config.Settings["shared_buffers"]
		ask["shared_buffers"] = &v
	}
	if len(ask) == 0 && !resized {
		p.add("nothing", deploy.CheckInfo, "Nothing changed yet", "")
		return p, nil
	}

	err := m.inside(ctx, d, true, func(n *node, t target) error {
		t.spec.MemoryMB = p.config.MemoryMB
		checked, err := m.driver.CheckSettings(ctx, n, t.spec, t.in, ask)
		if err != nil {
			return err
		}
		p.settings(checked, d.Settings)
		if !resized {
			return nil
		}
		return m.sizeChecks(ctx, p, d)
	})
	if err != nil {
		return nil, err
	}
	switch {
	case resized:
		p.Restart = true
		p.add("restart", deploy.CheckWarning, "It restarts", "Apps can't connect for a few seconds. It's tried on an empty server first, and if PostgreSQL then doesn't start, it goes back to what it had.")
	case !p.Restart && !p.Failed():
		p.add("restart", deploy.CheckOK, "Applied without a restart", "")
	}
	return p, nil
}

// Failed says whether a check did.
func (p *ConfigurePlan) Failed() bool {
	return slices.ContainsFunc(p.Checks, func(c deploy.Check) bool { return c.Status == deploy.CheckFailed })
}

func (p *ConfigurePlan) settings(checked []SettingCheck, before map[string]string) {
	fine, restart := []string{}, []string{}
	for _, c := range checked {
		switch {
		case c.Closed:
			p.add("setting:"+c.Name, deploy.CheckFailed, c.Problem, "Snapshots, replicas or the server's safety depend on it.")
			continue
		case c.Problem != "":
			p.add("setting:"+c.Name, deploy.CheckFailed, strings.ToUpper(c.Problem[:1])+c.Problem[1:], "")
			continue
		}
		if c.Name == "shared_buffers" && c.Bytes > 0 {
			limit := int64(p.config.MemoryMB) << 20
			title := fmt.Sprintf("shared_buffers = %s is %d%% of its %s of memory", *c.Value, c.Bytes*100/limit, formatMB(int64(p.config.MemoryMB)))
			switch {
			case c.Bytes > limit/4*3:
				p.add("setting:shared_buffers", deploy.CheckFailed, title, "Queries need some too, and the server is killed when it runs out. A quarter is usual.")
				continue
			case c.Bytes > limit/5*2:
				p.add("setting:shared_buffers", deploy.CheckWarning, title, "A quarter is usual: queries need some too, and the server is killed when it runs out.")
			}
		}
		if !slices.Contains(p.Changed, c.Name) {
			continue
		}
		line := c.Name + " = "
		if c.Value == nil {
			line += c.Preset + " again"
		} else {
			line += *c.Value
			if was, ok := before[c.Name]; ok {
				line += " (was " + was + ")"
			} else {
				line += " (was " + c.Preset + ")"
			}
		}
		fine = append(fine, line)
		if c.Restart {
			restart = append(restart, c.Name)
		}
	}
	if len(fine) > 0 {
		p.add("settings", deploy.CheckOK, "Changes "+strings.Join(fine, ", "), "")
	}
	if len(restart) > 0 {
		needs := " needs a restart"
		if len(restart) > 1 {
			needs = " need a restart"
		}
		p.Restart = true
		p.add("restart", deploy.CheckWarning, strings.Join(restart, ", ")+needs,
			"Apps can't connect for a few seconds. It's tried on an empty server first, and if PostgreSQL then doesn't start, the old settings come back.")
	}
}

func (m *Manager) sizeChecks(ctx context.Context, p *ConfigurePlan, d *database.ManagedDatabase) error {
	server, err := m.db.GetServerByName(d.Primary().Server)
	if err != nil {
		return err
	}
	if server == nil {
		return errNodeRemoved
	}
	usage, err := deploy.MeasureServer(ctx, server)
	if err != nil {
		return err
	}
	if p.config.CPUs > float64(usage.CPUs) {
		p.add("cpus", deploy.CheckFailed, fmt.Sprintf("%s has %d CPUs, fewer than the %g asked for", server.Name, usage.CPUs, p.config.CPUs), "")
	}
	if more := p.config.MemoryMB - d.MemoryMB; more > 0 {
		c := memoryCheck(usage, more)
		c.Title = strings.Replace(c.Title, " needed", " more needed", 1)
		p.Checks = append(p.Checks, c)
	}
	return nil
}

// checkSize says why a database can't have a size, on any node.
func checkSize(memoryMB int, cpus float64) error {
	if memoryMB < MinMemoryMB || memoryMB > maxMemoryMB {
		return fmt.Errorf("give it between %d and %d MB of memory", MinMemoryMB, maxMemoryMB)
	}
	// Docker takes no less than a hundredth
	if cpus != 0 && !(cpus >= 0.01 && cpus <= 1024) {
		return errors.New("give it at least 0.01 CPUs, or 0 for no limit")
	}
	return nil
}

// Configure changes a database's settings, memory or CPUs, in the
// background. The operation is nil when nothing changes.
func (m *Manager) Configure(ctx context.Context, d *database.ManagedDatabase, req ConfigureRequest, by string) (*database.ManagedDatabase, *database.ManagedOperation, error) {
	p, err := m.PlanConfigure(ctx, d, req)
	if err != nil {
		return nil, nil, err
	}
	if p.Failed() {
		return nil, nil, &PreflightError{p.Checks}
	}
	if len(p.Changed) == 0 && p.config.MemoryMB == d.MemoryMB && p.config.CPUs == d.CPUs {
		return d, nil, nil
	}
	return m.begin(d, database.OperationConfigure, database.ManagedRunning,
		database.OperationParams{Config: &p.config, Changed: p.Changed, Restart: p.Restart}, by, database.ManagedRunning)
}

// Restart stops a database and starts it again.
func (m *Manager) Restart(d *database.ManagedDatabase, by string) (*database.ManagedDatabase, *database.ManagedOperation, error) {
	return m.begin(d, database.OperationRestart, database.ManagedStarting, database.OperationParams{}, by, database.ManagedRunning)
}

// use has the job work with another config than the database's.
func (j *job) use(c *database.ManagedConfig) {
	j.spec.MemoryMB, j.spec.CPUs, j.spec.Settings = c.MemoryMB, c.CPUs, c.Settings
	j.patience = configurePatience
}

// try starts an empty cluster with the new config, beside the database.
func (j *job) try(ctx context.Context) error {
	j.logf("Trying the new settings on an empty server")
	ctx, cancel := context.WithTimeout(ctx, configurePatience)
	defer cancel()
	if err := j.m.driver.TrySettings(ctx, j.n, j.spec, j.in); err != nil {
		return fmt.Errorf("PostgreSQL doesn't start with them, so nothing was changed: %w", err)
	}
	return nil
}

func (j *job) writeConfig(ctx context.Context) error {
	if err := j.n.WriteFiles(ctx, j.in.Config, j.m.driver.Files(j.spec, j.in)); err != nil {
		return fmt.Errorf("writing its config: %w", err)
	}
	return nil
}

// reconfigure stops the database and gives it the config; ready starts it.
func (j *job) reconfigure(ctx context.Context) error {
	if err := j.findPublished(ctx); err != nil {
		return err
	}
	if j.op.Status != database.OperationUndoing {
		j.logf("Restarting it with the new settings: it's away for a few seconds")
	}
	if err := j.stop(ctx); err != nil {
		return err
	}
	if err := j.writeConfig(ctx); err != nil {
		return err
	}
	// Its memory and CPUs are the container's; else that stays, with its logs
	c, err := j.n.container(ctx, j.target)
	if err != nil {
		return err
	}
	if c != nil && (c.HostConfig == nil || c.HostConfig.Memory != int64(j.spec.MemoryMB)<<20 || c.HostConfig.NanoCPUs != int64(j.spec.CPUs*1e9)) {
		if err := j.n.removeContainer(ctx, j.target); err != nil {
			return err
		}
	}
	return j.container(ctx)
}

// reload gives a running database the config.
func (j *job) reload(ctx context.Context) error {
	values := map[string]*string{}
	for _, name := range j.op.Params.Changed {
		values[name] = nil
		if v, ok := j.spec.Settings[name]; ok {
			values[name] = &v
		}
	}
	checked, err := j.m.driver.CheckSettings(ctx, j.n, j.spec, j.in, values)
	if err != nil {
		return err
	}
	if err := j.writeConfig(ctx); err != nil {
		return err
	}
	j.logf("Applying %s without a restart", strings.Join(j.op.Params.Changed, ", "))
	if err := j.m.driver.Reload(ctx, j.n, j.in, checked); err != nil {
		return err
	}
	_, err = j.m.driver.Health(ctx, j.n, j.in)
	return err
}

// undoInPlace puts back what a database had: its settings or its image.
// While its node is away that waits; anything else that fails ends it, with
// the state that is found, as someone has to look.
func (j *job) undoInPlace(what, isBack string, patience time.Duration, putBack func(context.Context) error) error {
	d, err := j.m.db.GetManagedDatabaseByID(j.db.ID)
	if err != nil || d == nil {
		return err
	}
	j.target = targetOf(d, d.Primary())
	j.patience = patience
	ctx, cancel := context.WithTimeout(context.Background(), patience+2*configurePatience)
	defer cancel()
	message := j.op.Message
	n, err := j.m.node(j.inst.Server)
	if err != nil && !errors.Is(err, errNodeRemoved) {
		return err
	}
	if err == nil {
		defer n.Close()
		j.n = n
		if _, err := n.cli.Ping(ctx); err != nil {
			return fmt.Errorf("putting back %s of %s: %w", what, j.db.Name, err)
		}
		if err = putBack(ctx); err != nil && (errdefs.IsUnavailable(err) || client.IsErrConnectionFailed(err)) {
			return err
		}
	}
	if err != nil {
		j.logf("Putting back %s failed: %v", what, err)
		message += fmt.Sprintf(". Putting back %s failed too: %v", what, err)
	} else {
		back := strings.ToUpper(what[:1]) + what[1:] + " " + isBack
		j.logf("%s", back)
		message += ". " + back
	}
	return j.m.db.FinishManagedOperation(j.op, database.OperationFailed, message, j.found())
}

func (j *job) putBack(ctx context.Context) error {
	if err := j.n.removeHelpers(ctx, j.db.Stanza); err != nil {
		return err
	}
	if !j.op.Params.Restart {
		if err := j.writeConfig(ctx); err != nil {
			return err
		}
		return j.m.driver.Reload(ctx, j.n, j.in, nil)
	}
	if err := j.reconfigure(ctx); err != nil {
		return err
	}
	return j.ready(ctx)
}
