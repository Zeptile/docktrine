package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/wgnet"
)

// chainPrefix marks the agent's own iptables chains: any chain with it that
// the config doesn't list is removed, with its jumps.
const chainPrefix = "DOCKTRINE-WG-"

// Runner runs a command and returns its output (stdout and stderr). The
// agent only drives ip, wg, iptables and wireguard-go through it, so tests
// can fake them.
type Runner interface {
	Run(stdin []byte, name string, args ...string) (string, error)
}

// Agent applies a member's config to this host and reports on it. Its
// state lives in Dir: the private key and the last config applied.
type Agent struct {
	Dir string
	Run Runner
	// iptables or iptables-legacy, whichever the host's rules are in
	IPTables string
	// Force wireguard-go even when the kernel has WireGuard (for tests)
	Userspace bool
	// Where sysctls are read and written (/proc/sys)
	ProcSys string
	// Where bound sockets are read (/proc/net)
	ProcNet string
	// The host's system D-Bus socket, for firewalld; mounted only on
	// gateways that run firewalld
	DBusSocket string
	// Logs what changed; nil: quiet
	Log func(string)
	// Looks endpoint names up (IPv4); nil: the system's resolver
	Resolve func(ctx context.Context, host string) ([]netip.Addr, error)
	// nil: time.Now
	Now func() time.Time
	// When each peer's endpoint name was last looked up, by public key
	resolvedAt map[string]time.Time
	// The local services' nat chain last put in place (nil: none), once
	// known
	local      *wgnet.Chain
	localKnown bool
	// Likewise the chains that close the machine's own ports (nodeports.go)
	node      []wgnet.Chain
	nodeKnown bool
	// The host's resolv.conf; "": /etc/resolv.conf
	ResolvConf string
}

func (a *Agent) keyPath() string    { return filepath.Join(a.Dir, "private.key") }
func (a *Agent) configPath() string { return filepath.Join(a.Dir, "config.json") }

func (a *Agent) logf(format string, args ...any) {
	if a.Log != nil {
		a.Log(fmt.Sprintf(format, args...))
	}
}

// Key returns the member's private key, making one on first use. It never
// leaves this machine: only the public key is reported.
func (a *Agent) Key() (private, public string, err error) {
	b, err := os.ReadFile(a.keyPath())
	if errors.Is(err, os.ErrNotExist) {
		if private, public, err = wgnet.GenerateKey(); err != nil {
			return "", "", err
		}
		if err := os.MkdirAll(a.Dir, 0o700); err != nil {
			return "", "", err
		}
		if err := writeFile(a.keyPath(), []byte(private+"\n"), 0o600); err != nil {
			return "", "", err
		}
		a.logf("made a new key: %s", public)
		return private, public, nil
	}
	if err != nil {
		return "", "", err
	}
	private = strings.TrimSpace(string(b))
	public, err = wgnet.PublicKey(private)
	if err != nil {
		return "", "", fmt.Errorf("%s: %w", a.keyPath(), err)
	}
	return private, public, nil
}

// Saved returns the config last applied, nil when there's none.
func (a *Agent) Saved() (*wgnet.Config, error) {
	b, err := os.ReadFile(a.configPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var c wgnet.Config
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, fmt.Errorf("%s: %w", a.configPath(), err)
	}
	return &c, nil
}

// ApplyResult is what `apply` prints.
type ApplyResult struct {
	PublicKey  string `json:"public_key"`
	ConfigHash string `json:"config_hash"`
	// What had to change; empty when the host already matched
	Changed []string `json:"changed"`
	// Applied, but something is left to do (a chain whose parent doesn't
	// exist yet); the daemon tries again
	Warnings []string `json:"warnings"`
}

