package managed

import (
	"context"
	"errors"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/Zeptile/docktrine/internal/wgnet"
)

// outside stands in for the hub, the load balancer and deploys.
type outside struct {
	db *database.DB
	// Runs in the middle of a deploy, whose outcome it is
	deploying func() error
	deployed  []string
	synced    int
}

func (o *outside) ApplyNodeAccess(context.Context, *database.Server) error { return nil }
func (o *outside) SyncServices(context.Context) ([]string, error)          { o.synced++; return nil, nil }
func (o *outside) Apply(context.Context, string) (bool, error)             { return true, nil }
func (o *outside) Push(string)                                             {}

func (o *outside) deploy(spec *manifest.Spec, by string) (*database.Deployment, error) {
	env, err := o.db.GetEnvironment(spec.App, spec.Environment)
	if err != nil {
		return nil, err
	}
	dep, err := o.db.CreateDeployment(env, spec, by)
	if err != nil {
		return nil, err
	}
	o.deployed = append(o.deployed, spec.App+"/"+spec.Environment)
	status, message := database.DeploymentSucceeded, ""
	if o.deploying != nil {
		if err := o.deploying(); err != nil {
			status, message = database.DeploymentFailed, err.Error()
		}
	}
	return dep, o.db.SetDeploymentStatus(dep.ID, status, message)
}

func (o *outside) connect(m *Manager) {
	m.Connect(Outside{Firewall: o, LoadBalancer: o, Deploy: o.deploy, Encrypt: func(s string) ([]byte, error) { return []byte(s), nil },
		Decrypt: func(b []byte) (string, error) { return string(b), nil }})
}

// runs records an environment as deployed.
func runs(t *testing.T, db *database.DB, spec manifest.Spec) *database.Environment {
	t.Helper()
	spec.Image = "nginx"
	env, err := db.UpsertEnvironment(&spec)
	if err != nil {
		t.Fatal(err)
	}
	dep, err := db.CreateDeployment(env, &spec, "test")
	if err == nil {
		err = db.SetDeploymentStatus(dep.ID, database.DeploymentSucceeded, "")
	}
	if err == nil {
		err = db.SetCurrentDeployment(env.ID, dep.ID)
	}
	if err != nil {
		t.Fatal(err)
	}
	return env
}

func networkOn(t *testing.T, db *database.DB) {
	t.Helper()
	networkIn(t, db, "10.88.0.0/16")
}

