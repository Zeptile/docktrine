package managed

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/manifest"
)

func ptr(s string) *string { return &s }

// url is a person's connection string: the network is off in these tests.
func (d *dockerTest) url(p *NewPassword) string {
	d.Helper()
	return d.m.driver.URL(Hostname(d.name), d.m.driver.Port(), p.Database, p.User, p.Password)
}

func (d *dockerTest) refusal(err error, says string) {
	d.Helper()
	var refused *RefusedError
	if !errors.As(err, &refused) || !strings.Contains(err.Error(), says) || strings.Contains(err.Error(), "psql:") {
		d.Errorf("%v, want it refused with %q", err, says)
	}
}

func (d *dockerTest) invalid(err error, says string) {
	d.Helper()
	var invalid *InvalidError
	if !errors.As(err, &invalid) || !strings.Contains(err.Error(), says) {
		d.Errorf("%v, want it invalid with %q", err, says)
	}
}

// contents adds databases, users and extensions next to a linked app's.
func (d *dockerTest) contents() {
	ctx := context.Background()
	networkOn(d.T, d.db)
	(&outside{db: d.db}).connect(d.m)
	runs(d.T, d.db, manifest.Spec{App: "shop", Environment: "prod"})
	db := d.create("18")
	d.expect(database.ManagedRunning)
	if why := d.done(d.m.Link(db, LinkRequest{App: "shop", Environment: "prod"}, "test")); why != "" {
		d.Fatal(why)
	}
	shop := d.secret("shop", "prod", "DATABASE_URL")
	d.works(shop, "CREATE TABLE orders (id serial PRIMARY KEY, what text); INSERT INTO orders (what) VALUES ('tea')", "")
	d.works(shop, "CREATE SCHEMA old; CREATE TABLE old.orders (id int)", "")

	// Users: read, and read and write, on what is there and what comes
	reader, err := d.m.AddUser(ctx, db, UserRequest{Name: "maria", Database: "shop", Limit: 2})
	d.must(err)
	if reader.URL != d.url(reader) {
		d.Errorf("the connection string: %s", strings.ReplaceAll(reader.URL, reader.Password, "…"))
	}
	writer, err := d.m.AddUser(ctx, db, UserRequest{Name: "import-tool", Database: "shop", Rights: RightsWrite})
	d.must(err)
	d.works(shop, "CREATE TABLE later (id serial, n int); CREATE SCHEMA newer; CREATE TABLE newer.t (id int)", "")
	d.works(d.url(reader), "SELECT what FROM orders", "tea")
	d.works(d.url(reader), "SELECT (SELECT count(*) FROM later) + (SELECT count(*) FROM old.orders) + (SELECT count(*) FROM newer.t)", "0")
	d.refused(d.url(reader), "INSERT INTO orders (what) VALUES ('x')", "permission denied for table orders")
	d.refused(d.url(reader), "SELECT * FROM pg_authid", "permission denied")
	d.refused(d.url(reader), "CREATE TABLE mine (id int)", "permission denied")
	d.works(d.url(writer), "INSERT INTO orders (what) VALUES ('milk'); INSERT INTO later (n) VALUES (1); SELECT count(*) FROM orders", "2")
	d.refused(d.url(writer), "DROP TABLE orders", "must be owner")
	d.refused(d.url(writer), "SET ROLE shop", "permission denied")
	other := strings.Replace(d.url(reader), "/shop?", "/postgres?", 1)
	d.refused(other, "SELECT 1", "permission denied for database")

	// What can't be
	for _, name := range []string{"", "Maria", "pg_x", "shop_a", "postgres"} {
		_, err = d.m.AddUser(ctx, db, UserRequest{Name: name, Database: "shop"})
		d.invalid(err, "user")
	}
	_, err = d.m.AddUser(ctx, db, UserRequest{Name: "maria", Database: "shop"})
	d.refusal(err, "already exists")
	_, err = d.m.AddUser(ctx, db, UserRequest{Name: "bob", Database: "shop", Limit: 1000})
	d.invalid(err, "1 to 50")
	if _, err = d.m.AddUser(ctx, db, UserRequest{Name: "bob", Database: "nope"}); !errors.Is(err, ErrNoInner) {
		d.Errorf("a user for no database: %v", err)
	}

	// Without a password it can't sign in until it has one
	waiting, err := d.m.AddUser(ctx, db, UserRequest{Name: "bob", Database: "shop", WithoutPassword: true})
	d.must(err)
	if waiting.Password != "" || waiting.URL != "" {
		d.Error("it has a password")
	}
	d.refused(d.url(&NewPassword{User: "bob", Database: "shop", Password: "x"}), "SELECT 1", "password authentication failed")
	bob, err := d.m.SetUserPassword(ctx, db, "bob")
	d.must(err)
	d.works(d.url(bob), "SELECT count(*) FROM orders", "2")
	again, err := d.m.SetUserPassword(ctx, db, "bob")
	d.must(err)
	d.refused(d.url(bob), "SELECT 1", "password authentication failed")
	d.works(d.url(again), "SELECT 1", "1")

	// Limits, of a linked app too
	d.must(d.m.SetUserLimit(ctx, db, "shop", 1))
	if n := d.sql("SELECT string_agg(rolconnlimit::text, ',') FROM pg_roles WHERE rolname IN ('shop_a', 'shop_b')"); n != "1,1" {
		d.Errorf("the app's limit: %s", n)
	}
	d.must(d.m.SetUserLimit(ctx, db, "shop", 0))
	_, err = d.m.SetUserPassword(ctx, db, "shop")
	d.refusal(err, "rotate")
	d.refusal(d.m.RemoveUser(ctx, db, "shop"), "unlink")

	// Extensions: the app's own where PostgreSQL trusts them
	d.must(d.m.ChangeExtensions(ctx, db, "shop", []string{"pg_trgm", "earthdistance", "bloom"}, nil))
	d.works(shop, "CREATE INDEX trgm ON orders USING gin (what gin_trgm_ops)", "")
	if owner := d.inShop("SELECT pg_get_userbyid(extowner) FROM pg_extension WHERE extname = 'pg_trgm'"); owner != "shop" {
		d.Errorf("pg_trgm is %s's", owner)
	}
	d.refusal(d.m.ChangeExtensions(ctx, db, "shop", []string{"citext"}, []string{"pg_trgm"}), "depend")
	d.invalid(d.m.ChangeExtensions(ctx, db, "shop", []string{"file_fdw"}, nil), "file_fdw")
	d.invalid(d.m.ChangeExtensions(ctx, db, "shop", []string{"postgis"}, nil), "image")
	d.must(d.m.ChangeExtensions(ctx, db, "shop", nil, []string{"bloom"}))

	// Databases, and one made by hand
	d.must(d.m.AddInner(ctx, db, "reports"))
	d.refusal(d.m.AddInner(ctx, db, "reports"), "already")
	d.refusal(d.m.AddInner(ctx, db, "maria"), "user maria")
	d.invalid(d.m.AddInner(ctx, db, "template1"), "taken")
	_, err = d.m.AddUser(ctx, db, UserRequest{Name: "ann", Database: "reports"})
	d.must(err)
	d.sql(`CREATE DATABASE "By Hand"`)
	d.sql(`CREATE ROLE byhand LOGIN`)

	c, err := d.m.Contents(ctx, db)
	d.must(err)
	names := func(list []User) (out []string) {
		for _, u := range list {
			out = append(out, u.Name+" "+u.Kind)
		}
		return out
	}
	if len(c.Databases) != 3 || c.database("shop").App != "shop/prod" || !c.database("shop").Linked || c.database("reports").App != "" ||
		c.database("By Hand").Ours || c.database("shop").SizeBytes == 0 || !slices.Equal(c.database("shop").Extensions, []string{"cube", "earthdistance", "pg_trgm"}) {
		d.Errorf("databases %+v", c.Databases)
	}
	if want := []string{"ann person", "bob person", "byhand other", "import-tool person", "maria person", "shop app"}; !slices.Equal(names(c.Users), want) {
		d.Errorf("users %v, want %v", names(c.Users), want)
	}
	if m, s := c.user("maria"), c.user("shop"); m.Limit != 2 || m.Rights != RightsRead || m.PasswordAt == nil || s.App != "shop/prod" || s.PasswordAt == nil {
		d.Errorf("maria %+v, shop %+v", m, s)
	}
	d.refusal(d.m.RemoveUser(ctx, db, "byhand"), "didn't make")

	// Removed, with what it made kept
	d.works(d.url(writer), "SELECT lo_create(4242)", "4242")
	for _, u := range []string{"maria", "import-tool", "bob"} {
		d.must(d.m.RemoveUser(ctx, db, u))
	}
	d.refused(d.url(reader), "SELECT 1", "password authentication failed")
	if owner := d.inShop("SELECT pg_get_userbyid(lomowner) FROM pg_largeobject_metadata WHERE oid = 4242"); owner != "shop" {
		d.Errorf("the large object is %s's", owner)
	}
	d.works(shop, "SELECT count(*) FROM orders", "2")

	// Dropped: not while it's used, and with its users
	_, _, err = d.m.DropInner(ctx, db, "shop", "test")
	d.refusal(err, "unlink it first")
	_, _, err = d.m.DropInner(ctx, db, "By Hand", "test")
	d.refusal(err, "didn't make")
	plan, err := d.m.PlanDropInner(ctx, db, "reports")
	if err != nil || !slices.Equal(plan.Users, []string{"ann"}) {
		d.Errorf("plan %+v, %v", plan, err)
	}
	_, op, err := d.m.DropInner(ctx, db, "reports", "test")
	if err != nil || op != nil {
		d.Errorf("dropping it: %+v, %v", op, err)
	}
	if why := d.done(d.m.Unlink(db, "shop", "prod", false, "test")); why != "" {
		d.Fatal(why)
	}
	_, op, err = d.m.DropInner(ctx, db, "shop", "test")
	if why := d.done(db, op, err); why != "" || op == nil {
		d.Errorf("dropping what an app left: %s", why)
	}
	c, err = d.m.Contents(ctx, db)
	if err != nil || len(c.Databases) != 1 || !slices.Equal(names(c.Users), []string{"byhand other"}) {
		d.Errorf("in the end %+v, %v", c, err)
	}

	// Not while something else is done to it
	d.at("stop", errKilled)
	_, _, err = d.m.Restart(db, "test")
	d.must(err)
	d.m.wg.Wait()
	if err := d.m.AddInner(ctx, d.get(), "x"); !errors.Is(err, database.ErrDatabaseState) {
		d.Errorf("while it restarts: %v", err)
	}
	d.restart()
	d.expect(database.ManagedRunning)
}