// ParseConfig reads and checks a config from apply's stdin.
func ParseConfig(b []byte) (*wgnet.Config, error) {
	var c wgnet.Config
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	if err := wgnet.CheckPorts(c.Ports); err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	if err := wgnet.CheckDNS(c.DNS); err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	if err := c.NodePorts.Check(); err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	if !c.HasInterface() {
		// The gateway's ports alone, with the network off
		if c.Interface != (wgnet.InterfaceConfig{}) || len(c.Peers) > 0 || len(c.Firewall) > 0 || len(c.Sysctls) > 0 || c.DNS != nil || c.NodePorts != nil {
			return nil, fmt.Errorf("config: no interface name, so only ports can be set")
		}
	} else if len(c.Interface.Name) > 15 || strings.ContainsAny(c.Interface.Name, "/ \t") {
		return nil, fmt.Errorf("config: interface name %q", c.Interface.Name)
	} else if _, err := netip.ParsePrefix(c.Interface.Address); err != nil {
		return nil, fmt.Errorf("config: interface address: %w", err)
	} else if c.Interface.MTU < 1280 || c.Interface.MTU > 9000 {
		return nil, fmt.Errorf("config: MTU %d", c.Interface.MTU)
	} else if c.Interface.ListenPort < 0 || c.Interface.ListenPort > 65535 {
		return nil, fmt.Errorf("config: listen port %d", c.Interface.ListenPort)
	}
	for _, p := range c.Peers {
		if err := wgnet.CheckKey(p.PublicKey); err != nil {
			return nil, fmt.Errorf("config: peer: %w", err)
		}
		for _, ip := range p.AllowedIPs {
			if _, err := netip.ParsePrefix(ip); err != nil {
				return nil, fmt.Errorf("config: peer %s: allowed IP %q", p.PublicKey, ip)
			}
		}
	}
	for _, ch := range c.Firewall {
		if !strings.HasPrefix(ch.Name, chainPrefix) {
			return nil, fmt.Errorf("config: chain %q: the agent only owns chains named %s*", ch.Name, chainPrefix)
		}
		if ch.From == "" {
			return nil, fmt.Errorf("config: chain %s: no parent chain", ch.Name)
		}
		if ch.Table != "" && ch.Table != "nat" && ch.Table != "raw" {
			return nil, fmt.Errorf("config: chain %s: table %q", ch.Name, ch.Table)
		}
		// They go to iptables-restore as lines
		for _, args := range append([][]string{{ch.Name, ch.From}, ch.Jump}, ch.Rules...) {
			for _, arg := range args {
				if arg == "" || strings.ContainsAny(arg, " \t\r\n\"'\\#") {
					return nil, fmt.Errorf("config: chain %s: argument %q", ch.Name, arg)
				}
			}
		}
	}
	for k, v := range c.Sysctls {
		if !strings.HasPrefix(k, "net.") || strings.Contains(k, "..") || strings.ContainsAny(v, "\n") {
			return nil, fmt.Errorf("config: sysctl %s", k)
		}
	}
	if c.Peers == nil {
		c.Peers = []wgnet.Peer{}
	}
	if c.Firewall == nil {
		c.Firewall = []wgnet.Chain{}
	}
	return &c, nil
}

// Apply makes the host match c and saves it, so the daemon keeps it there.
// It's idempotent: what already matches isn't touched, so peers keep their
// handshakes and the firewall never has a gap.
func (a *Agent) Apply(c *wgnet.Config) (*ApplyResult, error) {
	private, public, err := a.Key()
	if err != nil {
		return nil, err
	}
	hash, err := c.Hash()
	if err != nil {
		return nil, err
	}
	res := &ApplyResult{PublicKey: public, ConfigHash: hash, Changed: []string{}, Warnings: []string{}}
	if !c.HasInterface() {
		if err := a.applyWithoutInterface(c, res); err != nil {
			return res, err
		}
		return res, a.save(c, res)
	}

	// Forwarding first: the gateway's chain is useless without it
	for _, k := range sortedKeys(c.Sysctls) {
		changed, err := a.sysctl(k, c.Sysctls[k])
		if err != nil {
			return res, err
		}
		if changed {
			res.Changed = append(res.Changed, "sysctl "+k)
		}
	}
	if changed, err := a.ensureInterface(c.Interface.Name); err != nil {
		return res, err
	} else if changed != "" {
		res.Changed = append(res.Changed, changed)
	}
	warnings, err := a.syncPeers(c, private)
	res.Warnings = append(res.Warnings, warnings...)
	if err != nil {
		return res, err
	}
	if changed, err := a.ensureAddress(c.Interface); err != nil {
		return res, err
	} else {
		res.Changed = append(res.Changed, changed...)
	}
	// Last: the containers of local services are reached once the rules
	// about who may are there
	chains := c.Firewall
	local, err := a.localNAT(c)
	if err != nil {
		res.Warnings = append(res.Warnings, "local services: "+err.Error())
	} else if local != nil {
		chains = append(slices.Clone(chains), *local)
	}
	node, err := a.nodePortChains(c)
	if err != nil {
		return res, err
	}
	chains = slices.Concat(chains, node)
	changed, warnings, err := a.syncFirewall(chains)
	res.Changed = append(res.Changed, changed...)
	res.Warnings = append(res.Warnings, warnings...)
	if err != nil {
		a.localKnown, a.nodeKnown = false, false
		return res, err
	}
	a.local, a.localKnown = local, true
	// With a warning a chain may be missing: looked at again soon
	a.node, a.nodeKnown = node, len(warnings) == 0
	a.applyPorts(c.Ports, c.DNS != nil, res)
	return res, a.save(c, res)
}

