package gateway

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/lb/patches"
)

// stateAdmin is a gateway whose image says what it can do.
type stateAdmin struct {
	*fakeAdmin
	patchSets bool
	staged    bool
}

func (a *stateAdmin) State(context.Context) (*lb.GatewayState, error) {
	return &lb.GatewayState{Tiers: true, WAF: true, PatchSets: a.patchSets, PatchSet: "bundled", StagedPatches: a.staged}, nil
}

// releases is GitHub's releases API, with what a test publishes.
type releases struct {
	mu    sync.Mutex
	srv   *httptest.Server
	list  []map[string]any
	files map[string][]byte
}

func newReleases(t *testing.T) *releases {
	r := &releases{files: map[string][]byte{}}
	r.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.mu.Lock()
		defer r.mu.Unlock()
		if req.URL.Path == "/releases" {
			json.NewEncoder(w).Encode(r.list)
			return
		}
		b, ok := r.files[req.URL.Path]
		if !ok {
			http.NotFound(w, req)
			return
		}
		w.Write(b)
	}))
	t.Cleanup(r.srv.Close)
	return r
}

// publish adds a release with set and sig; draft ones aren't published.
func (r *releases) publish(version string, set, sig []byte, draft bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	tag := "patches-" + version
	r.files["/"+tag+"/"+patches.SetFile] = set
	r.files["/"+tag+"/"+patches.SigFile] = sig
	r.list = append([]map[string]any{{"tag_name": tag, "draft": draft, "assets": []any{
		map[string]any{"name": patches.SetFile, "browser_download_url": r.srv.URL + "/" + tag + "/" + patches.SetFile},
		map[string]any{"name": patches.SigFile, "browser_download_url": r.srv.URL + "/" + tag + "/" + patches.SigFile},
	}}}, r.list...)
}

// testSet is the bundled set with a patch more, as version.
func testSet(t *testing.T, version string, key ed25519.PrivateKey) (set, sig []byte) {
	s := *patches.Bundled()
	s.Version = version
	extra := s.Patches[0]
	extra.ID, extra.CVEs, extra.Title = "VP-0099", []string{"CVE-2099-0001"}, "Test"
	extra.Rules = `SecRule &REQUEST_HEADERS:x-test "@gt 0" "id:3009900,phase:1,deny,log"`
	s.Patches = append(append([]patches.SetPatch(nil), s.Patches...), extra)
	b, err := s.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	return b, patches.Sign(b, key)
}

