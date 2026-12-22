package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/wgnet"
)

// fakeRunner answers commands from a table and records them.
type fakeRunner struct {
	calls   []string
	answers map[string]fakeAnswer
}

type fakeAnswer struct {
	out string
	err bool
}

func (f *fakeRunner) Run(stdin []byte, name string, args ...string) (string, error) {
	cmd := strings.Join(append([]string{name}, args...), " ")
	f.calls = append(f.calls, cmd)
	if strings.HasSuffix(name, "-restore") {
		// Its input too, a call a line
		f.calls = append(f.calls, strings.Split(strings.TrimSpace(string(stdin)), "\n")...)
	}
	for prefix, a := range f.answers {
		if cmd == prefix {
			if a.err {
				return a.out, fmt.Errorf("exit status 1")
			}
			return a.out, nil
		}
	}
	return "", nil
}

func (f *fakeRunner) ran(prefix string) bool {
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			return true
		}
	}
	return false
}

func TestParseConfigGolden(t *testing.T) {
	for _, name := range []string{"gateway", "node", "node-no-ingress", "docktrine",
		"gateway-services", "node-consumer", "node-provider"} {
		b, err := os.ReadFile(filepath.Join("..", "internal", "wgnet", "testdata", name+".golden.json"))
		if err != nil {
			t.Fatal(err)
		}
		c, err := ParseConfig(b)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		// The agent's hash must be Docktrine's, or the loop applies forever
		out, err := c.JSON()
		if err != nil {
			t.Fatal(err)
		}
		if strings.TrimSpace(string(out)) != strings.TrimSpace(string(b)) {
			t.Errorf("%s: config doesn't round-trip:\n%s", name, out)
		}
	}
}

func TestParseConfigRefuses(t *testing.T) {
	for _, in := range []string{
		`{"interface":{"name":"wg0","address":"10.88.0.1/16","mtu":1420},"peers":[],"firewall":[],"extra":1}`,
		`{"interface":{"name":"","address":"10.88.0.1/16","mtu":1420}}`,
		`{"interface":{"name":"wg0","address":"10.88.0.1","mtu":1420}}`,
		`{"interface":{"name":"wg0","address":"10.88.0.1/16","mtu":100}}`,
		`{"interface":{"name":"wg0","address":"10.88.0.1/16","mtu":1420},"firewall":[{"name":"DOCKER-USER","from":"FORWARD"}]}`,
		`{"interface":{"name":"wg0","address":"10.88.0.1/16","mtu":1420},"sysctls":{"kernel.panic":"1"}}`,
		`{"interface":{"name":"wg0","address":"10.88.0.1/16","mtu":1420},"firewall":[{"name":"DOCKTRINE-WG-X","from":"INPUT","table":"mangle"}]}`,
		`{"interface":{"name":"wg0","address":"10.88.0.1/16","mtu":1420},"firewall":[{"name":"DOCKTRINE-WG-X","from":"INPUT","rules":[["-j","DROP\n-F INPUT"]]}]}`,
		`{"interface":{"name":"wg0","address":"10.88.0.1/16","mtu":1420},"peers":[{"public_key":"nope"}]}`,
	} {
		if _, err := ParseConfig([]byte(in)); err == nil {
			t.Errorf("accepted %s", in)
		}
	}
}

func TestParseDump(t *testing.T) {
	out := "cHJpdg==\tcHVi\t51820\toff\n" +
		"AAA=\t(none)\t203.0.113.7:40001\t10.88.0.16/32\t1765630000\t1200\t3400\t25\n" +
		"BBB=\t(none)\t(none)\t10.88.0.17/32\t0\t0\t0\toff\n"
	port, peers, err := ParseDump(out)
	if err != nil {
		t.Fatal(err)
	}
	if port != 51820 || len(peers) != 2 {
		t.Fatalf("port %d, peers %+v", port, peers)
	}
	if p := peers[0]; p.Endpoint != "203.0.113.7:40001" || p.LatestHandshake != 1765630000 || p.RxBytes != 1200 || p.TxBytes != 3400 {
		t.Errorf("peer 0: %+v", p)
	}
	if p := peers[1]; p.Endpoint != "" || p.LatestHandshake != 0 {
		t.Errorf("peer 1: %+v", p)
	}
}

