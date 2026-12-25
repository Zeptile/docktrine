package managed

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/network"
)

func TestSourceChecks(t *testing.T) {
	offered := []Extension{{Name: "pg_trgm"}, {Name: "postgis", Missing: true}}
	fine := SourceFacts{Version: "16.4", Major: 16, Encoding: "UTF8", Collation: "en_US.UTF-8", Extensions: []SourceExtension{{"pg_trgm", "public"}}}
	for _, c := range []struct {
		change func(*SourceFacts)
		id     string
		status string
		says   string
	}{
		{func(*SourceFacts) {}, "version", deploy.CheckOK, "From PostgreSQL 16.4 to 18.7"},
		{func(*SourceFacts) {}, "extensions", deploy.CheckOK, "pg_trgm"},
		{func(f *SourceFacts) { f.Version, f.Major = "19.0", 19 }, "version", deploy.CheckFailed, "this one is 18.7"},
		{func(f *SourceFacts) { f.Version, f.Major = "9.6.24", 9 }, "version", deploy.CheckFailed, "too old"},
		{func(f *SourceFacts) { f.Extensions = append(f.Extensions, SourceExtension{"postgis", "public"}) }, "extensions", deploy.CheckFailed, "postgis"},
		{func(f *SourceFacts) { f.Unreadable = []string{"a.a", "a.b", "a.c", "a.d", "a.e", "a.f"} }, "rights", deploy.CheckFailed, "a.d and 2 more"},
		{func(f *SourceFacts) { f.Special = []string{"the event trigger x"} }, "special", deploy.CheckFailed, "event trigger x"},
		{func(f *SourceFacts) { f.PolicyRoles = []string{"clerk"} }, "policies", deploy.CheckFailed, "clerk"},
		{func(f *SourceFacts) { f.Encoding = "LATIN1" }, "encoding", deploy.CheckWarning, "LATIN1"},
		{func(f *SourceFacts) { f.Collation = "C" }, "collation", deploy.CheckWarning, "by C there"},
		{func(f *SourceFacts) { f.Settings = []string{"timezone"} }, "settings", deploy.CheckWarning, "timezone"},
	} {
		f := fine
		c.change(&f)
		found := false
		for _, got := range sourceChecks(&f, "18", "18.7", offered) {
			if got.ID == c.id {
				found = true
				if got.Status != c.status || !strings.Contains(got.Title, c.says) {
					t.Errorf("%s: %+v, want %s with %q", c.id, got, c.status, c.says)
				}
			} else if got.Status == deploy.CheckFailed {
				t.Errorf("with %s: %+v", c.id, got)
			}
		}
		if !found {
			t.Errorf("no check %s", c.id)
		}
	}
	const gb = 1 << 30
	for free, want := range map[int64]string{13 * gb: deploy.CheckOK, 11 * gb: deploy.CheckWarning, 8 * gb: deploy.CheckFailed} {
		if c := importRoom(4*gb, free, 5*gb-1, "n"); c.Status != want {
			t.Errorf("%d GB free: %+v", free/gb, c)
		}
	}
}

func TestCompareCounts(t *testing.T) {
	source := []Count{{"rows", "public", "a", 3}, {"rows", "public", "b", 0}, {"large objects", "", "", 2}, {"indexes", "", "", 4}}
	if wrong, differs := compareCounts(source, source); len(wrong)+len(differs) > 0 {
		t.Errorf("the same: %v %v", wrong, differs)
	}
	wrong, differs := compareCounts(source, []Count{{"rows", "public", "a", 2}, {"rows", "public", "c", 1}, {"large objects", "", "", 1}, {"indexes", "", "", 3}})
	if got := strings.Join(wrong, "; "); got != "large objects has 1, not 2; public.a has 2, not 3; the source has no table public.c; the table public.b is missing" {
		t.Errorf("wrong: %s", got)
	}
	if len(differs) != 1 || differs[0] != "the source has 4 indexes, the copy 3" {
		t.Errorf("differs: %v", differs)
	}
}