func networkIn(t *testing.T, db *database.DB, cidr string) {
	t.Helper()
	if err := db.CreateNetwork(&wgnet.Network{CIDR: cidr, ListenPort: 51820, Endpoint: "gw.example.com", MTU: 1420, Keepalive: 25, Enabled: true}, []byte("x")); err != nil {
		t.Fatal(err)
	}
	s, err := db.GetLBSettings()
	if err == nil {
		s.Router = lb.RouterLB
		err = db.SaveLBSettings(s)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// secret is an environment's connection string.
func (d *dockerTest) secret(app, env, key string) string {
	d.Helper()
	values, err := d.db.ManagedLinkSecrets(app, env)
	d.must(err)
	return string(values[key])
}

// as runs a query over TCP with a connection string.
func (d *dockerTest) as(url, query string) (string, error) {
	return d.n.Exec(context.Background(), containerName(d.name, d.get().Primary().Number), "postgres", "psql",
		strings.Replace(url, Hostname(d.name), "127.0.0.1", 1), "-XAtq", "-v", "ON_ERROR_STOP=1", "-c", query)
}

func (d *dockerTest) works(url, query, want string) {
	d.Helper()
	if got, err := d.as(url, query); err != nil || got != want {
		d.Fatalf("%s: %q, %v, want %q", query, got, err, want)
	}
}

func (d *dockerTest) refused(url, query, why string) {
	d.Helper()
	if got, err := d.as(url, query); err == nil || !strings.Contains(err.Error(), why) {
		d.Fatalf("%s: %q, %v, want it refused with %q", query, got, err, why)
	}
}

// done waits for an operation, and returns why it failed.
func (d *dockerTest) done(_ *database.ManagedDatabase, op *database.ManagedOperation, err error) string {
	d.Helper()
	d.must(err)
	d.m.wg.Wait()
	d.expect(database.ManagedRunning)
	if op == nil {
		return ""
	}
	ops, err := d.db.ListManagedOperations(op.DatabaseID, 20)
	d.must(err)
	for _, o := range ops {
		if o.ID == op.ID {
			if o.Status == database.OperationRunning {
				d.Fatalf("not finished: %+v", o)
			}
			return o.Message
		}
	}
	d.Fatal("the operation is gone")
	return ""
}

func (d *dockerTest) ok(db *database.ManagedDatabase, op *database.ManagedOperation, err error) {
	d.Helper()
	if why := d.done(db, op, err); why != "" {
		d.Fatal(why)
	}
}

func (d *dockerTest) linking() {
	o := &outside{db: d.db}
	o.connect(d.m)
	db := d.create("18")
	sum := d.write()
	shop := LinkRequest{App: "shop", Environment: "prod"}
	if why := d.done(d.m.Link(db, shop, "test")); !strings.Contains(why, "private network is off") {
		d.Fatalf("without the network: %q", why)
	}
	if db = d.get(); db.Message != "" {
		d.Errorf("the database blames itself: %q", db.Message)
	}

	// Published now, on the same data. Something else has the first port,
	// if it isn't a test that runs beside this one
	if l, err := net.Listen("tcp", "127.0.0.1:40000"); err == nil {
		defer l.Close()
	}
	networkOn(d.T, d.db)
	runs(d.T, d.db, manifest.Spec{App: "shop", Environment: "prod"})
	d.ok(d.m.Link(db, shop, "test"))
	if got := d.sum(); got != sum {
		d.Errorf("after making the container again %s, want %s", got, sum)
	}
	db = d.get()
	if c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(db.Primary().NodePort)), 5*time.Second); err != nil {
		d.Errorf("its node port: %v", err)
	} else {
		c.Close()
	}
	e, err := d.db.GetManagedEndpoint(db.ID, database.EndpointPrimary)
	d.must(err)
	routes, err := d.db.ListLBRoutes()
	d.must(err)
	if len(routes) != 1 || routes[0].Options.Service != e.Address+":5432" || routes[0].ListenPort != e.GatewayPort ||
		routes[0].Backends[0].Address != "127.0.0.1:"+strconv.Itoa(db.Primary().NodePort) {
		d.Errorf("endpoint %+v, routes %+v", e, routes)
	}
	first := d.secret("shop", "prod", "DATABASE_URL")
	if !strings.HasPrefix(first, "postgresql://shop_a:") || !strings.HasSuffix(first, "@"+d.name+".internal:5432/shop?sslmode=disable") {
		d.Fatalf("the secret is %s", first)
	}
	d.works(first, `CREATE TABLE made AS SELECT 7 AS n; SELECT current_user || ' ' || tableowner FROM pg_tables WHERE tablename = 'made'`, "shop shop")
	// Without its container again: it's published already
	c, err := d.n.cli.ContainerInspect(context.Background(), containerName(d.name, 1))
	d.must(err)
	blog := LinkRequest{App: "blog", Environment: "prod", DBName: "posts", Secret: "PG_URL"}
	d.ok(d.m.Link(db, blog, "test"))
	if again, err := d.n.cli.ContainerInspect(context.Background(), containerName(d.name, 1)); err != nil || again.ID != c.ID {
		d.Errorf("the second link made the container again (%v)", err)
	}

	// Apps can't get at each other, nor at the superuser's
	other := d.secret("blog", "prod", "PG_URL")
	d.works(other, "SELECT current_database()", "posts")
	for _, name := range []string{"shop", "postgres", "template1"} {
		d.refused(strings.Replace(other, "/posts?", "/"+name+"?", 1), "SELECT 1", "permission denied for database")
	}
	d.refused(other, "SET ROLE shop", "permission denied")
	d.refused(strings.Replace(other, "posts_a", "posts_b", 1), "SELECT 1", "password authentication failed")
	d.refused(strings.Replace(other, "posts_a", "posts", 1), "SELECT 1", "password authentication failed")

	// Whose connections there are, while one is open
	open := make(chan struct{})
	go func() { defer close(open); d.as(other, "SELECT pg_sleep(4)") }()
	var apps map[string]int
	for i := 0; i < 15 && apps["posts"] == 0; i++ {
		time.Sleep(200 * time.Millisecond)
		if st := d.m.Status(context.Background(), db)[0]; st.Health != nil {
			apps = st.Health.Apps
		} else {
			d.Fatalf("its health: %+v", st)
		}
	}
	if len(apps) != 1 || apps["posts"] != 1 {
		d.Errorf("connections by app: %v", apps)
	}
	<-open

	// What's asked for wrongly
	for _, c := range []struct {
		req  LinkRequest
		says string
	}{
		{LinkRequest{App: "x", Environment: "prod", DBName: "shop"}, "is shop/prod's"},
		{LinkRequest{App: "shop", Environment: "prod", DBName: "else"}, "already"},
		{LinkRequest{App: "x", Environment: "prod", DBName: "shop_a"}, "_a or _b"},
		{LinkRequest{App: "postgres", Environment: "prod"}, "taken by PostgreSQL"},
		{LinkRequest{App: "x", Environment: "*"}, "one environment"},
	} {
		if _, _, err := d.m.Link(db, c.req, "test"); err == nil || !strings.Contains(err.Error(), c.says) {
			d.Errorf("%+v: %v, want %q", c.req, err, c.says)
		}
	}
	d.must(d.db.SetSecret("theirs", "prod", "DATABASE_URL", []byte("their own")))
	if _, _, err := d.m.Link(db, LinkRequest{App: "theirs", Environment: "prod"}, "test"); err == nil || !strings.Contains(err.Error(), "a secret DATABASE_URL already") {
		d.Errorf("over a secret: %v", err)
	}
	if err := d.db.SetSecret("shop", "prod", "DATABASE_URL", []byte("x")); !errors.Is(err, database.ErrSecretManaged) {
		d.Errorf("setting it by hand: %v", err)
	}
	if _, err := d.db.DeleteSecret("shop", "prod", "DATABASE_URL"); !errors.Is(err, database.ErrSecretManaged) {
		d.Errorf("deleting it by hand: %v", err)
	}
	d.sql("CREATE ROLE byhand SUPERUSER")
	if why := d.done(d.m.Link(db, LinkRequest{App: "byhand", Environment: "prod"}, "test")); !strings.Contains(why, "didn't make") {
		d.Errorf("a role made by hand: %q", why)
	}
	if l, err := d.db.GetManagedLink(db.ID, "byhand", "prod"); err != nil || l == nil || l.DBName != "" {
		d.Errorf("the link keeps a name that isn't its own: %+v, %v", l, err)
	}
	if why := d.done(d.m.Link(db, LinkRequest{App: "byhand", Environment: "prod", DBName: "ownname"}, "test")); why != "" {
		d.Errorf("with another name: %q", why)
	}
	if why := d.done(d.m.Unlink(db, "byhand", "prod", true, "test")); why != "" {
		d.Errorf("unlinking it: %q", why)
	}

	d.rotating(o, db, first)
	d.unlinking(o, db, other)

	// Nothing of a password anywhere it's kept in the open
	ops, err := d.db.ListManagedOperations(db.ID, 50)
	d.must(err)
	logs, err := d.n.logs(context.Background(), containerName(d.name, 1), "all")
	d.must(err)
	for _, op := range ops {
		logs += op.Log + op.Message
	}
	password := strings.Split(strings.TrimPrefix(first, "postgresql://shop_a:"), "@")[0]
	if strings.Contains(logs, password) || strings.Contains(logs, "SCRAM-SHA-256$") {
		d.Error("a password is in the logs")
	}

	// The secrets and routes go with the database
	_, _, err = d.m.Destroy(d.get(), true, "test")
	d.must(err)
	d.m.wg.Wait()
	if s := d.secret("shop", "prod", "DATABASE_URL"); s != "" {
		d.Errorf("a secret of a deleted database: %s", s)
	}
	if routes, err := d.db.ListLBRoutes(); err != nil || len(routes) != 0 {
		d.Errorf("routes of a deleted database: %+v, %v", routes, err)
	}
}