func TestOverlaps(t *testing.T) {
	r := &fakeRunner{answers: map[string]fakeAnswer{
		"ip -4 route show table all": {out: `default via 192.168.1.1 dev eth0
10.88.0.0/16 dev wg0 proto kernel scope link src 10.88.0.1
10.88.5.0/24 dev br-x proto kernel scope link src 10.88.5.1
172.17.0.0/16 dev docker0 proto kernel scope link src 172.17.0.1
local 10.0.0.5 dev lo table local proto kernel scope host src 10.0.0.5
`}}}
	a := &Agent{Run: r}
	got, err := a.Overlaps("10.88.0.0/16", "wg0")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != "10.88.5.0/24 (br-x)" {
		t.Errorf("overlaps: %q", got)
	}
	if got, _ := a.Overlaps("10.0.0.0/8", "wg0"); len(got) != 1 || got[0] != "10.88.5.0/24 (br-x)" {
		t.Errorf("10/8: routes only, not the host's addresses: %q", got)
	}
	// Only a host address in the range: still a clash
	if got, _ := a.Overlaps("10.0.0.0/24", "wg0"); len(got) != 1 || got[0] != "10.0.0.5 (lo)" {
		t.Errorf("10.0.0.0/24: %q", got)
	}
}

func TestSyncFirewall(t *testing.T) {
	ch := wgnet.Chain{Name: wgnet.ChainForward, From: "FORWARD", Jump: []string{"-i", "wg0", "-o", "wg0"},
		Rules: [][]string{{"-s", "10.88.0.2/32", "-j", "ACCEPT"}, {"-j", "DROP"}}}

	// Nothing there yet: made, filled, jumped to
	r := &fakeRunner{answers: map[string]fakeAnswer{
		"ipt -w 5 -S DOCKTRINE-WG-FORWARD":                          {err: true},
		"ipt -w 5 -C FORWARD -i wg0 -o wg0 -j DOCKTRINE-WG-FORWARD": {err: true},
		"ipt -w 5 -S": {out: "-P FORWARD DROP\n"},
		"ipt -w 5 -C DOCKTRINE-WG-FORWARD -s 10.88.0.2/32 -j ACCEPT": {err: true},
	}}
	a := &Agent{Run: r, IPTables: "ipt"}
	changed, warnings, err := a.syncFirewall([]wgnet.Chain{ch})
	if err != nil || len(warnings) != 0 {
		t.Fatal(err, warnings)
	}
	for _, want := range []string{"ipt-restore -w 5 --noflush", "*filter", ":DOCKTRINE-WG-FORWARD - [0:0]",
		"-A DOCKTRINE-WG-FORWARD -s 10.88.0.2/32 -j ACCEPT", "-A DOCKTRINE-WG-FORWARD -j DROP", "COMMIT",
		"ipt -w 5 -I FORWARD 1 -i wg0 -o wg0 -j DOCKTRINE-WG-FORWARD"} {
		if !r.ran(want) {
			t.Errorf("didn't run %q; ran %q", want, r.calls)
		}
	}
	if len(changed) != 2 {
		t.Errorf("changed: %q", changed)
	}

	// Already in place: nothing flushed or added
	r = &fakeRunner{answers: map[string]fakeAnswer{
		"ipt -w 5 -S DOCKTRINE-WG-FORWARD": {out: "-N DOCKTRINE-WG-FORWARD\n-A DOCKTRINE-WG-FORWARD -s 10.88.0.2/32 -j ACCEPT\n-A DOCKTRINE-WG-FORWARD -j DROP\n"},
		"ipt -w 5 -S":                      {out: "-N DOCKTRINE-WG-FORWARD\n"},
	}}
	a.Run = r
	changed, _, err = a.syncFirewall([]wgnet.Chain{ch})
	if err != nil || len(changed) != 0 || r.ran("ipt-restore") || r.ran("ipt -w 5 -I") {
		t.Errorf("in sync, but changed %q (err %v); ran %q", changed, err, r.calls)
	}

	// A rule added by hand: refilled
	r.answers["ipt -w 5 -S DOCKTRINE-WG-FORWARD"] = fakeAnswer{out: "-N DOCKTRINE-WG-FORWARD\n-A DOCKTRINE-WG-FORWARD -j ACCEPT\n" +
		"-A DOCKTRINE-WG-FORWARD -s 10.88.0.2/32 -j ACCEPT\n-A DOCKTRINE-WG-FORWARD -j DROP\n"}
	r.calls = nil
	if changed, _, _ = a.syncFirewall([]wgnet.Chain{ch}); !r.ran(":DOCKTRINE-WG-FORWARD") || len(changed) != 1 {
		t.Errorf("drift not repaired: %q", r.calls)
	}

	// A parent that isn't there yet: a warning, nothing made
	r = &fakeRunner{answers: map[string]fakeAnswer{"ipt -w 5 -S DOCKER-USER": {err: true}}}
	a.Run = r
	_, warnings, err = a.syncFirewall([]wgnet.Chain{{Name: wgnet.ChainDocker, From: "DOCKER-USER"}})
	if err != nil || len(warnings) != 1 || r.ran("ipt-restore") {
		t.Errorf("missing parent: %v %q %q", err, warnings, r.calls)
	}
}

