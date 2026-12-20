package gateway

// Local patches (docs/firewall.md, "Local patches"): virtual patches an
// admin adds to this install only, usually written with Claude Code from a
// candidate. Docktrine gives the tools and checks what comes back: a patch
// is tested on the gateway (POST /docktrine/waf/patch-test: its own tests
// and the corpus of ordinary traffic, nothing applied) before it can be
// added, and adding, switching off and removing one is a load balancer
// config change. A new one runs in detect for a set time, then follows each
// route's mode: RunLocalPatchPromotions pushes the change when it's due.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/Zeptile/docktrine/lb/patches"
)

const (
	// How long a new local patch only logs, by default, and the bounds
	DefaultPatchDetect = 72 * time.Hour
	MinPatchDetect     = time.Hour
	MaxPatchDetect     = 30 * 24 * time.Hour
	// How often promotions out of detect are looked for
	patchPromoteEvery = 5 * time.Minute
	patchTestTimeout  = 2 * time.Minute
)

// CauseLocalPatch is the cause of a config version a local patch brought:
// "patch:LP-0001".
const CauseLocalPatch = "patch"

// PatchTestAdmin is the part of lb.AdminClient that tests patches.
type PatchTestAdmin interface {
	PatchTest(ctx context.Context, t lb.PatchTest) (*lb.PatchTestAnswer, error)
}

// ErrPatchTestsUnsupported is a gateway that can't test patches.
var ErrPatchTestsUnsupported = errors.New("the gateway can't test patches: the load balancer is off, unreachable, or its image is older than this Docktrine: update it")

// PatchTestReport is a patch's test, judged.
type PatchTestReport struct {
	Patch  string `json:"patch"`
	Passed bool   `json:"passed"`
	// Requests it must refuse, look-alikes it must pass, and the corpus
	// of ordinary traffic
	Caught TestCount `json:"caught"`
	Pass   TestCount `json:"pass"`
	Corpus TestCount `json:"corpus"`
	// What went wrong, request by request
	Failures []PatchTestFailure `json:"failures"`
	Millis   int64              `json:"duration_ms"`
	TestedAt time.Time          `json:"tested_at"`
}

// TestCount is how many requests of a kind behaved.
type TestCount struct {
	Total int `json:"total"`
	OK    int `json:"ok"`
}

// PatchTestFailure is one request that didn't behave.
type PatchTestFailure struct {
	// caught, pass or corpus
	Kind    string        `json:"kind"`
	Name    string        `json:"name"`
	Problem string        `json:"problem"`
	Status  int           `json:"status,omitempty"`
	Events  []lb.WAFEvent `json:"events,omitempty"`
}

// TestPatch runs f's tests and the corpus through a WAF with f on the
// gateway, and judges them as the harness does (lb/patches/test), in block
// mode. Nothing is applied. f must pass Check first.
func (m *Manager) TestPatch(ctx context.Context, f *patches.File) (*PatchTestReport, error) {
	if err := f.Check(); err != nil {
		return nil, err
	}
	pa, ok := m.admin.(PatchTestAdmin)
	st := m.Live(ctx).State
	if !ok || st == nil || !st.LocalPatches {
		return nil, ErrPatchTestsUnsupported
	}
	corpus := patches.Corpus()
	t := lb.PatchTest{Patch: lb.PatchTestPatch{ID: f.ID, CVEs: f.CVEs, Title: f.Title, Rules: f.Rules},
		Requests: slices.Concat(f.Tests.Caught, f.Tests.Pass, corpus)}
	ctx, cancel := context.WithTimeout(ctx, patchTestTimeout)
	defer cancel()
	a, err := pa.PatchTest(ctx, t)
	if err != nil {
		var refused *lb.AdminError
		if errors.As(err, &refused) {
			return nil, fmt.Errorf("the gateway refused the patch: %s", refused.Message)
		}
		return nil, err
	}
	if len(a.Results) != len(t.Requests) {
		return nil, fmt.Errorf("the gateway answered %d results for %d requests", len(a.Results), len(t.Requests))
	}
	return judgePatchTest(f, a, len(f.Tests.Caught), len(f.Tests.Pass)), nil
}