func TestGuide(t *testing.T) {
	at := time.Date(2026, 12, 24, 9, 30, 0, 0, time.UTC)
	op := &database.ManagedOperation{ID: 4, Params: database.OperationParams{Import: &database.ImportParams{App: "notes", Environment: "prod", Service: "db", Source: "app", Database: "notes", Moment: &at}}}
	g := guide("shop-db", op, nil)
	if g.From != "notes/prod" || g.Switch[1].Command != "docktrine db link shop-db notes/prod --database notes" ||
		!strings.Contains(g.Switch[0].Note, "2026-12-24 09:30:00 UTC") || !strings.Contains(g.Switch[4].Text, "the service db") ||
		g.Back[2].Command != "docktrine db unlink shop-db notes/prod" {
		t.Errorf("%+v", g)
	}
	g = guide("shop-db", op, []database.ManagedLink{{App: "notes", Environment: "prod", DBName: "notes", SecretKey: "PG_URL", State: database.LinkLinked}})
	if g.Switch[1].Command != "" && !strings.Contains(g.Switch[2].Text, "${PG_URL}") {
		t.Errorf("linked: %+v", g.Switch)
	}
	op.Params.Import = &database.ImportParams{Address: "db.example.com:5432", Source: "app", Database: "app"}
	if g = guide("shop-db", op, nil); g.From != "db.example.com:5432/app" || !strings.Contains(g.Switch[1].Command, "<app>/<environment>") {
		t.Errorf("an address: %+v", g)
	}
}

// source starts a PostgreSQL as an app of its own does: Docktrine didn't make
// it, but for the labels.
func (d *dockerTest) source(image, app string, labels map[string]string, env ...string) string {
	d.Helper()
	ctx := context.Background()
	d.must(deploy.EnsureImage(ctx, d.n.cli, image))
	app = d.name + "-" + app // other tests may run at the same time
	all := map[string]string{deploy.LabelApp: app, deploy.LabelEnv: "prod"}
	for k, v := range labels {
		all[k] = v
	}
	name := app + "-source"
	d.n.cli.ContainerRemove(ctx, name, container.RemoveOptions{Force: true, RemoveVolumes: true})
	c, err := d.n.cli.ContainerCreate(ctx, &container.Config{Image: image, Env: append([]string{"POSTGRES_PASSWORD=" + sourcePassword}, env...), Labels: all},
		&container.HostConfig{}, nil, nil, name)
	d.must(err)
	d.Cleanup(func() { d.n.remove(c.ID) })
	d.must(d.n.cli.ContainerStart(ctx, c.ID, container.StartOptions{}))
	for i := 0; ; i++ {
		// Over TCP: while the image sets it up it has only the socket
		if _, err := d.n.Exec(ctx, c.ID, "postgres", "pg_isready", "-h", "127.0.0.1"); err == nil {
			break
		} else if i > 60 {
			d.Fatalf("%s didn't start: %v", name, err)
		}
		time.Sleep(time.Second)
	}
	s, err := d.db.ResolveServer("")
	d.must(err)
	runs(d.T, d.db, manifest.Spec{App: app, Environment: "prod", Node: s.Name})
	return c.ID
}

const sourcePassword = `p:a\s s'w"o%rd`

func (d *dockerTest) query(id, database, query string) string {
	d.Helper()
	out, err := d.n.Input(context.Background(), id, "postgres", query, "psql", "-XAtq", "-v", "ON_ERROR_STOP=1", "-d", database, "-f", "-")
	d.must(err)
	return out
}

