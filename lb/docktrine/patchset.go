package docktrine

import (
	"errors"
	"fmt"
	"slices"

	"github.com/caddyserver/caddy/v2"
)

func init() {
	caddy.RegisterModule(PatchSetApp{})
}

// PatchSetApp is a virtual patch set Docktrine pushes in the config, newer
// than the image's: every WAF in the config runs it instead of the bundled
// set. Docktrine checked its signature before pushing it.
//
//	"apps": {"docktrine_patches": {"version": "2026-12-19",
//	  "patches": [{"id": "VP-0001", "cves": ["CVE-2025-29927"],
//	               "title": "...", "rules": "SecRule ..."}]}}
//
// A set the handler refuses (a bad rule, an ID out of range) fails the
// whole load: Caddy keeps the config it ran.
//
// local are the install's own patches (LP-0001), added after the set's;
// detect keeps one logging only. With no version and no patches, they're
// added to the image's set.
//
// detect names the set's (or the image's) patches still in their staged
// rollout: logged, never refused, like a local patch in detect. An ID the
// set doesn't have is ignored.
type PatchSetApp struct {
	Version string          `json:"version,omitempty"`
	Patches []PatchSetEntry `json:"patches,omitempty"`
	Local   []PatchSetEntry `json:"local,omitempty"`
	Detect  []string        `json:"detect,omitempty"`

	set *patchSet
}

// PatchSetEntry is one patch of the set, with its rules.
type PatchSetEntry struct {
	ID    string   `json:"id"`
	CVEs  []string `json:"cves"`
	Title string   `json:"title"`
	Rules string   `json:"rules"`
	// Local patches only: logged, never refused
	Detect bool `json:"detect,omitempty"`
}

// PatchSetAppID is the app's name in the config.
const PatchSetAppID = "docktrine_patches"

// CaddyModule returns the module's information.
func (PatchSetApp) CaddyModule() caddy.ModuleInfo {
	return caddy.ModuleInfo{
		ID:  PatchSetAppID,
		New: func() caddy.Module { return new(PatchSetApp) },
	}
}

// Provision checks the set as the bundled one is checked.
func (a *PatchSetApp) Provision(caddy.Context) error {
	var list []*Patch
	version := a.Version
	if a.Version == "" && len(a.Patches) == 0 {
		if len(a.Local) == 0 && len(a.Detect) == 0 {
			return fmt.Errorf("%s: no patches", PatchSetAppID)
		}
		base, err := patches()
		if err != nil {
			return fmt.Errorf("%s: the image's patches: %w", PatchSetAppID, err)
		}
		version, list = base.version, slices.Clone(base.list)
	} else {
		if a.Version == "" || a.Version == bundledVersion {
			return fmt.Errorf("%s: version is required", PatchSetAppID)
		}
		if len(a.Patches) == 0 {
			return fmt.Errorf("%s: no patches", PatchSetAppID)
		}
		for i, e := range a.Patches {
			if !patchID.MatchString(e.ID) || e.Detect {
				return fmt.Errorf("%s %s: patch %s: a set's patches are VP-<4 digits>, never detect", PatchSetAppID, a.Version, e.ID)
			}
			p, err := entryPatch(e, i, a.Patches)
			if err != nil {
				return fmt.Errorf("%s %s: %w", PatchSetAppID, a.Version, err)
			}
			list = append(list, p)
		}
	}
	for _, id := range a.Detect {
		if !patchID.MatchString(id) {
			return fmt.Errorf("%s: detect: %q isn't VP-<4 digits>", PatchSetAppID, id)
		}
	}
	for i, p := range list {
		if slices.Contains(a.Detect, p.ID) {
			// The image's patches are shared by every config: a copy
			c := *p
			c.detect = true
			list[i] = &c
		}
	}
	for i, e := range a.Local {
		if !localID.MatchString(e.ID) {
			return fmt.Errorf("%s: local patch %s: its ID is LP-<4 digits>", PatchSetAppID, e.ID)
		}
		p, err := entryPatch(e, i, a.Local)
		if err != nil {
			return fmt.Errorf("%s: local %w", PatchSetAppID, err)
		}
		list = append(list, p)
	}
	set, err := newPatchSet(version, list)
	if err != nil {
		return fmt.Errorf("%s %s: %w", PatchSetAppID, version, err)
	}
	a.set = set
	return nil
}

// entryPatch checks the ith entry of list, which must be in order.
func entryPatch(e PatchSetEntry, i int, list []PatchSetEntry) (*Patch, error) {
	p := &Patch{ID: e.ID, CVEs: e.CVEs, Title: e.Title, rules: e.Rules, detect: e.Detect}
	if err := p.check(); err != nil {
		return nil, fmt.Errorf("patch %s: %w", e.ID, err)
	}
	if i > 0 && list[i-1].ID >= e.ID {
		return nil, fmt.Errorf("patch %s: in order, each once", e.ID)
	}
	return p, nil
}

// Start implements caddy.App: the WAFs use the set as they're provisioned.
func (*PatchSetApp) Start() error { return nil }

// Stop implements caddy.App.
func (*PatchSetApp) Stop() error { return nil }

// patchesFor is the set a WAF in this config runs: the config's, or the
// image's.
func patchesFor(ctx caddy.Context) (*patchSet, error) {
	app, err := ctx.AppIfConfigured(PatchSetAppID)
	if err != nil {
		// Not configured, or no config at all (tests)
		if errors.Is(err, caddy.ErrNotConfigured) {
			return patches()
		}
		return nil, err
	}
	return app.(*PatchSetApp).set, nil
}

// Interface guards
var (
	_ caddy.App         = (*PatchSetApp)(nil)
	_ caddy.Provisioner = (*PatchSetApp)(nil)
)