// applyWithoutInterface applies a config of ports only: the network is off
// (or was turned off), so an interface and chains of the agent's go.
func (a *Agent) applyWithoutInterface(c *wgnet.Config, res *ApplyResult) error {
	prev, err := a.Saved()
	if err != nil {
		return err
	}
	if prev != nil && prev.HasInterface() {
		if kind := a.linkKind(prev.Interface.Name); kind == "wireguard" || kind == "tun" {
			if out, err := a.Run.Run(nil, "ip", "link", "del", "dev", prev.Interface.Name); err != nil {
				return fmt.Errorf("ip link del %s: %s", prev.Interface.Name, strings.TrimSpace(out))
			}
			res.Changed = append(res.Changed, "removed interface "+prev.Interface.Name)
		}
	}
	changed, warnings, err := a.syncFirewall(nil)
	res.Changed = append(res.Changed, changed...)
	res.Warnings = append(res.Warnings, warnings...)
	if err != nil {
		return err
	}
	a.applyPorts(c.Ports, false, res)
	return nil
}

// applyPorts opens the config's ports. A port that can't be opened is a
// warning, not a failed apply: the tunnel doesn't depend on it, and
// `ports` reports it.
func (a *Agent) applyPorts(ports []wgnet.Port, dns bool, res *ApplyResult) {
	changed, err := a.syncPorts(ports, dns)
	res.Changed = append(res.Changed, changed...)
	if err != nil {
		res.Warnings = append(res.Warnings, "ports: "+err.Error())
	}
	a.recordPortsError(err)
}

// save keeps c as the config the daemon re-applies, and logs what changed.
func (a *Agent) save(c *wgnet.Config, res *ApplyResult) error {
	b, err := c.JSON()
	if err != nil {
		return err
	}
	if err := writeFile(a.configPath(), append(b, '\n'), 0o600); err != nil {
		return err
	}
	for _, s := range res.Changed {
		a.logf("applied: %s", s)
	}
	for _, s := range res.Warnings {
		a.logf("warning: %s", s)
	}
	return nil
}

func (a *Agent) sysctl(name, want string) (bool, error) {
	path := filepath.Join(a.ProcSys, strings.ReplaceAll(name, ".", "/"))
	b, err := os.ReadFile(path)
	if err != nil {
		return false, fmt.Errorf("sysctl %s: %w", name, err)
	}
	if strings.TrimSpace(string(b)) == want {
		return false, nil
	}
	if err := os.WriteFile(path, []byte(want), 0o644); err != nil {
		// /proc/sys is read-only in a container that isn't privileged
		return false, fmt.Errorf("sysctl %s is %s and the agent can't set it (%v): run `sysctl -w %s=%s` on the host, and add it to /etc/sysctl.d so it stays",
			name, strings.TrimSpace(string(b)), err, name, want)
	}
	return true, nil
}

// linkKind is "wireguard" for the kernel's interface, "tun" for
// wireguard-go's, "" when there's no interface.
func (a *Agent) linkKind(name string) string {
	out, err := a.Run.Run(nil, "ip", "-d", "link", "show", "dev", name)
	if err != nil {
		return ""
	}
	if strings.Contains(out, "wireguard") {
		return "wireguard"
	}
	if strings.Contains(out, "tun") {
		return "tun"
	}
	return "other"
}