func judgePatchTest(f *patches.File, a *lb.PatchTestAnswer, caught, pass int) *PatchTestReport {
	r := &PatchTestReport{Patch: f.ID, Failures: []PatchTestFailure{}, Millis: a.Millis, TestedAt: time.Now().UTC()}
	for i, res := range a.Results {
		kind, count := "corpus", &r.Corpus
		switch {
		case i < caught:
			kind, count = "caught", &r.Caught
		case i < caught+pass:
			kind, count = "pass", &r.Pass
		}
		count.Total++
		problem := ""
		switch {
		case res.Error != "":
			problem = "the request can't be parsed as Go's HTTP server reads it, so it can't be a test: " + res.Error
		case kind == "caught" && len(res.Events) == 0:
			problem = "not caught: no rule of the patch matched"
		case kind == "caught" && (res.Passed || res.Status != 403):
			problem = fmt.Sprintf("matched, but not refused with 403 (status %d): its rules need deny,status:403", res.Status)
		case kind != "caught" && len(res.Events) > 0:
			e := res.Events[0]
			problem = fmt.Sprintf("caught by rule %d (%s = %q): a patch must let it through", e.RuleID, e.Variable, e.Value)
		}
		if problem == "" {
			count.OK++
			continue
		}
		r.Failures = append(r.Failures, PatchTestFailure{Kind: kind, Name: res.Name, Problem: problem, Status: res.Status, Events: res.Events})
	}
	r.Passed = len(r.Failures) == 0
	return r
}

// LocalPatchPlan is what adding, switching or removing a local patch
// changes, before (dry run) or after it's applied.
type LocalPatchPlan struct {
	// add, enable, disable, remove or none
	Action string        `json:"action"`
	Patch  patches.Patch `json:"patch"`
	// Until when it only logs; after, it follows each route's mode
	DetectUntil time.Time `json:"detect_until"`
	// The HTTP routes that run it once the change is applied (firewall on,
	// not in patches_off), with their mode
	Routes []PlanRoute `json:"routes"`
	// The test it passed (or failed) before an add
	Test   *PatchTestReport `json:"test,omitempty"`
	DryRun bool             `json:"dry_run"`
	// The gateway runs the change; false while it's pending
	Loaded  bool   `json:"loaded"`
	Warning string `json:"warning,omitempty"`
}

// PlanRoute is a route that runs a patch.
type PlanRoute struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Mode string `json:"mode"`
}

// ErrPatchTestFailed is an add refused because its test failed; the plan
// has the test.
var ErrPatchTestFailed = errors.New("the patch's test failed, so it wasn't added: fix it and test again")

// AddLocalPatch tests f, then adds it to this install, in detect for
// detectFor (0: DefaultPatchDetect). A dry run only tests it and says what
// would change.
func (m *Manager) AddLocalPatch(ctx context.Context, f *patches.File, detectFor time.Duration, actor string, dryRun bool) (*LocalPatchPlan, error) {
	if !patches.IsLocal(f.ID) {
		return nil, patches.ErrNotLocal
	}
	if detectFor == 0 {
		detectFor = DefaultPatchDetect
	}
	if detectFor < MinPatchDetect || detectFor > MaxPatchDetect {
		return nil, fmt.Errorf("a new patch is in detect for %s to %s, not %s", MinPatchDetect, MaxPatchDetect, detectFor)
	}
	if err := f.Check(); err != nil {
		return nil, err
	}
	if prev, err := m.db.GetLocalPatch(f.ID); err != nil {
		return nil, err
	} else if prev != nil {
		next, _ := m.NextLocalPatchID()
		return nil, fmt.Errorf("%s is already a local patch: use %s (its rules are %s), or remove %s first", f.ID, next, ruleRangeOf(next), f.ID)
	}
	report, err := m.TestPatch(ctx, f)
	if err != nil {
		return nil, err
	}
	p := &database.LocalPatch{ID: f.ID, File: *f, Enabled: true, DetectUntil: time.Now().UTC().Add(detectFor).Truncate(time.Second), AddedBy: actor}
	plan := &LocalPatchPlan{Action: "add", Patch: f.SetPatch().Patch, DetectUntil: p.DetectUntil, Test: report, DryRun: dryRun}
	if !report.Passed {
		return plan, ErrPatchTestFailed
	}
	if err := m.planRoutes(plan, f.ID); err != nil {
		return nil, err
	}
	if dryRun {
		return plan, nil
	}
	p.Test, _ = json.Marshal(report)
	if err := m.db.SaveLocalPatch(p); err != nil {
		return nil, err
	}
	undo := func() error { _, err := m.db.DeleteLocalPatch(f.ID); return err }
	return plan, m.applyLocalPatch(ctx, plan, f.ID, undo)
}

