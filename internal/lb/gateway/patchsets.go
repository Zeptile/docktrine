package gateway

// Virtual patch updates between releases (docs/releasing.md, "Virtual patch
// sets"): every few hours Docktrine looks for the newest patches-<date>
// release, checks its signature against the keys in the binary, and pushes
// it in the gateway's config like any other change, so it gets the config
// history and rollback. A set the gateway refuses is marked so and dropped
// from the config: Caddy loads a config whole or not at all, so it's never
// half-applied. With no network, nothing changes: the image's set stays.

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/Zeptile/docktrine/internal/version"
	"github.com/Zeptile/docktrine/lb/patches"
)

const (
	// Where the sets are published: GitHub's releases of the repository
	DefaultPatchReleases = "https://api.github.com/repos/Zeptile/docktrine/releases?per_page=100"
	// How often the background loop looks for a newer set
	patchCheckEvery = 6 * time.Hour
	// The first look, after a start: once the gateway has answered
	patchFirstCheck = 2 * time.Minute
	patchTimeout    = time.Minute
	// Bounds on what's downloaded
	maxReleasesBody = 4 << 20
	maxSetBody      = 4 << 20
	maxSigBody      = 1 << 10
)

// CausePatches is the cause of the config version a new set brought:
// "patches:2026-12-19".
const CausePatches = "patches"

// What a check found.
const (
	PatchUpToDate = "up-to-date"
	// Pushed, and the gateway runs it (or will, with its first firewall)
	PatchApplied = "applied"
	// Recorded, but the load balancer is paused, reverted or in safe mode
	PatchWaiting = "waiting"
	PatchRefused = "refused"
	// The load balancer is off, or its image can't take a set
	PatchUnsupported = "unsupported"
	PatchError       = "error"
)

// PatchCheck is the last look for a newer set.
type PatchCheck struct {
	At     time.Time `json:"at"`
	Result string    `json:"result"`
	// The newest published set, when it was found
	Newest string `json:"newest,omitempty"`
	Error  string `json:"error,omitempty"`
}

// patchUpdates is the manager's state for them.
type patchUpdates struct {
	// One check at a time
	run sync.Mutex
	mu  sync.Mutex
	// What the releases API is; "" when updates are off
	source string
	last   *PatchCheck
	// The current set, parsed, by its row
	cachedID  int64
	cachedSet *patches.Set
	// Keys a set may be signed with: patches.TrustedKeys, or a test's
	keys []ed25519.PublicKey
}

func (u *patchUpdates) trusted() []ed25519.PublicKey {
	if u.keys != nil {
		return u.keys
	}
	return patches.TrustedKeys()
}

// PatchReleasesFromEnv is where sets are looked for: DOCKTRINE_PATCH_RELEASES
// (a GitHub releases API URL, for a mirror or tests), or GitHub. With
// DOCKTRINE_PATCH_UPDATES=off, nowhere: the image's set stays.
func PatchReleasesFromEnv() string {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("DOCKTRINE_PATCH_UPDATES"))) {
	case "off", "0", "false":
		return ""
	}
	if u := strings.TrimSpace(os.Getenv("DOCKTRINE_PATCH_RELEASES")); u != "" {
		return u
	}
	return DefaultPatchReleases
}

// SetPatchReleases says where to look for sets; "" turns updates off.
func (m *Manager) SetPatchReleases(url string) {
	m.patchUpdates.mu.Lock()
	defer m.patchUpdates.mu.Unlock()
	m.patchUpdates.source = url
}

// currentPatchSet is the newest applied set, checked again, or nil for the
// image's. It's what Known accepts in patches_off too.
func (m *Manager) currentPatchSet() (*patches.Set, error) {
	row, err := m.db.CurrentPatchSet()
	if err != nil {
		return nil, err
	}
	u := &m.patchUpdates
	u.mu.Lock()
	defer u.mu.Unlock()
	if row == nil {
		u.cachedID, u.cachedSet = 0, nil
		patches.SetCurrent(nil)
		return nil, nil
	}
	if row.ID != u.cachedID {
		set, err := patches.Verify([]byte(row.SetJSON), []byte(row.Signature), u.trusted())
		if err != nil {
			// Not what was fetched: the image's set is safer than this
			return nil, fmt.Errorf("patch set %s: %w", row.Version, err)
		}
		u.cachedID, u.cachedSet = row.ID, set
	}
	patches.SetCurrent(u.cachedSet)
	return u.cachedSet, nil
}

