package gateway

// Staged rollouts of official virtual patches (docs/firewall.md, "Staged
// rollout"): a patch a fetched set brings, which this install didn't have,
// only logs for PatchRollout, then follows each route's mode. Docktrine
// promotes it by itself (PromotePatches, every few minutes) unless the
// admin holds it. Patches the image came with run as they always did.
//
// The gateway keeps them in detect from the docktrine_patches app's
// detect list; an image too old for it runs them as the routes say at once.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/Zeptile/docktrine/lb/patches"
)

// PatchRollout is how long a new official patch only logs.
const PatchRollout = 72 * time.Hour

// renderedStagedPatches are the patches of set (nil: the image's) still in
// their rollout, when the gateway's image can keep them in detect.
func (m *Manager) renderedStagedPatches(set *patches.Set) ([]string, error) {
	if !m.stagedPatches {
		return nil, nil
	}
	list, err := m.db.ListPatchRollouts()
	if err != nil {
		return nil, err
	}
	if set == nil {
		set = patches.Bundled()
	}
	var out []string
	for _, r := range list {
		if r.Detect() && slices.ContainsFunc(set.Patches, func(p patches.SetPatch) bool { return p.ID == r.ID }) {
			out = append(out, r.ID)
		}
	}
	return out, nil
}

// PatchRollouts are the official patches' rollouts on this install, by ID.
func (m *Manager) PatchRollouts() (map[string]database.PatchRollout, error) {
	list, err := m.db.ListPatchRollouts()
	if err != nil {
		return nil, err
	}
	out := make(map[string]database.PatchRollout, len(list))
	for _, r := range list {
		out[r.ID] = r
	}
	return out, nil
}

// PromotePatches records the rollouts that are over at now and not held,
// audits each and pushes the change once.
func (m *Manager) PromotePatches(ctx context.Context, now time.Time) error {
	list, err := m.db.ListPatchRollouts()
	if err != nil {
		return err
	}
	var due []string
	for _, r := range list {
		if r.PromotedAt != nil || r.Held || now.Before(r.DetectUntil) {
			continue
		}
		t := now.UTC()
		r.PromotedAt = &t
		if err := m.db.SavePatchRollout(&r); err != nil {
			return err
		}
		due = append(due, r.ID)
		m.auditRollout("firewall.patch.promote", r)
	}
	if len(due) > 0 {
		logger.Info("Virtual patches: out of detect: " + strings.Join(due, ", "))
		m.Push(CauseLocalPatch + ":" + strings.Join(due, ","))
	}
	return nil
}

func (m *Manager) auditRollout(action string, r database.PatchRollout) {
	e := &database.AuditEvent{Actor: "docktrine", Via: "system", Action: action,
		Target: "patch:" + r.ID, Outcome: database.AuditOK,
		Detail: map[string]any{"detect_until": r.DetectUntil, "set": r.Version}}
	if err := m.db.RecordAudit(e); err != nil {
		logger.Warn("Virtual patches: audit: " + err.Error())
	}
}

// PatchHold is what holding or releasing a patch did.
type PatchHold struct {
	Rollout database.PatchRollout `json:"rollout"`
	// The patch now follows each route's mode: a config change
	Promoted bool `json:"promoted"`
	// The gateway runs the change; false while it's pending
	Loaded bool `json:"loaded"`
}

// ErrNoRollout is a patch that isn't in a staged rollout here.
var ErrNoRollout = errors.New("not in a staged rollout on this install: it came with the gateway's image, or isn't a published patch. Turn it off on a route with patches_off")

// HoldPatch keeps an official patch in detect past its rollout (hold), or
// lets it go on (release): past its rollout, it's promoted at once, as a
// config change. A patch already promoted can't be held: patches_off turns
// it off where it gets in the way.
func (m *Manager) HoldPatch(ctx context.Context, id string, hold bool, actor string) (*PatchHold, error) {
	r, err := m.db.GetPatchRollout(id)
	if err != nil {
		return nil, err
	}
	if r == nil {
		return nil, fmt.Errorf("%s: %w", id, ErrNoRollout)
	}
	out, before := &PatchHold{}, *r
	switch {
	case hold && r.PromotedAt != nil:
		return nil, fmt.Errorf("%s already follows each route's mode (since %s): turn it off on a route with patches_off", id, r.PromotedAt.Format(time.RFC3339))
	case hold && !r.Held:
		t := time.Now().UTC().Truncate(time.Second)
		r.Held, r.HeldBy, r.HeldAt = true, actor, &t
	case !hold && r.Held:
		r.Held, r.HeldBy, r.HeldAt = false, "", nil
		if r.PromotedAt == nil && !time.Now().Before(r.DetectUntil) {
			t := time.Now().UTC()
			r.PromotedAt, out.Promoted = &t, true
		}
	}
	if err := m.db.SavePatchRollout(r); err != nil {
		return nil, err
	}
	out.Rollout = *r
	if !out.Promoted {
		// Still in detect: the config doesn't change
		return out, nil
	}
	cause := CauseLocalPatch + ":" + id
	loaded, err := m.Apply(ctx, cause)
	var refused *lb.AdminError
	switch {
	case errors.As(err, &refused):
		if uerr := m.db.SavePatchRollout(&before); uerr != nil {
			logger.Warn(fmt.Sprintf("Load balancer: putting back %s: %v", cause, uerr))
		} else {
			m.Push(cause)
		}
		return nil, fmt.Errorf("the load balancer refused the change, so nothing changed: %s", refused.Message)
	case err != nil:
		logger.Warn(fmt.Sprintf("Load balancer: %s is pending: %v", cause, err))
	}
	out.Loaded = loaded
	return out, nil
}