func TestRemoveChains(t *testing.T) {
	r := &fakeRunner{answers: map[string]fakeAnswer{"iptables -w 5 -S": {out: `-P INPUT ACCEPT
-N DOCKER-USER
-N DOCKTRINE-WG-DOCKER
-N DOCKTRINE-WG-INPUT
-A INPUT -i wg0 -j DOCKTRINE-WG-INPUT
-A DOCKER-USER -i wg0 -j DOCKTRINE-WG-DOCKER
-A DOCKER-USER -j RETURN
-A DOCKTRINE-WG-INPUT -j DROP
`}}}
	a := &Agent{Run: r, IPTables: "iptables"}
	removed, err := a.removeChains(map[chainID]bool{{"iptables", "", wgnet.ChainInput}: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(removed) != 1 || !r.ran("iptables -w 5 -D DOCKER-USER -i wg0 -j DOCKTRINE-WG-DOCKER") ||
		!r.ran("iptables -w 5 -X DOCKTRINE-WG-DOCKER") || r.ran("iptables -w 5 -D INPUT") || r.ran("iptables -w 5 -X DOCKTRINE-WG-INPUT") {
		t.Errorf("removed %q; ran %q", removed, r.calls)
	}
}

func TestKeyIsKept(t *testing.T) {
	a := &Agent{Dir: t.TempDir()}
	_, pub1, err := a.Key()
	if err != nil {
		t.Fatal(err)
	}
	_, pub2, _ := a.Key()
	if pub1 != pub2 {
		t.Errorf("key changed: %s, %s", pub1, pub2)
	}
	fi, err := os.Stat(a.keyPath())
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("key file: %v %v", fi.Mode(), err)
	}
}

// syncRunner keeps the config each `wg syncconf` was given (the agent
// removes the file once wg has it).
type syncRunner struct {
	fakeRunner
	configs []string
}

func (s *syncRunner) Run(stdin []byte, name string, args ...string) (string, error) {
	if name == "wg" && len(args) == 3 && args[0] == "syncconf" {
		b, _ := os.ReadFile(args[2])
		s.configs = append(s.configs, string(b))
	}
	return s.fakeRunner.Run(stdin, name, args...)
}

// A node has no listen port of its own: re-applying must keep the one the
// interface has, or the gateway loses it until the next keepalive.
func TestSyncPeersKeepsPort(t *testing.T) {
	r := &syncRunner{fakeRunner: fakeRunner{answers: map[string]fakeAnswer{
		"wg show wg0 listen-port": {out: "34120\n"},
	}}}
	a := &Agent{Run: r, Dir: t.TempDir()}
	c := &wgnet.Config{Interface: wgnet.InterfaceConfig{Name: "wg0", Address: "10.88.0.16/16", MTU: 1420}}
	if _, err := a.syncPeers(c, "cHJpdg=="); err != nil {
		t.Fatal(err)
	}
	if len(r.configs) != 1 || !strings.Contains(r.configs[0], "ListenPort = 34120\n") {
		t.Fatalf("node's port not kept: %q", r.configs)
	}
	// The gateway's own port wins, and isn't asked for
	r.configs, r.calls = nil, nil
	c.Interface.ListenPort = 51820
	if _, err := a.syncPeers(c, "cHJpdg=="); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(r.configs[0], "ListenPort = 51820\n") || r.ran("wg show") {
		t.Fatalf("gateway: %q, calls %q", r.configs, r.calls)
	}
}

// Forget leaves nothing to join again with: the next key is another.
func TestForget(t *testing.T) {
	a := &Agent{Dir: t.TempDir(), Run: &fakeRunner{}, IPTables: "iptables-nft"}
	_, old, err := a.Key()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Rotate(); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Forget("wg0"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(a.nextKeyPath()); err == nil {
		t.Error("the next key is still there")
	}
	if _, key, _ := a.Key(); key == old {
		t.Error("the same key came back")
	}
}
