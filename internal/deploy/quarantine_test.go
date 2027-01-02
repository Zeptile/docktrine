package deploy

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/links"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/Zeptile/docktrine/internal/wgnet"
)

// quarantineFixture is an environment with two replicas on nodes whose
// Docker doesn't answer.
func quarantineFixture(t *testing.T) (*keeperFixture, *Deployer) {
	t.Helper()
	spec := &manifest.Spec{App: "web", Environment: "prod", Image: "web:1", Replicas: 2, Secrets: []string{"TOKEN"}}
	f := newKeeperFixture(t, spec, "n1", "n2")
	if _, err := f.db.Exec(`UPDATE servers SET host = 'tcp://127.0.0.1:1'`); err != nil {
		t.Fatal(err)
	}
	var err error
	if f.env, err = f.db.GetEnvironment("web", "prod"); err != nil {
		t.Fatal(err)
	}
	return f, f.k.d
}

func (f *keeperFixture) quarantine() *database.Quarantine {
	f.t.Helper()
	q, err := f.db.GetQuarantine(f.env.ID)
	if err != nil {
		f.t.Fatal(err)
	}
	return q
}

func TestQuarantineUnreachable(t *testing.T) {
	f, d := quarantineFixture(t)
	q, err := d.Quarantine(f.env, "odd traffic", "ana")
	if err != nil {
		t.Fatal(err)
	}
	if q.State != database.QuarantineOn || q.By != "ana" || q.Reason != "odd traffic" || len(q.Nodes) != 2 {
		t.Fatalf("%+v", q)
	}
	for _, n := range q.Nodes {
		if n.Done || !strings.Contains(n.Error, "can't be reached") {
			t.Errorf("%s isn't said to be unreachable: %+v", n.Server, n)
		}
	}
	v, err := d.ViewQuarantine(f.env)
	if err != nil {
		t.Fatal(err)
	}
	if !v.Quarantined || v.Complete || v.Reads.NodeKnown || !slices.Equal(v.Reads.Secrets, []string{"TOKEN"}) {
		t.Errorf("%+v", v)
	}
	// Again is the same one
	if q, err = d.Quarantine(f.env, "again", "bob"); err != nil || q.By != "ana" {
		t.Errorf("%+v %v", q, err)
	}

	// Lifted, it isn't over until its nodes were reached
	if q, err = d.LiftQuarantine(f.env, "bob"); err != nil || q == nil || q.State != database.QuarantineLifting || len(q.Nodes) != 2 {
		t.Fatalf("%+v %v", q, err)
	}
	if err := d.liftable(f.env); err == nil || !strings.Contains(err.Error(), "lifted already") {
		t.Error(err)
	}
	// A node that was removed from Docktrine doesn't hold it up
	for _, n := range []string{"n1", "n2"} {
		if err := f.db.DeleteServer(n); err != nil {
			t.Fatal(err)
		}
	}
	d.settleQuarantines()
	if q := f.quarantine(); q != nil {
		t.Errorf("not over: %+v", q)
	}
	if err := d.liftable(f.env); !errors.Is(err, ErrNotQuarantined) {
		t.Error(err)
	}
}

func TestQuarantineRefuses(t *testing.T) {
	f, d := quarantineFixture(t)
	if _, err := d.Quarantine(f.env, "", "ana"); err != nil {
		t.Fatal(err)
	}
	refused := func(what string, err error) {
		t.Helper()
		var q *QuarantinedError
		if !errors.As(err, &q) {
			t.Errorf("%s isn't refused: %v", what, err)
		}
	}
	_, err := d.Start(f.dep.Spec, "test", true)
	refused("a deploy", err)
	_, err = d.Rollback(f.env, f.dep.ID, "test", Access{})
	refused("a rollback", err)
	_, err = d.Scale(f.env, 1, nil, "test", Access{}, false)
	refused("scaling", err)
	_, err = d.BackupNow(f.env, "test")
	refused("a backup", err)
	_, err = d.Restore(&database.Backup{App: "web", Environment: "prod", Server: "n1", Status: database.BackupSucceeded,
		Path: BackupsDir() + "/web-prod/20260101-000000"}, RestoreOptions{CreatedBy: "test", HostAccess: true})
	refused("a restore", err)
	_, err = d.Destroy(f.env, true, true, false)
	refused("destroying it", err)

	// Another environment of the app isn't
	other := *f.dep.Spec
	other.Environment, other.Replicas, other.Node = "dev", 0, "n1"
	if _, err := d.Start(&other, "test", true); err != nil {
		t.Error(err)
	}
	d.Wait()

	// Nor is an expired preview reaped
	if _, err := f.db.Exec(`UPDATE environments SET is_preview = 1, expires_at = ? WHERE id = ?`, time.Now().Add(-time.Hour).UTC(), f.env.ID); err != nil {
		t.Fatal(err)
	}
	d.reapPreviews()
	if e, err := f.db.GetEnvironment("web", "prod"); e == nil || err != nil {
		t.Errorf("the janitor destroyed it: %v", err)
	}
}