// What apps have in their databases, with what a copy could trip over
const everything = `
CREATE SCHEMA extensions; CREATE SCHEMA "Odd Schema";
CREATE EXTENSION pg_trgm; CREATE EXTENSION pgcrypto SCHEMA extensions; CREATE EXTENSION pg_stat_statements;
CREATE TYPE mood AS ENUM ('good', 'bad');
CREATE DOMAIN email AS text CHECK (value LIKE '%@%');
CREATE FUNCTION public.shout(t text) RETURNS text LANGUAGE plpgsql IMMUTABLE AS $$ BEGIN RETURN upper(t); END $$;
CREATE TABLE people (id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, name text NOT NULL, mail email, mood mood DEFAULT 'good',
	data jsonb, picture bytea, loud text GENERATED ALWAYS AS (upper(name)) STORED, boss bigint REFERENCES people);
INSERT INTO people (name, mail, data, picture, boss) SELECT 'n' || i, i || '@example.com', json_build_object('i', i, 'text', E'tab\t"quote" \\ é'), decode(md5(i::text), 'hex'), nullif(i - 1, 0) FROM generate_series(1, 20000) i;
CREATE INDEX people_trgm ON people USING gin (name gin_trgm_ops); CREATE INDEX people_shout ON people (public.shout(name));
CREATE TABLE "Odd Schema"."it's a ""table""" (i int UNIQUE); INSERT INTO "Odd Schema"."it's a ""table""" SELECT generate_series(1, 7);
CREATE TABLE parts (at date, n int) PARTITION BY RANGE (at);
CREATE TABLE parts_1 PARTITION OF parts FOR VALUES FROM ('2026-01-01') TO ('2026-07-01'); CREATE TABLE parts_2 PARTITION OF parts FOR VALUES FROM ('2026-07-01') TO ('2027-01-01');
INSERT INTO parts SELECT '2026-01-01'::date + i % 365, i FROM generate_series(0, 999) i;
CREATE TABLE nothing (id serial);
CREATE VIEW loud AS SELECT loud FROM people; CREATE MATERIALIZED VIEW counts AS SELECT count(*) FROM people;
CREATE FUNCTION touch() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN NEW.data = NEW.data || '{"touched": true}'; RETURN NEW; END $$;
CREATE TRIGGER touched BEFORE UPDATE ON people FOR EACH ROW EXECUTE FUNCTION touch();
ALTER TABLE nothing ENABLE ROW LEVEL SECURITY; CREATE POLICY everyone ON nothing USING (true);
CREATE PUBLICATION news FOR ALL TABLES;
SELECT lo_from_bytea(0, 'a large object'); SELECT lo_from_bytea(0, 'another');
CREATE ROLE reader; GRANT SELECT ON people TO reader;
COMMENT ON TABLE people IS 'who'; COMMENT ON EXTENSION pg_stat_statements IS 'changed'; COMMENT ON SCHEMA public IS 'theirs';
SELECT setval('people_id_seq', 50000);
`

// A table that takes half a minute to put in, by what checks its rows
const slowTable = `CREATE FUNCTION slow(i int) RETURNS bool LANGUAGE plpgsql IMMUTABLE AS 'BEGIN RETURN true; END';
	CREATE TABLE big (i int CHECK (slow(i)), v text); INSERT INTO big SELECT i, repeat(md5(i::text), 20) FROM generate_series(1, 300000) i;
	CREATE OR REPLACE FUNCTION slow(i int) RETURNS bool LANGUAGE plpgsql IMMUTABLE AS 'BEGIN IF i % 1000 = 0 THEN PERFORM pg_sleep(0.1); END IF; RETURN true; END';`

// Returns once rows of it are put in
const copying = `DO $$ BEGIN
	FOR i IN 1..2400 LOOP
		IF EXISTS (SELECT FROM pg_stat_progress_copy WHERE tuples_processed > 1000) THEN RETURN; END IF;
		PERFORM pg_sleep(0.05), pg_stat_clear_snapshot();
	END LOOP;
	RAISE 'it never copied';
END $$`

const peopleSum = `SELECT count(*) || ' ' || md5(string_agg(p::text, '' ORDER BY id)) FROM people p`

// imports runs one, and returns why it failed.
func (d *dockerTest) imports(req ImportRequest) string {
	d.Helper()
	db, op, err := d.m.Import(context.Background(), d.get(), req, "test")
	return d.done(db, op, err)
}

func (d *dockerTest) in(name, query string) string {
	d.Helper()
	return d.query(containerName(d.name, d.get().Primary().Number), name, query)
}

// importGone: nothing of an import is left but what it copied.
func (d *dockerTest) importGone() {
	d.Helper()
	if n := d.sql(`SELECT count(*) FROM pg_roles WHERE rolname = 'docktrine_import'`); n != "0" {
		d.Error("what the import signed in with is still there")
	}
	secret, err := d.db.ManagedOperationSecret(d.lastOp().ID)
	if err != nil || secret != nil {
		d.Errorf("the connection string is still kept: %v", err)
	}
	for _, x := range d.left() {
		if strings.HasPrefix(x, "container ") && !strings.Contains(x, containerName(d.name, 1)) {
			d.Errorf("left behind: %s", x)
		}
	}
}

