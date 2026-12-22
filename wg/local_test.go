package main

import (
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Zeptile/docktrine/internal/wgnet"
)

func TestDockerPublished(t *testing.T) {
	rules := `-N DOCKER
-A DOCKER -d 10.88.0.17/32 ! -i br-1 -p tcp -m tcp --dport 15432 -j DNAT --to-destination 10.89.0.2:5432
-A DOCKER -d 10.88.0.17/32 ! -i br-1 -p udp -m udp --dport 15432 -j DNAT --to-destination 10.89.0.2:5353
-A DOCKER -d 10.88.0.16/32 ! -i br-1 -p tcp -m tcp --dport 15433 -j DNAT --to-destination 10.89.0.3:5432
-A DOCKER ! -d 10.88.0.17/32 -p tcp -m tcp --dport 15434 -j DNAT --to-destination 10.89.0.4:5432
-A DOCKER -p tcp -m tcp --dport 80 -j DNAT --to-destination 172.17.0.2:80
-A DOCKER -i docker0 -j RETURN
`
	got := dockerPublished(rules, netip.MustParseAddr("10.88.0.17"))
	want := map[wgnet.Port]netip.AddrPort{
		{Protocol: "tcp", Port: 15432}: netip.MustParseAddrPort("10.89.0.2:5432"),
		{Protocol: "udp", Port: 15432}: netip.MustParseAddrPort("10.89.0.2:5353"),
	}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%v: got %v, want %v", k, got[k], v)
		}
	}
}

// The daemon points same-node services at their containers as Docker
// moves them, and leaves them to the gateway once there is none.
func TestRefreshLocal(t *testing.T) {
	h := newFakeHost("iptables", "iptables nat")
	h.order["iptables nat"] = []string{"PREROUTING", "DOCKER"}
	h.tables["iptables nat"]["PREROUTING"] = []string{"-m addrtype --dst-type LOCAL -j DOCKER"}
	h.tables["iptables nat"]["DOCKER"] = []string{
		"-d 10.88.0.17/32 ! -i br-db -p tcp -m tcp --dport 15432 -j DNAT --to-destination 10.89.0.2:5432",
	}
	dir := t.TempDir()
	b, err := os.ReadFile(filepath.Join("..", "internal", "wgnet", "testdata", "node-both.golden.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	a := &Agent{Dir: dir, Run: h, IPTables: "iptables"}
	nat := func() []string { return h.tables["iptables nat"][wgnet.ChainServiceLocal] }

	if _, err := a.refreshLocal(); err != nil {
		t.Fatal(err)
	}
	if got := nat(); !slices.Equal(got, []string{"-i br-shop -d 10.88.255.254/32 -p tcp --dport 5432 -j DNAT --to-destination 10.89.0.2:5432"}) {
		t.Errorf("nat: %q", got)
	}
	if got := h.tables["iptables nat"]["PREROUTING"]; got[0] != "-d 10.88.0.0/16 -j "+wgnet.ChainServiceLocal {
		t.Errorf("PREROUTING: %q", got)
	}
	// Nothing changed: iptables is only read
	before := len(h.calls)
	if changed, err := a.refreshLocal(); err != nil || len(changed) != 0 || len(h.calls) != before+1 {
		t.Errorf("changed %q, %v, calls %q", changed, err, h.calls[before:])
	}

	// Restarted with another address, and the udp port published too
	h.tables["iptables nat"]["DOCKER"] = []string{
		"-d 10.88.0.17/32 ! -i br-db -p tcp -m tcp --dport 15432 -j DNAT --to-destination 10.89.0.9:5432",
		"-d 10.88.0.17/32 ! -i br-db -p udp -m udp --dport 15432 -j DNAT --to-destination 10.89.0.9:5353",
	}
	if _, err := a.refreshLocal(); err != nil {
		t.Fatal(err)
	}
	if got := nat(); len(got) != 2 || got[0] != "-i br-shop -d 10.88.255.254/32 -p tcp --dport 5432 -j DNAT --to-destination 10.89.0.9:5432" {
		t.Errorf("nat after a restart: %q", got)
	}

	// Stopped: through the gateway
	h.tables["iptables nat"]["DOCKER"] = []string{}
	if _, err := a.refreshLocal(); err != nil {
		t.Fatal(err)
	}
	if _, ok := h.tables["iptables nat"][wgnet.ChainServiceLocal]; ok || len(h.tables["iptables nat"]["PREROUTING"]) != 1 {
		t.Errorf("left: %q", h.tables["iptables nat"])
	}
	before = len(h.calls)
	if changed, _ := a.refreshLocal(); len(changed) != 0 || len(h.calls) != before+1 {
		t.Errorf("changed %q, calls %q", changed, h.calls[before:])
	}
}
