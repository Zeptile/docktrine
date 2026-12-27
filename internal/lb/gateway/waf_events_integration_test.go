package gateway

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/client"
)

// TestWAFEventsAgainstDocker sends attacks through the real docktrine-lb
// image with a route in detect, and stores what its firewall saw: read
// once, then again from the start after the gateway restarts.
// lb/test-gateway.sh runs it.
func TestWAFEventsAgainstDocker(t *testing.T) {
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
	r := addRoute(t, db, "waf.example.com")
	r.TLS = lb.TLSNone
	r.Firewall = &lb.Firewall{Mode: lb.FirewallDetect}
	if err := db.SaveLBRoute(r); err != nil {
		t.Fatal(err)
	}
	quiet := addRoute(t, db, "quiet.example.com")
	quiet.TLS = lb.TLSNone
	// A new install's default is detect
	quiet.Firewall = &lb.Firewall{Mode: lb.FirewallOff}
	if err := db.SaveLBRoute(quiet); err != nil {
		t.Fatal(err)
	}
	if err := m.Reconcile(ctx, CauseReconcile); err != nil {
		t.Fatal(err)
	}

	send := func(host, query string) {
		t.Helper()
		var lastErr error
		for range 30 {
			req, _ := http.NewRequest(http.MethodGet, "http://"+lbHost+"/?"+query, nil)
			req.Host = host
			res, err := http.DefaultClient.Do(req)
			if err == nil {
				io.Copy(io.Discard, res.Body)
				res.Body.Close()
				if res.StatusCode == http.StatusOK {
					return
				}
				lastErr = &lb.AdminError{Status: res.StatusCode, Message: res.Status}
			} else {
				lastErr = err
			}
			time.Sleep(time.Second)
		}
		t.Fatalf("%s: %v", host, lastErr)
	}
	poll := func() int {
		t.Helper()
		m.traffic.at = time.Time{}
		n, err := m.pollEvents(ctx, m.Live(ctx))
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	sqli := "id=" + url.QueryEscape("1' OR '1'='1' UNION SELECT password FROM users--")

	send("waf.example.com", sqli)
	send("quiet.example.com", sqli)
	send("waf.example.com", "q=hello")
	stored := poll()
	if stored == 0 || poll() != 0 {
		t.Fatalf("stored %d events, then more", stored)
	}
	events, err := db.ListWAFEvents(database.WAFEventFilter{}, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range events {
		if e.RouteID == nil || *e.RouteID != r.ID || e.Host != "waf.example.com" || e.Action == lb.ActionBlocked {
			t.Fatalf("event %+v", e)
		}
		// Nobody had used the route before; whoami answered it
		if e.Status == nil || *e.Status != http.StatusOK || e.ClientOK == nil || *e.ClientOK != 0 || e.Credentials == nil || *e.Credentials {
			t.Fatalf("evidence of %+v", e)
		}
	}
	counts, err := db.CountWAFEvents(database.WAFEventFilter{}, database.WAFByRule, 10)
	if err != nil || len(counts) == 0 {
		t.Fatalf("%+v %v", counts, err)
	}
	t.Logf("stored %d events of one request; most: rule %s %q (%s)", stored, counts[0].Key, counts[0].Message, events[0].Action)
	before, _ := db.GetWAFEventCursor("gateway")

	// Restarted: the ring starts again from 1, and is read from there
	docker, err := client.NewClientWithOpts(client.WithHost(opts.DockerHost), client.WithAPIVersionNegotiation())
	if err != nil {
		t.Fatal(err)
	}
	if err := docker.ContainerRestart(ctx, lbHost, container.StopOptions{}); err != nil {
		t.Fatal(err)
	}
	send("waf.example.com", "cmd="+url.QueryEscape("; cat /etc/passwd"))
	again := poll()
	after, _ := db.GetWAFEventCursor("gateway")
	if again == 0 || after.Started.Equal(before.Started) || after.Seq != uint64(again) {
		t.Fatalf("after the restart: stored %d, cursor %+v then %+v", again, before, after)
	}
	t.Logf("after the restart: stored %d more, cursor seq %d -> %d", again, before.Seq, after.Seq)
}