// ensureInterface makes the interface: the kernel's WireGuard, or
// wireguard-go on /dev/net/tun when the kernel has none.
func (a *Agent) ensureInterface(name string) (string, error) {
	switch a.linkKind(name) {
	case "wireguard", "tun":
		return "", nil
	case "other":
		return "", fmt.Errorf("%s exists and isn't a WireGuard interface: Docktrine won't touch it", name)
	}
	if !a.Userspace {
		out, err := a.Run.Run(nil, "ip", "link", "add", "dev", name, "type", "wireguard")
		if err == nil {
			return "interface " + name + " (kernel)", nil
		}
		a.logf("the kernel has no WireGuard (%s), trying wireguard-go", strings.TrimSpace(out))
	}
	if _, err := os.Stat("/dev/net/tun"); err != nil {
		return "", fmt.Errorf("can't make %s: the kernel has no WireGuard module (Linux 5.6+ has it; `modprobe wireguard` on the host) and there's no /dev/net/tun for wireguard-go", name)
	}
	// wireguard-go runs in the background, inside this container: unlike
	// the kernel's, this interface goes when the container does
	if out, err := a.Run.Run(nil, "wireguard-go", name); err != nil {
		return "", fmt.Errorf("wireguard-go %s: %s", name, strings.TrimSpace(out))
	}
	for i := 0; i < 50 && a.linkKind(name) == ""; i++ {
		time.Sleep(100 * time.Millisecond)
	}
	if a.linkKind(name) == "" {
		return "", fmt.Errorf("wireguard-go started but %s didn't appear", name)
	}
	return "interface " + name + " (wireguard-go)", nil
}

// syncPeers sets the key, the port and the peers with `wg syncconf`, which
// changes only what differs: peers that stay keep their sessions. Endpoint
// names are resolved here, not by wg (see endpoints).
func (a *Agent) syncPeers(c *wgnet.Config, private string) ([]string, error) {
	endpoints, warnings, err := a.endpoints(c)
	if err != nil {
		return warnings, err
	}
	var b strings.Builder
	b.WriteString("[Interface]\nPrivateKey = " + private + "\n")
	port := c.Interface.ListenPort
	if port == 0 {
		// Members other than the gateway dial out from any port, but
		// syncconf without one picks a new port on every apply, and the
		// gateway would send to the old one until the next keepalive:
		// keep the one the interface has
		if out, err := a.Run.Run(nil, "wg", "show", c.Interface.Name, "listen-port"); err == nil {
			port, _ = strconv.Atoi(strings.TrimSpace(out))
		}
	}
	if port != 0 {
		b.WriteString("ListenPort = " + strconv.Itoa(port) + "\n")
	}
	for _, p := range c.Peers {
		b.WriteString("\n[Peer]\nPublicKey = " + p.PublicKey + "\n")
		if len(p.AllowedIPs) > 0 {
			b.WriteString("AllowedIPs = " + strings.Join(p.AllowedIPs, ", ") + "\n")
		}
		if ep := endpoints[p.PublicKey]; ep != "" {
			b.WriteString("Endpoint = " + ep + "\n")
		}
		if p.PersistentKeepalive != 0 {
			b.WriteString("PersistentKeepalive = " + strconv.Itoa(p.PersistentKeepalive) + "\n")
		}
	}
	// The private key goes through a file only this agent can read, gone
	// as soon as wg has it
	f, err := os.CreateTemp(a.Dir, ".wg-*.conf")
	if err != nil {
		return warnings, err
	}
	defer os.Remove(f.Name())
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return warnings, err
	}
	if _, err := f.WriteString(b.String()); err != nil {
		f.Close()
		return warnings, err
	}
	if err := f.Close(); err != nil {
		return warnings, err
	}
	if out, err := a.Run.Run(nil, "wg", "syncconf", c.Interface.Name, f.Name()); err != nil {
		return warnings, fmt.Errorf("wg syncconf: %s", strings.TrimSpace(out))
	}
	return warnings, nil
}

