package docktrine

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/caddyserver/caddy/v2"
)

// caddy-l4's random_choose ends the process here: three of four backends
// down leaves empty slots in its sample. Ours answers every time, from the
// one that's up, and shares between the ones that are.
func TestRandomChooseDown(t *testing.T) {
	a, b, c, d := newTierBackend(t, "a"), newTierBackend(t, "b"), newTierBackend(t, "c"), newTierBackend(t, "d")
	addr := runTiers(t, tierTCP, "docktrine_random_choose", 0, 0, a, b, c, d)
	waitAnswers(t, addr, "a", "b", "c", "d")
	b.stop()
	c.stop()
	d.stop()
	waitAnswers(t, addr, "a")

	var mu sync.Mutex
	got := map[string]int{}
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			for range 50 {
				answer := tierGet(addr, "/")
				mu.Lock()
				got[answer]++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if got["a"] != 1000 {
		t.Errorf("answers: %v, want 1000 from a", got)
	}
	d.start()
	waitAnswers(t, addr, "a", "d")
	a.stop()
	d.stop()
	waitAnswers(t, addr, "")
}

func TestRandomChooseRefused(t *testing.T) {
	ctx, cancel := caddy.NewContext(caddy.Context{Context: t.Context()})
	defer cancel()
	for cfg, want := range map[string]string{
		`{}`:            "",
		`{"choose": 3}`: "",
		`{"choose": 1}`: "at least 2",
	} {
		_, err := ctx.LoadModuleByID("layer4.proxy.selection_policies.docktrine_random_choose", json.RawMessage(cfg))
		if (want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), want)) {
			t.Errorf("%s: %v, want %q", cfg, err, want)
		}
	}
}
