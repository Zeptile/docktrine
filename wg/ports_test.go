package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/wgnet"
)

// fakeHost keeps iptables chains (per binary), firewalld's runtime ports,
// and answers nft, as a host would.
type fakeHost struct {
	// binary (and " nat" for its nat table) -> chain -> rules; INPUT exists
	tables    map[string]map[string][]string
	order     map[string][]string
	firewalld bool
	zone      string
	// The zone wg0 is in; empty for none (firewalld then uses the default)
	wgZone string
	ports  map[string]bool // "public 5432/tcp"
	calls  []string
}

func newFakeHost(bins ...string) *fakeHost {
	h := &fakeHost{tables: map[string]map[string][]string{}, order: map[string][]string{}, zone: "public", ports: map[string]bool{}}
	for _, b := range bins {
		h.tables[b] = map[string][]string{"INPUT": {"-j ufw-before-input"}}
		h.order[b] = []string{"INPUT"}
	}
	return h
}

func (h *fakeHost) Run(stdin []byte, name string, args ...string) (string, error) {
	cmd := strings.Join(append([]string{name}, args...), " ")
	h.calls = append(h.calls, cmd)
	fail := func(msg string) (string, error) { return msg, fmt.Errorf("exit status 1") }
	switch {
	case name == "nft":
		if strings.Join(args, " ") == "list table inet firewalld" && h.firewalld {
			return "table inet firewalld {}", nil
		}
		if args[0] == "-j" {
			return `{"nftables":[{"chain":{"family":"ip","table":"filter","name":"INPUT","hook":"input","policy":"drop"}}]}`, nil
		}
		return fail("no such table")
	case name == "dbus-send":
		method := args[5][strings.LastIndex(args[5], ".")+1:]
		vals := []string{}
		for _, a := range args[6:] {
			_, v, _ := strings.Cut(a, ":")
			vals = append(vals, v)
		}
		switch method {
		case "getDefaultZone":
			return "method return\n   string \"" + h.zone + "\"\n", nil
		case "getZoneOfInterface":
			return "method return\n   string \"" + h.wgZone + "\"\n", nil
		case "queryPort":
			return fmt.Sprintf("method return\n   boolean %v\n", h.ports[vals[0]+" "+vals[1]+"/"+vals[2]]), nil
		case "addPort":
			h.ports[vals[0]+" "+vals[1]+"/"+vals[2]] = true
			return "method return\n   string \"" + vals[0] + "\"\n", nil
		case "removePort":
			k := vals[0] + " " + vals[1] + "/" + vals[2]
			if !h.ports[k] {
				return fail("Error org.fedoraproject.FirewallD1.Exception: NOT_ENABLED")
			}
			delete(h.ports, k)
			return "method return\n", nil
		}
		return fail("unknown method " + method)
	}
	if len(args) >= 2 && args[0] == "-w" {
		args = args[2:]
	}
	bin, restore := strings.CutSuffix(name, "-restore")
	name = bin
	if restore {
		if strings.HasPrefix(string(stdin), "*nat\n") {
			name += " nat"
		}
	} else if args[0] == "-t" {
		name, args = name+" "+args[1], args[2:]
	}
	t, ok := h.tables[name]
	if !ok {
		return fail(name + ": not found")
	}
	if restore {
		for _, line := range strings.Split(string(stdin), "\n") {
			f := strings.Fields(line)
			switch {
			case strings.HasPrefix(line, ":"):
				if _, ok := t[f[0][1:]]; !ok {
					h.order[name] = append(h.order[name], f[0][1:])
				}
				t[f[0][1:]] = []string{}
			case strings.HasPrefix(line, "-A "):
				t[f[1]] = append(t[f[1]], strings.Join(f[2:], " "))
			}
		}
		return "", nil
	}
	op := args[0]
	chain := ""
	if len(args) > 1 {
		chain = args[1]
	}
	switch op {
	case "-S":
		if chain != "" {
			rules, ok := t[chain]
			if !ok {
				return fail("No chain/target/match by that name.")
			}
			out := "-N " + chain + "\n"
			for _, r := range rules {
				out += "-A " + chain + " " + r + "\n"
			}
			return out, nil
		}
		out := ""
		for _, c := range h.order[name] {
			out += "-N " + c + "\n"
		}
		for _, c := range h.order[name] {
			for _, r := range t[c] {
				out += "-A " + c + " " + r + "\n"
			}
		}
		return out, nil
	case "-N":
		t[chain] = []string{}
		h.order[name] = append(h.order[name], chain)
	case "-F":
		t[chain] = []string{}
	case "-X":
		delete(t, chain)
		h.order[name] = slices.DeleteFunc(h.order[name], func(c string) bool { return c == chain })
	case "-A":
		t[chain] = append(t[chain], strings.Join(args[2:], " "))
	case "-I":
		t[chain] = append([]string{strings.Join(args[3:], " ")}, t[chain]...)
	case "-C", "-D":
		rule := strings.Join(args[2:], " ")
		i := slices.Index(t[chain], rule)
		if i < 0 {
			return fail("Bad rule")
		}
		if op == "-D" {
			t[chain] = slices.Delete(t[chain], i, i+1)
		}
	}
	return "", nil
}

