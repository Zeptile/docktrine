package suggest

import (
	"testing"

	"github.com/Zeptile/docktrine/internal/database"
)

// One that was put away comes back for a new path, not for another ID.
func TestAway(t *testing.T) {
	put := func(rule int, places ...string) database.WAFPutAway {
		return database.WAFPutAway{Rule: rule, Places: places}
	}
	for _, c := range []struct {
		name   string
		places []string
		list   []database.WAFPutAway
		want   bool
	}{
		{"nothing put away", []string{"/a"}, nil, false},
		{"the same", []string{"/a"}, []database.WAFPutAway{put(1, "/a")}, true},
		{"another rule's", []string{"/a"}, []database.WAFPutAway{put(2, "/a")}, false},
		{"less than then", []string{"/a"}, []database.WAFPutAway{put(1, "/a", "/b")}, true},
		{"more than then", []string{"/a", "/b"}, []database.WAFPutAway{put(1, "/a")}, false},
		{"under it is new too", []string{"/a/photo"}, []database.WAFPutAway{put(1, "/a")}, false},
		{"joined, of two put away", []string{"/a", "/b"}, []database.WAFPutAway{put(1, "/a"), put(1, "/b")}, true},
		{"a short ID nothing gave away", []string{"/orders/8f3a"}, []database.WAFPutAway{put(1, "/orders/")}, true},
		{"a name where IDs were", []string{"/orders/export"}, []database.WAFPutAway{put(1, "/orders/")}, false},
		{"IDs where a name was", []string{"/orders/"}, []database.WAFPutAway{put(1, "/orders/export")}, false},
	} {
		if got := away(Suggestion{Rule: 1, Places: c.places}, c.list); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}
