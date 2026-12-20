package gateway

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/lb/patches"
)

// runningDetect is the detect list of the config the gateway runs.
func runningDetect(t *testing.T, fake *fakeAdmin) []string {
	t.Helper()
	var running struct {
		Apps map[string]struct {
			Detect []string `json:"detect"`
		} `json:"apps"`
	}
	if err := json.Unmarshal(fake.running, &running); err != nil {
		t.Fatal(err)
	}
	return running.Apps[lb.PatchSetApp].Detect
}

// A patch a fetched set brings logs for PatchRollout, then follows the
// routes' modes, unless held; the image's patches are never staged.
func TestPatchRollout(t *testing.T) {
	defer patches.SetCurrent(nil)
	m, db, fake, _ := setup(t)
	admin := &stateAdmin{fakeAdmin: fake, patchSets: true, staged: true}
	m.admin = admin
	pub, key, _ := ed25519.GenerateKey(nil)
	m.patchUpdates.keys = []ed25519.PublicKey{pub}
	rel := newReleases(t)
	m.SetPatchReleases(rel.srv.URL + "/releases")
	ctx := context.Background()
	turnOn(t, db)
	addRoute(t, db, "shop.example.com")
	if err := m.Reconcile(ctx, "test"); err != nil {
		t.Fatal(err)
	}

	set, sig := testSet(t, "2026-12-19", key)
	rel.publish("2026-12-19", set, sig, false)
	if c := m.UpdatePatches(ctx); c.Result != PatchApplied {
		t.Fatalf("%+v", c)
	}
	if d := runningDetect(t, fake); strings.Join(d, ",") != "VP-0099" {
		t.Fatalf("detect %v", d)
	}
	r, _ := db.GetPatchRollout("VP-0099")
	if r == nil || r.Version != "2026-12-19" || r.DetectUntil.Sub(r.ArrivedAt) != PatchRollout {
		t.Fatalf("rollout %+v", r)
	}
	if r, _ := db.GetPatchRollout(patches.Bundled().Patches[0].ID); r != nil {
		t.Fatalf("an image's patch is staged: %+v", r)
	}

	// Held: not promoted when its time is over
	if _, err := m.HoldPatch(ctx, patches.Bundled().Patches[0].ID, true, "ann"); err == nil {
		t.Error("held an image's patch")
	}
	loads := fake.loads
	h, err := m.HoldPatch(ctx, "VP-0099", true, "ann")
	if err != nil || !h.Rollout.Held || h.Rollout.HeldBy != "ann" || h.Promoted {
		t.Fatalf("hold: %+v %v", h, err)
	}
	if fake.loads != loads {
		t.Error("holding changed the config")
	}
	later := time.Now().Add(PatchRollout + time.Minute)
	if err := m.PromotePatches(ctx, later); err != nil {
		t.Fatal(err)
	}
	if r, _ := db.GetPatchRollout("VP-0099"); r.PromotedAt != nil {
		t.Fatal("a held patch was promoted")
	}

	// Released before its time: still in detect; promoted when it's over
	if h, err := m.HoldPatch(ctx, "VP-0099", false, "ann"); err != nil || h.Promoted || h.Rollout.Held {
		t.Fatalf("release: %+v %v", h, err)
	}
	if err := m.PromotePatches(ctx, later); err != nil {
		t.Fatal(err)
	}
	if err := m.Reconcile(ctx, "patch:VP-0099"); err != nil {
		t.Fatal(err)
	}
	if d := runningDetect(t, fake); len(d) != 0 {
		t.Fatalf("promoted, still in detect: %v", d)
	}
	if _, err := m.HoldPatch(ctx, "VP-0099", true, "ann"); err == nil || !strings.Contains(err.Error(), "patches_off") {
		t.Errorf("held after promotion: %v", err)
	}
	audit, _ := db.ListAudit(database.AuditFilter{Action: "firewall.patch.promote"})
	if len(audit) != 1 || audit[0].Target != "patch:VP-0099" {
		t.Errorf("audit %+v", audit)
	}

	// Released after its time: promoted at once, as a config change
	db.StartPatchRollouts([]string{"VP-0001"}, "2026-12-19", time.Now().Add(-PatchRollout), time.Now().Add(-time.Second))
	if _, err := m.HoldPatch(ctx, "VP-0001", true, "ann"); err != nil {
		t.Fatal(err)
	}
	if err := m.Reconcile(ctx, "test"); err != nil {
		t.Fatal(err)
	}
	if d := runningDetect(t, fake); !slices.Equal(d, []string{"VP-0001"}) {
		t.Fatalf("held, detect %v", d)
	}
	if h, err := m.HoldPatch(ctx, "VP-0001", false, "ann"); err != nil || !h.Promoted || !h.Loaded {
		t.Fatalf("release: %+v %v", h, err)
	}
	if d := runningDetect(t, fake); len(d) != 0 {
		t.Fatalf("released, detect %v", d)
	}

	// An image that can't keep them in detect gets no list
	db.StartPatchRollouts([]string{"VP-0002"}, "2026-12-19", time.Now(), time.Now().Add(PatchRollout))
	admin.staged = false
	m.mu.Lock()
	m.detectImage(ctx)
	m.mu.Unlock()
	if err := m.Reconcile(ctx, "test"); err != nil {
		t.Fatal(err)
	}
	if d := runningDetect(t, fake); len(d) != 0 {
		t.Fatalf("old image, detect %v", d)
	}
}