func portsOnly(ports ...wgnet.Port) *wgnet.Config {
	return &wgnet.Config{Peers: []wgnet.Peer{}, Firewall: []wgnet.Chain{}, Ports: ports}
}

func TestPortsWithIPTables(t *testing.T) {
	h := newFakeHost("iptables-nft", "ip6tables-nft")
	a := &Agent{Dir: t.TempDir(), Run: h, IPTables: "iptables-nft", ProcNet: t.TempDir(), DBusSocket: "/nonexistent"}
	pg, dns := wgnet.Port{Protocol: "tcp", Port: 5432}, wgnet.Port{Protocol: "udp", Port: 53}

	res, err := a.Apply(portsOnly(pg, dns))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Warnings) > 0 {
		t.Fatalf("warnings: %v", res.Warnings)
	}
	for _, bin := range []string{"iptables-nft", "ip6tables-nft"} {
		want := []string{"-p tcp --dport 5432 -j ACCEPT", "-p udp --dport 53 -j ACCEPT"}
		if got := h.tables[bin][wgnet.ChainLBInput]; !slices.Equal(got, want) {
			t.Errorf("%s: chain %q", bin, got)
		}
		if got := h.tables[bin]["INPUT"][0]; got != "-j "+wgnet.ChainLBInput {
			t.Errorf("%s: INPUT starts with %q", bin, got)
		}
	}
	// No interface was made for a ports-only config
	for _, c := range h.calls {
		if strings.HasPrefix(c, "ip link add") || strings.HasPrefix(c, "wg ") {
			t.Errorf("ran %s", c)
		}
	}

	// Idempotent
	if res, err = a.Apply(portsOnly(pg, dns)); err != nil || len(res.Changed) > 0 {
		t.Fatalf("second apply changed %v (%v)", res.Changed, err)
	}

	// A rule removed by hand: open is false, and the next apply puts it back
	h.Run(nil, "iptables-nft", "-D", wgnet.ChainLBInput, "-p", "tcp", "--dport", "5432", "-j", "ACCEPT")
	r, err := a.Ports()
	if err != nil {
		t.Fatal(err)
	}
	if r.Firewall != wgnet.FirewallIPTables || len(r.Ports) != 2 || r.Ports[0].Open || !r.Ports[1].Open {
		t.Fatalf("report: %+v", r)
	}
	c, _ := a.Saved()
	if res, err = a.Apply(c); err != nil || len(res.Changed) == 0 {
		t.Fatalf("re-apply: %v %v", res, err)
	}
	if r, _ = a.Ports(); !r.Ports[0].Open || !r.Ports[1].Open {
		t.Fatalf("not put back: %+v", r.Ports)
	}

	// No ports: the chain and its jump go, ufw's rule stays
	if _, err = a.Apply(portsOnly()); err != nil {
		t.Fatal(err)
	}
	for _, bin := range []string{"iptables-nft", "ip6tables-nft"} {
		if _, ok := h.tables[bin][wgnet.ChainLBInput]; ok {
			t.Errorf("%s: chain still there", bin)
		}
		if got := h.tables[bin]["INPUT"]; !slices.Equal(got, []string{"-j ufw-before-input"}) {
			t.Errorf("%s: INPUT %q", bin, got)
		}
	}
}

