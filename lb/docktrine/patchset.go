package docktrine

import (
	"errors"
	"fmt"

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
type PatchSetApp struct {
	Version string          `json:"version"`
	Patches []PatchSetEntry `json:"patches"`

	set *patchSet
}

// PatchSetEntry is one patch of the set, with its rules.
type PatchSetEntry struct {
	ID    string   `json:"id"`
	CVEs  []string `json:"cves"`
	Title string   `json:"title"`
	Rules string   `json:"rules"`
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
	if a.Version == "" || a.Version == bundledVersion {
		return fmt.Errorf("%s: version is required", PatchSetAppID)
	}
	if len(a.Patches) == 0 {
		return fmt.Errorf("%s: no patches", PatchSetAppID)
	}
	list := make([]*Patch, len(a.Patches))
	for i, e := range a.Patches {
		p := &Patch{ID: e.ID, CVEs: e.CVEs, Title: e.Title, rules: e.Rules}
		if err := p.check(); err != nil {
			return fmt.Errorf("%s %s: patch %s: %w", PatchSetAppID, a.Version, e.ID, err)
		}
		if i > 0 && list[i-1].ID >= p.ID {
			return fmt.Errorf("%s %s: patch %s: in order, each once", PatchSetAppID, a.Version, e.ID)
		}
		list[i] = p
	}
	set, err := newPatchSet(a.Version, list)
	if err != nil {
		return fmt.Errorf("%s %s: %w", PatchSetAppID, a.Version, err)
	}
	a.set = set
	return nil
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