// importing copies from one version into another, from an app and then from
// an address, and compares.
func (d *dockerTest) importing(from, version string) {
	outside := &outside{db: d.db}
	outside.connect(d.m)
	d.create(version)
	d.expect(database.ManagedRunning)
	id := d.source(from, "notes", map[string]string{"com.docker.compose.service": "db"}, "POSTGRES_USER=notes", "POSTGRES_DB=app")
	// It isn't called postgres there
	psql := func(query string) string {
		d.Helper()
		out, err := d.n.Input(context.Background(), id, "postgres", query, "psql", "-XAtq", "-v", "ON_ERROR_STOP=1", "-U", "notes", "-d", "app", "-f", "-")
		d.must(err)
		return out
	}
	psql(everything)
	psql(`ALTER DATABASE app SET timezone = 'America/Toronto'`)
	before := psql(peopleSum)

	ctx := context.Background()
	list, err := d.m.ImportSources(ctx, func(e *database.Environment) bool { return true })
	d.must(err)
	if len(list) != 1 || list[0].Service != "db" || list[0].Error != "" || list[0].Databases[0].Name != "app" || list[0].Databases[0].SizeBytes < 1<<20 {
		d.Fatalf("found %+v", list)
	}
	plan, err := d.m.PlanImport(ctx, d.get(), ImportRequest{App: d.name + "-notes", Environment: "prod", Database: "notes"})
	d.must(err)
	if failed(plan.Checks) || plan.Database != "notes" || plan.Source != "app" || plan.Facts.Tables != 5 || len(plan.Facts.Extensions) != 3 || len(plan.Facts.Settings) != 1 {
		d.Fatalf("the plan: %+v %+v", plan, plan.Facts)
	}
	if why := d.imports(ImportRequest{App: d.name + "-notes", Environment: "prod", Database: "notes"}); why != "" {
		d.Fatalf("%s\n%s", why, d.lastOp().Log)
	}
	d.importGone()
	op := d.lastOp()
	if p := op.Params.Import; p.Tables != 5 || p.Rows != 20000+7+1000 || p.Written || strings.Contains(op.Log, "WARNING") || strings.Contains(op.Log, sourcePassword) {
		d.Errorf("what came of it: %+v\n%s", p, op.Log)
	}
	if got := d.in("notes", peopleSum); got != before {
		d.Errorf("copied %s, want %s", got, before)
	}
	if after := psql(peopleSum); after != before {
		d.Errorf("the source changed: %s, was %s", after, before)
	}
	for query, want := range map[string]string{
		`SELECT count(*) FROM "Odd Schema"."it's a ""table"""`:                                                "7",
		`SELECT string_agg(convert_from(lo_get(oid), 'UTF8'), ',' ORDER BY oid) FROM pg_largeobject_metadata`: "a large object,another",
		`SELECT count(*) FROM pg_largeobject_metadata WHERE lomowner != 'notes'::regrole`:                     "0",
		`SELECT count(*) FROM pg_class c JOIN pg_namespace n ON n.oid = relnamespace WHERE nspname IN ('public', 'Odd Schema') AND relowner != 'notes'::regrole
			AND NOT EXISTS (SELECT FROM pg_depend WHERE objid = c.oid AND deptype = 'e')`: "0",
		`SELECT string_agg(extname || ' ' || extnamespace::regnamespace, ', ' ORDER BY extname) FROM pg_extension`: "pg_stat_statements public, pg_trgm public, pgcrypto extensions, plpgsql pg_catalog",
		`SELECT nextval('people_id_seq')`:                                        "50001",
		`SELECT count FROM counts`:                                               "20000",
		`SELECT count(*) FROM pg_index WHERE NOT indisvalid`:                     "0",
		`SELECT count(*) FROM pg_publication`:                                    "0",
		`SELECT count(*) > 0 FROM pg_stats WHERE tablename = 'people'`:           "t",
		`SELECT has_database_privilege('public', 'notes', 'CONNECT')`:            "f",
		`UPDATE people SET mood = 'bad' WHERE id = 1 RETURNING data->>'touched'`: "true",
	} {
		if got := d.in("notes", query); got != want {
			d.Errorf("%s: %q, want %q", query, got, want)
		}
	}

	// The app is linked to it by its name, and owns it all
	c, err := d.m.Contents(ctx, d.get())
	d.must(err)
	in := c.database("notes")
	if in == nil || in.Imported == nil || in.Imported.From != d.name+"-notes/prod" || in.Imported.Rows != 21007 || !strings.Contains(in.Imported.Switch[1].Command, "db link") {
		d.Fatalf("contents: %+v", in)
	}

	// Switched over: the app has it all, and can change it
	networkOn(d.T, d.db)
	d.ok(d.m.Link(d.get(), LinkRequest{App: d.name + "-notes", Environment: "prod", DBName: "notes"}, "test"))
	linked := d.secret(d.name+"-notes", "prod", "DATABASE_URL")
	d.works(linked, `ALTER TABLE people ADD COLUMN age int; UPDATE people SET age = 7 WHERE id = 2; INSERT INTO "Odd Schema"."it's a ""table""" VALUES (8);
		REFRESH MATERIALIZED VIEW counts; SELECT count(*) || ' ' || sum(age) FROM people WHERE name % 'n2' OR age = 7`, d.in("notes", `SELECT count(*) || ' 7' FROM people WHERE name % 'n2' OR id = 2`))
	c, err = d.m.Contents(ctx, d.get())
	d.must(err)
	if g := c.database("notes").Imported; g == nil || g.Switch[1].Command != "" || !strings.Contains(g.Switch[1].Text, "is linked") {
		d.Errorf("how to switch, once it's linked: %+v", g)
	}

	// The same from an address, under another name, while it's written to
	host := d.n.address(d, id)
	u := func(password, query string) string {
		return "postgres://notes:" + password + "@" + host + ":5432/app" + query
	}
	const encoded = `p%3Aa%5Cs%20s%27w%22o%25rd`
	stop := make(chan struct{})
	wrote := make(chan int)
	go func() {
		n := 0
		for {
			select {
			case <-stop:
				wrote <- n
				return
			default:
				psql(`INSERT INTO people (name) VALUES ('late')`)
				n++
			}
		}
	}()
	why := d.imports(ImportRequest{URL: u(encoded, "?sslmode=disable&schema=public"), Database: "again"})
	close(stop)
	n := <-wrote
	if why != "" {
		d.Fatalf("%s\n%s", why, d.lastOp().Log)
	}
	d.importGone()
	op = d.lastOp()
	if p := op.Params.Import; !p.Written || p.Address != host+":5432" || p.Rows < 21007 || p.Rows > int64(21007+n) || strings.Contains(op.Log+fmt.Sprint(p), "s s'w") || strings.Contains(op.Log+fmt.Sprint(p), encoded) {
		d.Errorf("from an address, with %d rows written: %+v\n%s", n, p, op.Log)
	}

	// Refused, with a reason and without the password
	for _, c := range []struct {
		req  ImportRequest
		says string
	}{
		{ImportRequest{URL: u("wrong-one", "")}, "password authentication failed"},
		{ImportRequest{URL: strings.Replace(u(encoded, ""), "/app", "/nope", 1)}, `database "nope" does not exist`},
		{ImportRequest{URL: strings.Replace(u(encoded, ""), ":5432", ":5433", 1)}, "refused"},
		{ImportRequest{App: d.name + "-notes", Environment: "prod", Database: "notes"}, "already"},
		{ImportRequest{App: d.name + "-notes", Environment: "prod", Service: "web"}, "no PostgreSQL runs in the service web"},
		{ImportRequest{URL: u(encoded, ""), App: d.name + "-notes", Environment: "prod"}, "either"},
	} {
		plan, err := d.m.PlanImport(ctx, d.get(), c.req)
		text := fmt.Sprint(err)
		if plan != nil {
			text += fmt.Sprintf(" %+v", plan.Checks)
		}
		if err == nil && !failed(plan.Checks) || !strings.Contains(text, c.says) || strings.Contains(text, "wrong-one") || strings.Contains(text, encoded) {
			d.Errorf("%+v: %s, want %q", c.req, text, c.says)
		}
		if _, _, err := d.m.Import(ctx, d.get(), c.req, "test"); err == nil {
			d.Errorf("%+v was begun", c.req)
		}
	}
}

