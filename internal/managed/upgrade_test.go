package managed_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/Zeptile/docktrine/internal/managed"
	"github.com/Zeptile/docktrine/internal/managed/postgres"
)

// What the registry says is kept with its digest, and it isn't asked again
// too soon.
func TestCheckReleases(t *testing.T) {
	t.Setenv("CONFIG_PATH", t.TempDir())
	logger.Init()
	db, err := database.NewDatabaseConnection()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	m := managed.New(db, postgres.New())
	asked, away := 0, error(nil)
	digest := "sha256:" + strings.Repeat("b", 64)
	tags := []string{"18.98-trixie", "18.97-trixie", "18-trixie", "19.99-trixie", "17.98-bookworm", "18.99-alpine"}
	m.Connect(managed.Outside{
		Tags: func(_ context.Context, repository string) ([]string, error) {
			asked++
			if repository != "postgres" {
				t.Errorf("asked for %s", repository)
			}
			return tags, away
		},
		Digest: func(_ context.Context, image string) (string, error) {
			if image != "postgres:18.98-trixie" {
				t.Errorf("asked for the digest of %s", image)
			}
			return digest, nil
		},
	})
	check := func(fresh, retry time.Duration, want int) error {
		t.Helper()
		err := m.CheckReleases(ctx, fresh, retry)
		if asked != want {
			t.Errorf("asked %d times, want %d", asked, want)
		}
		return err
	}
	// Without databases there is nothing to ask for
	if err := check(0, 0, 0); err != nil {
		t.Fatal(err)
	}
	made := func(name, version, image string) *database.ManagedDatabase {
		op, err := db.CreateManagedDatabase(&database.ManagedDatabase{Name: name, Engine: managed.PostgreSQL, Version: version, Image: image, MemoryMB: 512, Stanza: name},
			"local", "v", database.OperationParams{}, "test")
		if err == nil {
			err = db.FinishManagedOperation(op, database.OperationSucceeded, "", database.ManagedStopped)
		}
		if err != nil {
			t.Fatal(err)
		}
		d, _ := db.GetManagedDatabase(name)
		return d
	}
	pins := map[string]managed.Version{}
	for _, v := range m.Versions() {
		pins[v.Major] = v
	}
	shop, wiki, old := made("shop", "18", pins["18"].Image), made("wiki", "17", pins["17"].Image), made("old", "16", "postgres:16.1-trixie")
	fails := made("fails", "18", pins["18"].Image)
	fails.State = database.ManagedFailed

	// Before it's asked, those that Docktrine comes with
	if at, err := m.Notice(shop, wiki, old, fails); err != nil || at != nil || shop.Upgrade != nil || wiki.Upgrade != nil || old.Upgrade == nil || old.Upgrade.Image != pins["16"].Image {
		t.Errorf("at first: %v %v, %+v %+v %+v", at, err, shop.Upgrade, wiki.Upgrade, old.Upgrade)
	}
	if err := check(time.Hour, time.Hour, 1); err != nil {
		t.Fatal(err)
	}
	at, err := m.Notice(shop, wiki, old, fails)
	if err != nil || at == nil || time.Since(*at) > time.Minute {
		t.Errorf("asked at %v, %v", at, err)
	}
	if u := shop.Upgrade; u == nil || u.Version != "18.98" || u.Image != "postgres:18.98-trixie@"+digest || u.Problem != "" || !strings.HasSuffix(u.Notes, "/release/18.98/") {
		t.Errorf("shop: %+v", u)
	}
	if u := wiki.Upgrade; u == nil || u.Version != "17.98" || !strings.Contains(u.Problem, "another Debian release") {
		t.Errorf("wiki: %+v", u)
	}
	if u := old.Upgrade; u == nil || u.Image != pins["16"].Image {
		t.Errorf("old: %+v", u)
	}
	if fails.Upgrade != nil {
		t.Errorf("one that isn't there: %+v", fails.Upgrade)
	}

	// Not again too soon, also after a failure, which keeps what is known
	check(time.Hour, 0, 1)
	check(0, time.Hour, 1)
	away = errors.New("no route to host")
	if err := check(0, 0, 2); !errors.Is(err, away) {
		t.Errorf("away: %v", err)
	}
	if known, err := db.ManagedReleases(); err != nil || len(known.Images) != 2 || !known.CheckedAt.Equal(*at) {
		t.Errorf("after a failure: %+v, %v", known, err)
	}

	// What can't be, and why
	refused := func(d *database.ManagedDatabase, version string) string {
		t.Helper()
		p, err := m.PlanUpgrade(ctx, d, managed.UpgradeRequest{Version: version})
		if err != nil {
			return err.Error()
		}
		for _, c := range p.Checks {
			if c.Status == "failed" {
				return c.Title + ": " + c.Detail
			}
		}
		return ""
	}
	for _, c := range []struct {
		d             *database.ManagedDatabase
		version, says string
	}{
		{shop, "19", "another major version than 18"},
		{shop, "19.0", "Create a new database with 19"},
		{shop, "17.12", "older major version"},
		{shop, "18.97", "the newest of 18, which is 18.98"},
		{shop, "18.98", "Start it first"},
		{shop, "", "Start it first"},
		{wiki, "", "Another Debian release"},
	} {
		if got := refused(c.d, c.version); !strings.Contains(got, c.says) {
			t.Errorf("%s to %q: %q, want %q", c.d.Name, c.version, got, c.says)
		}
	}
	tags, away = nil, nil
	if err := check(0, 0, asked+1); err != nil {
		t.Fatal(err)
	}
	p, err := m.PlanUpgrade(ctx, shop, managed.UpgradeRequest{})
	if err != nil || p.To != "" || !slices.ContainsFunc(p.Checks, func(c deploy.Check) bool { return strings.Contains(c.Title, "newest version") }) {
		t.Errorf("the newest: %+v, %v", p, err)
	}
	if got := refused(shop, "18.98"); !strings.Contains(got, "isn't out") {
		t.Errorf("one that isn't out: %q", got)
	}
}
