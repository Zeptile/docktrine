package gateway

import (
	"context"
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

// TestLocalPatchesAgainstDocker tests a local patch on the real
// docktrine-lb image (nothing applied, no events), refuses one whose test
// fails, adds one: in detect it logs on a route in block and lets the
// request through, then once promoted it refuses it. lb/test-gateway.sh
// runs it.
func TestLocalPatchesAgainstDocker(t *testing.T) {
	image, network, prefix := os.Getenv("DOCKTRINE_LB_TEST_IMAGE"), os.Getenv("DOCKTRINE_LB_TEST_NETWORK"), os.Getenv("DOCKTRINE_LB_TEST_PREFIX")
	if image == "" || network == "" || prefix == "" {
		t.Skip("needs Docker and the docktrine-lb image: see lb/test-gateway.sh")
	}
	defer patches.SetLocal(nil)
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
	turnOn(t, db)
	r := addRoute(t, db, "local.example.com")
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
	send := func(target string) int {
		t.Helper()
		last := 0
		for range 30 {
			req, _ := http.NewRequest(http.MethodGet, "http://"+lbHost+target, nil)
			req.Host = "local.example.com"
			req.Header.Set("Accept", "text/html")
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
	exploit := "/run?cmd=exploit"
	if got := send(exploit); got != http.StatusOK {
		t.Fatalf("before: %d", got)
	}
	m.traffic.at = time.Time{}

	f := testFile("LP-0001")
	rep, err := m.TestPatch(ctx, f)
	if err != nil || !rep.Passed {
		t.Fatalf("test: %+v %v", rep, err)
	}
	t.Logf("test: caught %d/%d, pass %d/%d, corpus %d/%d in %d ms", rep.Caught.OK, rep.Caught.Total, rep.Pass.OK, rep.Pass.Total, rep.Corpus.OK, rep.Corpus.Total, rep.Millis)
	// A rule that catches a parameter every form has
	bad := testFile("LP-0001")
	bad.Rules = `SecRule ARGS_NAMES "@rx ." "id:4000100,phase:2,deny,status:403,log,msg:'too wide',tag:'virtual-patch'"`
	if rep, err := m.TestPatch(ctx, bad); err != nil || rep.Passed || rep.Corpus.OK == rep.Corpus.Total {
		t.Fatalf("too wide: %+v %v", rep, err)
	} else {
		t.Logf("too wide: %d failures, first %q: %s", len(rep.Failures), rep.Failures[0].Name, rep.Failures[0].Problem)
	}
	// One Coraza can't compile
	broken := testFile("LP-0001")
	broken.Rules = `SecRule ARGS "@nope x" "id:4000100,phase:1,deny,status:403,log"`
	if _, err := m.TestPatch(ctx, broken); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("broken: %v", err)
	}
	if _, err := m.pollEvents(ctx, m.Live(ctx)); err != nil {
		t.Fatal(err)
	}
	if ev, _ := db.ListWAFEvents(database.WAFEventFilter{}, 0, 100); len(ev) != 0 {
		t.Fatalf("tests' events in the log: %+v", ev)
	}

	plan, err := m.AddLocalPatch(ctx, f, time.Hour, "admin", false)
	if err != nil || !plan.Loaded {
		t.Fatalf("add: %+v %v", plan, err)
	}
	if got := send(exploit); got != http.StatusOK {
		t.Fatalf("in detect: %d", got)
	}
	m.traffic.at = time.Time{}
	if _, err := m.pollEvents(ctx, m.Live(ctx)); err != nil {
		t.Fatal(err)
	}
	ev, err := db.ListWAFEvents(database.WAFEventFilter{RouteID: &r.ID, Action: lb.ActionWouldBlock}, 0, 100)
	if err != nil || len(ev) == 0 || !strings.HasPrefix(ev[0].Message, "Virtual patch LP-0001 (CVE-2024-1234): ") {
		t.Fatalf("detect events %v %+v", err, ev)
	}
	t.Logf("in detect: 200, event %q", ev[0].Message)

	if err := m.PromoteLocalPatches(ctx, time.Now().Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := m.Reconcile(ctx, "patch:LP-0001"); err != nil {
		t.Fatal(err)
	}
	m.traffic.at = time.Time{}
	if got := send(exploit); got != http.StatusForbidden {
		t.Fatalf("out of detect: %d", got)
	}
	if got := send("/run?cmd=list"); got != http.StatusOK {
		t.Fatalf("a look-alike: %d", got)
	}
	t.Log("out of detect: 403; look-alike 200")
}
