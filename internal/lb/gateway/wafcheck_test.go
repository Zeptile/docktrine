package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/requests"
)

// checkAdmin is a gateway that's busy for its first checks.
type checkAdmin struct {
	*fakeAdmin
	state    *lb.GatewayState
	stateErr error
	busy     int
	err      error
	short    bool
	got      lb.WAFCheck
	running  atomic.Int32
	together atomic.Bool
}

func (a *checkAdmin) State(context.Context) (*lb.GatewayState, error) { return a.state, a.stateErr }

func (a *checkAdmin) WAFCheck(_ context.Context, w lb.WAFCheck) (*lb.WAFCheckAnswer, error) {
	if a.running.Add(1) > 1 {
		a.together.Store(true)
	}
	defer a.running.Add(-1)
	time.Sleep(time.Millisecond)
	if a.busy > 0 {
		a.busy--
		return nil, &lb.AdminError{Status: 429, Message: "another patch test or check is running"}
	}
	if a.err != nil {
		return nil, a.err
	}
	a.got = w
	out := &lb.WAFCheckAnswer{Results: make([]lb.WAFCheckResult, len(w.Requests.([]requests.Request)))}
	if a.short {
		out.Results = nil
	}
	return out, nil
}

func TestCheckFirewall(t *testing.T) {
	defer func(w, r time.Duration) { wafCheckWait, wafCheckRetry = w, r }(wafCheckWait, wafCheckRetry)
	wafCheckWait, wafCheckRetry = 200*time.Millisecond, 5*time.Millisecond
	ctx := context.Background()
	qs := []requests.Request{{Name: "a", Method: "GET", Target: "/"}}
	route := lb.Route{Kind: lb.KindHTTP, Source: lb.SourceGenerated,
		Firewall: &lb.Firewall{Mode: lb.FirewallOff, Exclusions: []lb.FirewallExclusion{{Rule: 911100, Path: "/api"}}}}
	good := &lb.GatewayState{WAF: true, WAFChecks: true}
	check := func(a *checkAdmin, r lb.Route, on bool) error {
		t.Helper()
		m, db, fake, _ := setup(t)
		a.fakeAdmin = fake
		m.admin = a
		if on {
			turnOn(t, db)
			s, _ := db.GetLBSettings()
			s.Firewall = lb.Firewall{Mode: lb.FirewallDetect, Paranoia: 2}
			if err := db.SaveLBSettings(s); err != nil {
				t.Fatal(err)
			}
		}
		_, err := m.CheckFirewall(ctx, r, qs)
		return err
	}

	// Busy, then free; the route's settings on the default, as block
	a := &checkAdmin{state: good, busy: 3}
	if err := check(a, route, true); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(a.got.Firewall)
	if s := string(b); strings.Contains(s, "handler") || !strings.Contains(s, `"mode":"block"`) || !strings.Contains(s, `"paranoia":2`) ||
		!strings.Contains(s, `"exclusions":[{"path":"/api","rule":911100}]`) {
		t.Errorf("sent %s", s)
	}
	if route.Firewall.Mode != lb.FirewallOff {
		t.Error("changed the route it was given")
	}

	if err := check(&checkAdmin{state: good, busy: 1 << 30}, route, true); !errors.Is(err, ErrWAFCheckBusy) {
		t.Errorf("always busy: %v", err)
	}
	if err := check(&checkAdmin{state: &lb.GatewayState{WAF: true}}, route, true); !errors.Is(err, ErrWAFChecksUnsupported) {
		t.Errorf("an older image: %v", err)
	}
	if err := check(&checkAdmin{stateErr: &lb.AdminError{Status: 404}}, route, true); !errors.Is(err, ErrWAFChecksUnsupported) {
		t.Errorf("an image without a state: %v", err)
	}
	if err := check(&checkAdmin{stateErr: errors.New("connection refused")}, route, true); err == nil || !strings.Contains(err.Error(), "doesn't answer: connection refused") {
		t.Errorf("away: %v", err)
	}
	if err := check(&checkAdmin{state: good}, route, false); !errors.Is(err, ErrOff) {
		t.Errorf("off: %v", err)
	}
	if err := check(&checkAdmin{state: good, short: true}, route, true); err == nil {
		t.Error("an answer without the results passed")
	}
	var refused *lb.AdminError
	if err := check(&checkAdmin{state: good, err: &lb.AdminError{Status: 400, Message: "no"}}, route, true); !errors.As(err, &refused) {
		t.Errorf("refused: %v", err)
	}
	if err := check(&checkAdmin{state: good}, lb.Route{Kind: lb.KindTCP}, true); !errors.Is(err, ErrNoFirewall) {
		t.Errorf("tcp: %v", err)
	}

	// Several at once take turns
	m, db, fake, _ := setup(t)
	a = &checkAdmin{fakeAdmin: fake, state: good}
	m.admin = a
	turnOn(t, db)
	done := make(chan error)
	for range 8 {
		go func() { _, err := m.CheckFirewall(ctx, route, qs); done <- err }()
	}
	for range 8 {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	if a.together.Load() {
		t.Error("two checks ran together")
	}
}