func (d *dockerTest) inShop(query string) string {
	d.Helper()
	out, err := d.n.Exec(context.Background(), containerName(d.name, 1), "postgres", "psql", "-XAtq", "-d", "shop", "-c", query)
	d.must(err)
	return out
}

func (d *dockerTest) started() string { return d.sql("SELECT pg_postmaster_start_time()") }

func (d *dockerTest) configure(req ConfigureRequest) (*database.ManagedOperation, string) {
	d.Helper()
	db, op, err := d.m.Configure(context.Background(), d.get(), req, "test")
	return op, d.done(db, op, err)
}

func check(p *ConfigurePlan, id string) deploy.Check {
	for _, c := range p.Checks {
		if c.ID == id {
			return c
		}
	}
	return deploy.Check{}
}

func (d *dockerTest) settings(version string) {
	ctx := context.Background()
	d.create(version)
	db := d.expect(database.ManagedRunning)
	sum, before := d.write(), d.started()

	// What can be changed, and what each is without it
	s, err := d.m.Settings(ctx, db, true)
	d.must(err)
	if len(s.Changed) != 0 || len(s.Available) < 150 {
		d.Errorf("%d changed, %d available", len(s.Changed), len(s.Available))
	}
	presets := map[string]Setting{}
	for _, x := range s.Available {
		presets[x.Name] = x
	}
	for name, want := range map[string]string{"shared_buffers": "128MB", "checkpoint_timeout": "5min", "random_page_cost": "4", "autovacuum": "on", "max_connections": "50"} {
		if presets[name].Preset != want || presets[name].About == "" {
			d.Errorf("%s: %+v, want %s", name, presets[name], want)
		}
	}
	if !presets["shared_buffers"].Restart || presets["work_mem"].Restart {
		d.Error("which ones restart")
	}

	// Refused, each with its reason
	bad := map[string][2]string{
		"archive_mode": {"off", "Docktrine's own"}, "listen_addresses": {"", "Docktrine's own"}, "shared_preload_libraries": {"x", "Docktrine's own"},
		"archive_command": {"touch /tmp/x", "Docktrine's own"}, "ssl_passphrase_command": {"id", "Docktrine's own"}, "dynamic_library_path": {"/tmp", "Docktrine's own"},
		"config_file": {"/x", "Docktrine's own"}, "fsync": {"off", "Docktrine's own"}, "session_replication_role": {"replica", "Docktrine's own"},
		"work_mem": {"lots", `Invalid value for parameter "work_mem": "lots"`}, "max_connections": {"0", "outside the valid range"},
		"wal_compression": {"maybe", "Invalid value"}, "nonsense": {"1", "no setting"}, "work_mem = 1; x": {"1", "no setting"},
		"search_path": {"a\nfsync = off", "characters"}, "shared_buffers": {"500MB", "97% of its 512 MB"},
	}
	ask := map[string]*string{}
	for name, c := range bad {
		ask[name] = &c[0]
	}
	p, err := d.m.PlanConfigure(ctx, db, ConfigureRequest{Settings: ask})
	d.must(err)
	for name, c := range bad {
		if got := check(p, "setting:"+name); got.Status != deploy.CheckFailed || !strings.Contains(got.Title, c[1]) {
			d.Errorf("%s = %q: %+v, want %q", name, c[0], p.Checks, c[1])
		}
	}
	var refused *PreflightError
	if _, _, err := d.m.Configure(ctx, db, ConfigureRequest{Settings: map[string]*string{"work_mem": ptr("lots")}}, "test"); !errors.As(err, &refused) {
		d.Errorf("a bad value: %v", err)
	}

	// Without a restart
	op, why := d.configure(ConfigureRequest{Settings: map[string]*string{"Work_Mem": ptr("8MB"), "search_path": ptr(`"$user", public, "it's"`), "statement_timeout": ptr("1500")}})
	if why != "" || op.Params.Restart {
		d.Fatalf("%+v: %s", op, why)
	}
	if got := d.sql("SHOW work_mem") + " " + d.sql("SHOW search_path") + " " + d.sql("SHOW statement_timeout"); got != `8MB "$user", public, "it's" 1500ms` {
		d.Errorf("now %s", got)
	}
	if d.started() != before {
		d.Error("it restarted")
	}
	if n := d.get().Settings; len(n) != 3 || n["work_mem"] != "8MB" {
		d.Errorf("kept %v", n)
	}
	if op, _ := d.configure(ConfigureRequest{Settings: map[string]*string{"work_mem": ptr("8MB"), "jit": nil}}); op != nil {
		d.Errorf("nothing changed: %+v", op)
	}

	// With one, and back to the preset
	op, why = d.configure(ConfigureRequest{Settings: map[string]*string{"max_connections": ptr("77"), "work_mem": nil}})
	if why != "" || !op.Params.Restart {
		d.Fatalf("%+v: %s", op, why)
	}
	if got := d.sql("SHOW max_connections") + " " + d.sql("SHOW work_mem"); got != "77 2MB" {
		d.Errorf("now %s", got)
	}
	if got := d.sum(); got != sum {
		d.Errorf("the data is %s, want %s", got, sum)
	}

	// The memory, whose preset the changed one stands out from
	op, why = d.configure(ConfigureRequest{MemoryMB: 768, CPUs: new(float64)})
	if why != "" || !op.Params.Restart {
		d.Fatalf("%+v: %s", op, why)
	}
	c, err := d.n.cli.ContainerInspect(ctx, containerName(d.name, 1))
	d.must(err)
	if got := d.sql("SHOW max_connections") + " " + d.sql("SHOW shared_buffers"); got != "77 192MB" || c.HostConfig.Memory != 768<<20 {
		d.Errorf("resized: %s, %d", got, c.HostConfig.Memory)
	}
	if got := d.sum(); got != sum {
		d.Errorf("the data is %s, want %s", got, sum)
	}
	if _, err := d.m.PlanConfigure(ctx, d.get(), ConfigureRequest{MemoryMB: 100}); err == nil {
		d.Error("100 MB of memory")
	}
	p, err = d.m.PlanConfigure(ctx, d.get(), ConfigureRequest{MemoryMB: maxMemoryMB})
	if err != nil || check(p, "memory").Status != deploy.CheckFailed {
		d.Errorf("a terabyte: %+v, %v", p, err)
	}

	// Destroyed and brought back, it has its settings
	_, _, err = d.m.Destroy(d.get(), false, "test")
	d.must(err)
	d.m.wg.Wait()
	_, _, err = d.m.Start(d.expect(database.ManagedDestroyed), "test")
	d.must(err)
	d.m.wg.Wait()
	d.expect(database.ManagedRunning)
	if got := d.sql("SHOW max_connections") + " " + d.sum(); got != "77 "+sum {
		d.Errorf("brought back: %s", got)
	}
}

