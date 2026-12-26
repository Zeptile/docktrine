package gateway

import (
	"context"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/limits"
	"github.com/docker/docker/api/types/container"
)

func TestLimited(t *testing.T) {
	r := &dockerRuntime{opts: Options{Network: "host", DataVolume: "d", AdminVolume: "a"}}
	if !limited(limits.Least(r.hostConfig(), capabilities...)) {
		t.Fatal("a new container would be replaced again and again")
	}
	if limited(nil) || limited(&container.HostConfig{}) {
		t.Fatal("a container from before the limits passes")
	}
	for what, change := range map[string]func(*container.HostConfig){
		"privileged":     func(h *container.HostConfig) { h.Privileged = true },
		"writable":       func(h *container.HostConfig) { h.ReadonlyRootfs = false },
		"nothing drop":   func(h *container.HostConfig) { h.CapDrop = nil },
		"one more cap":   func(h *container.HostConfig) { h.CapAdd = append(h.CapAdd, "NET_RAW") },
		"no cap":         func(h *container.HostConfig) { h.CapAdd = nil },
		"new privileges": func(h *container.HostConfig) { h.SecurityOpt = []string{"no-new-privileges:false"} },
	} {
		h := limits.Least(r.hostConfig(), capabilities...)
		change(h)
		if limited(h) {
			t.Errorf("%s passes", what)
		}
	}
}

// An old container that was put back serves, so the instance is fine, but
// the status and an alert say it wasn't updated.
func TestKeptIsReported(t *testing.T) {
	m, db, _, rt := setup(t)
	turnOn(t, db)
	rt.kept = "the new container didn't serve"
	if err := m.Reconcile(context.Background(), CauseReconcile); err != nil {
		t.Fatal(err)
	}
	st, err := m.Status(context.Background())
	if err != nil || st.Error != rt.kept || !st.InSync {
		t.Fatalf("status %+v, %v", st, err)
	}
	open := func() (messages []string) {
		m.updateAlerts()
		alerts, err := db.ListAlerts(false, 50)
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range alerts {
			if a.Kind == AlertInstance {
				messages = append(messages, a.Message)
			}
		}
		return messages
	}
	if a := open(); len(a) != 1 || !strings.Contains(a[0], rt.kept) {
		t.Fatalf("alerts %q", a)
	}
	rt.kept = ""
	if a := open(); len(a) != 0 {
		t.Fatalf("alerts after an update: %q", a)
	}
}
