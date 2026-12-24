package managed

import (
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/logger"
	_ "github.com/mattn/go-sqlite3"
)

func openDB(t *testing.T) *database.DB {
	t.Helper()
	t.Setenv("CONFIG_PATH", t.TempDir())
	logger.Init()
	db, err := database.NewDatabaseConnection()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestCheckName(t *testing.T) {
	for _, name := range []string{"shop", "shop-db", "a", "db2", strings.Repeat("a", 40)} {
		if err := CheckName(name); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, name := range []string{"", "Shop", "shop_db", "shop.db", "-shop", "shop-", "shop-ro", "options", "new", "a/b", strings.Repeat("a", 41)} {
		if CheckName(name) == nil {
			t.Errorf("%q is allowed", name)
		}
	}
}

func TestResourceChecks(t *testing.T) {
	const gb = int64(1) << 30
	u := &deploy.Usage{MemTotal: 8 * gb, MemUsed: 5 * gb, DiskTotal: 100 * gb, DiskUsed: 50 * gb}
	for _, c := range []struct {
		memory int
		want   string
	}{{1024, deploy.CheckOK}, {2560, deploy.CheckWarning}, {3072, deploy.CheckWarning}, {4096, deploy.CheckFailed}} {
		if got := memoryCheck(u, c.memory); got.Status != c.want {
			t.Errorf("%d MB: %+v, want %s", c.memory, got, c.want)
		}
	}
	for _, c := range []struct {
		used int64
		want string
	}{{50, deploy.CheckOK}, {90, deploy.CheckWarning}, {98, deploy.CheckFailed}} {
		u.DiskUsed = c.used * gb
		if got := diskCheck(u, 3072); got.Status != c.want {
			t.Errorf("%d GB used: %+v, want %s", c.used, got, c.want)
		}
	}
}

func TestVersionCheck(t *testing.T) {
	v := Version{Major: "15", Minor: "15.20", EndOfLife: time.Date(2027, 11, 1, 0, 0, 0, 0, time.UTC)}
	for at, want := range map[string]string{"2026-06-01": deploy.CheckOK, "2027-01-01": deploy.CheckWarning, "2028-01-01": deploy.CheckWarning} {
		now, _ := time.Parse(time.DateOnly, at)
		if got := versionCheck(&v, "15", []Version{v}, now); got.Status != want {
			t.Errorf("at %s: %+v, want %s", at, got, want)
		}
	}
	if got := versionCheck(nil, "9", []Version{v}, time.Now()); got.Status != deploy.CheckFailed || !strings.Contains(got.Detail, "15") {
		t.Errorf("%+v", got)
	}
}

// A node that is gone can't be cleaned up: its databases can still be
// taken off the list, and a create that was cut short ends.
func TestNodeRemoved(t *testing.T) {
	db := openDB(t)
	if err := db.CreateServer(&database.Server{Name: "gone", Host: "tcp://127.0.0.1:1"}); err != nil {
		t.Fatal(err)
	}
	m := New(db, nil)
	op, err := db.CreateManagedDatabase(&database.ManagedDatabase{Name: "shop-db", Engine: PostgreSQL, Version: "18",
		Image: "x", MemoryMB: 512, Stanza: "s1"}, "gone", "docktrine-db.shop-db.1", database.OperationParams{}, "test")
	if err != nil {
		t.Fatal(err)
	}
	m.start(op)
	m.wg.Wait()
	ops, err := db.UnfinishedManagedOperations()
	if err != nil || len(ops) != 1 || ops[0].Status != database.OperationUndoing || !strings.Contains(ops[0].Message, "can't reach gone") {
		t.Fatalf("with the node down: %+v, %v; want it to wait for the node", ops, err)
	}
	if err := db.DeleteServer("gone"); err != nil {
		t.Fatal(err)
	}
	m.Resume()
	m.wg.Wait()
	d, err := db.GetManagedDatabase("shop-db")
	if err != nil || d.State != database.ManagedFailed {
		t.Fatalf("%+v, %v", d, err)
	}
	if _, _, err := m.Destroy(d, false, "test"); err != nil {
		t.Fatal(err)
	}
	m.wg.Wait()
	if d, _ := db.GetManagedDatabase("shop-db"); d != nil {
		t.Errorf("still there: %+v", d)
	}
}