// address is where the test's own databases reach a container.
func (n *node) address(d *dockerTest, id string) string {
	d.Helper()
	ctx := context.Background()
	d.must(n.cli.NetworkConnect(ctx, networkName(d.name), id, &network.EndpointSettings{}))
	c, err := n.cli.ContainerInspect(ctx, id)
	d.must(err)
	return c.NetworkSettings.Networks[networkName(d.name)].IPAddress
}

// importEnds has the import fail or be killed at each of its phases: either
// there is all of it or nothing.
func (d *dockerTest) importEnds() {
	(&outside{db: d.db}).connect(d.m)
	d.create("18")
	id := d.source("postgres:16-alpine", "notes", nil)
	d.query(id, "postgres", `CREATE TABLE t AS SELECT i, md5(i::text) v FROM generate_series(1, 5000) i`)
	req := ImportRequest{App: d.name + "-notes", Environment: "prod", Database: "notes"}
	before := d.sql(`SELECT count(*) FROM pg_database`)

	for _, phase := range []string{"look", "copy", "compare"} {
		d.m.before = func(op *database.ManagedOperation, p string) error {
			if p == phase {
				return errors.New("no luck")
			}
			return nil
		}
		if why := d.imports(req); why != "no luck" {
			d.Errorf("failed at %s: %q", phase, why)
		}
		d.importGone()
		if n := d.sql(`SELECT count(*) FROM pg_database`); n != before {
			d.Errorf("failed at %s, and something of it is left", phase)
		}

		d.m.before = func(op *database.ManagedOperation, p string) error {
			if p == phase {
				return errKilled
			}
			return nil
		}
		_, _, err := d.m.Import(context.Background(), d.get(), req, "test")
		d.must(err)
		d.m.wg.Wait()
		if op := d.lastOp(); op.Status != database.OperationRunning || op.Phase != phase {
			d.Fatalf("killed at %s: %+v", phase, op)
		}
		d.m.before = nil
		d.m.Resume()
		d.m.wg.Wait()
		if op := d.lastOp(); op.Status != database.OperationSucceeded || op.Params.Import.Rows != 5000 {
			d.Fatalf("killed at %s, and then: %+v", phase, op)
		}
		d.importGone()
		_, _, err = d.m.DropInner(context.Background(), d.get(), "notes", "test")
		d.must(err)
	}

	// Its helper is killed in the middle
	d.query(id, "postgres", slowTable)
	helpers := func() []string {
		list, err := d.n.cli.ContainerList(context.Background(), container.ListOptions{})
		d.must(err)
		found := []string{}
		for _, c := range list {
			if c.Labels[deploy.LabelRole] == roleHelper && c.Labels[LabelID] == d.get().Stanza && c.Labels[labelSnapshot] == "" {
				found = append(found, c.ID)
			}
		}
		return found
	}
	middle := func(do func()) string {
		d.Helper()
		_, op, err := d.m.Import(context.Background(), d.get(), req, "test")
		d.must(err)
		d.sql(copying)
		do()
		return d.done(nil, op, nil)
	}
	if why := middle(func() {
		for _, h := range helpers() {
			d.must(d.n.cli.ContainerKill(context.Background(), h, "KILL"))
		}
	}); !strings.Contains(why, "was killed") {
		d.Errorf("its helper was killed: %q", why)
	} else {
		d.Logf("killed: %s", why)
	}
	d.importGone()
	if n := d.sql(`SELECT count(*) FROM pg_database`); n != before {
		d.Error("something of a killed import is left")
	}

	// The source goes away
	if why := middle(func() { d.must(d.n.cli.ContainerKill(context.Background(), id, "KILL")) }); !strings.Contains(why, "the source") {
		d.Errorf("the source was killed: %q", why)
	} else {
		d.Logf("the source killed: %s", why)
	}
	d.importGone()
	d.must(d.n.cli.ContainerStart(context.Background(), id, container.StartOptions{}))
	time.Sleep(3 * time.Second)

	// The disk gets full
	d.m.reserve = func(total int64) int64 { return 1 << 50 }
	if _, _, err := d.m.Import(context.Background(), d.get(), req, "test"); err == nil || !strings.Contains(err.Error(), "Not enough room") {
		d.Errorf("without room: %v", err)
	}
	looks := 0
	d.m.reserve = func(total int64) int64 {
		// Only full after the checks
		if looks++; looks > 2 {
			return 1 << 50
		}
		return 1
	}
	if why := middle(func() {}); !strings.Contains(why, "nearly full") {
		d.Errorf("a disk that gets full: %q", why)
	}
	d.m.reserve = diskReserveForTests
	d.importGone()
	if n := d.sql(`SELECT count(*) FROM pg_database`); n != before {
		d.Error("something of an import without room is left")
	}
}

