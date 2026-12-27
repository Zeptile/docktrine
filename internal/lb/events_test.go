package lb

import (
	"encoding/json"
	"testing"
)

// Zero and unknown are told apart: an older gateway doesn't send the
// evidence, and a newer one says 0.
func TestWAFEventEvidence(t *testing.T) {
	var p WAFEventPage
	if err := json.Unmarshal([]byte(`{"events": [
		{"seq": 1, "rule_id": 942100, "blocked": true, "would_block": true},
		{"seq": 2, "rule_id": 942100, "blocked": true, "would_block": true, "status": 0, "client_ok": 0, "credentials": false}]}`), &p); err != nil {
		t.Fatal(err)
	}
	if e := p.Events[0]; e.Status != nil || e.ClientOK != nil || e.Credentials != nil {
		t.Errorf("an older gateway's: %+v", e)
	}
	if e := p.Events[1]; e.Status == nil || *e.Status != 0 || e.ClientOK == nil || *e.ClientOK != 0 || e.Credentials == nil || *e.Credentials {
		t.Errorf("zero: %+v", e)
	}
}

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