// settingsUndone has settings that pass every check but don't start.
func (d *dockerTest) settingsUndone() {
	d.create("18")
	d.expect(database.ManagedRunning)
	sum, before := d.write(), d.started()

	// Found on the empty server: the database isn't touched. Its memory
	// for locks alone is more than any machine has
	op, why := d.configure(ConfigureRequest{Settings: map[string]*string{"max_locks_per_transaction": ptr("2000000000")}})
	if op == nil || !strings.Contains(why, "nothing was changed") {
		d.Errorf("%+v: %s", op, why)
	}
	if d.started() != before || len(d.get().Settings) != 0 {
		d.Errorf("it was touched: %+v", d.get())
	}

	// Found only by the database itself
	tried := d.m.driver
	d.m.driver = untried{tried}
	_, why = d.configure(ConfigureRequest{MemoryMB: 640, Settings: map[string]*string{"max_locks_per_transaction": ptr("2000000000")}})
	d.m.driver = tried
	if !strings.Contains(why, "it stopped right after it started") || !strings.HasSuffix(why, "The old settings are back") {
		d.Errorf("message %q", why)
	}
	db := d.expect(database.ManagedRunning)
	if db.Message != "" || len(db.Settings) != 0 || db.MemoryMB != 512 || d.sql("SHOW max_locks_per_transaction") != "64" {
		d.Errorf("after it: %+v", db)
	}
	c, err := d.n.cli.ContainerInspect(context.Background(), containerName(d.name, 1))
	if err != nil || c.HostConfig.Memory != 512<<20 {
		d.Errorf("its container: %+v, %v", c.HostConfig.Memory, err)
	}
	if got := d.sum(); got != sum {
		d.Errorf("the data is %s, want %s", got, sum)
	}

	// One that applies without a restart, and fails after it was written
	d.m.driver = noReload{tried, new(int)}
	_, why = d.configure(ConfigureRequest{Settings: map[string]*string{"work_mem": ptr("9MB")}})
	d.m.driver = tried
	if !strings.HasSuffix(why, "The old settings are back") || d.sql("SHOW work_mem") != "2MB" {
		d.Errorf("%q, work_mem %s", why, d.sql("SHOW work_mem"))
	}
}

