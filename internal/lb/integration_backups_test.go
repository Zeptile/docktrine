package lb

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"regexp"
	"testing"
	"time"
)

// TestAgainstCaddyBackups loads routes with two main backends (app1, app2)
// and a backup (app3) into a real docktrine-lb container, then kills the
// main ones one after the other and starts them again: the backup must only
// answer while both are down, for HTTP and TCP, with and without health
// checks. With an image from before TiersPolicy, it must never answer.
// lb/test-render.sh sets it up.
func TestAgainstCaddyBackups(t *testing.T) {
	socket, lbHost := os.Getenv("DOCKTRINE_LB_TEST_SOCKET"), os.Getenv("DOCKTRINE_LB_TEST_HOST")
	dockerSock, prefix := os.Getenv("DOCKTRINE_LB_TEST_DOCKER"), os.Getenv("DOCKTRINE_LB_TEST_PREFIX")
	if socket == "" || lbHost == "" || dockerSock == "" || prefix == "" {
		t.Skip("needs a docktrine-lb container and Docker: see lb/test-render.sh")
	}
	ctx := context.Background()
	admin := NewAdminClient(socket)
	st, err := admin.State(ctx)
	if err != nil {
		t.Fatal(err)
	}
	s := DefaultSettings()
	s.ACMECA = ACMEStaging
	s.Traffic, s.Tiers = true, st.Tiers
	t.Logf("the image can use backups: %v", st.Tiers)

	routes := backupRoutes()
	for i := range routes {
		if err := Validate(&routes[i]); err != nil {
			t.Fatalf("route %q: %v", routes[i].Name, err)
		}
	}
	config, err := Render(routes, nil, s)
	if err != nil {
		t.Fatal(err)
	}
	if err := admin.Load(ctx, config); err != nil {
		t.Fatal(err)
	}

	docker := &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", dockerSock)
		},
	}}
	container := func(name, action string) {
		t.Helper()
		resp, err := docker.Post("http://docker/v1.41/containers/"+prefix+name+"/"+action, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode/100 != 2 && resp.StatusCode != http.StatusNotModified {
			t.Fatalf("docker %s %s: %s", action, name, resp.Status)
		}
	}

	nameRE := regexp.MustCompile(`(?m)^Name: (\S+)`)
	// The backend that answered, "" when the request failed
	ask := func(r Route) string {
		port, host := "80", "any"
		if r.Kind == KindTCP {
			port = ServerName(r.Kind, r.ListenPort)[len("tcp-"):]
		} else {
			host = r.Hostnames[0]
		}
		c := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
			DisableKeepAlives: true,
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, network, lbHost+":"+port)
			},
		}}
		resp, err := c.Get("http://" + host + "/")
		if err != nil {
			return ""
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		m := nameRE.FindSubmatch(b)
		if resp.StatusCode != 200 || m == nil {
			return ""
		}
		return string(m[1])
	}

	// settled waits until 12 requests in a row get what they should, from
	// each of want, and then checks 30 more. Main backends come back one by one, as the failures counted
	// against them expire.
	settled := func(when string, want ...string) {
		t.Helper()
		for _, r := range routes {
			// Idle, Caddy's random_choose always takes the first one
			all := len(want)
			if r.Options.Balance == BalanceRandomTwo {
				all = 1
			}
			start, failed, row, seen := time.Now(), 0, 0, map[string]bool{}
			ok := func(name string) bool {
				for _, w := range want {
					if w == name {
						return true
					}
				}
				return false
			}
			for row < 12 || len(seen) < all {
				name := ask(r)
				if name == "app3" && want[0] != "app3" && when != "back" {
					t.Fatalf("%s, %s: the backup answered", when, r.Name)
				}
				if name == "" {
					failed++
				}
				seen[name] = true
				if row++; !ok(name) {
					row, seen = 0, map[string]bool{}
				}
				if time.Since(start) > time.Minute {
					t.Fatalf("%s, %s: still answered by %q", when, r.Name, name)
				}
			}
			took := time.Since(start).Round(100 * time.Millisecond)
			seen = map[string]bool{}
			for range 30 {
				name := ask(r)
				if !ok(name) {
					t.Errorf("%s, %s: answered by %q, want %v", when, r.Name, name, want)
				}
				seen[name] = true
			}
			if len(seen) < all {
				t.Errorf("%s, %s: answered by %s, want each of %v", when, r.Name, keys(seen), want)
			}
			t.Logf("ok   %s, %s: %v (settled in %s, %d failed)", when, r.Name, want, took, failed)
		}
	}

	// The tests after this one need them too; starting one that runs is fine
	defer container("app1", "start")
	defer container("app2", "start")
	settled("all up", "app1", "app2")
	container("app1", "kill")
	settled("app1 down", "app2")
	container("app2", "kill")
	if st.Tiers {
		settled("both down", "app3")
	} else {
		// Each one retries for 5 s before it fails
		for _, r := range routes {
			for range 2 {
				if name := ask(r); name != "" {
					t.Errorf("both down, %s: answered by %q, want a failure", r.Name, name)
				}
			}
		}
		t.Log("ok   both down: requests fail, the backup never answers")
	}
	container("app1", "start")
	container("app2", "start")
	settled("back", "app1", "app2")
}
