package storage

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestMissing(t *testing.T) {
	disk := (&Disk{}).Provides()
	cluster := Provides{Ranges: true, Large: true, Links: true}
	for use, need := range Needs {
		for what, p := range map[string]Provides{"a disk": disk, "the cluster": cluster} {
			if missing, err := Missing(use, p); err != nil || len(missing) > 0 {
				t.Errorf("%s can't go on %s: %v, %v", use, what, missing, err)
			}
		}
		// What the cluster says yes to and doesn't do
		for _, f := range []Feature{PutNew, Versions, Lock} {
			if slices.Contains(need.Must, f) || slices.Contains(need.Better, f) {
				t.Errorf("%s needs %s, which the cluster doesn't have", use, f)
			}
		}
	}
	got, err := Missing(Images, Provides{PutNew: true})
	if err != nil || !slices.Equal(got, []Feature{Ranges, Large}) {
		t.Errorf("images on a store with nothing: %v, %v", got, err)
	}
	if _, err := Missing("other", disk); err == nil {
		t.Error("an unknown use is fine with everything")
	}
}

// A feature is called the same in Provides, where it's kept, and as a Feature.
func TestFeatureNames(t *testing.T) {
	var all map[string]bool
	b, _ := json.Marshal(Provides{})
	if err := json.Unmarshal(b, &all); err != nil {
		t.Fatal(err)
	}
	if len(all) != 6 {
		t.Errorf("Provides has %d features", len(all))
	}
	for name := range all {
		var p Provides
		if err := json.Unmarshal([]byte(`{"`+name+`":true}`), &p); err != nil || !p.Has(Feature(name)) {
			t.Errorf("Has doesn't know %s: %v", name, err)
		}
	}
}
