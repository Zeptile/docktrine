package postgres

import (
	"errors"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/managed"
)

func TestParseSource(t *testing.T) {
	for in, want := range map[string]managed.ImportSource{
		"postgres://me:p%40ss@db.example.com/shop":                                   {Host: "db.example.com", Port: 5432, User: "me", Password: "p@ss", Database: "shop"},
		" postgresql://me@[fd00::1]:5433?sslmode=verify-full&schema=public ":         {Host: "fd00::1", Port: 5433, User: "me", Database: "me", SSLMode: "verify-full"},
		"postgres://me:x@db/shop?options=endpoint%3Dabc&channel_binding=require&a=b": {Host: "db", Port: 5432, User: "me", Password: "x", Database: "shop", Options: "endpoint=abc", ChannelBinding: "require"},
	} {
		if got, err := (Driver{}).ParseSource(in); err != nil || *got != want {
			t.Errorf("%s: %+v, %v", in, got, err)
		}
	}
	for _, in := range []string{"", "db.example.com", "mysql://me:secret@db/x", "postgres://db/x", "postgres://me:secret@/x", "postgres://me:se%cret@db/x",
		"postgres://me:a@b/secret@db/x", "postgres://me:secret@a,b/x", "postgres://me:secret@db:99999/x", "postgres://me:secret@db/x?sslmode=on",
		"postgres://me:secret%0Ahost=evil@db/x", "host=db password=secret"} {
		if _, err := (Driver{}).ParseSource(in); err == nil || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "se%cret") {
			t.Errorf("%s: %v", in, err)
		}
	}
}

func TestSourceIn(t *testing.T) {
	for _, c := range []struct {
		env  []string
		want managed.ImportSource
		file string
		ok   bool
	}{
		{[]string{"PG_MAJOR=16", "POSTGRES_PASSWORD=x"}, managed.ImportSource{Host: "127.0.0.1", Port: 5432, SSLMode: "prefer", User: "postgres", Password: "x", Database: "postgres"}, "", true},
		{[]string{"PG_MAJOR=16", "POSTGRES_USER=me", "POSTGRES_PASSWORD_FILE=/run/secrets/p", "PGPORT=5555"}, managed.ImportSource{Host: "127.0.0.1", Port: 5555, SSLMode: "prefer", User: "me", Database: "me"}, "/run/secrets/p", true},
		{[]string{"BITNAMI_APP_NAME=postgresql", "POSTGRESQL_USERNAME=me", "POSTGRESQL_PASSWORD=a=b", "POSTGRESQL_DATABASE=shop"}, managed.ImportSource{Host: "127.0.0.1", Port: 5432, SSLMode: "prefer", User: "me", Password: "a=b", Database: "shop"}, "", true},
		{[]string{"DATABASE_URL=postgres://db"}, managed.ImportSource{}, "", false},
	} {
		if got, file, ok := (Driver{}).SourceIn(c.env); got != c.want || file != c.file || ok != c.ok {
			t.Errorf("%v: %+v %q %v", c.env, got, file, ok)
		}
	}
}

func TestImportTrouble(t *testing.T) {
	for in, want := range map[string]string{
		"<<source: psql: error: connection to server at \"10.0.0.5\", port 5432 failed: FATAL:  password authentication failed for user \"me\"\t>>":                                                              `the source: password authentication failed for user "me"`,
		"<<target: pg_restore: error: could not execute query: ERROR:  duplicate key value\tDETAIL:  Key (mail)=(a@b.c) already exists.\t>>":                                                                     "putting it in: duplicate key value",
		"<<target: pg_restore: error: COPY failed for table \"t\": ERROR:  value too long\tCONTEXT:  COPY t, line 1: \"private\"\t>>; <<source: pg_dump: error: could not write to output file: Broken pipe\t>>": "putting it in: value too long",
		"<<source: pg_dump: error: query failed: server closed the connection unexpectedly\t>>; <<target: pg_restore: error: could not read from input file: end of file\t>>":                                    "the source: query failed: server closed the connection unexpectedly",
		"<<target: pg_restore: error: could not execute query: ERROR:  unrecognized parameter \"pg_attver\"\t>>":                                                                                                 "putting it in: unrecognized parameter \"pg_attver\", which a newer minor version made: upgrade this database to its newest one, then import again",
		"<<target: \t>>; docktrine: the disk is nearly full": managed.ErrDiskFull.Error(),
		"<<source: >>":                   "the copy was cut short",
		"exited with 137: it was killed": "exited with 137: it was killed",
	} {
		if got := importTrouble(errors.New(in)).Error(); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}
