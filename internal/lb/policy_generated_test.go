package lb

import "testing"

// A replicated app's tcp route is checked actively only: one refused dial
// during a rolling deploy mustn't take a replica out for 30 s.
func TestGeneratedTCPChecks(t *testing.T) {
	r := GeneratedL4Route("web", "prod", 1, KindTCP, 5432, "10.88.0.16:40000", "", nil, Options{Health: &Health{}})
	r.Backends = append(r.Backends, Backend{Address: "10.88.0.17:40000"})
	for source, passive := range map[string]bool{SourceGenerated: false, SourceCustom: true} {
		r.Source = source
		proxy := obj{}
		l4Balancing(proxy, &r, false, true)
		checks := proxy["health_checks"].(obj)
		if _, ok := checks["passive"]; ok != passive || checks["active"] == nil {
			t.Errorf("%s: %v", source, checks)
		}
	}
}
