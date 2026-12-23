package gateway

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
)

// banAdmin is a gateway with bans, kept in memory as the module does.
type banAdmin struct {
	*fakeAdmin
	started time.Time
	policy  *lb.BanPolicy
	bans    map[string]lb.Ban
	seq     uint64
	puts    int
	fail    error
}

func (a *banAdmin) restart() {
	a.started, a.policy, a.bans, a.seq = a.started.Add(time.Hour), nil, map[string]lb.Ban{}, 0
}

// ban is one the gateway makes.
func (a *banAdmin) ban(address string, since time.Time, length time.Duration, count int) {
	a.seq++
	a.bans[address] = lb.Ban{Address: address, Since: since, Until: since.Add(length), Count: count,
		Reason: "20 refused requests in 10m", Route: "7", RequestID: "id-" + address, Seq: a.seq}
}

func (a *banAdmin) Bans(_ context.Context, after uint64) (*lb.BanPage, error) {
	if a.fail != nil {
		return nil, a.fail
	}
	p := &lb.BanPage{Started: a.started}
	if a.policy != nil {
		p.Policy = a.policy.Hash
	}
	for _, b := range a.bans {
		if b.Seq > after {
			p.Bans = append(p.Bans, b)
		}
	}
	slices.SortFunc(p.Bans, func(x, y lb.Ban) int { return int(x.Seq) - int(y.Seq) })
	// Pages of two
	if len(p.Bans) > 2 {
		p.Bans, p.More = p.Bans[:2], true
	}
	return p, nil
}

func (a *banAdmin) PutBans(_ context.Context, policy *lb.BanPolicy, bans []lb.Ban) error {
	if a.fail != nil {
		return a.fail
	}
	a.puts++
	if policy != nil {
		a.policy = policy
	}
	for _, b := range bans {
		if a.bans[b.Address].Since.After(b.Since) {
			continue
		}
		a.seq++
		b.Seq = a.seq
		a.bans[b.Address] = b
	}
	return nil
}

func (a *banAdmin) LiftBan(_ context.Context, address string) error {
	if a.fail != nil {
		return a.fail
	}
	delete(a.bans, address)
	return nil
}

func bansSetup(t *testing.T, on bool) (*Manager, *database.DB, *banAdmin) {
	m, db, fake, _ := setup(t)
	a := &banAdmin{fakeAdmin: fake, started: time.Unix(1000, 0), bans: map[string]lb.Ban{}}
	m.admin = a
	s := lb.DefaultSettings()
	s.Router, s.Bans.Enabled = lb.RouterLB, on
	s.Bans.Allow, s.TrustedProxies = []string{"198.51.100.1/32"}, []string{"192.0.2.0/24"}
	if err := db.SaveLBSettings(s); err != nil {
		t.Fatal(err)
	}
	return m, db, a
}

func banned(t *testing.T, m *Manager) []string {
	t.Helper()
	list, n, err := m.Bans(context.Background(), "", 0)
	if err != nil || n != len(list) {
		t.Fatal(n, len(list), err)
	}
	out := []string{}
	for _, b := range list {
		out = append(out, b.Address)
	}
	slices.Sort(out)
	return out
}

func TestBansSurviveAGatewayRestart(t *testing.T) {
	m, _, a := bansSetup(t, true)
	ctx, now := context.Background(), time.Now()
	for _, ip := range []string{"203.0.113.1", "203.0.113.2", "203.0.113.3"} {
		a.ban(ip, now, time.Hour, 2)
	}
	a.ban("203.0.113.4", now.Add(-2*time.Hour), time.Hour, 3)
	if err := m.SyncBans(ctx); err != nil {
		t.Fatal(err)
	}
	if a.policy == nil || !a.policy.Enabled || !slices.Equal(a.policy.Never, []string{"198.51.100.1/32", "192.0.2.0/24"}) {
		t.Fatalf("policy %+v", a.policy)
	}
	if got := banned(t, m); len(got) != 3 {
		t.Fatalf("banned %v", got)
	}
	// Nothing new: nothing sent
	puts := a.puts
	if err := m.SyncBans(ctx); err != nil || a.puts != puts {
		t.Fatalf("%d puts for nothing, %v", a.puts-puts, err)
	}
	a.restart()
	if err := m.SyncBans(ctx); err != nil {
		t.Fatal(err)
	}
	// The one that ended too: its visitor's next is longer
	if len(a.bans) != 4 || a.bans["203.0.113.1"].Count != 2 || a.bans["203.0.113.4"].Count != 3 || a.policy == nil {
		t.Fatalf("after the restart: %+v", a.bans)
	}

	// A gateway that fails halfway gets everything the next time
	a.restart()
	if _, err := m.db.Exec(`UPDATE lb_settings SET trusted_proxies = '[]'`); err != nil {
		t.Fatal(err)
	}
	a.fail = errors.New("no answer")
	if m.SyncBans(ctx) == nil {
		t.Fatal("no error")
	}
	a.fail = nil
	if err := m.SyncBans(ctx); err != nil || len(a.bans) != 4 {
		t.Fatalf("%v %+v", err, a.bans)
	}

	// Docktrine restarted, the gateway didn't
	m2 := New(m.db, m.opts, a, m.runtime)
	a.ban("203.0.113.5", now, time.Hour, 1)
	if got := banned(t, m2); len(got) != 4 {
		t.Fatalf("banned %v", got)
	}
}