// LastPatchCheck is the last look for a newer set, nil before the first.
func (m *Manager) LastPatchCheck() *PatchCheck {
	m.patchUpdates.mu.Lock()
	defer m.patchUpdates.mu.Unlock()
	if m.patchUpdates.last == nil {
		return nil
	}
	c := *m.patchUpdates.last
	return &c
}

// PatchUpdatesOn reports whether Docktrine looks for sets.
func (m *Manager) PatchUpdatesOn() bool {
	m.patchUpdates.mu.Lock()
	defer m.patchUpdates.mu.Unlock()
	return m.patchUpdates.source != ""
}

// RunPatchUpdates looks for a newer set shortly after a start, then every
// few hours, until ctx is done. Nothing when updates are off.
func (m *Manager) RunPatchUpdates(ctx context.Context) {
	if !m.PatchUpdatesOn() {
		return
	}
	wait := patchFirstCheck
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = patchCheckEvery
		c := m.UpdatePatches(ctx)
		switch c.Result {
		case PatchError, PatchRefused:
			logger.Warn("Virtual patches: " + c.Result + ": " + c.Error)
		case PatchApplied, PatchWaiting:
			logger.Info("Virtual patches: set " + c.Newest + " " + c.Result)
		}
	}
}

// UpdatePatches looks for a newer set and applies it.
func (m *Manager) UpdatePatches(ctx context.Context) PatchCheck {
	u := &m.patchUpdates
	u.run.Lock()
	defer u.run.Unlock()
	c := m.updatePatches(ctx)
	c.At = time.Now().UTC()
	u.mu.Lock()
	u.last = &c
	u.mu.Unlock()
	return c
}

func (m *Manager) updatePatches(ctx context.Context) PatchCheck {
	fail := func(err error) PatchCheck { return PatchCheck{Result: PatchError, Error: err.Error()} }
	u := &m.patchUpdates
	u.mu.Lock()
	source := u.source
	u.mu.Unlock()
	if source == "" {
		return PatchCheck{Result: PatchUnsupported, Error: "updates are off (DOCKTRINE_PATCH_UPDATES)"}
	}
	s, err := m.db.GetLBSettings()
	if err != nil {
		return fail(err)
	}
	if !s.Active() {
		return PatchCheck{Result: PatchUnsupported, Error: "the load balancer is off"}
	}
	if !m.takesPatchSets() {
		return PatchCheck{Result: PatchUnsupported, Error: "the gateway's image can't take a patch set: update it"}
	}

	ctx, cancel := context.WithTimeout(ctx, patchTimeout)
	defer cancel()
	newest, data, sig, err := fetchNewestSet(ctx, source)
	if err != nil {
		return fail(err)
	}
	c := PatchCheck{Newest: newest}
	cur, err := m.currentPatchSet()
	if err != nil {
		return fail(err)
	}
	if cur == nil {
		cur = patches.Bundled()
	}
	if cmp, ok := patches.CompareVersions(newest, cur.Version); !ok || cmp <= 0 {
		c.Result = PatchUpToDate
		return c
	}
	if prev, err := m.db.GetPatchSet(newest); err != nil {
		return fail(err)
	} else if prev != nil {
		// Refused before: not tried again
		c.Result, c.Error = PatchRefused, prev.Error
		return c
	}
	set, err := patches.Verify(data, sig, u.trusted())
	if err != nil {
		c.Result, c.Error = PatchError, fmt.Sprintf("set %s: %v", newest, err)
		return c
	}
	if set.Version != newest {
		c.Result, c.Error = PatchError, fmt.Sprintf("release %s holds set %s", newest, set.Version)
		return c
	}

	row := &database.PatchSet{Version: set.Version, SetJSON: string(data), Signature: string(sig),
		Previous: cur.Version, Changes: patches.Diff(cur, set)}
	if err := m.db.AddPatchSet(row); err != nil {
		return fail(err)
	}
	// What this install didn't have starts in detect (rollouts.go)
	now := time.Now().UTC().Truncate(time.Second)
	if err := m.db.StartPatchRollouts(row.Changes.Added, set.Version, now, now.Add(PatchRollout)); err != nil {
		return fail(err)
	}
	live, err := m.Apply(ctx, CausePatches+":"+set.Version)
	var refused *lb.AdminError
	switch {
	case errors.As(err, &refused):
		if e := m.db.RefusePatchSet(row.ID, refused.Message); e != nil {
			return fail(e)
		}
		if e := m.db.DeletePatchRollouts(set.Version); e != nil {
			return fail(e)
		}
		// Back to the set it ran
		m.Push(CauseReconcile)
		c.Result, c.Error = PatchRefused, refused.Message
	case err != nil:
		// Recorded: the loop pushes it once the gateway answers
		c.Result, c.Error = PatchWaiting, err.Error()
	case !live:
		c.Result = PatchWaiting
	default:
		c.Result = PatchApplied
	}
	m.auditPatches(row, c)
	return c
}

