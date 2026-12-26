package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
	_ "github.com/mattn/go-sqlite3"
)

// fakeAdmin is Caddy's admin API: it hands configs back re-encoded, as
// Caddy does, and refuses them while refuse is set.
type fakeAdmin struct {
	running []byte
	loads   int
	refuse  bool
	down    bool
}

func (a *fakeAdmin) Load(_ context.Context, config []byte) error {
	if a.down {
		return &downErr{}
	}
	if a.refuse {
		return &lb.AdminError{Status: 400, Message: "loading new config: nope"}
	}
	a.loads++
	var buf bytes.Buffer
	if err := json.Compact(&buf, config); err != nil {
		return err
	}
	a.running = buf.Bytes()
	return nil
}

func (a *fakeAdmin) Config(context.Context) ([]byte, error) {
	if a.down {
		return nil, &downErr{}
	}
	if a.running == nil {
		return []byte("null\n"), nil
	}
	return a.running, nil
}

type downErr struct{}

func (*downErr) Error() string { return "dial unix: connection refused" }

type fakeRuntime struct {
	ensured, stopped int
	kept             string
}

func (r *fakeRuntime) Ensure(context.Context) (bool, error) { r.ensured++; return false, nil }
func (r *fakeRuntime) Stop(context.Context) (bool, error)   { r.stopped++; return true, nil }
func (r *fakeRuntime) Kept() string                         { return r.kept }
func (r *fakeRuntime) Inspect(context.Context) (string, string, error) {
	return "docktrine-lb:test", "running", nil
}

func setup(t *testing.T) (*Manager, *database.DB, *fakeAdmin, *fakeRuntime) {
	t.Setenv("CONFIG_PATH", t.TempDir())
	db, err := database.NewDatabaseConnection()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	admin, rt := &fakeAdmin{}, &fakeRuntime{}
	opts := OptionsFromEnv()
	return New(db, opts, admin, rt), db, admin, rt
}

func turnOn(t *testing.T, db *database.DB) {
	s := lb.DefaultSettings()
	s.Router = lb.RouterLB
	if err := db.SaveLBSettings(s); err != nil {
		t.Fatal(err)
	}
}

func addRoute(t *testing.T, db *database.DB, host string) *lb.Route {
	r := &lb.Route{Name: host, Kind: lb.KindHTTP, Hostnames: []string{host},
		Backends: []lb.Backend{{Address: "app:80"}}, TLS: lb.TLSAuto, Source: lb.SourceCustom, Enabled: true}
	if err := db.SaveLBRoute(r); err != nil {
		t.Fatal(err)
	}
	return r
}

func history(t *testing.T, m *Manager) []database.LBConfigVersion {
	h, err := m.History(0)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestOffUntilRouterIsLB(t *testing.T) {
	m, db, admin, rt := setup(t)
	ctx := context.Background()
	if err := m.Reconcile(ctx, CauseReconcile); err != nil {
		t.Fatal(err)
	}
	if rt.ensured != 0 || admin.loads != 0 || rt.stopped != 0 {
		t.Fatal("the load balancer was started or stopped while the router is npm and it never ran")
	}
	if _, err := m.Pause(ctx); err != ErrOff {
		t.Fatalf("pause while off: %v", err)
	}
	st, err := m.Status(ctx)
	if err != nil || st.Mode != ModeOff {
		t.Fatalf("status %+v, %v", st, err)
	}
	turnOn(t, db)
	if err := m.Reconcile(ctx, CauseReconcile); err != nil {
		t.Fatal(err)
	}
	if rt.ensured != 1 || admin.loads != 1 {
		t.Fatalf("ensured %d, loads %d", rt.ensured, admin.loads)
	}
}

func TestSideBySideTurnsItOnAndOff(t *testing.T) {
	m, db, admin, rt := setup(t)
	ctx := context.Background()
	// The migration starts: NPM moves behind the load balancer, deploys
	// still go to NPM
	s := lb.DefaultSettings()
	s.NPMHTTP, s.NPMHTTPS = "127.0.0.1:8080", "127.0.0.1:8443"
	if err := db.SaveLBSettings(s); err != nil {
		t.Fatal(err)
	}
	if err := m.Reconcile(ctx, CauseReconcile); err != nil {
		t.Fatal(err)
	}
	if rt.ensured != 1 || admin.loads != 1 || !strings.Contains(string(admin.running), "127.0.0.1:8443") {
		t.Fatalf("ensured %d, loads %d: %s", rt.ensured, admin.loads, admin.running)
	}
	st, err := m.Status(ctx)
	if err != nil || st.Mode != ModeLive || st.Router != lb.RouterNPM || st.NPM != "127.0.0.1:8080 and 127.0.0.1:8443" {
		t.Fatalf("status %+v, %v", st, err)
	}

	// Turned off (NPM back on 80 and 443): stopped, every time it's found
	// running
	s.NPMHTTP, s.NPMHTTPS = "", ""
	if err := db.SaveLBSettings(s); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := m.Reconcile(ctx, CauseReconcile); err != nil {
			t.Fatal(err)
		}
	}
	if rt.stopped != 2 || rt.ensured != 1 || admin.loads != 1 {
		t.Fatalf("stopped %d, ensured %d, loads %d", rt.stopped, rt.ensured, admin.loads)
	}
	if _, err := m.Pause(ctx); err != ErrOff {
		t.Fatalf("pause while off: %v", err)
	}
}