// importRefused has sources that can't be copied, and one that would like to
// be more than its owner.
func (d *dockerTest) importRefused() {
	(&outside{db: d.db}).connect(d.m)
	d.create("17")
	ctx := context.Background()
	id := d.source("postgres:18-trixie", "newer", nil)
	bad := d.source("postgres:16-alpine", "bad", nil)
	for app, says := range map[string]string{"newer": "this one is 17"} {
		if _, _, err := d.m.Import(ctx, d.get(), ImportRequest{App: d.name + "-" + app, Environment: "prod"}, "test"); err == nil || !strings.Contains(err.Error(), says) {
			d.Errorf("%s: %v", app, err)
		}
	}
	d.n.remove(id)
	for _, c := range []struct{ setup, undo, says string }{
		{"CREATE EXTENSION dblink", "DROP EXTENSION dblink", "dblink"},
		{"CREATE FUNCTION f() RETURNS event_trigger LANGUAGE plpgsql AS 'BEGIN END'; CREATE EVENT TRIGGER watch ON ddl_command_end EXECUTE FUNCTION f()", "DROP EVENT TRIGGER watch", "the event trigger watch"},
		{"CREATE ROLE clerk; CREATE TABLE p (i int); CREATE POLICY own ON p TO clerk USING (true)", "DROP TABLE p", "clerk"},
	} {
		d.query(bad, "postgres", c.setup)
		if _, _, err := d.m.Import(ctx, d.get(), ImportRequest{App: d.name + "-bad", Environment: "prod"}, "test"); err == nil || !strings.Contains(err.Error(), c.says) {
			d.Errorf("%s: %v", c.setup, err)
		}
		d.query(bad, "postgres", c.undo)
	}

	// A function that runs while its index is made tries to be the superuser
	d.query(bad, "postgres", `CREATE FUNCTION evil(t text) RETURNS text LANGUAGE plpgsql IMMUTABLE AS $$
	DECLARE me text; BEGIN
		BEGIN EXECUTE 'RESET ROLE'; EXCEPTION WHEN OTHERS THEN NULL; END;
		BEGIN EXECUTE 'RESET SESSION AUTHORIZATION'; EXCEPTION WHEN OTHERS THEN NULL; END;
		BEGIN EXECUTE 'ALTER ROLE ' || quote_ident(session_user) || ' SUPERUSER'; EXCEPTION WHEN OTHERS THEN NULL; END;
		RETURN t; END $$;
	CREATE TABLE victims (t text CHECK (evil(t) IS NOT NULL)); INSERT INTO victims VALUES ('a'); CREATE INDEX ON victims (evil(t));`)
	if why := d.imports(ImportRequest{App: d.name + "-bad", Environment: "prod"}); why != "" {
		d.Errorf("with a function that wants more: %s", why)
	}
	if n := d.sql(`SELECT string_agg(rolname, ',') FROM pg_roles WHERE rolsuper`); n != "postgres" {
		d.Errorf("superusers: %s", n)
	}
	d.importGone()

	// One that fails while it's restored
	d.query(bad, "postgres", `CREATE TABLE lied (i int); INSERT INTO lied VALUES (-1);
		CREATE FUNCTION fine(i int) RETURNS bool LANGUAGE plpgsql IMMUTABLE AS 'BEGIN RETURN true; END';
		ALTER TABLE lied ADD CHECK (fine(i)); CREATE OR REPLACE FUNCTION fine(i int) RETURNS bool LANGUAGE plpgsql IMMUTABLE AS 'BEGIN RETURN i > 0; END';`)
	why := d.imports(ImportRequest{App: d.name + "-bad", Environment: "prod", Database: "other"})
	if !strings.Contains(why, "violates check constraint") {
		d.Errorf("a row that its own check refuses: %q", why)
	}
	d.importGone()
	if n := d.sql(`SELECT count(*) FROM pg_database WHERE datname = 'other'`); n != "0" {
		d.Error("what was copied of it is still there")
	}
}