func (d *dockerTest) rotating(o *outside, db *database.ManagedDatabase, first string) {
	// Both work while the app is deployed
	var second string
	o.deploying = func() error {
		second = d.secret("shop", "prod", "DATABASE_URL")
		d.works(first, "SELECT n FROM made", "7")
		d.works(second, "ALTER TABLE made ADD COLUMN by_b int; SELECT n FROM made", "7")
		return nil
	}
	d.ok(d.m.Rotate(db, "shop", "prod", "test"))
	if len(o.deployed) != 1 || !strings.HasPrefix(second, "postgresql://shop_b:") {
		d.Fatalf("deployed %v with %s", o.deployed, second)
	}
	d.refused(first, "SELECT 1", "password authentication failed")
	d.works(second, "SELECT n FROM made", "7")

	// The app doesn't come up with the new one: the old one stays, and
	// rotating again doesn't touch it
	o.deploying = func() error { return errors.New("unhealthy") }
	if why := d.done(d.m.Rotate(db, "shop", "prod", "test")); !strings.Contains(why, "old password still works") {
		d.Fatalf("a failed deploy: %q", why)
	}
	third := d.secret("shop", "prod", "DATABASE_URL")
	if why := d.done(d.m.Rotate(db, "shop", "prod", "test")); !strings.Contains(why, "unhealthy") {
		d.Fatalf("again: %q", why)
	}
	d.works(second, "SELECT n FROM made", "7")
	d.works(third, "SELECT n FROM made", "7")
	o.deploying = nil
	d.ok(d.m.Rotate(db, "shop", "prod", "test"))
	if now := d.secret("shop", "prod", "DATABASE_URL"); now != third {
		d.Errorf("finishing it changed the password once more")
	}
	d.refused(second, "SELECT 1", "password authentication failed")

	// Docktrine dies in the middle
	for _, phase := range []string{"password", "deploy", "retire"} {
		before := d.secret("shop", "prod", "DATABASE_URL")
		d.at(phase, errKilled)
		_, _, err := d.m.Rotate(db, "shop", "prod", "test")
		d.must(err)
		d.m.wg.Wait()
		d.restart()
		d.expect(database.ManagedRunning)
		d.refused(before, "SELECT 1", "password authentication failed")
		d.works(d.secret("shop", "prod", "DATABASE_URL"), "SELECT n FROM made", "7")
	}
}

