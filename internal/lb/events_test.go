package lb

import "testing"

func TestEventRetention(t *testing.T) {
	if r := (EventRetention{}).WithDefaults(); r != (EventRetention{Days: 14, Events: 100000}) {
		t.Fatalf("defaults: %+v", r)
	}
	if r := (EventRetention{Days: 3}).WithDefaults(); r != (EventRetention{Days: 3, Events: 100000}) {
		t.Fatalf("days only: %+v", r)
	}
	for _, r := range []EventRetention{{}, {Days: 1, Events: 1000}, {Days: 365, Events: 10000000}} {
		if err := r.Validate(); err != nil {
			t.Errorf("%+v: %v", r, err)
		}
	}
	for _, r := range []EventRetention{{Days: -1}, {Days: 366}, {Events: 999}, {Events: 10000001}} {
		if err := r.Validate(); err == nil {
			t.Errorf("%+v passed", r)
		}
	}
	for _, e := range []struct {
		e    WAFEvent
		want string
	}{{WAFEvent{Blocked: true, WouldBlock: true}, ActionBlocked}, {WAFEvent{WouldBlock: true}, ActionWouldBlock}, {WAFEvent{}, ActionLogged}} {
		if got := e.e.Action(); got != e.want {
			t.Errorf("%+v: %s", e.e, got)
		}
	}
}