// ensureAddress gives the interface its address (and only that), its MTU,
// and brings it up.
func (a *Agent) ensureAddress(ic wgnet.InterfaceConfig) ([]string, error) {
	changed := []string{}
	out, err := a.Run.Run(nil, "ip", "-o", "-4", "addr", "show", "dev", ic.Name)
	if err != nil {
		return changed, fmt.Errorf("ip addr show %s: %s", ic.Name, strings.TrimSpace(out))
	}
	have := []string{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		for i := 0; i+1 < len(f); i++ {
			if f[i] == "inet" {
				have = append(have, f[i+1])
			}
		}
	}
	if len(have) != 1 || have[0] != ic.Address {
		if len(have) > 0 {
			if out, err := a.Run.Run(nil, "ip", "addr", "flush", "dev", ic.Name); err != nil {
				return changed, fmt.Errorf("ip addr flush %s: %s", ic.Name, strings.TrimSpace(out))
			}
		}
		if out, err := a.Run.Run(nil, "ip", "addr", "add", ic.Address, "dev", ic.Name); err != nil {
			return changed, fmt.Errorf("ip addr add %s: %s", ic.Address, strings.TrimSpace(out))
		}
		changed = append(changed, "address "+ic.Address)
	}
	out, err = a.Run.Run(nil, "ip", "-o", "link", "show", "dev", ic.Name)
	if err != nil {
		return changed, fmt.Errorf("ip link show %s: %s", ic.Name, strings.TrimSpace(out))
	}
	mtu := ""
	if f := strings.Fields(out); len(f) > 0 {
		for i := 0; i+1 < len(f); i++ {
			if f[i] == "mtu" {
				mtu = f[i+1]
			}
		}
	}
	up := strings.Contains(out, ",UP") || strings.Contains(out, "<UP")
	if mtu != strconv.Itoa(ic.MTU) || !up {
		if out, err := a.Run.Run(nil, "ip", "link", "set", "dev", ic.Name, "mtu", strconv.Itoa(ic.MTU), "up"); err != nil {
			return changed, fmt.Errorf("ip link set %s: %s", ic.Name, strings.TrimSpace(out))
		}
		if mtu != strconv.Itoa(ic.MTU) {
			changed = append(changed, "mtu "+strconv.Itoa(ic.MTU))
		}
		if !up {
			changed = append(changed, "up")
		}
	}
	return changed, nil
}

// iptWith runs bin (iptables or ip6tables, nft or legacy).
func (a *Agent) iptWith(bin string, args ...string) (string, error) {
	// -w: wait for the xtables lock Docker holds while it changes rules
	return a.Run.Run(nil, bin, append([]string{"-w", "5"}, args...)...)
}

// iptIn is iptWith in a table; "" is the filter table.
func (a *Agent) iptIn(bin, table string, args ...string) (string, error) {
	if table != "" {
		args = append([]string{"-t", table}, args...)
	}
	return a.iptWith(bin, args...)
}

// chainInSync reports whether chain holds exactly rules: as many rules,
// and each one found by `iptables -C` (which compares them the way
// iptables writes them, so `-p tcp --dport 22` matches `-p tcp -m tcp`).
func (a *Agent) chainInSync(bin string, ch wgnet.Chain) bool {
	out, err := a.iptIn(bin, ch.Table, "-S", ch.Name)
	if err != nil {
		return false
	}
	n := 0
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "-A ") {
			n++
		}
	}
	if n != len(ch.Rules) {
		return false
	}
	for _, r := range ch.Rules {
		if _, err := a.iptIn(bin, ch.Table, append([]string{"-C", ch.Name}, r...)...); err != nil {
			return false
		}
	}
	return true
}

// chainID is where a chain of the agent's is.
type chainID struct{ bin, table, name string }

// syncFirewall fills each chain the config lists and puts its jump first
// in its parent, and removes chains of the agent's that it no longer
// lists. A chain whose parent doesn't exist yet (DOCKER-USER before Docker
// starts) is a warning, unless it has another to be jumped to from
// meanwhile: the daemon tries again.
func (a *Agent) syncFirewall(chains []wgnet.Chain) (changed, warnings []string, err error) {
	want, changed, warnings, err := a.putChains(chains)
	if err != nil {
		return changed, warnings, err
	}
	removed, err := a.removeChains(want)
	return append(changed, removed...), warnings, err
}