func TestQuarantineKeeper(t *testing.T) {
	f, d := quarantineFixture(t)
	if _, err := d.Quarantine(f.env, "", "ana"); err != nil {
		t.Fatal(err)
	}
	f.dark["n2"] = true
	f.status("n2", wgnet.StatusDown)
	if p := f.passes(15 * time.Minute); p != nil {
		t.Fatalf("a replica in quarantine was replaced: %s", p.sched.Describe())
	}
	open, err := f.db.ListAlerts(false, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range open {
		if slices.Contains(AlertKinds, a.Kind) {
			t.Errorf("an alert for what's down on purpose: %+v", a)
		}
	}
	// Once it's lifted, the lost one is
	if _, err := d.LiftQuarantine(f.env, "ana"); err != nil {
		t.Fatal(err)
	}
	if p := f.passes(2 * time.Minute); p == nil || len(p.starts) != 1 || p.starts[0].Server != "n3" {
		t.Errorf("the lost replica isn't replaced after lifting: %+v", p)
	}
}

func TestQuarantineRoutes(t *testing.T) {
	d, f, r := routerFixture(t)
	if err := d.db.SetDeploymentStatus(r.deploymentID, database.DeploymentSucceeded, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := d.db.Exec(`UPDATE servers SET host = 'tcp://127.0.0.1:1'`); err != nil {
		t.Fatal(err)
	}
	router, err := d.router()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := router.Routes(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	enabled := func() bool {
		t.Helper()
		routes, err := d.db.ListLBRoutes()
		if err != nil {
			t.Fatal(err)
		}
		if routes, err = d.PrepareRoutes(routes); err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(routes, func(r lb.Route) bool { return r.Source == lb.SourceGenerated })
		return routes[i].Enabled
	}
	if !enabled() {
		t.Fatal("off before")
	}
	f.applied = nil
	f.err = errors.New("no answer")
	q, err := d.Quarantine(r.env, "", "ana")
	if err != nil {
		t.Fatal(err)
	}
	if enabled() || len(f.applied) != 1 {
		t.Errorf("its route goes on: %v", f.applied)
	}
	if q.RoutesDone || !strings.Contains(q.RoutesError, "no answer") {
		t.Errorf("a gateway that doesn't answer isn't said: %+v", q)
	}
	// Tried again until it works, then left alone
	f.err = nil
	d.settleQuarantines()
	d.settleQuarantines()
	if q, _ = d.db.GetQuarantine(r.env.ID); !q.RoutesDone || q.RoutesError != "" || len(f.applied) != 2 {
		t.Errorf("%+v %v", q, f.applied)
	}
	if _, err := d.LiftQuarantine(r.env, "ana"); err != nil {
		t.Fatal(err)
	}
	if !enabled() || len(f.applied) != 3 {
		t.Errorf("its route stays off: %v", f.applied)
	}
}

// The deploy that lifts it decides, also when Docktrine restarted in it.
func TestQuarantineCleanDeploy(t *testing.T) {
	f, d := quarantineFixture(t)
	if _, err := d.LiftWithDeploy(f.env, "ana", Access{}); !errors.Is(err, ErrNotQuarantined) {
		t.Error(err)
	}
	for _, status := range []string{database.DeploymentFailed, database.DeploymentSucceeded} {
		if _, err := d.Quarantine(f.env, "why", "ana"); err != nil {
			t.Fatal(err)
		}
		dep := f.deployment(f.dep.Spec)
		f.db.SetDeploymentStatus(dep.ID, database.DeploymentRunning, "")
		if err := f.db.SetQuarantineState(f.env.ID, database.QuarantineDeploying, "bob", dep.ID, time.Now()); err != nil {
			t.Fatal(err)
		}
		d.settleQuarantines()
		if q := f.quarantine(); q.State != database.QuarantineDeploying {
			t.Fatalf("while it deploys: %+v", q)
		}
		f.db.SetDeploymentStatus(dep.ID, status, "")
		d.settleQuarantines()
		q := f.quarantine()
		if status == database.DeploymentFailed && (q.State != database.QuarantineOn || q.LiftedBy != "" || q.Reason != "why") {
			t.Errorf("a failed deploy lifted it: %+v", q)
		}
		if status == database.DeploymentSucceeded && (q.State != database.QuarantineLifting || q.LiftedBy != "bob" || *q.DeploymentID != dep.ID) {
			t.Errorf("a deploy that succeeded didn't lift it: %+v", q)
		}
	}
}

func TestQuarantineReads(t *testing.T) {
	f, d := quarantineFixture(t)
	api, err := f.db.UpsertEnvironment(&manifest.Spec{App: "api", Environment: "prod", Node: "n1"})
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range []struct {
		env  *database.Environment
		spec *manifest.Spec
	}{
		{api, &manifest.Spec{App: "api", Environment: "prod", Node: "n1", Image: "api:1",
			Private: []manifest.PrivateService{{Port: 80, Allow: []string{"web/prod"}}}}},
		{f.env, &manifest.Spec{App: "web", Environment: "prod", Image: "web:1", Uses: []string{"api/prod", "gone/prod"}}},
	} {
		dep, err := f.db.CreateDeployment(x.env, x.spec, "test")
		if err != nil {
			t.Fatal(err)
		}
		if err := f.db.SetCurrentDeployment(x.env.ID, dep.ID); err != nil {
			t.Fatal(err)
		}
	}
	env, err := f.db.GetEnvironment("web", "prod")
	if err != nil {
		t.Fatal(err)
	}
	v, err := d.ViewQuarantine(env)
	if err != nil {
		t.Fatal(err)
	}
	if want := []links.Ref{{App: "api", Environment: "prod"}}; !slices.Equal(v.Reads.Links, want) || v.Quarantined || v.Quarantine != nil {
		t.Errorf("%+v", v)
	}
}
