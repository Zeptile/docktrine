package managed

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/docker/docker/api/types/container"
)

func (d *dockerTest) look(at time.Time) {
	d.Helper()
	d.must(d.m.WatchMonitor(context.Background(), at))
}

func (d *dockerTest) monitored(version string) {
	ctx := context.Background()
	db := d.create(version)
	id := containerName(d.name, 1)
	d.must(d.m.AddInner(ctx, db, "shop"))
	now := time.Now()
	d.look(now)
	if s := d.m.monitor.of(db.ID); s.trouble != "" {
		d.Fatalf("counting the queries: %s", s.trouble)
	}

	// As an app: one that is slow with a value in it, one that is run often,
	// and a password in a command
	const secret = "s3cret-value-4711"
	d.query(id, "shop", `SET ROLE shop; CREATE TABLE orders (id int, note text);
INSERT INTO orders SELECT n, 'x' FROM generate_series(1, 20000) n;
SELECT count(*), pg_sleep(0.4) FROM orders WHERE note != '`+secret+`';
SELECT count(*), pg_sleep(0.4) FROM orders WHERE note != 'another value';
SET SESSION my.password = '`+secret+`';
DO $x$ BEGIN PERFORM '`+secret+`', pg_sleep(0.3); END $x$;`)
	// The superuser's own don't count
	d.sql("SELECT pg_sleep(0.5) AS mine")
	d.look(now.Add(5 * time.Minute))
	r, err := d.m.Monitoring(db, 1, now.Add(5*time.Minute))
	d.must(err)
	out, _ := json.Marshal(r)
	if strings.Contains(string(out), secret) || strings.Contains(string(out), "another value") {
		d.Errorf("a value is in the answer: %s", out)
	}
	if len(r.Queries) < 2 || !strings.HasPrefix(r.Queries[0].Text, "SELECT count(*), pg_sleep($1) FROM orders WHERE note != $2") || r.Queries[0].Calls != 2 ||
		r.Queries[0].MS < 800 || r.Queries[0].Database != "shop" || r.Queries[0].Share < 40 || r.Queries[0].Share > 90 {
		d.Errorf("the slowest: %+v", r.Queries)
	}
	do := false
	for _, q := range r.Queries {
		do = do || strings.HasPrefix(q.Text, "DO")
		if strings.Contains(q.Text, "AS mine") {
			d.Errorf("a query of the superuser: %+v", q)
		}
	}
	if !do {
		d.Errorf("the DO isn't there: %+v", r.Queries)
	}
	health := d.m.Status(ctx, db)[0].Health
	if len(r.Size) == 0 || r.MeasuredAt == nil || r.DiskFree <= 0 || r.DiskTotal <= r.DiskFree || r.Size[len(r.Size)-1].Value < float64(health.SizeBytes)*0.9 {
		d.Errorf("measured: %s", out)
	}
	// Nothing ran since: it isn't counted twice, and neither after a restart
	// of Docktrine
	before := r.Queries[0].Calls
	d.look(now.Add(10 * time.Minute))
	d.m.monitor = newMonitorWatch()
	d.look(now.Add(15 * time.Minute))
	d.look(now.Add(20 * time.Minute))
	if r, err = d.m.Monitoring(db, 1, now.Add(20*time.Minute)); err != nil || r.Queries[0].Calls != before {
		d.Errorf("counted again: %+v, %v", r.Queries, err)
	}

	// Its connections, up to the last: 50 with 512 MB, of which PostgreSQL
	// keeps 3 for the superuser
	made, err := d.n.cli.ContainerExecCreate(ctx, id, container.ExecOptions{User: "postgres", Cmd: []string{"sh", "-c",
		"for i in $(seq 47); do psql -XAtq -d postgres -c 'SELECT pg_sleep(600)' & done; wait"}})
	d.must(err)
	d.must(d.n.cli.ContainerExecStart(ctx, made.ID, container.ExecStartOptions{Detach: true}))
	for i := 0; d.sql("SELECT count(*) >= 47 FROM pg_stat_activity WHERE query LIKE 'SELECT pg_sleep(600)%'") != "t"; i++ {
		if i == 60 {
			d.Fatal("the connections don't come")
		}
		time.Sleep(500 * time.Millisecond)
	}
	d.look(now.Add(21 * time.Minute))
	d.look(now.Add(22 * time.Minute))
	if a := d.alerts(); !strings.Contains(a, "database-connections warning: 47 of the 50 connections") {
		d.Errorf("with 47 connections: %q", a)
	}
	d.sql("SELECT count(pg_terminate_backend(pid)) FROM pg_stat_activity WHERE query LIKE 'SELECT pg_sleep(600)%' AND pid != pg_backend_pid()")
	time.Sleep(time.Second)
	d.look(now.Add(25 * time.Minute))
	if a := d.alerts(); strings.Contains(a, "database-connections") {
		d.Errorf("without them: %q", a)
	}
	// The chart has them, though they were gone when it was kept
	if r, err = d.m.Monitoring(db, 1, now.Add(25*time.Minute)); err != nil || r.Connections[len(r.Connections)-1].Value < 47 {
		d.Errorf("connections: %+v, %v", r.Connections, err)
	}

	// A crash, and nobody starts it
	d.must(d.n.cli.ContainerKill(ctx, id, "KILL"))
	d.look(now.Add(26 * time.Minute))
	if a := d.alerts(); strings.Contains(a, "database-down") {
		d.Errorf("at once: %q", a)
	}
	d.look(now.Add(30 * time.Minute))
	if a := d.alerts(); !strings.Contains(a, "database-down critical: The database "+d.name) || !strings.Contains(a, "is not running") {
		d.Errorf("after 4 minutes: %q", a)
	}
	d.ok(d.m.Start(db, "test"))
	d.look(now.Add(31 * time.Minute))
	if a := d.alerts(); strings.Contains(a, "database-down") {
		d.Errorf("it answers again: %q", a)
	}
	// Frozen: it's asked, and nothing comes
	d.must(d.n.cli.ContainerPause(ctx, id))
	began := time.Now()
	d.look(now.Add(32 * time.Minute))
	d.must(d.n.cli.ContainerUnpause(ctx, id))
	if took := time.Since(began); took > monitorTimeout+5*time.Second {
		d.Errorf("a frozen one held it up for %s", took)
	}
	d.look(now.Add(33 * time.Minute))
	if s := d.m.monitor.of(db.ID); !s.away.IsZero() {
		d.Errorf("still away: %s", s.why)
	}
}

// lagKept has the replicas' lag kept.
func (o *otherNode) lagKept() {
	o.create("18")
	o.add()
	o.watch()
	now := time.Now()
	o.look(now)
	r, err := o.m.Monitoring(o.get(), 1, now)
	o.must(err)
	if len(r.Lag) != 1 || r.Lag[0].Node != "node-b" || len(r.Lag[0].Points) != 1 || r.Lag[0].Points[0].Value > 60 {
		o.Fatalf("lag: %+v", r.Lag)
	}
}