// putChains is syncFirewall without removing any: want are those it put.
func (a *Agent) putChains(chains []wgnet.Chain) (want map[chainID]bool, changed, warnings []string, err error) {
	want = map[chainID]bool{}
	for _, ch := range chains {
		bin, prefix := a.IPTables, ""
		if ch.IPv6 {
			if bin = a.ip6tables(); !a.hasIPv6(bin) {
				continue
			}
			prefix = bin + ": "
		}
		want[chainID{bin, ch.Table, ch.Name}] = true
		orFrom := ch.OrFrom
		if ch.From == "" {
			// Another chain jumps to it
		} else if _, err := a.iptIn(bin, ch.Table, "-S", ch.From); err != nil {
			if orFrom == "" {
				warnings = append(warnings, fmt.Sprintf("chain %s isn't there yet, so %s isn't applied", ch.From, ch.Name))
				continue
			}
			ch.From, orFrom = orFrom, ""
		}
		done, err := a.syncChain(bin, ch)
		for _, s := range done {
			changed = append(changed, prefix+s)
		}
		if err != nil {
			return want, changed, warnings, err
		}
		if orFrom == "" {
			continue
		}
		// The parent is there now: the jump that stood in for it goes
		jump := append(append([]string{orFrom}, ch.Jump...), "-j", ch.Name)
		if _, err := a.iptIn(bin, ch.Table, append([]string{"-C"}, jump...)...); err == nil {
			if out, err := a.iptIn(bin, ch.Table, append([]string{"-D"}, jump...)...); err != nil {
				return want, changed, warnings, fmt.Errorf("%s -D %s: %s", bin, strings.Join(jump, " "), strings.TrimSpace(out))
			}
			changed = append(changed, prefix+"removed jump "+orFrom+" -> "+ch.Name)
		}
	}
	return want, changed, warnings, nil
}

// syncChain makes ch in bin's table hold exactly its rules, and puts the
// jump to it first in its parent when it isn't there.
func (a *Agent) syncChain(bin string, ch wgnet.Chain) (changed []string, err error) {
	if !a.chainInSync(bin, ch) {
		// Made or replaced in one go (naming a chain empties it), so a
		// packet never meets half of it: without its last DROP it would
		// let everything in, without the rest nobody
		table := ch.Table
		if table == "" {
			table = "filter"
		}
		var b strings.Builder
		b.WriteString("*" + table + "\n:" + ch.Name + " - [0:0]\n")
		for _, r := range ch.Rules {
			b.WriteString("-A " + ch.Name + " " + strings.Join(r, " ") + "\n")
		}
		b.WriteString("COMMIT\n")
		if out, err := a.Run.Run([]byte(b.String()), bin+"-restore", "-w", "5", "--noflush"); err != nil {
			return changed, fmt.Errorf("%s-restore %s: %s", bin, ch.Name, strings.TrimSpace(out))
		}
		changed = append(changed, "chain "+ch.Name)
	}
	if ch.From == "" {
		return changed, nil
	}
	jump := append(append([]string{}, ch.Jump...), "-j", ch.Name)
	if _, err := a.iptIn(bin, ch.Table, append([]string{"-C", ch.From}, jump...)...); err != nil {
		if out, err := a.iptIn(bin, ch.Table, append([]string{"-I", ch.From, "1"}, jump...)...); err != nil {
			return changed, fmt.Errorf("%s -I %s: %s", bin, ch.From, strings.TrimSpace(out))
		}
		changed = append(changed, "jump "+ch.From+" -> "+ch.Name)
	}
	return changed, nil
}

// removeChains removes the agent's chains not in keep, and every jump to
// them.
func (a *Agent) removeChains(keep map[chainID]bool) ([]string, error) {
	var removed []string
	for _, in := range []chainID{{bin: a.IPTables}, {bin: a.IPTables, table: "nat"}, {bin: a.IPTables, table: "raw"}, {bin: a.ip6tables()}} {
		if in != (chainID{bin: a.IPTables}) {
			// No IPv6, or no nat or raw table: none of the agent's chains there
			if _, err := a.iptIn(in.bin, in.table, "-S"); err != nil {
				continue
			}
		}
		done, err := a.removeChainsWith(in.bin, in.table, func(name string) bool {
			return strings.HasPrefix(name, chainPrefix) && !keep[chainID{in.bin, in.table, name}]
		})
		for _, s := range done {
			if in.bin != a.IPTables {
				s = in.bin + ": " + s
			}
			removed = append(removed, s)
		}
		if err != nil {
			return removed, err
		}
	}
	return removed, nil
}