// SetLocalPatch switches a local patch on or off.
func (m *Manager) SetLocalPatch(ctx context.Context, id string, enabled, dryRun bool) (*LocalPatchPlan, error) {
	p, err := m.db.GetLocalPatch(id)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, fmt.Errorf("no local patch %s", id)
	}
	plan := &LocalPatchPlan{Action: "disable", Patch: p.File.SetPatch().Patch, DetectUntil: p.DetectUntil, DryRun: dryRun, Routes: []PlanRoute{}}
	if enabled {
		plan.Action = "enable"
		if err := m.planRoutes(plan, id); err != nil {
			return nil, err
		}
	}
	if p.Enabled == enabled {
		plan.Action = "none"
	}
	if dryRun || plan.Action == "none" {
		return plan, nil
	}
	before := *p
	p.Enabled = enabled
	if err := m.db.SaveLocalPatch(p); err != nil {
		return nil, err
	}
	return plan, m.applyLocalPatch(ctx, plan, id, func() error { return m.db.SaveLocalPatch(&before) })
}

// RemoveLocalPatch removes a local patch. Routes' patches_off may still
// name it: an ID the gateway doesn't have is ignored.
func (m *Manager) RemoveLocalPatch(ctx context.Context, id string, dryRun bool) (*LocalPatchPlan, error) {
	p, err := m.db.GetLocalPatch(id)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, fmt.Errorf("no local patch %s", id)
	}
	plan := &LocalPatchPlan{Action: "remove", Patch: p.File.SetPatch().Patch, DetectUntil: p.DetectUntil, DryRun: dryRun, Routes: []PlanRoute{}}
	if dryRun {
		return plan, nil
	}
	if _, err := m.db.DeleteLocalPatch(id); err != nil {
		return nil, err
	}
	return plan, m.applyLocalPatch(ctx, plan, id, func() error { return m.db.SaveLocalPatch(p) })
}

// applyLocalPatch loads the change; a config the gateway refuses is put
// back as it was.
func (m *Manager) applyLocalPatch(ctx context.Context, plan *LocalPatchPlan, id string, undo func() error) error {
	cause := CauseLocalPatch + ":" + id
	loaded, err := m.Apply(ctx, cause)
	var refused *lb.AdminError
	switch {
	case errors.As(err, &refused):
		if uerr := undo(); uerr != nil {
			logger.Warn(fmt.Sprintf("Load balancer: putting back %s: %v", cause, uerr))
		} else {
			m.Push(cause)
		}
		return fmt.Errorf("the load balancer refused the change, so nothing changed: %s", refused.Message)
	case err != nil:
		logger.Warn(fmt.Sprintf("Load balancer: %s is pending: %v", cause, err))
	}
	plan.Loaded = loaded
	return nil
}

