package lb

import (
	"reflect"
	"testing"
)

func TestOwnExclusions(t *testing.T) {
	block := Firewall{Mode: FirewallBlock}
	r := Route{ID: 1, Kind: KindHTTP, Source: SourceSystem, Firewall: &Firewall{Mode: FirewallBlock,
		Exclusions: []FirewallExclusion{{Rule: 942100, Path: "/api/me"}}}}
	has := func(h obj, want obj) bool {
		list, _ := h["exclusions"].([]any)
		for _, x := range list {
			if reflect.DeepEqual(x, want) {
				return true
			}
		}
		return false
	}
	method, own := obj{"rule": 911100}, obj{"rule": 942100, "path": "/api/me"}
	content := obj{"rule": 930000, "to": 944999, "path": "/api/deployments"}

	h := renderWAF(&r, block, true)
	if !has(h, method) || !has(h, content) || !has(h, own) {
		t.Errorf("Docktrine's own route: %v", h["exclusions"])
	}
	// They're not the admin's, so they're not stored with theirs
	if len(r.Firewall.Exclusions) != 1 {
		t.Errorf("stored: %v", r.Firewall.Exclusions)
	}
	// An older gateway refuses a config with a range in it
	h = renderWAF(&r, block, false)
	for _, x := range h["exclusions"].([]any) {
		if _, ok := x.(obj)["to"]; ok {
			t.Errorf("a range for a gateway without them: %v", x)
		}
	}
	if !has(h, method) || !has(h, own) {
		t.Errorf("without ranges: %v", h["exclusions"])
	}
	// Still off until it's turned on, and nobody else gets them
	r.Firewall = nil
	if h := renderWAF(&r, block, true); h != nil {
		t.Errorf("on by itself: %v", h)
	}
	r.Source = SourceGenerated
	if h := renderWAF(&r, block, true); h["exclusions"] != nil {
		t.Errorf("an app's route: %v", h["exclusions"])
	}
}
