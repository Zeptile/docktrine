package gateway

import (
	"context"
	"strconv"
	"testing"

	"github.com/Zeptile/docktrine/internal/lb"
)

// fakeModule is a gateway with the docktrine module: it keeps lists and
// hands back their hashes.
type fakeModule struct {
	*fakeAdmin
	lists   map[string]lb.UpstreamList
	puts    int
	deletes int
}

func (a *fakeModule) Upstreams(context.Context) (map[string]lb.UpstreamStatus, error) {
	if a.down {
		return nil, &downErr{}
	}
	out := map[string]lb.UpstreamStatus{}
	for id, l := range a.lists {
		st := lb.UpstreamStatus{Hash: l.Hash}
		for _, b := range l.Backends {
			st.Backends = append(st.Backends, lb.UpstreamBackendStatus{UpstreamBackend: b, Healthy: true})
		}
		out[id] = st
	}
	return out, nil
}

func (a *fakeModule) PutUpstreams(_ context.Context, id string, l lb.UpstreamList) error {
	a.puts++
	a.lists[id] = l
	return nil
}

func (a *fakeModule) DeleteUpstreams(_ context.Context, id string) error {
	a.deletes++
	delete(a.lists, id)
	return nil
}

func TestSyncUpstreams(t *testing.T) {
	m, db, admin, _ := setup(t)
	mod := &fakeModule{fakeAdmin: admin, lists: map[string]lb.UpstreamList{}}
	m.admin = mod
	turnOn(t, db)
	r := addRoute(t, db, "web.example.com")
	id := strconv.FormatInt(r.ID, 10)

	// Step 5 marks replicated routes; here a variable stands in
	dynamic := true
	backends := []lb.Backend{{Address: "10.13.0.2:80"}, {Address: "10.13.0.3:80"}}
	m.SetRoutes(func(routes []lb.Route) ([]lb.Route, error) {
		for i := range routes {
			if routes[i].ID == r.ID && dynamic {
				routes[i].Dynamic = true
				routes[i].Backends = backends
			}
		}
		return routes, nil
	})
	draining := map[string]bool{}
	m.SetDraining(func() map[string]bool { return draining })
	ctx := context.Background()
	step := func(name string, loads, puts, deletes int) {
		t.Helper()
		if err := m.Reconcile(ctx, CauseReconcile); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if admin.loads != loads || mod.puts != puts || mod.deletes != deletes {
			t.Fatalf("%s: %d loads, %d puts, %d deletes; want %d, %d, %d",
				name, admin.loads, mod.puts, mod.deletes, loads, puts, deletes)
		}
	}

	step("first", 1, 1, 0)
	if got := len(mod.lists[id].Backends); got != 2 {
		t.Fatalf("list has %d backends", got)
	}
	step("nothing changed", 1, 1, 0)

	backends = backends[:1]
	step("a backend left", 1, 2, 0)

	draining["10.13.0.2:80"] = true
	step("draining", 1, 3, 0)
	if !mod.lists[id].Backends[0].Draining {
		t.Fatal("not draining in the module")
	}

	// A gateway restarted without its state file gets its lists back
	mod.lists = map[string]lb.UpstreamList{}
	step("module lost its lists", 1, 4, 0)

	// A list for a route that's gone is dropped
	mod.lists["999"] = lb.UpstreamList{Hash: "old"}
	step("stale list", 1, 4, 1)

	st, err := m.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if st.Upstreams == nil || len(st.Upstreams.Routes[id].Backends) != 1 || !st.Upstreams.Routes[id].Backends[0].Healthy {
		t.Fatalf("status upstreams: %+v", st.Upstreams)
	}

	// Back to one replica: static again, one load, and the list goes
	dynamic = false
	step("static again", 2, 4, 2)

	// A gateway that can't answer: the load error is what's reported
	mod.down = true
	if err := m.Reconcile(ctx, CauseReconcile); err == nil {
		t.Fatal("no error with the gateway down")
	}
}

func TestSyncUpstreamsOldImage(t *testing.T) {
	m, db, admin, _ := setup(t)
	m.admin = &oldImage{admin}
	turnOn(t, db)
	addRoute(t, db, "web.example.com")
	// No dynamic routes and no module: not an error
	if err := m.Reconcile(context.Background(), CauseReconcile); err != nil {
		t.Fatal(err)
	}
}

// oldImage is a gateway image from before the module.
type oldImage struct{ *fakeAdmin }

func (oldImage) Upstreams(context.Context) (map[string]lb.UpstreamStatus, error) {
	return nil, &lb.AdminError{Status: 404, Message: "not found"}
}
func (oldImage) PutUpstreams(context.Context, string, lb.UpstreamList) error { return nil }
func (oldImage) DeleteUpstreams(context.Context, string) error               { return nil }