func (d *dockerTest) unlinking(o *outside, db *database.ManagedDatabase, other string) {
	ctx := context.Background()
	url := d.secret("shop", "prod", "DATABASE_URL")
	cut := make(chan error, 1)
	go func() {
		_, err := d.as(url, "SELECT pg_sleep(120)")
		cut <- err
	}()
	for d.sql(`SELECT count(*) FROM pg_stat_activity WHERE query LIKE '%pg_sleep(120)%' AND usename LIKE 'shop%'`) != "1" {
		time.Sleep(100 * time.Millisecond)
	}
	d.ok(d.m.Unlink(db, "shop", "prod", false, "test"))
	select {
	case err := <-cut:
		if err == nil || !strings.Contains(err.Error(), "terminating connection") {
			d.Errorf("its open connection: %v", err)
		}
	case <-time.After(10 * time.Second):
		d.Error("its open connection wasn't cut")
	}
	d.refused(url, "SELECT 1", "password authentication failed")
	if s := d.secret("shop", "prod", "DATABASE_URL"); s != "" {
		d.Errorf("its secret is still there: %s", s)
	}
	d.works(other, "SELECT 1", "1")

	// A deploy doesn't bring it back, someone does, with its data
	anyone := func(*database.ManagedDatabase) bool { return true }
	declares := &manifest.Spec{App: "shop", Environment: "prod", Databases: []manifest.DatabaseLink{{Name: d.name}}}
	if w, err := d.m.LinkForDeploy(ctx, declares, anyone, "test", true, d.Logf); err != nil || len(w) != 1 || !strings.Contains(w[0], "unlinked by test") {
		d.Errorf("a deploy after it: %v, %v", w, err)
	}
	if _, _, err := d.m.Link(db, LinkRequest{App: "new", Environment: "prod"}, "test"); err != nil {
		d.Fatal(err)
	}
	d.m.wg.Wait()
	d.ok(d.m.Link(db, LinkRequest{App: "shop", Environment: "prod"}, "test"))
	url = d.secret("shop", "prod", "DATABASE_URL")
	d.works(url, "SELECT n FROM made", "7")

	// Previews ask once, and get one each, which goes with them
	preview := &manifest.Spec{App: "shop", Environment: "preview-x", Preview: true, Databases: []manifest.DatabaseLink{{Name: d.name}}}
	runs(d.T, d.db, *preview)
	if w, err := d.m.LinkForDeploy(ctx, preview, nil, "dev", true, d.Logf); err != nil || len(w) != 1 || !strings.Contains(w[0], "pending") {
		d.Errorf("a preview nobody approved: %v, %v", w, err)
	}
	if _, op, err := d.m.Link(db, LinkRequest{App: "shop", Environment: "preview"}, "test"); err != nil || op != nil {
		d.Errorf("approving previews: %+v, %v", op, err)
	}
	if w, err := d.m.LinkForDeploy(ctx, preview, nil, "dev", true, d.Logf); err != nil || len(w) != 0 {
		d.Fatalf("an approved preview: %v, %v", w, err)
	}
	d.works(d.secret("shop", "preview-x", "DATABASE_URL"), "SELECT current_database()", "shop_preview-x")
	env, err := d.db.GetEnvironment("shop", "preview-x")
	d.must(err)
	d.must(d.db.DeleteEnvironment(env.ID))
	if s := d.secret("shop", "preview-x", "DATABASE_URL"); s != "" {
		d.Errorf("the secret of a destroyed preview: %s", s)
	}
	d.m.EnvironmentGone()
	d.m.wg.Wait()
	if n := d.sql(`SELECT (SELECT count(*) FROM pg_database WHERE datname LIKE 'shop_preview%') + (SELECT count(*) FROM pg_roles WHERE rolname LIKE 'shop_preview%')`); n != "0" {
		d.Errorf("%s things of a destroyed preview", n)
	}

	// With its data, also when it was unlinked before
	d.ok(d.m.Unlink(db, "blog", "prod", false, "test"))
	plan, err := d.m.PlanUnlink(db, "blog", "prod", true)
	if err != nil || len(plan.Deletes) != 1 || len(plan.Keeps) != 0 {
		d.Errorf("the plan: %+v, %v", plan, err)
	}
	d.ok(d.m.Unlink(db, "blog", "prod", true, "test"))
	if n := d.sql(`SELECT count(*) FROM pg_database WHERE datname = 'posts'`); n != "0" {
		d.Error("its data is still there")
	}
	if _, _, err := d.m.Unlink(db, "blog", "prod", true, "test"); !errors.Is(err, ErrNotLinked) {
		d.Errorf("unlinking it once more: %v", err)
	}
}

