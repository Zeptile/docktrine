package main

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/wgnet"
)

// handshakeRunner answers `wg show wg0 latest-handshakes` with the time it
// returns, and records the rest.
type handshakeRunner struct {
	calls     []string
	handshake func() int64
	gw        string
}

func (h *handshakeRunner) Run(stdin []byte, name string, args ...string) (string, error) {
	cmd := strings.Join(append([]string{name}, args...), " ")
	h.calls = append(h.calls, cmd)
	if cmd == "wg show wg0 latest-handshakes" {
		return fmt.Sprintf("%s\t%d\n", h.gw, h.handshake()), nil
	}
	return "", nil
}

func rotationAgent(t *testing.T, r Runner, now *time.Time) (*Agent, string) {
	t.Helper()
	_, gw, _ := wgnet.GenerateKey()
	a := &Agent{Dir: t.TempDir(), Run: r, Now: func() time.Time { return *now }}
	c := &wgnet.Config{
		Interface: wgnet.InterfaceConfig{Name: "wg0", Address: "10.88.0.16/16", MTU: 1420},
		Peers:     []wgnet.Peer{{PublicKey: gw, AllowedIPs: []string{"10.88.0.0/16"}, Endpoint: "wg.test:51820", PersistentKeepalive: 25}},
		Firewall:  []wgnet.Chain{},
	}
	b, _ := c.JSON()
	if err := os.WriteFile(a.configPath(), b, 0o600); err != nil {
		t.Fatal(err)
	}
	return a, gw
}

func TestRotateKeepsNextKey(t *testing.T) {
	now := time.Now()
	a, _ := rotationAgent(t, &fakeRunner{}, &now)
	first, err := a.Rotate()
	if err != nil {
		t.Fatal(err)
	}
	again, err := a.Rotate()
	if err != nil {
		t.Fatal(err)
	}
	if first.PendingPublicKey == first.PublicKey || again.PendingPublicKey != first.PendingPublicKey || again.PublicKey != first.PublicKey {
		t.Fatalf("rotate should make one next key and keep it: %+v then %+v", first, again)
	}
	if _, err := os.Stat(a.switchPath()); err == nil {
		t.Fatal("rotate alone mustn't schedule a switch")
	}
}

func TestSwitchNeedsNextKey(t *testing.T) {
	now := time.Now()
	a, _ := rotationAgent(t, &fakeRunner{}, &now)
	if _, err := a.ScheduleSwitch(); err == nil {
		t.Fatal("switched with no next key")
	}
}

func TestSwitchKeepsKeyAfterHandshake(t *testing.T) {
	now := time.Now()
	r := &handshakeRunner{}
	a, gw := rotationAgent(t, r, &now)
	r.gw = gw
	rot, _ := a.Rotate()
	if _, err := a.ScheduleSwitch(); err != nil {
		t.Fatal(err)
	}
	// The old handshake, then a new one 3 s after the switch
	start := now.Add(SwitchDelay)
	r.handshake = func() int64 {
		if now.Sub(start) >= 3*time.Second {
			return now.Unix()
		}
		return start.Add(-time.Minute).Unix()
	}
	ran, err := a.RunSwitch(func(d time.Duration) { now = now.Add(d) })
	if !ran || err != nil {
		t.Fatalf("ran %v, err %v", ran, err)
	}
	_, public, _ := a.Key()
	if public != rot.PendingPublicKey {
		t.Fatalf("key is %s, want the new %s", public, rot.PendingPublicKey)
	}
	for _, f := range []string{a.nextKeyPath(), a.switchPath()} {
		if _, err := os.Stat(f); err == nil {
			t.Errorf("%s left behind", f)
		}
	}
	if !strings.Contains(strings.Join(r.calls, "\n"), "wg set wg0 private-key "+a.nextKeyPath()) {
		t.Errorf("never switched: %v", r.calls)
	}
}

func TestSwitchGoesBackWithoutHandshake(t *testing.T) {
	now := time.Now()
	r := &handshakeRunner{handshake: func() int64 { return 0 }}
	a, gw := rotationAgent(t, r, &now)
	r.gw = gw
	rot, _ := a.Rotate()
	a.ScheduleSwitch()
	ran, err := a.RunSwitch(func(d time.Duration) { now = now.Add(d) })
	if !ran || err == nil || !strings.Contains(err.Error(), "back on the old key") {
		t.Fatalf("ran %v, err %v", ran, err)
	}
	_, public, _ := a.Key()
	if public != rot.PublicKey {
		t.Fatalf("key is %s, want the old %s", public, rot.PublicKey)
	}
	last := r.calls[len(r.calls)-2]
	if last != "wg set wg0 private-key "+a.keyPath() {
		t.Errorf("didn't put the old key back: %v", r.calls)
	}
	if _, err := os.Stat(a.nextKeyPath()); err == nil {
		t.Error("the failed key was kept")
	}
}

func TestSwitchTooLate(t *testing.T) {
	now := time.Now()
	r := &handshakeRunner{handshake: func() int64 { return 0 }}
	a, gw := rotationAgent(t, r, &now)
	r.gw = gw
	a.Rotate()
	a.ScheduleSwitch()
	now = now.Add(5 * time.Minute)
	ran, err := a.RunSwitch(func(d time.Duration) { now = now.Add(d) })
	if !ran || err == nil {
		t.Fatalf("ran %v, err %v", ran, err)
	}
	for _, c := range r.calls {
		if strings.HasPrefix(c, "wg set") {
			t.Fatalf("switched a stale request: %v", r.calls)
		}
	}
}
