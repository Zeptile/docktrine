package lb

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestHistogram(t *testing.T) {
	if (Histogram{}).Quantile(0.5) != nil {
		t.Error("a quantile of nothing")
	}
	h := make(Histogram, len(LatencyBounds)+1)
	h[5] = 90  // 7.5 to 10 ms
	h[11] = 10 // 75 to 100 ms
	if p := *h.Quantile(0.5); p < 7.5 || p > 10 {
		t.Errorf("p50 %v", p)
	}
	if p := *h.Quantile(0.95); p < 75 || p > 100 {
		t.Errorf("p95 %v", p)
	}
	slow := make(Histogram, len(LatencyBounds)+1)
	slow[len(LatencyBounds)] = 1
	if p := *slow.Quantile(0.5); p != 60000 {
		t.Errorf("slower than every bound: %v", p)
	}
	if got := UnpackHistogram(h.Pack()); !slices.Equal(got, h[:12]) {
		t.Errorf("unpacked %v", got)
	}
	if got := h.Add(Histogram{1}); got[0] != 1 || got[5] != 90 || h[0] != 0 {
		t.Errorf("added %v", got)
	}
}

// Counting is only in the config when the gateway can do it, and wraps
// every HTTP route once, the catch-all never.
func TestRenderTraffic(t *testing.T) {
	s := DefaultSettings()
	off, err := Render(fullRoutes(), testCerts(t), s)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(off), TrafficHandler) {
		t.Error("counting without being asked")
	}
	s.Traffic = true
	on, err := Render(fullRoutes(), testCerts(t), s)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Count(string(on), TrafficHandler), strings.Count(string(on), `"handler": "subroute"`); got != want || got == 0 {
		t.Errorf("%d counted of %d", got, want)
	}
	if !json.Valid(on) {
		t.Error("not JSON")
	}
}
