package gateway

import (
	"context"
	"crypto/ed25519"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/lb/patches"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/client"
)

// TestPatchSetAgainstDocker pushes a signed set with a patch the image
// doesn't have to the real docktrine-lb image: a route in block refuses
// what it catches, and its events name it. A set Coraza can't compile is
// refused whole, and the gateway keeps running the one before.
// lb/test-gateway.sh runs it.
func TestPatchSetAgainstDocker(t *testing.T) {
	image, network, prefix := os.Getenv("DOCKTRINE_LB_TEST_IMAGE"), os.Getenv("DOCKTRINE_LB_TEST_NETWORK"), os.Getenv("DOCKTRINE_LB_TEST_PREFIX")
	if image == "" || network == "" || prefix == "" {
		t.Skip("needs Docker and the docktrine-lb image: see lb/test-gateway.sh")
	}
	defer patches.SetCurrent(nil)
	ctx := context.Background()
	lbHost := prefix + "-lb"
	opts := Options{
		InstanceName: "gateway", Image: image, Container: lbHost,
		DataVolume: prefix + "-data", AdminVolume: prefix + "-admin", Network: network,
		AdminSocket: lb.AdminSocket, DockerHost: "unix://" + database.LocalDockerSocket,
		Interval: time.Minute, ACMEDirectory: "https://pebble:14000/dir", ACMERoots: "/data/pebble.minica.pem",
	}
	_, db, _, _ := setup(t)
	m := New(db, opts, nil, nil)
	pub, key, _ := ed25519.GenerateKey(nil)
	m.patchUpdates.keys = []ed25519.PublicKey{pub}
	rel := newReleases(t)
	m.SetPatchReleases(rel.srv.URL + "/releases")
	turnOn(t, db)
	r := addRoute(t, db, "patched.example.com")
	r.TLS = lb.TLSNone
	r.Firewall = &lb.Firewall{Mode: lb.FirewallBlock}
	if err := db.SaveLBRoute(r); err != nil {
		t.Fatal(err)
	}
	if err := m.Reconcile(ctx, CauseReconcile); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		docker, err := client.NewClientWithOpts(client.WithHost(opts.DockerHost), client.WithAPIVersionNegotiation())
		if err != nil {
			t.Error(err)
			return
		}
		defer docker.Close()
		if err := docker.ContainerRestart(ctx, lbHost, container.StopOptions{}); err != nil {
			t.Error(err)
		}
	})
	send := func(header string) int {
		t.Helper()
		last := 0
		for range 30 {
			req, _ := http.NewRequest(http.MethodGet, "http://"+lbHost+"/?q=hello", nil)
			req.Host = "patched.example.com"
			req.Header.Set("Accept", "text/html")
			if header != "" {
				req.Header.Set(header, "1")
			}
			res, err := http.DefaultClient.Do(req)
			if err == nil {
				res.Body.Close()
				last = res.StatusCode
				if last != http.StatusBadGateway && last != http.StatusNotFound {
					return last
				}
			}
			time.Sleep(time.Second)
		}
		t.Fatalf("no answer: %d", last)
		return 0
	}
	if got := send("X-Test"); got != http.StatusOK {
		t.Fatalf("the image's set: %d", got)
	}
	if v := m.PatchSetRunning(ctx); v != "bundled" {
		t.Fatalf("running %q", v)
	}

	set, sig := testSet(t, "2026-12-19", key)
	rel.publish("2026-12-19", set, sig, false)
	if c := m.UpdatePatches(ctx); c.Result != PatchApplied {
		t.Fatalf("%+v", c)
	}
	// New to this install: staged, it only logs (rollouts.go)
	if got := send("X-Test"); got != http.StatusOK {
		t.Fatalf("with VP-0099 staged: %d", got)
	}
	m.traffic.at = time.Time{}
	if v := m.PatchSetRunning(ctx); v != "2026-12-19" {
		t.Fatalf("running %q", v)
	}
	if _, err := m.pollEvents(ctx, m.Live(ctx)); err != nil {
		t.Fatal(err)
	}
	events, err := db.ListWAFEvents(database.WAFEventFilter{RouteID: &r.ID, Action: lb.ActionWouldBlock}, 0, 100)
	if err != nil || len(events) == 0 || !strings.HasPrefix(events[0].Message, "Virtual patch VP-0099 (CVE-2099-0001): ") {
		t.Fatalf("staged events %v %+v", err, events)
	}
	t.Logf("set 2026-12-19, VP-0099 staged: 200, event %q (%s)", events[0].Message, events[0].Action)

	// Its rollout over: it follows the route's mode
	if err := m.PromotePatches(ctx, time.Now().Add(PatchRollout+time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := m.Reconcile(ctx, "patch:VP-0099"); err != nil {
		t.Fatal(err)
	}
	if got := send("X-Test"); got != http.StatusForbidden {
		t.Fatalf("with VP-0099 promoted: %d", got)
	}
	if _, err := m.pollEvents(ctx, m.Live(ctx)); err != nil {
		t.Fatal(err)
	}
	events, err = db.ListWAFEvents(database.WAFEventFilter{RouteID: &r.ID, Action: lb.ActionBlocked}, 0, 100)
	if err != nil || len(events) == 0 || !strings.HasPrefix(events[0].Message, "Virtual patch VP-0099 (CVE-2099-0001): ") {
		t.Fatalf("events %v %+v", err, events)
	}
	t.Logf("set 2026-12-19: 403, event %q", events[0].Message)

	// Signed and well-formed, but Coraza doesn't know the operator
	bad := *patches.Bundled()
	bad.Version = "2026-12-20"
	extra := bad.Patches[0]
	extra.ID, extra.CVEs, extra.Title = "VP-0098", []string{"CVE-2099-0002"}, "Bad"
	extra.Rules = `SecRule ARGS "@nosuchoperator x" "id:3009800,phase:1,deny,log"`
	bad.Patches = append(append([]patches.SetPatch(nil), bad.Patches...), extra)
	b, _ := bad.Marshal()
	rel.publish("2026-12-20", b, patches.Sign(b, key), false)
	c := m.UpdatePatches(ctx)
	if c.Result != PatchRefused || c.Error == "" {
		t.Fatalf("%+v", c)
	}
	if err := m.Reconcile(ctx, CauseReconcile); err != nil {
		t.Fatal(err)
	}
	m.traffic.at = time.Time{}
	if v := m.PatchSetRunning(ctx); v != "2026-12-19" {
		t.Fatalf("after the refused set, running %q", v)
	}
	if got := send("X-Test"); got != http.StatusForbidden {
		t.Fatalf("after the refused set: %d", got)
	}
	t.Logf("set 2026-12-20 refused (%s); the gateway still runs 2026-12-19 and blocks with it", c.Error)
}
