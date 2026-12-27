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
	"github.com/Zeptile/docktrine/internal/requests"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/client"
)

// TestWAFCheckAgainstDocker checks requests on the real docktrine-lb image:
// each gets what the route itself answers, the settings are the ones given
// rather than the route's, and no event is kept. lb/test-gateway.sh runs it.
func TestWAFCheckAgainstDocker(t *testing.T) {
	image, network, prefix := os.Getenv("DOCKTRINE_LB_TEST_IMAGE"), os.Getenv("DOCKTRINE_LB_TEST_NETWORK"), os.Getenv("DOCKTRINE_LB_TEST_PREFIX")
	if image == "" || network == "" || prefix == "" {
		t.Skip("needs Docker and the docktrine-lb image: see lb/test-gateway.sh")
	}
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
	r := addRoute(t, db, "check.example.com")
	r.TLS = lb.TLSNone
	r.Firewall = &lb.Firewall{Mode: lb.FirewallBlock, Exclusions: []lb.FirewallExclusion{{Rule: 911100, Path: "/api/profile"}}}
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

	headers := map[string]string{"Host": "check.example.com", "User-Agent": "Mozilla/5.0", "Accept": "*/*",
		"Referer": "https://shop.example.com/", "Content-Type": "application/json"}
	qs := []requests.Request{
		{Name: "book", Method: "POST", Target: "/api/bookings", Headers: headers, Body: `{"sessionId": "c1a9", "seat": 4}`},
		{Name: "profile", Method: "PUT", Target: "/api/profile", Headers: headers, Body: `{"name": "Ana"}`},
		{Name: "other", Method: "PUT", Target: "/api/other", Headers: headers, Body: `{"name": "Ana"}`},
	}
	want := []bool{false, true, false}
	a, err := m.CheckFirewall(ctx, *r, qs)
	if err != nil {
		t.Fatal(err)
	}
	for i, res := range a.Results {
		if !res.Checked || res.Passed != want[i] {
			t.Errorf("%s: %+v, want passed %v", qs[i].Name, res, want[i])
		}
		blocked := false
		for range 30 {
			req, _ := http.NewRequest(qs[i].Method, "http://"+lbHost+qs[i].Target, strings.NewReader(qs[i].Body))
			for k, v := range headers {
				req.Header.Set(k, v)
			}
			req.Host = headers["Host"]
			got, err := http.DefaultClient.Do(req)
			if err == nil {
				got.Body.Close()
				if got.StatusCode != http.StatusBadGateway && got.StatusCode != http.StatusNotFound {
					blocked = got.StatusCode == http.StatusForbidden
					break
				}
			}
			time.Sleep(time.Second)
		}
		if blocked == res.Passed {
			t.Errorf("%s: the route blocked it: %v, the check passed it: %v", qs[i].Name, blocked, res.Passed)
		}
	}

	// Other settings than the route's, as a docktrine.yaml's
	if _, err := m.pollEvents(ctx, m.Live(ctx)); err != nil {
		t.Fatal(err)
	}
	m.traffic.at = time.Time{}
	before, _ := db.ListWAFEvents(database.WAFEventFilter{}, 0, 100)
	next := *r
	next.Firewall = &lb.Firewall{Exclusions: []lb.FirewallExclusion{{Rule: 943110, Path: "/api/bookings"}}}
	if a, err = m.CheckFirewall(ctx, next, qs); err != nil {
		t.Fatal(err)
	}
	if !a.Results[0].Passed || a.Results[1].Passed {
		t.Errorf("with other settings: %+v", a.Results)
	}
	time.Sleep(time.Second)
	m.traffic.at = time.Time{}
	if _, err := m.pollEvents(ctx, m.Live(ctx)); err != nil {
		t.Fatal(err)
	}
	if after, _ := db.ListWAFEvents(database.WAFEventFilter{}, 0, 100); len(after) != len(before) {
		t.Errorf("a check left events: %d, then %d", len(before), len(after))
	}
	t.Logf("checked in %d ms with patch set %s", a.Millis, a.PatchSet)
}