func TestReconcile(t *testing.T) {
	m, db, admin, _ := setup(t)
	ctx := context.Background()
	turnOn(t, db)
	addRoute(t, db, "app.example.com")

	if err := m.Reconcile(ctx, "route:1"); err != nil {
		t.Fatal(err)
	}
	h := history(t, m)
	if len(h) != 1 || h[0].Cause != "route:1" || h[0].Accepted == nil || !*h[0].Accepted {
		t.Fatalf("history %+v", h)
	}
	// Same state, same hash, even though the fake hands it back compacted
	if err := m.Reconcile(ctx, CauseReconcile); err != nil {
		t.Fatal(err)
	}
	if admin.loads != 1 {
		t.Fatalf("reloaded an instance in sync: %d loads", admin.loads)
	}
	st, _ := m.Status(ctx)
	if !st.InSync || st.Mode != ModeLive || st.Instance.Status != lb.InstanceOK {
		t.Fatalf("status %+v", st)
	}

	// Drift: changed by hand
	admin.running = []byte(`{"apps":{}}`)
	if err := m.Reconcile(ctx, CauseReconcile); err != nil {
		t.Fatal(err)
	}
	if h := history(t, m); admin.loads != 2 || h[0].Cause != CauseReconcile {
		t.Fatalf("drift not repaired: loads %d, history %+v", admin.loads, h)
	}

	// Refused: recorded once, not retried every minute, old config stays
	good := admin.running
	addRoute(t, db, "two.example.com")
	admin.refuse = true
	if err := m.Reconcile(ctx, "route:2"); err == nil {
		t.Fatal("refusal not reported")
	}
	if err := m.Reconcile(ctx, CauseReconcile); err != nil {
		t.Fatal(err)
	}
	h = history(t, m)
	if len(h) != 3 || h[0].Accepted == nil || *h[0].Accepted || !strings.Contains(h[0].Error, "nope") {
		t.Fatalf("history %+v", h)
	}
	if !bytes.Equal(admin.running, good) {
		t.Fatal("a refused config replaced the running one")
	}
	st, _ = m.Status(ctx)
	if st.InSync || st.Instance.Status != lb.InstanceRefused || st.Error == "" {
		t.Fatalf("status %+v", st)
	}

	// Unreachable: accepted stays unknown, and it's retried
	admin.refuse = false
	addRoute(t, db, "three.example.com")
	admin.down = true
	if err := m.Reconcile(ctx, "route:3"); err == nil {
		t.Fatal("no error while down")
	}
	admin.down = false
	if err := m.Reconcile(ctx, CauseReconcile); err != nil {
		t.Fatal(err)
	}
	if st, _ := m.Status(ctx); !st.InSync {
		t.Fatalf("not back in sync: %+v", st)
	}
}