// removeChainsWith removes the chains of bin's table that remove says go,
// and every jump to them.
func (a *Agent) removeChainsWith(bin, table string, remove func(name string) bool) ([]string, error) {
	out, err := a.iptIn(bin, table, "-S")
	if err != nil {
		return nil, fmt.Errorf("%s -S %s: %s", bin, table, strings.TrimSpace(out))
	}
	var removed []string
	gone := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		if name, ok := strings.CutPrefix(line, "-N "); ok && remove(name) {
			gone[name] = true
		}
	}
	if len(gone) == 0 {
		return nil, nil
	}
	// Jumps first: a chain that something jumps to can't be deleted
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 4 || f[0] != "-A" || f[len(f)-2] != "-j" || !gone[f[len(f)-1]] || gone[f[1]] {
			continue
		}
		if out, err := a.iptIn(bin, table, append([]string{"-D"}, f[1:]...)...); err != nil {
			return removed, fmt.Errorf("%s -D %s: %s", bin, strings.Join(f[1:], " "), strings.TrimSpace(out))
		}
	}
	for _, name := range sortedKeys(gone) {
		if out, err := a.iptIn(bin, table, "-F", name); err != nil {
			return removed, fmt.Errorf("%s -F %s: %s", bin, name, strings.TrimSpace(out))
		}
	}
	// Once all are empty: some jump to each other
	for _, name := range sortedKeys(gone) {
		if out, err := a.iptIn(bin, table, "-X", name); err != nil {
			return removed, fmt.Errorf("%s -X %s: %s", bin, name, strings.TrimSpace(out))
		}
		removed = append(removed, "removed chain "+name)
	}
	return removed, nil
}

// Down removes what the agent made: its chains, the interface, and the
// saved config. The key stays, so the member keeps its identity if it
// comes back.
func (a *Agent) Down(name string) ([]string, error) {
	removed, err := a.removeChains(nil)
	if err != nil {
		return removed, err
	}
	// The load balancer's ports too: Docktrine downs the agent once neither
	// the network nor a tcp or udp route needs it
	ports, err := a.syncPorts(nil, false)
	removed = append(removed, ports...)
	if err != nil {
		return removed, err
	}
	os.Remove(a.portsErrorPath())
	os.Remove(a.trialPath())
	if a.linkKind(name) != "" {
		if out, err := a.Run.Run(nil, "ip", "link", "del", "dev", name); err != nil {
			return removed, fmt.Errorf("ip link del %s: %s", name, strings.TrimSpace(out))
		}
		removed = append(removed, "interface "+name)
	}
	if err := os.Remove(a.configPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return removed, err
	}
	for _, s := range removed {
		a.logf("down: %s", s)
	}
	return removed, nil
}

// Forget is Down for a member that won't come back as itself: its keys go
// too, so if this machine joins again it's with a new one, and a key that
// was stolen stays useless.
func (a *Agent) Forget(name string) ([]string, error) {
	removed, err := a.Down(name)
	if err != nil {
		return removed, err
	}
	for _, p := range []string{a.switchPath(), a.nextKeyPath(), a.keyPath()} {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return removed, err
		}
	}
	a.logf("down: forgot the key")
	return append(removed, "key"), nil
}

// Status is what `status` prints.
type Status struct {
	PublicKey string `json:"public_key"`
	// Of the config last applied; "" before the first
	ConfigHash string `json:"config_hash"`
	Interface  struct {
		Name string `json:"name"`
		// "kernel", "wireguard-go", or "" when there's no interface
		Mode       string `json:"mode"`
		ListenPort int    `json:"listen_port"`
	} `json:"interface"`
	Peers []PeerStatus `json:"peers"`
	// The next key while a rotation is under way (see rotate.go)
	PendingPublicKey string `json:"pending_public_key,omitempty"`
	// The network's DNS (dns.go), when the config has it
	DNS *wgnet.DNSStatus `json:"dns,omitempty"`
	// Whether the machine's own ports are closed to containers now, as the
	// firewall has it: closed, trial or open
	NodePorts string `json:"node_ports"`
}

type PeerStatus struct {
	PublicKey string `json:"public_key"`
	// ip:port the last packet came from; "" before any
	Endpoint string `json:"endpoint"`
	// Unix seconds; 0: never
	LatestHandshake int64 `json:"latest_handshake"`
	RxBytes         int64 `json:"rx_bytes"`
	TxBytes         int64 `json:"tx_bytes"`
}

