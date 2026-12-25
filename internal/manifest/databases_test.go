package manifest

import (
	"strings"
	"testing"
)

func TestDatabases(t *testing.T) {
	parse := func(databases string) (*Manifest, error) {
		return Parse([]byte("app: shop\nimage: nginx\nenvironments:\n  prod:\n    node: n1\n    port: 80\n    env: {MODE: live}\n    databases:\n" + databases))
	}
	m, err := parse("      - name: shop-db\n      - {name: stats, secret: STATS_URL, database: numbers}\n")
	if err != nil {
		t.Fatal(err)
	}
	spec, err := m.Resolve("prod", "", "nginx")
	if err != nil || len(spec.Databases) != 2 || spec.Databases[0].SecretName() != "DATABASE_URL" || spec.Databases[1] != (DatabaseLink{Name: "stats", Secret: "STATS_URL", Database: "numbers"}) {
		t.Fatalf("%+v, %v", spec, err)
	}
	if m, err := parse("      - {name: a, replicas_secret: DB_RO_URL}\n"); err != nil {
		t.Error(err)
	} else if s, err := m.Resolve("prod", "", "nginx"); err != nil || s.Databases[0].ReplicasSecret != "DB_RO_URL" {
		t.Errorf("%+v, %v", s, err)
	}
	for databases, says := range map[string]string{
		"      - secret: X\n":                                "databases[0].name is required",
		"      - name: Shop\n":                               "isn't a database's name",
		"      - name: a\n      - name: a\n":                 "listed twice",
		"      - name: a\n      - name: b\n":                 "another database's already",
		"      - {name: a, secret: MODE}\n":                  "env sets MODE too",
		"      - {name: a, secret: 1X}\n":                    "name of a secret",
		"      - {name: a, replicas_secret: DATABASE_URL}\n": "secret of a database already",
		"      - {name: a, replicas_secret: MODE}\n":         "env sets MODE too",
		"      - {name: a, replicas_secret: 1X}\n":           "name of a secret",
	} {
		if _, err := parse(databases); err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("%q: %v, want %q", databases, err, says)
		}
	}
	spec.Environment, spec.Preview = "preview-x", true
	if err := spec.Validate(); err == nil || !strings.Contains(err.Error(), "previews") {
		t.Errorf("a named database for a preview: %v", err)
	}
}