// auditPatches records what Docktrine did by itself.
func (m *Manager) auditPatches(row *database.PatchSet, c PatchCheck) {
	e := &database.AuditEvent{Actor: "docktrine", Via: "system", Action: "lb.patches.apply",
		Target: "patches:" + row.Version, Outcome: database.AuditOK,
		Detail: map[string]any{"previous": row.Previous, "changes": row.Changes, "result": c.Result}}
	if c.Result == PatchRefused {
		e.Outcome, e.Detail["error"] = database.AuditFailed, c.Error
	}
	if err := m.db.RecordAudit(e); err != nil {
		logger.Warn("Virtual patches: audit: " + err.Error())
	}
}

// takesPatchSets reports whether the running image takes a set, as
// prepare last saw.
func (m *Manager) takesPatchSets() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.patchSets
}

// PatchSetRunning is the set's version the gateway said it runs, "" when
// it hasn't said.
func (m *Manager) PatchSetRunning(ctx context.Context) string {
	if st := m.Live(ctx).State; st != nil && st.PatchSets {
		return st.PatchSet
	}
	return ""
}

type ghRelease struct {
	TagName string `json:"tag_name"`
	Draft   bool   `json:"draft"`
	Assets  []struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
	} `json:"assets"`
}

// fetchNewestSet finds the newest patches-<version> release and downloads
// its set and signature.
func fetchNewestSet(ctx context.Context, source string) (version string, data, sig []byte, err error) {
	body, err := download(ctx, source, maxReleasesBody)
	if err != nil {
		return "", nil, nil, fmt.Errorf("looking for patch sets: %w", err)
	}
	var releases []ghRelease
	if err := json.Unmarshal(body, &releases); err != nil {
		return "", nil, nil, fmt.Errorf("looking for patch sets: %w", err)
	}
	var best *ghRelease
	for i, r := range releases {
		v, ok := strings.CutPrefix(r.TagName, "patches-")
		if !ok || r.Draft {
			continue
		}
		if _, ok := patches.CompareVersions(v, v); !ok || v == patches.BundledVersion {
			continue
		}
		if best != nil {
			if cmp, _ := patches.CompareVersions(v, strings.TrimPrefix(best.TagName, "patches-")); cmp <= 0 {
				continue
			}
		}
		best = &releases[i]
	}
	if best == nil {
		return "", nil, nil, errors.New("no patch set is published")
	}
	version = strings.TrimPrefix(best.TagName, "patches-")
	var setURL, sigURL string
	for _, a := range best.Assets {
		switch a.Name {
		case patches.SetFile:
			setURL = a.URL
		case patches.SigFile:
			sigURL = a.URL
		}
	}
	if setURL == "" || sigURL == "" {
		return version, nil, nil, fmt.Errorf("release %s lacks %s or %s", best.TagName, patches.SetFile, patches.SigFile)
	}
	if data, err = download(ctx, setURL, maxSetBody); err != nil {
		return version, nil, nil, fmt.Errorf("set %s: %w", version, err)
	}
	if sig, err = download(ctx, sigURL, maxSigBody); err != nil {
		return version, nil, nil, fmt.Errorf("set %s: signature: %w", version, err)
	}
	return version, data, sig, nil
}

func download(ctx context.Context, url string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json, application/octet-stream")
	req.Header.Set("User-Agent", "docktrine/"+version.Version)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", url, resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("%s: over %d bytes", url, limit)
	}
	return b, nil
}