// GetStatus reads the interface as WireGuard sees it.
func (a *Agent) GetStatus() (*Status, error) {
	_, public, err := a.Key()
	if err != nil {
		return nil, err
	}
	st := &Status{PublicKey: public, Peers: []PeerStatus{}}
	if _, err := os.Stat(a.nextKeyPath()); err == nil {
		if _, next, err := a.nextKey(); err == nil {
			st.PendingPublicKey = next
		}
	}
	st.Interface.Name = wgnet.Interface
	c, err := a.Saved()
	if err != nil {
		return nil, err
	}
	if c != nil {
		st.Interface.Name = c.Interface.Name
		if st.ConfigHash, err = c.Hash(); err != nil {
			return nil, err
		}
		st.DNS = a.dnsStatus(c)
	}
	st.NodePorts = a.nodePortsState(c)
	switch a.linkKind(st.Interface.Name) {
	case "":
		return st, nil
	case "wireguard":
		st.Interface.Mode = "kernel"
	case "tun":
		st.Interface.Mode = "wireguard-go"
	}
	out, err := a.Run.Run(nil, "wg", "show", st.Interface.Name, "dump")
	if err != nil {
		return nil, fmt.Errorf("wg show %s: %s", st.Interface.Name, strings.TrimSpace(out))
	}
	port, peers, err := ParseDump(out)
	if err != nil {
		return nil, err
	}
	st.Interface.ListenPort, st.Peers = port, peers
	return st, nil
}

// ParseDump reads `wg show <if> dump`: the interface's line (private key,
// public key, listen port, fwmark), then one line per peer (public key,
// preshared key, endpoint, allowed IPs, latest handshake, rx, tx,
// keepalive), tab-separated.
func ParseDump(out string) (int, []PeerStatus, error) {
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) == 0 || lines[0] == "" {
		return 0, nil, fmt.Errorf("wg show dump: no output")
	}
	head := strings.Split(lines[0], "\t")
	if len(head) < 3 {
		return 0, nil, fmt.Errorf("wg show dump: %q", lines[0])
	}
	port, _ := strconv.Atoi(head[2])
	peers := []PeerStatus{}
	for _, line := range lines[1:] {
		f := strings.Split(line, "\t")
		if len(f) < 8 {
			return 0, nil, fmt.Errorf("wg show dump: %q", line)
		}
		p := PeerStatus{PublicKey: f[0]}
		if f[2] != "(none)" {
			p.Endpoint = f[2]
		}
		p.LatestHandshake, _ = strconv.ParseInt(f[4], 10, 64)
		p.RxBytes, _ = strconv.ParseInt(f[5], 10, 64)
		p.TxBytes, _ = strconv.ParseInt(f[6], 10, 64)
		peers = append(peers, p)
	}
	return port, peers, nil
}

// Overlaps lists the host's routes that overlap cidr, outside the
// interface itself, as "destination (device)": a network the host already
// reaches that the tunnel would shadow. The host's own addresses count too,
// but are listed only when no route is.
func (a *Agent) Overlaps(cidr, iface string) ([]string, error) {
	p, err := netip.ParsePrefix(cidr)
	if err != nil {
		return nil, err
	}
	out, err := a.Run.Run(nil, "ip", "-4", "route", "show", "table", "all")
	if err != nil {
		return nil, fmt.Errorf("ip route: %s", strings.TrimSpace(out))
	}
	routes, locals := []string{}, []string{}
	seen := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		dst, local := f[0], false
		switch dst {
		case "local", "broadcast", "unreachable", "blackhole", "prohibit", "throw", "anycast", "multicast":
			if len(f) < 2 {
				continue
			}
			local = f[0] == "local"
			if f[0] == "broadcast" || f[0] == "multicast" || f[0] == "anycast" {
				continue
			}
			dst = f[1]
		case "default":
			continue
		}
		dev := ""
		for i := 0; i+1 < len(f); i++ {
			if f[i] == "dev" {
				dev = f[i+1]
			}
		}
		if dev == iface {
			continue
		}
		r, err := netip.ParsePrefix(dst)
		if err != nil {
			ip, err := netip.ParseAddr(dst)
			if err != nil {
				continue
			}
			r = netip.PrefixFrom(ip, ip.BitLen())
		}
		if !r.Overlaps(p) {
			continue
		}
		s := dst
		if dev != "" {
			s += " (" + dev + ")"
		}
		if seen[s] {
			continue
		}
		seen[s] = true
		if local {
			locals = append(locals, s)
		} else {
			routes = append(routes, s)
		}
	}
	if len(routes) > 0 {
		return routes, nil
	}
	return locals, nil
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// writeFile replaces path atomically.
func writeFile(path string, b []byte, mode os.FileMode) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, mode); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