func TestBansAddedAndLifted(t *testing.T) {
	m, _, a := bansSetup(t, true)
	ctx := context.Background()
	b, err := m.AddBan(ctx, "203.0.113.1", "scraper", "ana", time.Hour)
	if err != nil || b.Pending || !b.Manual || b.CreatedBy != "ana" || a.bans["203.0.113.1"].Reason != "scraper" {
		t.Fatalf("%+v %v", b, err)
	}
	// Read back from the gateway, it keeps who made it
	m.SyncBans(ctx)
	if list, _, _ := m.Bans(ctx, "203.0.113.1", 0); len(list) != 1 || list[0].CreatedBy != "ana" {
		t.Fatalf("%+v", list)
	}
	var refused *BanRefused
	for _, ip := range []string{"198.51.100.1", "192.0.2.7", "10.0.0.1"} {
		if _, err := m.AddBan(ctx, ip, "", "ana", time.Hour); !errors.As(err, &refused) {
			t.Errorf("%s: %v", ip, err)
		}
	}

	// One made since the last exchange is lifted too
	a.ban("203.0.113.2", time.Now(), time.Hour, 1)
	if l, err := m.LiftBans(ctx, "203.0.113.2"); err != nil || l.Lifted != 1 || l.Pending || len(a.bans) != 1 {
		t.Fatalf("%+v %v", l, err)
	}
	if l, err := m.LiftBans(ctx, "203.0.113.9"); err != nil || l.Lifted != 0 {
		t.Fatalf("%+v %v", l, err)
	}

	// A gateway that doesn't answer gets both later, and what it says
	// meanwhile doesn't bring the lifted one back
	a.fail = errors.New("no answer")
	if l, err := m.LiftBans(ctx, "203.0.113.1"); err != nil || l.Lifted != 1 || !l.Pending {
		t.Fatalf("%+v %v", l, err)
	}
	if b, err := m.AddBan(ctx, "203.0.113.3", "", "ana", time.Hour); err != nil || !b.Pending {
		t.Fatalf("%+v %v", b, err)
	}
	if got := banned(t, m); !slices.Equal(got, []string{"203.0.113.3"}) {
		t.Fatalf("banned %v", got)
	}
	a.fail = nil
	m.bans.seq = 0
	if err := m.SyncBans(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := a.bans["203.0.113.1"]; ok || len(a.bans) != 1 {
		t.Fatalf("gateway has %+v", a.bans)
	}
	a.ban("203.0.113.4", time.Now(), time.Hour, 1)
	if l, err := m.LiftBans(ctx, ""); err != nil || l.Lifted != 2 || len(a.bans) != 0 || len(banned(t, m)) != 0 {
		t.Fatalf("%+v %v %+v", l, err, a.bans)
	}
}

func TestBansOff(t *testing.T) {
	m, db, a := bansSetup(t, false)
	ctx := context.Background()
	if err := m.SyncBans(ctx); err != nil || a.puts != 0 {
		t.Fatalf("%d puts while never on, %v", a.puts, err)
	}
	if _, err := m.AddBan(ctx, "203.0.113.1", "", "ana", time.Hour); !errors.Is(err, ErrBansOff) {
		t.Fatal(err)
	}
	// Turned off after a while: the gateway's told
	s, _ := db.GetLBSettings()
	s.Bans.Enabled = true
	db.SaveLBSettings(s)
	m.SyncBans(ctx)
	s.Bans.Enabled = false
	db.SaveLBSettings(s)
	if err := m.SyncBans(ctx); err != nil || a.policy == nil || a.policy.Enabled {
		t.Fatalf("%+v %v", a.policy, err)
	}
	// An image without bans
	a.fail = &lb.AdminError{Status: 404}
	if err := m.SyncBans(ctx); err != nil {
		t.Fatal(err)
	}
}

// Safe mode lets everyone in, whatever bans say.
func TestSafeModeHasNoBans(t *testing.T) {
	m, db, _ := bansSetup(t, true)
	s, _ := db.GetLBSettings()
	s.Bans.OwnHostnames = true
	db.SaveLBSettings(s)
	r := addRoute(t, db, "d.example.com")
	if _, err := db.Exec(`UPDATE lb_routes SET source = 'system' WHERE id = ?`, r.ID); err != nil {
		t.Fatal(err)
	}
	m.canBan = true
	s, err := m.settings()
	if err != nil {
		t.Fatal(err)
	}
	for safe, want := range map[bool]bool{false: true, true: false} {
		config, err := m.render(s, safe)
		if err != nil || strings.Contains(string(config), lb.BanHandler) != want {
			t.Errorf("safe %v: %v", safe, err)
		}
	}
}

func TestPruneBans(t *testing.T) {
	_, db, _ := bansSetup(t, true)
	now := time.Now()
	db.SaveGatewayBans([]lb.Ban{{Address: "203.0.113.1", Since: now.Add(-9 * 24 * time.Hour), Until: now.Add(-lb.BanForget - time.Minute)},
		{Address: "203.0.113.2", Since: now.Add(-time.Hour), Until: now.Add(-time.Minute)}})
	if err := db.PruneBans(now); err != nil {
		t.Fatal(err)
	}
	if list, err := db.ListBans(database.BanFilter{}); err != nil || len(list) != 1 || list[0].Address != "203.0.113.2" {
		t.Fatalf("%+v %v", list, err)
	}
}
