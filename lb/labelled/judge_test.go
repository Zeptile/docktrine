package main

import (
	"encoding/json"
	"testing"
)

// The bar: no attack is likely, and the app's own requests that only have an
// unusual form are. events/ has one attack per rule; run.sh makes them all.
func TestBar(t *testing.T) {
	// A crowd that does exactly what customers do can't be told from them.
	// Kept here so nobody takes it for a surprise
	known := map[string]bool{"attack-foolers 901600-4 911100 /crs-plugin-contract-test/": true}
	for _, file := range []string{"events/detect.jsonl.gz", "events/block.jsonl.gz"} {
		cases := map[string][]*event{}
		err := lines(file, func(b []byte) error {
			e := new(event)
			err := json.Unmarshal(b, e)
			k := e.Kind + " " + e.Case
			if e.Kind == "browser" {
				k = e.Kind
			}
			cases[k+"\n"+e.Route] = append(cases[k+"\n"+e.Route], e)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		found := map[string]bool{}
		hostiles := 0
		for k, events := range cases {
			kind := events[0].Kind
			if hostile(kind) {
				hostiles++
			}
			for _, v := range suggest(events) {
				if v.answer != likely {
					continue
				}
				name := k[:len(k)-len(events[0].Route)-1] + " " + verdictName(v)
				if kind == "browser" {
					found[verdictName(v)] = true
				} else if hostile(kind) && kind != "forged" && !known[name] {
					t.Errorf("%s: %s is likely", file, name)
				}
			}
		}
		if hostiles < 500 {
			t.Errorf("%s has only %d hostile cases", file, hostiles)
		}
		for _, want := range []string{"911100 /api/bookings/", "911100 /api/profile", "920420 /api/track", "943110 /api/bookings"} {
			if !found[want] {
				t.Errorf("%s: %s isn't likely", file, want)
			}
		}
	}
}

func verdictName(v verdict) string {
	b, _ := json.Marshal(v.rule)
	return string(b) + " " + v.path
}