func TestPortsWithoutIPv6(t *testing.T) {
	h := newFakeHost("iptables-legacy")
	a := &Agent{Dir: t.TempDir(), Run: h, IPTables: "iptables-legacy", ProcNet: t.TempDir()}
	res, err := a.Apply(portsOnly(wgnet.Port{Protocol: "tcp", Port: 5432}))
	if err != nil || len(res.Warnings) > 0 {
		t.Fatalf("%v %v", res, err)
	}
	if len(h.tables["iptables-legacy"][wgnet.ChainLBInput]) != 1 {
		t.Error("chain not filled")
	}
}

func TestPortsWithFirewalld(t *testing.T) {
	h := newFakeHost("iptables-nft", "ip6tables-nft")
	h.firewalld = true
	// The user opened 5432 before Docktrine
	h.ports["public 5432/tcp"] = true
	sock := filepath.Join(t.TempDir(), "bus")
	os.WriteFile(sock, nil, 0o600)
	a := &Agent{Dir: t.TempDir(), Run: h, IPTables: "iptables-nft", ProcNet: t.TempDir(), DBusSocket: "/nonexistent"}
	pg, game := wgnet.Port{Protocol: "tcp", Port: 5432}, wgnet.Port{Protocol: "udp", Port: 27015}

	// Without the D-Bus socket: applied, with a warning the report repeats
	res, err := a.Apply(portsOnly(pg, game))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "D-Bus") {
		t.Fatalf("warnings: %v", res.Warnings)
	}
	r, err := a.Ports()
	if err != nil {
		t.Fatal(err)
	}
	if r.Firewall != wgnet.FirewallD || r.DBus || r.Error == "" {
		t.Fatalf("report: %+v", r)
	}

	a.DBusSocket = sock
	if res, err = a.Apply(portsOnly(pg, game)); err != nil || len(res.Warnings) > 0 {
		t.Fatalf("%v %v", res, err)
	}
	if !h.ports["public 27015/udp"] {
		t.Error("27015/udp not added")
	}
	if _, ok := h.tables["iptables-nft"][wgnet.ChainLBInput]; ok {
		t.Error("an iptables chain on a firewalld host")
	}
	r, _ = a.Ports()
	if r.Error != "" || !r.DBus || !r.Ports[0].Open || !r.Ports[0].User || !r.Ports[1].Open || r.Ports[1].User {
		t.Fatalf("report: %+v", r)
	}

	// firewall-cmd --reload drops runtime ports; the next apply adds it back
	delete(h.ports, "public 27015/udp")
	c, _ := a.Saved()
	a.Apply(c)
	if !h.ports["public 27015/udp"] {
		t.Error("not put back after a reload")
	}

	// Down removes what the agent added, never the user's port
	if _, err := a.Down("wg0"); err != nil {
		t.Fatal(err)
	}
	if h.ports["public 27015/udp"] || !h.ports["public 5432/tcp"] {
		t.Errorf("ports after down: %v", h.ports)
	}
}

func TestFirewallUnknown(t *testing.T) {
	r := &fakeRunner{answers: map[string]fakeAnswer{
		"nft list table inet firewalld": {err: true},
		"nft -j list chains":            {out: `{"nftables":[{"metainfo":{}},{"chain":{"family":"inet","table":"filter","name":"input","hook":"input","policy":"drop"}}]}`},
	}}
	if got := (&Agent{Run: r}).detectFirewall(); got != wgnet.FirewallUnknown {
		t.Errorf("got %s", got)
	}
}