func TestUpdatePatches(t *testing.T) {
	defer patches.SetCurrent(nil)
	m, db, fake, _ := setup(t)
	admin := &stateAdmin{fakeAdmin: fake, patchSets: true}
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
	if strings.Contains(string(fake.running), lb.PatchSetApp) {
		t.Fatal("a set before any was fetched")
	}
	if c := m.UpdatePatches(ctx); c.Result != PatchError || !strings.Contains(c.Error, "no patch set") {
		t.Fatalf("nothing published: %+v", c)
	}

	// Older and draft ones are passed over
	set, sig := testSet(t, "2026-12-19", key)
	rel.publish("2026-12-19", set, sig, false)
	draft, dsig := testSet(t, "2026-12-25", key)
	rel.publish("2026-12-25", draft, dsig, true)
	c := m.UpdatePatches(ctx)
	if c.Result != PatchApplied || c.Newest != "2026-12-19" {
		t.Fatalf("%+v", c)
	}
	var running struct {
		Apps map[string]struct {
			Version string `json:"version"`
			Patches []struct {
				ID string `json:"id"`
			} `json:"patches"`
		} `json:"apps"`
	}
	json.Unmarshal(fake.running, &running)
	app := running.Apps[lb.PatchSetApp]
	if app.Version != "2026-12-19" || len(app.Patches) != len(patches.Bundled().Patches)+1 {
		t.Fatalf("running %+v", app)
	}
	if h := history(t, m); h[0].Cause != "patches:2026-12-19" {
		t.Errorf("cause %q", h[0].Cause)
	}
	cur, _ := db.CurrentPatchSet()
	if cur == nil || cur.Previous != "bundled" || strings.Join(cur.Changes.Added, ",") != "VP-0099" {
		t.Fatalf("%+v", cur)
	}
	if !patches.Known("VP-0099") {
		t.Error("VP-0099 can't be turned off")
	}
	audit, _ := db.ListAudit(database.AuditFilter{Action: "lb.patches.apply"})
	if len(audit) != 1 || audit[0].Target != "patches:2026-12-19" {
		t.Errorf("audit %+v", audit)
	}
	if c := m.UpdatePatches(ctx); c.Result != PatchUpToDate {
		t.Fatalf("again: %+v", c)
	}

	// Signed by another key: nothing changes
	_, other, _ := ed25519.GenerateKey(nil)
	bad, badSig := testSet(t, "2026-12-20", other)
	rel.publish("2026-12-20", bad, badSig, false)
	loads := fake.loads
	if c := m.UpdatePatches(ctx); c.Result != PatchError || !strings.Contains(c.Error, "signature") {
		t.Fatalf("bad signature: %+v", c)
	}
	// Tampered after signing
	set21, sig21 := testSet(t, "2026-12-21", key)
	rel.publish("2026-12-21", []byte(strings.Replace(string(set21), "deny", "pass", 1)), sig21, false)
	if c := m.UpdatePatches(ctx); c.Result != PatchError || !strings.Contains(c.Error, "signature") {
		t.Fatalf("tampered: %+v", c)
	}
	if fake.loads != loads {
		t.Fatal("a bad set was loaded")
	}

	// Refused by the gateway: dropped whole, and not tried again
	set22, sig22 := testSet(t, "2026-12-22", key)
	rel.publish("2026-12-22", set22, sig22, false)
	fake.refuse = true
	if c := m.UpdatePatches(ctx); c.Result != PatchRefused {
		t.Fatalf("refused: %+v", c)
	}
	fake.refuse = false
	if err := m.Reconcile(ctx, CauseReconcile); err != nil {
		t.Fatal(err)
	}
	json.Unmarshal(fake.running, &running)
	if v := running.Apps[lb.PatchSetApp].Version; v != "2026-12-19" {
		t.Fatalf("after a refused set, the gateway runs %q", v)
	}
	if cur, _ := db.CurrentPatchSet(); cur.Version != "2026-12-19" {
		t.Fatalf("current %s", cur.Version)
	}
	loads = fake.loads
	if c := m.UpdatePatches(ctx); c.Result != PatchRefused || fake.loads != loads {
		t.Fatalf("tried again: %+v", c)
	}
	sets, _ := db.ListPatchSets(10)
	if len(sets) != 2 || sets[0].Status != database.PatchSetRefused || sets[0].Error == "" {
		t.Fatalf("%+v", sets)
	}
}

// An image that can't take a set, or the load balancer off: nothing done.
func TestUpdatePatchesUnsupported(t *testing.T) {
	m, db, fake, _ := setup(t)
	m.admin = &stateAdmin{fakeAdmin: fake}
	rel := newReleases(t)
	m.SetPatchReleases(rel.srv.URL + "/releases")
	ctx := context.Background()
	if c := m.UpdatePatches(ctx); c.Result != PatchUnsupported || !strings.Contains(c.Error, "off") {
		t.Fatalf("off: %+v", c)
	}
	turnOn(t, db)
	if err := m.Reconcile(ctx, "test"); err != nil {
		t.Fatal(err)
	}
	if c := m.UpdatePatches(ctx); c.Result != PatchUnsupported || !strings.Contains(c.Error, "image") {
		t.Fatalf("old image: %+v", c)
	}
	m.SetPatchReleases("")
	if m.PatchUpdatesOn() {
		t.Fatal("on")
	}
}
