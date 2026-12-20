package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/client"
)

// TestWAFBlockAgainstDocker sends an attack through the real docktrine-lb
// image to a route in block, one in detect and one off: only the first
// refuses it, with a 403 whose request ID is its events'.
// lb/test-gateway.sh runs it.
func TestWAFBlockAgainstDocker(t *testing.T) {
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
	routes := map[string]*lb.Route{}
	for _, mode := range []string{lb.FirewallBlock, lb.FirewallDetect, lb.FirewallOff} {
		r := addRoute(t, db, mode+".example.com")
		r.TLS = lb.TLSNone
		r.Firewall = &lb.Firewall{Mode: mode}
		if err := db.SaveLBRoute(r); err != nil {
			t.Fatal(err)
		}
		routes[mode] = r
	}
	if err := m.Reconcile(ctx, CauseReconcile); err != nil {
		t.Fatal(err)
	}
	// The gateway's ring outlives this test's database: restarted, it
	// starts empty for the next test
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

	type answer struct {
		status int
		header http.Header
		body   string
	}
	// send retries until the gateway has the route: anything but a 502.
	// A query starting with / is a path and query.
	send := func(host, query, accept string) answer {
		t.Helper()
		target := "/?" + query
		if strings.HasPrefix(query, "/") {
			target = query
		}
		var last answer
		for range 30 {
			req, _ := http.NewRequest(http.MethodGet, "http://"+lbHost+target, nil)
			req.Host = host
			req.Header.Set("Accept", accept)
			res, err := http.DefaultClient.Do(req)
			if err == nil {
				b, _ := io.ReadAll(res.Body)
				res.Body.Close()
				last = answer{res.StatusCode, res.Header, string(b)}
				if res.StatusCode != http.StatusBadGateway && res.StatusCode != http.StatusNotFound {
					return last
				}
			}
			time.Sleep(time.Second)
		}
		t.Fatalf("%s: %d %s", host, last.status, last.body)
		return last
	}
	sqli := "id=" + url.QueryEscape("1' OR '1'='1' UNION SELECT password FROM users--")
	page := "text/html,application/xhtml+xml"

	// Ordinary requests pass on every route
	for mode := range routes {
		if a := send(mode+".example.com", "q=hello", page); a.status != http.StatusOK {
			t.Fatalf("%s: ordinary request got %d", mode, a.status)
		}
	}
	blocked := send("block.example.com", sqli, page)
	id := blocked.header.Get("X-Request-Id")
	if blocked.status != http.StatusForbidden || id == "" || !strings.Contains(blocked.body, id) ||
		!strings.HasPrefix(blocked.header.Get("Content-Type"), "text/html") {
		t.Fatalf("block: %d %v %q", blocked.status, blocked.header, blocked.body)
	}
	asJSON := send("block.example.com", sqli, "application/json")
	var body struct {
		Status    int    `json:"status"`
		RequestID string `json:"request_id"`
	}
	if err := json.Unmarshal([]byte(asJSON.body), &body); err != nil || asJSON.status != http.StatusForbidden ||
		body.Status != http.StatusForbidden || body.RequestID == "" || body.RequestID == id {
		t.Fatalf("block as JSON: %d %q %v", asJSON.status, asJSON.body, err)
	}
	for _, mode := range []string{lb.FirewallDetect, lb.FirewallOff} {
		if a := send(mode+".example.com", sqli, page); a.status != http.StatusOK || a.header.Get("X-Request-Id") != "" {
			t.Fatalf("%s: the attack got %d", mode, a.status)
		}
	}
	t.Logf("block: 403, request ID %s; detect and off: 200", id)

	m.traffic.at = time.Time{}
	if _, err := m.pollEvents(ctx, m.Live(ctx)); err != nil {
		t.Fatal(err)
	}
	count := func(mode, action, request string) int {
		t.Helper()
		events, err := db.ListWAFEvents(database.WAFEventFilter{RouteID: &routes[mode].ID, Action: action}, 0, 1000)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, e := range events {
			if request == "" || e.RequestID == request {
				n++
			}
		}
		return n
	}
	if count(lb.FirewallBlock, lb.ActionBlocked, id) == 0 || count(lb.FirewallBlock, lb.ActionBlocked, body.RequestID) == 0 {
		t.Fatal("no blocked events with the requests' IDs")
	}
	if count(lb.FirewallDetect, lb.ActionBlocked, "") != 0 || count(lb.FirewallDetect, lb.ActionWouldBlock, "") == 0 {
		t.Fatal("detect: want would_block events and no blocked ones")
	}
	if n := count(lb.FirewallOff, "", ""); n != 0 {
		t.Fatalf("off: %d events", n)
	}
	t.Logf("events: block %d blocked (request %s among them), detect %d would_block, off none",
		count(lb.FirewallBlock, lb.ActionBlocked, ""), id, count(lb.FirewallDetect, lb.ActionWouldBlock, ""))

	// A spike of blocks raises an alert on the route; its would_block
	// events don't raise one on detect
	for range WAFSpikeMin {
		send("block.example.com", sqli, page)
		send("detect.example.com", sqli, page)
	}
	if _, err := m.pollEvents(ctx, m.Live(ctx)); err != nil {
		t.Fatal(err)
	}
	if err := m.wafAlerts(time.Now()); err != nil {
		t.Fatal(err)
	}
	wafOpen := func() map[string]database.Alert {
		out := map[string]database.Alert{}
		for k, a := range openAlerts(t, db) {
			if strings.HasPrefix(k, "waf-") {
				out[k] = a
			}
		}
		return out
	}
	alerts := wafOpen()
	spike, ok := alerts[AlertWAFBlocks+" "+routes[lb.FirewallBlock].Name]
	if !ok || len(alerts) != 1 || !strings.Contains(spike.Message, fmt.Sprintf("blocked %d requests", WAFSpikeMin+2)) {
		t.Fatalf("alerts %+v", alerts)
	}
	t.Logf("alert: %s", spike.Message)
	if err := m.wafAlerts(time.Now().Add(WAFAlertWindow)); err != nil {
		t.Fatal(err)
	}
	if alerts := wafOpen(); len(alerts) != 0 {
		t.Fatalf("still open %+v", alerts)
	}

	// Exclusions: the rules that blocked it, turned off under /search, let
	// it through there and nowhere else on the route
	events, err := db.ListWAFEvents(database.WAFEventFilter{RouteID: &routes[lb.FirewallBlock].ID}, 0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	r := routes[lb.FirewallBlock]
	r.Firewall = &lb.Firewall{Mode: lb.FirewallBlock}
	var rules []string
	for _, e := range events {
		x := lb.FirewallExclusion{Rule: e.RuleID, Path: "/search"}
		if e.RequestID == id && !slices.Contains(r.Firewall.Exclusions, x) {
			r.Firewall.Exclusions = append(r.Firewall.Exclusions, x)
			rules = append(rules, strconv.Itoa(e.RuleID))
		}
	}
	if err := db.SaveLBRoute(r); err != nil {
		t.Fatal(err)
	}
	if err := m.Reconcile(ctx, CauseReconcile); err != nil {
		t.Fatal(err)
	}
	if a := send("block.example.com", "/search/x?"+sqli, page); a.status != http.StatusOK {
		t.Fatalf("excluded under /search: %d %q", a.status, a.body)
	}
	if a := send("block.example.com", "/other?"+sqli, page); a.status != http.StatusForbidden {
		t.Fatalf("outside /search: %d", a.status)
	}
	t.Logf("rules %s off under /search: 200 there, 403 under /other", strings.Join(rules, ", "))
}
