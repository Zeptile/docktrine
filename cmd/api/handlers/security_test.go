package handlers

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/nodechecks"
	"github.com/gofiber/fiber/v2"
)

func newLimiter() *loginLimiter { return &loginLimiter{attempts: map[string][]time.Time{}} }

func TestLoginLimiterCountsAttemptsMadeAtOnce(t *testing.T) {
	l := newLimiter()
	var wg sync.WaitGroup
	var mu sync.Mutex
	allowed := 0
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, ok := l.take("203.0.113.7", "alex"); ok {
				mu.Lock()
				allowed++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if allowed != loginAttempts {
		t.Errorf("%d attempts got through, want %d", allowed, loginAttempts)
	}
	// Someone else isn't locked out with them
	if _, ok := l.take("203.0.113.8", "sam"); !ok {
		t.Error("another address was refused")
	}
}

func TestLoginLimiterPerAccountAndNetwork(t *testing.T) {
	l := newLimiter()
	allowed := 0
	for i := 0; i < 150; i++ {
		if _, ok := l.take(fmt.Sprintf("203.0.113.%d", i), "alex"); ok {
			allowed++
		}
	}
	if allowed != accountAttempts {
		t.Errorf("%d attempts on one account, want %d", allowed, accountAttempts)
	}
	allowed = 0
	for i := 0; i < 50; i++ {
		if _, ok := l.take(fmt.Sprintf("2001:db8::%x", i), fmt.Sprint("user", i)); ok {
			allowed++
		}
	}
	if allowed != loginAttempts {
		t.Errorf("%d attempts from one IPv6 /64, want %d", allowed, loginAttempts)
	}
}

func TestLoginLimiterForgivesSuccess(t *testing.T) {
	l := newLimiter()
	for i := 0; i < 50; i++ {
		undo, ok := l.take("203.0.113.7", "alex")
		if !ok {
			t.Fatalf("refused after %d right passwords", i)
		}
		undo()
	}
	if len(l.attempts) != 0 {
		t.Errorf("attempts left behind: %v", l.attempts)
	}
}

func as(p *middleware.Principal) fiber.Handler {
	return func(c *fiber.Ctx) error {
		c.Locals("principal", p)
		return c.Next()
	}
}

func send(t *testing.T, app *fiber.App, method, path, body string) int {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req, -1)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode
}

func TestContainerVolumesNeedHostAccess(t *testing.T) {
	h, _ := testJoinHandler(t)
	app := fiber.New()
	app.Use(as(principal(access.RoleDeployer)))
	app.Post("/create", h.CreateContainer)
	for _, volume := range []string{"/:/host", "/var/run/docker.sock:/var/run/docker.sock", "gitea-data:/x"} {
		if got := send(t, app, "POST", "/create", `{"name":"x","image":"busybox","volumes":["`+volume+`"]}`); got != 403 {
			t.Errorf("%s: status %d, want 403", volume, got)
		}
	}
}

func TestMovingANodeNeedsEveryNode(t *testing.T) {
	h, _ := testJoinHandler(t)
	if err := h.db.CreateServer(&database.Server{Name: "web-01", Host: "ssh://docktrine@10.0.0.5"}); err != nil {
		t.Fatal(err)
	}
	onNode := &middleware.Principal{
		User: &database.User{Username: "scoped"},
		Access: &access.Set{Grants: []access.Grant{{
			Scope: access.Scope{Kind: "server", Server: "web-01"}, Role: access.RoleAdmin,
			Permissions: access.BuiltinPermissions(access.RoleAdmin),
		}}},
	}
	cases := []struct {
		name string
		p    *middleware.Principal
		body string
		want int
	}{
		{"description", onNode, `{"description":"front"}`, 200},
		{"the gateway's socket", onNode, `{"host":"unix:///var/run/docker.sock"}`, 403},
		{"another node", onNode, `{"host":"ssh://docktrine@10.0.0.6"}`, 403},
		{"another node's ingress", onNode, `{"ingress_host":"10.0.0.6","ingress_port":80}`, 403},
		{"an admin", principal(access.RoleAdmin), `{"host":"ssh://docktrine@10.0.0.6"}`, 200},
		{"an admin, open Docker port", principal(access.RoleAdmin), `{"host":"tcp://10.0.0.6:2375"}`, 400},
	}
	for _, c := range cases {
		app := fiber.New()
		app.Use(as(c.p))
		app.Put("/nodes/:name", h.UpdateServer)
		if got := send(t, app, "PUT", "/nodes/web-01", c.body); got != c.want {
			t.Errorf("%s: status %d, want %d", c.name, got, c.want)
		}
	}
}

func TestExposureWarnings(t *testing.T) {
	got := nodechecks.APIWarnings([]string{
		"WARNING: No swap limit support",
		"WARNING: API is accessible on http://0.0.0.0:2375 without encryption.",
		"[DEPRECATION NOTICE]: API is accessible on http://0.0.0.0:2375 without encryption.",
	})
	if len(got) != 2 {
		t.Errorf("got %v", got)
	}
}