func TestRevertPauseSafeMode(t *testing.T) {
	m, db, admin, _ := setup(t)
	ctx := context.Background()
	turnOn(t, db)
	addRoute(t, db, "one.example.com")
	if err := m.Reconcile(ctx, "route:1"); err != nil {
		t.Fatal(err)
	}
	v1 := admin.running
	addRoute(t, db, "two.example.com")
	if err := m.Reconcile(ctx, "route:2"); err != nil {
		t.Fatal(err)
	}

	v, err := m.Revert(ctx, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	if v.Cause != "revert:1" || !bytes.Equal(admin.running, v1) {
		t.Fatalf("revert loaded %s (%s)", admin.running, v.Cause)
	}
	// Pinned: a route change and the loop leave it alone
	addRoute(t, db, "three.example.com")
	loads := admin.loads
	if err := m.Reconcile(ctx, "route:3"); err != nil {
		t.Fatal(err)
	}
	if admin.loads != loads {
		t.Fatal("the reconcile loop undid a revert")
	}
	st, _ := m.Status(ctx)
	if st.Mode != ModeReverted || !st.InSync || st.Pinned.ID != v.ID {
		t.Fatalf("status %+v", st)
	}
	// ...but a pinned instance that drifts gets its pinned version back
	admin.running = []byte(`{}`)
	if err := m.Reconcile(ctx, CauseReconcile); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(admin.running, v1) {
		t.Fatal("pinned version not restored after drift")
	}

	if err := m.Resume(ctx); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(admin.running), "three.example.com") {
		t.Fatal("resume didn't load the routes")
	}
	if _, err := m.Revert(ctx, 999, nil); err == nil {
		t.Fatal("reverted to a version that doesn't exist")
	}

	v, err = m.Pause(ctx)
	if err != nil || v.Cause != CausePause {
		t.Fatalf("pause: %+v, %v", v, err)
	}
	addRoute(t, db, "four.example.com")
	if err := m.Reconcile(ctx, "route:4"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(admin.running), "four.example.com") {
		t.Fatal("a route change went through while paused")
	}
	if st, _ := m.Status(ctx); st.Mode != ModePaused {
		t.Fatalf("mode %s", st.Mode)
	}

	if _, err := m.SafeMode(ctx); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(admin.running), "example.com") || !strings.Contains(string(admin.running), `"internal"`) {
		t.Fatalf("safe mode config: %s", admin.running)
	}
	if st, _ := m.Status(ctx); st.Mode != ModeSafe {
		t.Fatalf("mode %s", st.Mode)
	}
}

func TestHistoryIsTrimmed(t *testing.T) {
	_, db, _, _ := setup(t)
	inst, err := db.EnsureLBInstance("gateway", "unix//x")
	if err != nil {
		t.Fatal(err)
	}
	yes, no := true, false
	add := func(accepted *bool) int64 {
		v := &database.LBConfigVersion{InstanceID: inst.ID, ConfigJSON: "{}", Hash: "h", Cause: "test", Accepted: accepted}
		if err := db.AddLBConfigVersion(v); err != nil {
			t.Fatal(err)
		}
		return v.ID
	}
	good := add(&yes)
	for i := 0; i < database.KeepLBConfigVersions+20; i++ {
		add(&no)
	}
	h, err := db.ListLBConfigVersions(inst.ID, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if len(h) != database.KeepLBConfigVersions+1 || h[len(h)-1].ID != good {
		t.Fatalf("%d versions kept, oldest %d (want %d)", len(h), h[len(h)-1].ID, good)
	}
}

func TestApplyAndSyncedAt(t *testing.T) {
	m, db, admin, _ := setup(t)
	ctx := context.Background()
	turnOn(t, db)
	if !m.SyncedAt().IsZero() {
		t.Fatal("synced before any reconcile")
	}

	addRoute(t, db, "a.example.com")
	loaded, err := m.Apply(ctx, "deploy:1")
	if err != nil || !loaded {
		t.Fatalf("loaded %v, %v", loaded, err)
	}
	synced := m.SyncedAt()
	if last := history(t, m)[0]; last.Cause != "deploy:1" {
		t.Errorf("cause %q", last.Cause)
	}

	// Unreachable: an error, nothing synced
	admin.down = true
	addRoute(t, db, "b.example.com")
	if loaded, err := m.Apply(ctx, "deploy:2"); err == nil || loaded {
		t.Fatalf("loaded %v, %v", loaded, err)
	}
	if !m.SyncedAt().Equal(synced) {
		t.Error("synced while down")
	}

	// Refused: an error wrapping the AdminError
	admin.down, admin.refuse = false, true
	var refused *lb.AdminError
	if _, err := m.Apply(ctx, "deploy:3"); !errors.As(err, &refused) {
		t.Fatalf("error %v", err)
	}

	// The same render isn't tried again: still not loaded, no error
	admin.refuse = false
	if loaded, err := m.Apply(ctx, "deploy:3"); err != nil || loaded {
		t.Fatalf("refused again: loaded %v, %v", loaded, err)
	}

	// Paused: no error, not loaded
	addRoute(t, db, "d.example.com")
	if loaded, err := m.Apply(ctx, "deploy:4"); err != nil || !loaded {
		t.Fatalf("loaded %v, %v", loaded, err)
	}
	if _, err := m.Pause(ctx); err != nil {
		t.Fatal(err)
	}
	addRoute(t, db, "c.example.com")
	if loaded, err := m.Apply(ctx, "deploy:5"); err != nil || loaded {
		t.Fatalf("paused: loaded %v, %v", loaded, err)
	}
}