type untried struct{ Driver }

func (untried) TrySettings(context.Context, Node, Spec, Instance) error { return nil }

// noReload fails the first time, after PostgreSQL has the values.
type noReload struct {
	Driver
	times *int
}

func (r noReload) Reload(ctx context.Context, n Node, in Instance, c []SettingCheck) error {
	err := r.Driver.Reload(ctx, n, in, c)
	if *r.times++; *r.times == 1 {
		return errors.New("no")
	}
	return err
}

func (d *dockerTest) settingsKilled() {
	d.create("18")
	d.expect(database.ManagedRunning)
	sum := d.write()
	for i, phase := range []string{"try", "apply", "ready"} {
		want := []string{"71", "72", "73"}[i]
		d.at(phase, errKilled)
		_, _, err := d.m.Configure(context.Background(), d.get(), ConfigureRequest{Settings: map[string]*string{"max_connections": &want}}, "test")
		d.must(err)
		d.m.wg.Wait()
		d.restart()
		d.expect(database.ManagedRunning)
		if got := d.sql("SHOW max_connections"); got != want || d.get().Settings["max_connections"] != want {
			d.Errorf("killed at %s: %s, want %s", phase, got, want)
		}
	}
	// Killed while it goes back
	d.at("ready", errors.New("no"))
	db, op, err := d.m.Configure(context.Background(), d.get(), ConfigureRequest{Settings: map[string]*string{"max_connections": ptr("99")}}, "test")
	if why := d.done(db, op, err); !strings.Contains(why, "old settings are back") {
		d.Errorf("message %q", why)
	}
	d.must(func() error {
		_, err := d.db.Exec(`UPDATE managed_database_operations SET status = ?, finished_at = NULL WHERE id = ?`, database.OperationUndoing, op.ID)
		return err
	}())
	d.restart()
	d.expect(database.ManagedRunning)
	if got := d.sql("SHOW max_connections") + " " + d.sum(); got != "73 "+sum {
		d.Errorf("in the end %s", got)
	}
}
