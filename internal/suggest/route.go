package suggest

import (
	"slices"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/exclusions"
	"github.com/Zeptile/docktrine/internal/lb"
)

const (
	// Window is how far back suggestions look, unless told
	Window = 7 * 24 * time.Hour
	// maxEvents is how many events are read at most, the newest
	maxEvents = 50_000
)

// Found is what a route's stored events suggest.
type Found struct {
	Events []database.WAFEvent
	// There were more, older ones
	Cut bool
	// All of them, as Judge gives them, and those not put away
	All, Shown []Suggestion
	// What was put away, also what no longer hides anything
	PutAway []database.WAFPutAway
}

// Route judges a route's events since a time. have are its exclusions.
func Route(db *database.DB, routeID int64, have []lb.FirewallExclusion, since time.Time) (*Found, error) {
	// Only the route and the time narrow it: a visitor is judged on all it did
	events, err := db.ListWAFEvents(database.WAFEventFilter{RouteID: &routeID, Since: since}, 0, maxEvents+1)
	if err != nil {
		return nil, err
	}
	f := &Found{Events: events}
	if f.Cut = len(events) > maxEvents; f.Cut {
		f.Events = events[:maxEvents]
	}
	if f.PutAway, err = db.ListWAFPutAway(routeID); err != nil {
		return nil, err
	}
	f.All = Judge(f.Events, have)
	for _, s := range f.All {
		if s.Answer == LeftAlone || !away(s, f.PutAway) {
			f.Shown = append(f.Shown, s)
		}
	}
	return f, nil
}

// away says whether a suggestion was put away, and covers nothing new since.
func away(s Suggestion, list []database.WAFPutAway) bool {
	var known []string
	for _, p := range list {
		if p.Rule == s.Rule {
			known = append(known, p.Places...)
		}
	}
	for _, place := range s.Places {
		if !slices.ContainsFunc(known, func(k string) bool { return exclusions.Same(k, place) }) {
			return false
		}
	}
	return len(known) > 0
}

// MayBeLikely is a cheap look at whether a route can have a likely suggestion
// at all, before its events are read and judged. It's never wrong when it
// says no.
func MayBeLikely(db *database.DB, routeID int64, since time.Time) (bool, error) {
	n, err := db.WAFCustomers(routeID, since, formRules, minUse)
	return n >= minSessions, err
}

// Likelies are the likely ones of a list.
func Likelies(list []Suggestion) []Suggestion {
	n := slices.IndexFunc(list, func(s Suggestion) bool { return s.Answer != Likely })
	if n < 0 {
		n = len(list)
	}
	return list[:n]
}
