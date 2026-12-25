package postgres

import "testing"

func TestParseRestored(t *testing.T) {
	r, err := parseRestored("INFO\n" + separator + "\n3\n2026-12-24T09:29:59.123456Z\nheap table \"a.b.c\":\n    ERROR:  invalid page\n")
	if err != nil || r.Epoch != 3 || r.Last == nil || r.Last.Second() != 59 || r.Damage != `heap table "a.b.c": ERROR: invalid page` {
		t.Errorf("%+v %v", r, err)
	}
	// Nothing was committed since the snapshot
	if r, err := parseRestored(separator + "\n2\n\n"); err != nil || r.Last != nil || r.Damage != "" {
		t.Errorf("%+v %v", r, err)
	}
	for _, bad := range []string{"", "2\n\n", separator + "\n\n", separator + "\n2\nyesterday\n"} {
		if r, err := parseRestored(bad); err == nil {
			t.Errorf("%q: %+v", bad, r)
		}
	}
}
