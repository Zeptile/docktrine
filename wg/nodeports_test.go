package main

import (
	"net/netip"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/wgnet"
)

// nodeHost is a fakeHost with bridges.
type nodeHost struct {
	*fakeHost
	links string
}

func (h *nodeHost) Run(stdin []byte, name string, args ...string) (string, error) {
	if name == "ip" {
		if slices.Contains(args, "link") {
			return h.links, nil
		}
		return "2: eth0    inet 192.0.2.10/24 brd 192.0.2.255 scope global eth0\n", nil
	}
	return h.fakeHost.Run(stdin, name, args...)
}

const someBridges = `3: docker0: <BROADCAST,MULTICAST,UP> mtu 1500
4: br-0123456789ab: <BROADCAST,MULTICAST,UP> mtu 1500
5: br-lan: <BROADCAST,MULTICAST,UP> mtu 1500
6: apps0: <BROADCAST,MULTICAST,UP> mtu 1500
7: virbr0: <BROADCAST,MULTICAST,UP> mtu 1500
`

func setupNodePorts(t *testing.T) (*Agent, *nodeHost, *time.Time) {
	h := &nodeHost{fakeHost: newFakeHost("iptables", "ip6tables"), links: someBridges}
	for _, bin := range []string{"iptables", "ip6tables"} {
		h.order[bin] = []string{"INPUT", "FORWARD", "DOCKER-USER", "DOCKER-BRIDGE"}
		h.tables[bin]["FORWARD"], h.tables[bin]["DOCKER-USER"] = []string{}, []string{"-i virbr0 -j ACCEPT"}
		h.tables[bin]["DOCKER-BRIDGE"] = []string{"-o br-0123456789ab -j DOCKER", "-o apps0 -j DOCKER"}
	}
	now := time.Unix(1_800_000_000, 0)
	a := &Agent{Dir: t.TempDir(), Run: h, IPTables: "iptables", ResolvConf: t.TempDir() + "/resolv.conf", Now: func() time.Time { return now }}
	if err := os.WriteFile(a.ResolvConf, []byte("nameserver 127.0.0.53\nnameserver 192.0.2.10\nnameserver 192.0.2.53\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return a, h, &now
}

func closedConfig(trial int) *wgnet.Config {
	return &wgnet.Config{Interface: wgnet.InterfaceConfig{Name: "wg0", Address: "10.88.0.16/16", MTU: 1420},
		Peers: []wgnet.Peer{}, Firewall: []wgnet.Chain{}, NodePorts: &wgnet.NodePorts{Trial: trial, Declared: []wgnet.BridgePort{}}}
}

// save is what apply leaves for the daemon, without an interface to make.
func (h *nodeHost) apply(t *testing.T, a *Agent, c *wgnet.Config) {
	t.Helper()
	if err := a.startTrial(c); err != nil {
		t.Fatal(err)
	}
	if err := a.save(c, &ApplyResult{}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.refreshNodePorts(); err != nil {
		t.Fatal(err)
	}
}

func (h *nodeHost) closed() bool {
	n := 0
	for _, bin := range []string{"iptables", "ip6tables"} {
		if slices.Contains(h.tables[bin]["INPUT"], "-j "+wgnet.ChainNodeInput) {
			n++
		}
	}
	if n == 1 {
		panic("closed in one of iptables and ip6tables")
	}
	return n == 2
}

// The bridges: Docker's by its own rules, not the user's own.
func TestNodePortBridges(t *testing.T) {
	a, h, _ := setupNodePorts(t)
	on, err := a.bridges()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(on.Named, []string{"apps0"}) || !slices.Equal(on.Foreign, []string{"br-lan"}) ||
		!slices.Equal(on.Resolvers, []netip.Addr{netip.MustParseAddr("192.0.2.10")}) {
		t.Errorf("bridges: %+v", on)
	}

	h.apply(t, a, closedConfig(0))
	if !h.closed() || h.tables["iptables"]["INPUT"][0] != "-j "+wgnet.ChainNodeInput {
		t.Fatalf("INPUT: %q", h.tables["iptables"]["INPUT"])
	}
	calls := func() int {
		n := 0
		for _, c := range h.calls {
			if strings.Contains(c, "-restore") || strings.Contains(c, " -I ") || strings.Contains(c, " -X ") {
				n++
			}
		}
		return n
	}
	before := calls()
	if changed, err := a.refreshNodePorts(); err != nil || len(changed) != 0 || calls() != before {
		t.Errorf("nothing changed, but %q (%v)", changed, err)
	}
	// A network with a bridge of its own name comes
	h.links += "8: more0: <BROADCAST,MULTICAST,UP> mtu 1500\n"
	h.tables["iptables"]["DOCKER-BRIDGE"] = append(h.tables["iptables"]["DOCKER-BRIDGE"], "-o more0 -j DOCKER")
	if _, err := a.refreshNodePorts(); err != nil {
		t.Fatal(err)
	}
	if want := "-i more0 -j " + wgnet.ChainNodeInputRules; !slices.Contains(h.tables["ip6tables"][wgnet.ChainNodeInput], want) {
		t.Errorf("no %q in %q", want, h.tables["ip6tables"][wgnet.ChainNodeInput])
	}

	// Another agent, as after its restart: open again leaves nothing
	c := closedConfig(0)
	c.NodePorts = nil
	b := &Agent{Dir: a.Dir, Run: h, IPTables: "iptables", ResolvConf: a.ResolvConf}
	h.apply(t, b, c)
	for bin, chains := range h.tables {
		for name, rules := range chains {
			if strings.Contains(name+strings.Join(rules, " "), "DOCKTRINE") {
				t.Errorf("%s: %s is left: %q", bin, name, rules)
			}
		}
	}
}

// A trial ends by itself, also for an agent that was restarted, and
// applying the same config again gives it no more time.
func TestNodePortsTrial(t *testing.T) {
	a, h, now := setupNodePorts(t)
	h.apply(t, a, closedConfig(90))
	if !h.closed() || a.nodePortsState(closedConfig(90)) != "trial" {
		t.Fatal("not closed on trial")
	}
	restarted := func() *Agent {
		return &Agent{Dir: a.Dir, Run: h, IPTables: "iptables", ResolvConf: a.ResolvConf, Now: a.Now}
	}
	*now = now.Add(80 * time.Second)
	b := restarted()
	if _, err := b.refreshNodePorts(); err != nil || !h.closed() {
		t.Fatalf("open after 80 s: %v", err)
	}
	*now = now.Add(11 * time.Second)
	if _, err := b.refreshNodePorts(); err != nil || h.closed() || b.nodePortsState(closedConfig(90)) != "open" {
		t.Fatalf("closed after 91 s: %v", err)
	}
	// Kept: closed for good
	h.apply(t, a, closedConfig(90))
	h.apply(t, a, closedConfig(0))
	*now = now.Add(time.Hour)
	if _, err := restarted().refreshNodePorts(); err != nil || !h.closed() || a.nodePortsState(closedConfig(0)) != "closed" {
		t.Fatalf("open after it was kept: %v", err)
	}
	// Without its deadline, or with the clock set back, a trial is over
	h.apply(t, a, closedConfig(90))
	*now = now.Add(-time.Hour)
	if !a.trialOver(closedConfig(90)) {
		t.Error("the clock set back gives it an hour more")
	}
	*now = now.Add(time.Hour)
	if a.trialOver(closedConfig(90)) {
		t.Error("over at once")
	}
	os.Remove(a.trialPath())
	if !a.trialOver(closedConfig(90)) {
		t.Error("no deadline, and not over")
	}
}