// planRoutes fills in the routes that run patch id, and warns when none
// will.
func (m *Manager) planRoutes(plan *LocalPatchPlan, id string) error {
	s, err := m.db.GetLBSettings()
	if err != nil {
		return err
	}
	routes, err := m.db.ListLBRoutes()
	if err != nil {
		return err
	}
	plan.Routes = []PlanRoute{}
	for _, r := range routes {
		if r.Kind != lb.KindHTTP || !r.Enabled {
			continue
		}
		f := lb.EffectiveFirewall(r, s.Firewall)
		if f.Mode == "" || f.Mode == lb.FirewallOff || slices.Contains(f.PatchesOff, id) {
			continue
		}
		plan.Routes = append(plan.Routes, PlanRoute{ID: r.ID, Name: r.Name, Mode: f.Mode})
	}
	var warn []string
	if len(plan.Routes) == 0 {
		warn = append(warn, "no route has the firewall on: the patch runs once one does")
	}
	if !s.Active() {
		warn = append(warn, "the load balancer is off: the patch runs once it's on")
	}
	plan.Warning = strings.Join(warn, "; ")
	return nil
}

// NextLocalPatchID is the first LP- number after every local patch's.
func (m *Manager) NextLocalPatchID() (string, error) {
	list, err := m.db.ListLocalPatches()
	if err != nil {
		return "", err
	}
	n := 0
	for _, p := range list {
		if k, err := strconv.Atoi(strings.TrimPrefix(p.ID, "LP-")); err == nil && k > n {
			n = k
		}
	}
	return fmt.Sprintf("LP-%04d", n+1), nil
}

func ruleRangeOf(id string) string {
	lo, hi, ok := patches.RuleRange(id)
	if !ok {
		return "?"
	}
	return fmt.Sprintf("%d to %d", lo, hi)
}

// renderedLocalPatches are the enabled local patches, as the gateway gets
// them, when its image takes them. It records every local patch's
// ID for patches_off (patches.Known).
func (m *Manager) renderedLocalPatches() ([]lb.LocalPatch, error) {
	list, err := m.db.ListLocalPatches()
	if err != nil {
		return nil, err
	}
	ids := make([]string, len(list))
	var out []lb.LocalPatch
	for i, p := range list {
		ids[i] = p.ID
		if p.Enabled {
			out = append(out, lb.LocalPatch{SetPatch: p.File.SetPatch(), Detect: p.Detect()})
		}
	}
	patches.SetLocal(ids)
	if !m.localPatches {
		return nil, nil
	}
	return out, nil
}

// RunLocalPatchPromotions looks every few minutes for local patches whose
// detect time is over, and pushes the config that has them follow each
// route's mode, until ctx is done.
func (m *Manager) RunLocalPatchPromotions(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(patchPromoteEvery):
		}
		if err := m.PromoteLocalPatches(ctx, time.Now()); err != nil {
			logger.Warn("Local patches: " + err.Error())
		}
		if err := m.PromotePatches(ctx, time.Now()); err != nil {
			logger.Warn("Virtual patches: " + err.Error())
		}
	}
}

// PromoteLocalPatches records the local patches whose detect time is over
// at now, audits it and pushes the change once.
func (m *Manager) PromoteLocalPatches(ctx context.Context, now time.Time) error {
	list, err := m.db.ListLocalPatches()
	if err != nil {
		return err
	}
	var due []string
	for _, p := range list {
		if p.PromotedAt != nil || now.Before(p.DetectUntil) {
			continue
		}
		t := now.UTC()
		p.PromotedAt = &t
		if err := m.db.SaveLocalPatch(&p); err != nil {
			return err
		}
		if p.Enabled {
			due = append(due, p.ID)
		}
		e := &database.AuditEvent{Actor: "docktrine", Via: "system", Action: "firewall.patch.promote",
			Target: "patch:" + p.ID, Outcome: database.AuditOK,
			Detail: map[string]any{"detect_until": p.DetectUntil, "enabled": p.Enabled}}
		if err := m.db.RecordAudit(e); err != nil {
			logger.Warn("Local patches: audit: " + err.Error())
		}
	}
	if len(due) > 0 {
		logger.Info("Local patches: out of detect: " + strings.Join(due, ", "))
		m.Push(CauseLocalPatch + ":" + strings.Join(due, ","))
	}
	return nil
}