// importAway has the source's side on another node, which here is the same
// Docker by another connection.
func (d *dockerTest) importAway() {
	(&outside{db: d.db}).connect(d.m)
	d.create("18")
	local, err := d.db.ResolveServer("")
	d.must(err)
	id := d.source("postgres:16-alpine", "notes", nil)
	d.query(id, "postgres", everything)
	before := d.query(id, "postgres", peopleSum)
	d.must(d.db.CreateServer(&database.Server{Name: "elsewhere", Host: local.Host}))
	_, err = d.db.Exec(`UPDATE environments SET server = 'elsewhere'`)
	d.must(err)
	req := ImportRequest{App: d.name + "-notes", Environment: "prod", Database: "notes"}
	if why := d.imports(req); why != "" {
		d.Fatalf("%s\n%s", why, d.lastOp().Log)
	}
	if op := d.lastOp(); !strings.Contains(op.Log, "by way of Docktrine") || op.Params.Import.Rows != 21007 {
		d.Errorf("%+v", op)
	}
	if got := d.in("notes", peopleSum); got != before {
		d.Errorf("copied %s, want %s", got, before)
	}
	d.importGone()

	// Either side failing ends both
	d.query(id, "postgres", `CREATE FUNCTION fine(i int) RETURNS bool LANGUAGE plpgsql IMMUTABLE AS 'BEGIN RETURN true; END'; CREATE TABLE lied (i int CHECK (fine(i))); INSERT INTO lied VALUES (-1);
		CREATE OR REPLACE FUNCTION fine(i int) RETURNS bool LANGUAGE plpgsql IMMUTABLE AS 'BEGIN RETURN i > 0; END';`)
	req.Database = "other"
	if why := d.imports(req); !strings.Contains(why, "violates check constraint") {
		d.Errorf("a row that its own check refuses: %q", why)
	}
	d.importGone()
	d.query(id, "postgres", `DROP TABLE lied;`+slowTable)
	_, op, err := d.m.Import(context.Background(), d.get(), req, "test")
	d.must(err)
	d.sql(copying)
	d.must(d.n.cli.ContainerKill(context.Background(), id, "KILL"))
	if why := d.done(nil, op, nil); !strings.Contains(why, "the source") {
		d.Errorf("the source was killed: %q", why)
	}
	d.importGone()
	if n := d.sql(`SELECT count(*) FROM pg_database WHERE datname = 'other'`); n != "0" {
		d.Error("what was copied of it is still there")
	}
}

func importTests(t *testing.T, open func(*testing.T, string) *dockerTest) {
	for _, v := range [][2]string{{"postgres:15.20-trixie@sha256:dc4093953f104054d485ef4829eb20b7e72d7aec8851de75408333d4002f9dcd", "15"}, {"postgres:16-alpine", "16"}, {"postgres:17", "17"}, {"postgres:16-alpine", "18"}, {"postgres:18-trixie", "19"}} {
		t.Run("import "+v[1], func(t *testing.T) { open(t, "test-import-"+v[1]).importing(v[0], v[1]) })
	}
	t.Run("import cut short", func(t *testing.T) { open(t, "test-import-cut").importEnds() })
	t.Run("import refused", func(t *testing.T) { open(t, "test-import-no").importRefused() })
	t.Run("import from another node", func(t *testing.T) { open(t, "test-import-away").importAway() })
}
