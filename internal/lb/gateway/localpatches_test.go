package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/lb/patches"
)

// patchAdmin is a gateway that takes local patches; its patch tests
// refuse whatever has "exploit" in its target.
type patchAdmin struct {
	*fakeAdmin
	tests int
}

func (a *patchAdmin) State(context.Context) (*lb.GatewayState, error) {
	return &lb.GatewayState{Tiers: true, WAF: true, PatchSets: true, PatchSet: "bundled", LocalPatches: true}, nil
}

func (a *patchAdmin) PatchTest(_ context.Context, t lb.PatchTest) (*lb.PatchTestAnswer, error) {
	a.tests++
	out := &lb.PatchTestAnswer{}
	for _, r := range t.Requests {
		res := lb.PatchTestResult{Name: r.Name, Status: 200, Passed: true, Events: []lb.WAFEvent{}}
		if strings.Contains(r.Target, "exploit") {
			res.Status, res.Passed = 403, false
			res.Events = []lb.WAFEvent{{RuleID: 4000100, Message: "Virtual patch " + t.Patch.ID, Variable: "ARGS:cmd", Value: "exploit"}}
		}
		out.Results = append(out.Results, res)
	}
	return out, nil
}

func testFile(id string) *patches.File {
	return &patches.File{ID: id, CVEs: []string{"CVE-2024-1234"}, Title: "Example RCE", Software: "Example", Versions: []string{"< 2.0"},
		Sources: []patches.Source{{Kind: "advisory", URL: "https://example.com/advisory"}},
		Tests: patches.Tests{
			Caught: []patches.Request{{Name: "the exploit", Method: "GET", Target: "/run?cmd=exploit"}},
			Pass:   []patches.Request{{Name: "a look-alike", Method: "GET", Target: "/run?cmd=list"}},
		},
		Rules: `SecRule ARGS:cmd "@streq exploit" "id:4000100,phase:1,deny,status:403,log,msg:'x',tag:'virtual-patch'"`}
}

func TestLocalPatches(t *testing.T) {
	defer patches.SetLocal(nil)
	m, db, fake, _ := setup(t)
	admin := &patchAdmin{fakeAdmin: fake}
	m.admin = admin
	ctx := context.Background()
	turnOn(t, db)
	addRoute(t, db, "shop.example.com")
	if err := m.Reconcile(ctx, "test"); err != nil {
		t.Fatal(err)
	}

	// The test: caught, look-alikes and the corpus
	r, err := m.TestPatch(ctx, testFile("LP-0001"))
	if err != nil || !r.Passed || r.Caught != (TestCount{1, 1}) || r.Pass != (TestCount{1, 1}) || r.Corpus.Total != len(patches.Corpus()) {
		t.Fatalf("%+v %v", r, err)
	}
	bad := testFile("LP-0001")
	bad.Tests.Pass = append(bad.Tests.Pass, patches.Request{Name: "caught by mistake", Method: "GET", Target: "/exploit-docs"})
	bad.Tests.Caught = append(bad.Tests.Caught, patches.Request{Name: "missed", Method: "GET", Target: "/run?cmd=other"})
	if r, err := m.TestPatch(ctx, bad); err != nil || r.Passed || len(r.Failures) != 2 {
		t.Fatalf("%+v %v", r, err)
	}

	// A failed test adds nothing; a VP- ID isn't local
	if plan, err := m.AddLocalPatch(ctx, bad, 0, "admin", false); !errors.Is(err, ErrPatchTestFailed) || plan.Test == nil {
		t.Fatalf("%+v %v", plan, err)
	}
	if _, err := m.AddLocalPatch(ctx, testFile("VP-0001"), 0, "admin", false); !errors.Is(err, patches.ErrNotLocal) {
		t.Fatal(err)
	}

	// Dry run: nothing in the config
	plan, err := m.AddLocalPatch(ctx, testFile("LP-0001"), 0, "admin", true)
	if err != nil || len(plan.Routes) != 1 || plan.Routes[0].Mode != lb.FirewallDetect || !plan.DryRun {
		t.Fatalf("%+v %v", plan, err)
	}
	if strings.Contains(string(fake.running), "LP-0001") {
		t.Fatal("a dry run applied it")
	}

	plan, err = m.AddLocalPatch(ctx, testFile("LP-0001"), 2*time.Hour, "admin", false)
	if err != nil || !plan.Loaded {
		t.Fatalf("%+v %v", plan, err)
	}
	local := runningLocal(t, fake)
	if len(local) != 1 || local[0].ID != "LP-0001" || !local[0].Detect {
		t.Fatalf("running %+v", local)
	}
	if h := history(t, m); h[0].Cause != "patch:LP-0001" {
		t.Errorf("cause %q", h[0].Cause)
	}
	if !patches.Known("LP-0001") {
		t.Error("LP-0001 can't be turned off on a route")
	}
	if _, err := m.AddLocalPatch(ctx, testFile("LP-0001"), 0, "admin", false); err == nil || !strings.Contains(err.Error(), "LP-0002") {
		t.Errorf("added twice: %v", err)
	}

	// Out of detect once its time is over, once
	if err := m.PromoteLocalPatches(ctx, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if p, _ := db.GetLocalPatch("LP-0001"); p.PromotedAt != nil {
		t.Fatal("promoted early")
	}
	later := time.Now().Add(3 * time.Hour)
	if err := m.PromoteLocalPatches(ctx, later); err != nil {
		t.Fatal(err)
	}
	if p, _ := db.GetLocalPatch("LP-0001"); p.PromotedAt == nil {
		t.Fatal("not promoted")
	}
	if err := m.Reconcile(ctx, "patch:LP-0001"); err != nil {
		t.Fatal(err)
	}
	if l := runningLocal(t, fake); len(l) != 1 || l[0].Detect {
		t.Fatalf("promoted, but running %+v", l)
	}
	audit, _ := db.ListAudit(database.AuditFilter{Action: "firewall.patch.promote"})
	if len(audit) != 1 || audit[0].Target != "patch:LP-0001" {
		t.Fatalf("audit %+v", audit)
	}

	// Off, then removed
	if _, err := m.SetLocalPatch(ctx, "LP-0001", false, false); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(fake.running), "LP-0001") {
		t.Error("off, but running")
	}
	if _, err := m.SetLocalPatch(ctx, "LP-0001", true, false); err != nil || len(runningLocal(t, fake)) != 1 {
		t.Fatal(err)
	}
	if _, err := m.RemoveLocalPatch(ctx, "LP-0001", false); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(fake.running), lb.PatchSetApp) {
		t.Error("removed, but the app is still there")
	}
	if next, _ := m.NextLocalPatchID(); next != "LP-0001" {
		t.Errorf("next %s", next)
	}
}

type runningPatch struct {
	ID     string `json:"id"`
	Detect bool   `json:"detect"`
}

func runningLocal(t *testing.T, fake *fakeAdmin) []runningPatch {
	t.Helper()
	var c struct {
		Apps map[string]struct {
			Version string         `json:"version"`
			Local   []runningPatch `json:"local"`
		} `json:"apps"`
	}
	if err := json.Unmarshal(fake.running, &c); err != nil {
		t.Fatal(err)
	}
	app := c.Apps[lb.PatchSetApp]
	if app.Version != "" {
		t.Errorf("a version with no fetched set: %q", app.Version)
	}
	return app.Local
}