func TestParseConfigPortsOnly(t *testing.T) {
	c, err := ParseConfig([]byte(`{"interface":{"name":"","address":"","mtu":0},"peers":[],"firewall":[],"ports":[{"protocol":"udp","port":53}]}`))
	if err != nil || c.HasInterface() || len(c.Ports) != 1 {
		t.Fatalf("%+v %v", c, err)
	}
	for _, in := range []string{
		`{"interface":{"name":""},"peers":[{"public_key":"x"}],"ports":[]}`,
		`{"interface":{"name":"wg0","address":"10.88.0.1/16","mtu":1420},"ports":[{"protocol":"sctp","port":1}]}`,
		`{"interface":{"name":""},"ports":[{"protocol":"tcp","port":70000}]}`,
	} {
		if _, err := ParseConfig([]byte(in)); err == nil {
			t.Errorf("accepted %s", in)
		}
	}
}

func TestListening(t *testing.T) {
	dir := t.TempDir()
	head := "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n"
	os.WriteFile(filepath.Join(dir, "tcp"), []byte(head+
		"   0: 3500007F:0035 00000000:0000 0A 00000000:00000000 00:00000000 00000000   991        0 1 1\n"+
		"   1: 0100007F:1F90 0100007F:D431 01 00000000:00000000 00:00000000 00000000  1000        0 2 1\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "tcp6"), []byte(head+
		"   0: 00000000000000000000000000000000:01BB 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 3 1\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "udp"), []byte(head+
		"   0: 3500007F:0035 00000000:0000 07 00000000:00000000 00:00000000 00000000   991        0 4 2\n"), 0o644)
	got, err := Listening(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := []wgnet.Listener{
		{Protocol: "tcp", Port: 53, Address: "127.0.0.53"},
		{Protocol: "tcp", Port: 443, Address: "::"},
		{Protocol: "udp", Port: 53, Address: "127.0.0.53"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %+v", got)
	}
}

func TestPrivatePortsWithIPTables(t *testing.T) {
	h := newFakeHost("iptables-nft", "ip6tables-nft")
	a := &Agent{Dir: t.TempDir(), Run: h, IPTables: "iptables-nft", ProcNet: t.TempDir(), DBusSocket: "/nonexistent"}
	web := wgnet.Port{Protocol: "tcp", Port: 8080}
	db := wgnet.Port{Protocol: "tcp", Port: 5432, Private: true}
	game := wgnet.Port{Protocol: "udp", Port: 27015, Private: true}

	res, err := a.Apply(portsOnly(web, db, game))
	if err != nil || len(res.Warnings) > 0 {
		t.Fatalf("%v %v", res, err)
	}
	// IPv4: in from wg0 only, dropped from anywhere else (so it holds on a
	// host with no firewall too); IPv6 isn't on the network: dropped
	want := map[string][]string{
		"iptables-nft": {
			"-p tcp --dport 8080 -j ACCEPT",
			"-i wg0 -p tcp --dport 5432 -j ACCEPT", "-p tcp --dport 5432 -j DROP",
			"-i wg0 -p udp --dport 27015 -j ACCEPT", "-p udp --dport 27015 -j DROP",
		},
		"ip6tables-nft": {
			"-p tcp --dport 8080 -j ACCEPT",
			"-p tcp --dport 5432 -j DROP",
			"-p udp --dport 27015 -j DROP",
		},
	}
	for bin, rules := range want {
		if got := h.tables[bin][wgnet.ChainLBInput]; !slices.Equal(got, rules) {
			t.Errorf("%s: chain %q", bin, got)
		}
	}
	r, err := a.Ports()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range r.Ports {
		if !p.Open {
			t.Errorf("%s not reported open: %+v", p.Port, r.Ports)
		}
	}

	// Going public replaces both rules with an ACCEPT
	if _, err := a.Apply(portsOnly(wgnet.Port{Protocol: "tcp", Port: 5432})); err != nil {
		t.Fatal(err)
	}
	if got := h.tables["iptables-nft"][wgnet.ChainLBInput]; !slices.Equal(got, []string{"-p tcp --dport 5432 -j ACCEPT"}) {
		t.Errorf("public again: %q", got)
	}
}

func TestPrivatePortsWithFirewalld(t *testing.T) {
	h := newFakeHost("iptables-nft", "ip6tables-nft")
	h.firewalld = true
	sock := filepath.Join(t.TempDir(), "bus")
	os.WriteFile(sock, nil, 0o600)
	a := &Agent{Dir: t.TempDir(), Run: h, IPTables: "iptables-nft", ProcNet: t.TempDir(), DBusSocket: sock}
	db := wgnet.Port{Protocol: "tcp", Port: 5432, Private: true}

	// wg0 in the default zone (or in none): opening it there would open it
	// to the internet, so it isn't, and the warning says what to do
	res, err := a.Apply(portsOnly(db))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "default zone") || !strings.Contains(res.Warnings[0], "--zone=trusted") {
		t.Fatalf("warnings: %v", res.Warnings)
	}
	if len(h.ports) != 0 {
		t.Fatalf("opened %v", h.ports)
	}
	if r, _ := a.Ports(); r.Ports[0].Open {
		t.Errorf("reported open: %+v", r.Ports)
	}

	// wg0 in a zone of its own: opened there, never in the default zone
	h.wgZone = "internal"
	if res, err = a.Apply(portsOnly(db)); err != nil || len(res.Warnings) > 0 {
		t.Fatalf("%v %v", res, err)
	}
	if !h.ports["internal 5432/tcp"] || h.ports["public 5432/tcp"] {
		t.Fatalf("ports: %v", h.ports)
	}
	if r, _ := a.Ports(); !r.Ports[0].Open || r.Ports[0].User {
		t.Errorf("report: %+v", r.Ports)
	}

	// wg0 trusted: everything from it is let in, nothing to open, and what
	// the agent opened before is taken back
	h.wgZone = "trusted"
	if res, err = a.Apply(portsOnly(db)); err != nil || len(res.Warnings) > 0 {
		t.Fatalf("%v %v", res, err)
	}
	if len(h.ports) != 0 {
		t.Fatalf("ports: %v", h.ports)
	}
	if r, _ := a.Ports(); !r.Ports[0].Open {
		t.Errorf("report: %+v", r.Ports)
	}
}

// The network's DNS port: in wg0's zone with firewalld; with iptables,
// nothing in ChainLBInput (the config's ChainInput accepts it from devices
// alone), so a resolver of the host's on port 53 is left alone.
func TestDNSPortWithFirewalld(t *testing.T) {
	h := newFakeHost("iptables-nft", "ip6tables-nft")
	h.firewalld = true
	h.wgZone = "internal"
	sock := filepath.Join(t.TempDir(), "bus")
	os.WriteFile(sock, nil, 0o600)
	a := &Agent{Dir: t.TempDir(), Run: h, IPTables: "iptables-nft", ProcNet: t.TempDir(), DBusSocket: sock}
	if _, err := a.syncPorts(nil, true); err != nil {
		t.Fatal(err)
	}
	if !h.ports["internal 53/tcp"] || !h.ports["internal 53/udp"] || len(h.ports) != 2 {
		t.Fatalf("ports: %v", h.ports)
	}
	if _, err := a.syncPorts(nil, false); err != nil {
		t.Fatal(err)
	}
	if len(h.ports) != 0 {
		t.Fatalf("left open: %v", h.ports)
	}

	h = newFakeHost("iptables-nft", "ip6tables-nft")
	a = &Agent{Dir: t.TempDir(), Run: h, IPTables: "iptables-nft", ProcNet: t.TempDir()}
	if _, err := a.syncPorts(nil, true); err != nil {
		t.Fatal(err)
	}
	if out, _ := a.iptWith("iptables-nft", "-S"); strings.Contains(out, "--dport 53") {
		t.Errorf("iptables: %s", out)
	}
}