// Docktrine dies at each phase of a link, and goes on with it.
func (d *dockerTest) linkKilled() {
	o := &outside{db: d.db}
	o.connect(d.m)
	db := d.create("18")
	networkOn(d.T, d.db)
	for _, p := range phasesOf(&database.ManagedOperation{Kind: database.OperationLink}) {
		app := "app-" + p.name
		d.at(p.name, errKilled)
		_, _, err := d.m.Link(db, LinkRequest{App: app, Environment: "prod"}, "test")
		d.must(err)
		d.m.wg.Wait()
		if l, err := d.db.GetManagedLink(db.ID, app, "prod"); err != nil || (l.State == database.LinkLinked) != (p.name == "open") {
			d.Errorf("killed at %s: %+v, %v", p.name, l, err)
		}
		d.m = New(d.db, d.m.driver)
		o.connect(d.m)
		d.m.Resume()
		d.m.wg.Wait()
		d.expect(database.ManagedRunning)
		d.works(d.secret(app, "prod", "DATABASE_URL"), "SELECT current_user", app)
	}
	// The network is turned off: a start makes it without its port
	d.must(d.db.DeleteNetwork())
	_, _, err := d.m.Stop(d.get(), "test")
	d.must(err)
	d.m.wg.Wait()
	d.ok(d.m.Start(d.get(), "test"))
	if c, err := d.n.cli.ContainerInspect(context.Background(), containerName(d.name, 1)); err != nil || len(c.HostConfig.PortBindings) != 0 {
		d.Errorf("still published: %+v, %v", c.HostConfig, err)
	}
}
