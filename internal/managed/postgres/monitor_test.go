package postgres

import (
	"strings"
	"testing"
)

func TestWithoutValues(t *testing.T) {
	for in, want := range map[string]string{
		"SELECT *\n\tFROM orders  WHERE id = $1 LIMIT 10":                    "SELECT * FROM orders WHERE id = $1 LIMIT 10",
		"CREATE ROLE bob LOGIN PASSWORD 'it''s secret' VALID UNTIL '2027'":   "CREATE ROLE bob LOGIN PASSWORD … VALID UNTIL …",
		`SELECT E'a\'secret', 2`:                                             "SELECT E…, 2",
		`SELECT 'C:\' , 'secret'`:                                            "SELECT …",
		"DO $$ BEGIN PERFORM 'secret'; END $$":                               "DO …",
		"SELECT $a$ secret $$ $a$, x$1, $2":                                  "SELECT …, x$1, $2",
		"SELECT 'secret":                                                     "SELECT …",
		"SELECT $x$ secret":                                                  "SELECT …",
		"SELECT 1 /* user=secret /* nested */ still secret */ + 2 -- secret": "SELECT 1 + 2",
		"/* secret": "",
		`SELECT "odd 'name" FROM "t--x" WHERE card = 4111111111111111`:          `SELECT "odd 'name" FROM "t--x" WHERE card = …`,
		"SELECT * FROM log_2026 WHERE pi > 3.14159 AND t2.a1000 = 5 GROUP BY 1": "SELECT * FROM log_2026 WHERE pi > … AND t2.a1000 = 5 GROUP BY 1",
		"SELECT name'secret'": "SELECT name…",
	} {
		if got := withoutValues(in); got != want {
			t.Errorf("%s\n got %s\nwant %s", in, got, want)
		}
	}
	long := withoutValues("SELECT " + strings.Repeat("é", mostText))
	if len(long) > mostText+len("…") || !strings.HasSuffix(long, "é…") {
		t.Errorf("%d long, ends in %q", len(long), long[len(long)-10:])
	}
}

func TestParseMeasured(t *testing.T) {
	m, err := parseMeasured("  700 200 1000\n{\"size\": 50, \"connections\": 3, \"max\": 100}")
	if err != nil || m.Disk.Free != 700 || m.Disk.Total != 900 || m.SizeBytes != 50 || m.Connections != 3 || m.MaxConnections != 100 {
		t.Errorf("%+v, %v", m, err)
	}
	if _, err := parseMeasured("nonsense"); err == nil {
		t.Error("read nonsense")
	}
}
