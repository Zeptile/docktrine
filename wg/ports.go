package main

import (
	"bufio"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/Zeptile/docktrine/internal/wgnet"
)

// The load balancer's ports on the gateway (design: "The firewall", in
// "TCP and UDP routes"). With ufw or no manager, the agent's own chain
// ChainLBInput, in iptables and ip6tables, jumped to first from INPUT;
// with firewalld, ports added to its runtime config over D-Bus. Only
// what the agent added is ever removed.

// firewalldEntry is a port the agent added to firewalld, so it removes only
// that: a port firewalld already had open is the user's.
type firewalldEntry struct {
	Zone string `json:"zone"`
	wgnet.Port
}

func (a *Agent) firewalldPath() string { return filepath.Join(a.Dir, "firewalld.json") }

// portsErrorPath holds what the last apply said about the ports, for
// `ports` to report; gone when it went well.
func (a *Agent) portsErrorPath() string { return filepath.Join(a.Dir, "ports-error") }

// ip6tables is the IPv6 twin of the iptables the agent uses.
func (a *Agent) ip6tables() string {
	return strings.Replace(a.IPTables, "iptables", "ip6tables", 1)
}

// detectFirewall says who drops what reaches the host: firewalld (its
// nftables table is there), an nftables ruleset of the user's own with a
// dropping input chain (unknown), or iptables (ufw's chains, or nothing).
func (a *Agent) detectFirewall() string {
	if _, err := a.Run.Run(nil, "nft", "list", "table", "inet", "firewalld"); err == nil {
		return wgnet.FirewallD
	}
	out, err := a.Run.Run(nil, "nft", "-j", "list", "chains")
	if err != nil {
		return wgnet.FirewallIPTables
	}
	var list struct {
		Nftables []struct {
			Chain *struct {
				Family string `json:"family"`
				Table  string `json:"table"`
				Hook   string `json:"hook"`
				Policy string `json:"policy"`
			} `json:"chain"`
		} `json:"nftables"`
	}
	if json.Unmarshal([]byte(out), &list) != nil {
		return wgnet.FirewallIPTables
	}
	for _, e := range list.Nftables {
		c := e.Chain
		if c == nil || c.Hook != "input" || c.Policy != "drop" {
			continue
		}
		// iptables-nft's own tables are where ufw and the agent's chain live
		if c.Table == "filter" && (c.Family == "ip" || c.Family == "ip6") {
			continue
		}
		return wgnet.FirewallUnknown
	}
	return wgnet.FirewallIPTables
}

// lbChain is ChainLBInput holding ports, for iptables or (v6) ip6tables.
// A private port is let in from the WireGuard interface only and dropped
// from everywhere else, so it stays closed to the internet even on a host
// with no firewall of its own; the network is IPv4, so ip6tables drops it.
func lbChain(ports []wgnet.Port, v6 bool) wgnet.Chain {
	ch := wgnet.Chain{Name: wgnet.ChainLBInput, From: "INPUT", Jump: []string{}, Rules: [][]string{}}
	for _, p := range ports {
		match := []string{"-p", p.Protocol, "--dport", strconv.Itoa(p.Port)}
		switch {
		case !p.Private:
			ch.Rules = append(ch.Rules, append(match, "-j", "ACCEPT"))
		case v6:
			ch.Rules = append(ch.Rules, append(match, "-j", "DROP"))
		default:
			ch.Rules = append(ch.Rules,
				append([]string{"-i", wgnet.Interface}, append(slices.Clone(match), "-j", "ACCEPT")...),
				append(match, "-j", "DROP"))
		}
	}
	return ch
}

// syncPorts opens exactly ports in the host's firewall, closing those the
// agent opened before that aren't in it. Its errors don't stop the rest of
// the config: they're warnings, and `ports` reports them.
// With dns, firewalld also opens the network's DNS port in wg0's zone; with
// iptables, the config's own ChainInput accepts it from devices alone.
func (a *Agent) syncPorts(ports []wgnet.Port, dns bool) (changed []string, err error) {
	fw := a.detectFirewall()
	if fw == wgnet.FirewallD {
		// firewalld's table drops what an iptables rule accepts: only
		// firewalld itself can open the port
		open := ports
		if dns {
			open = append(slices.Clone(ports),
				wgnet.Port{Protocol: "tcp", Port: wgnet.DNSPort, Private: true},
				wgnet.Port{Protocol: "udp", Port: wgnet.DNSPort, Private: true})
		}
		changed, err = a.syncFirewalld(open)
		removed, e := a.removeLBChains()
		return append(changed, removed...), errors.Join(err, e)
	}
	c, err := a.syncFirewalld(nil)
	changed = append(changed, c...)
	if len(ports) == 0 {
		removed, e := a.removeLBChains()
		return append(changed, removed...), errors.Join(err, e)
	}
	for _, bin := range []string{a.IPTables, a.ip6tables()} {
		done, e := a.syncChain(bin, lbChain(ports, bin != a.IPTables))
		if e != nil {
			if bin != a.IPTables && !a.hasIPv6(bin) {
				// A host without IPv6: Caddy listens on IPv4 alone
				continue
			}
			err = errors.Join(err, e)
			continue
		}
		if done != nil {
			changed = append(changed, bin+": "+strings.Join(done, ", "))
		}
	}
	return changed, err
}

// hasIPv6 reports whether bin works on this host at all.
func (a *Agent) hasIPv6(bin string) bool {
	_, err := a.iptWith(bin, "-S", "INPUT")
	return err == nil
}

// removeLBChains removes ChainLBInput, and the jump to it, from iptables
// and ip6tables.
func (a *Agent) removeLBChains() ([]string, error) {
	var removed []string
	var errs error
	for _, bin := range []string{a.IPTables, a.ip6tables()} {
		if _, err := a.iptWith(bin, "-S", wgnet.ChainLBInput); err != nil {
			continue
		}
		r, err := a.removeChainsWith(bin, "", func(name string) bool { return name == wgnet.ChainLBInput })
		errs = errors.Join(errs, err)
		for _, s := range r {
			removed = append(removed, bin+": "+s)
		}
	}
	return removed, errs
}

// dbus calls a firewalld method on the system bus.
func (a *Agent) dbus(method string, args ...string) (string, error) {
	iface := "org.fedoraproject.FirewallD1"
	if strings.HasPrefix(method, "zone.") {
		iface += ".zone"
		method = strings.TrimPrefix(method, "zone.")
	}
	out, err := a.Run.Run(nil, "dbus-send", append([]string{"--system", "--print-reply", "--reply-timeout=5000",
		"--dest=org.fedoraproject.FirewallD1", "/org/fedoraproject/FirewallD1", iface + "." + method}, args...)...)
	if err != nil {
		return "", fmt.Errorf("firewalld %s: %s", method, strings.TrimSpace(out))
	}
	return out, nil
}

// dbusValue is the first value of a dbus-send reply: `string "public"`,
// `boolean true`.
func dbusValue(out string) string {
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) == 2 && (f[0] == "string" || f[0] == "boolean") {
			return strings.Trim(f[1], `"`)
		}
	}
	return ""
}

// HasDBus reports whether the system bus's socket is there.
func (a *Agent) HasDBus() bool {
	_, err := os.Stat(a.DBusSocket)
	return err == nil
}

func (a *Agent) firewalldEntries() ([]firewalldEntry, error) {
	b, err := os.ReadFile(a.firewalldPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var entries []firewalldEntry
	if err := json.Unmarshal(b, &entries); err != nil {
		return nil, fmt.Errorf("%s: %w", a.firewalldPath(), err)
	}
	return entries, nil
}

func (a *Agent) saveFirewalldEntries(entries []firewalldEntry) error {
	if len(entries) == 0 {
		if err := os.Remove(a.firewalldPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	b, err := json.Marshal(entries)
	if err != nil {
		return err
	}
	return writeFile(a.firewalldPath(), b, 0o600)
}

// syncFirewalld adds ports to firewalld's default zone (runtime only, never
// --permanent) and removes the ones it added before that aren't wanted any
// more. A port firewalld had open already is the user's: left alone. A
// private port goes in the WireGuard interface's zone instead (see
// privateZone).
func (a *Agent) syncFirewalld(ports []wgnet.Port) ([]string, error) {
	entries, err := a.firewalldEntries()
	if err != nil {
		return nil, err
	}
	if len(ports) == 0 && len(entries) == 0 {
		return nil, nil
	}
	if !a.HasDBus() {
		return nil, fmt.Errorf("firewalld runs on this host, and the agent has no D-Bus socket (%s) to open ports with: Docktrine recreates its container with one", a.DBusSocket)
	}
	out, err := a.dbus("getDefaultZone")
	if err != nil {
		return nil, err
	}
	zone := dbusValue(out)
	if zone == "" {
		return nil, fmt.Errorf("firewalld getDefaultZone: %q", out)
	}
	var changed []string
	var errs error
	keep := []firewalldEntry{}
	ours := func(e firewalldEntry) bool { return slices.Contains(entries, e) }
	for _, p := range ports {
		zone := zone
		if p.Private {
			z, err := a.privateZone(zone)
			if err != nil {
				errs = errors.Join(errs, fmt.Errorf("%s: %w", p, err))
				continue
			}
			if z == "" {
				// wg0 is trusted: it's open from there already
				continue
			}
			zone = z
		}
		e := firewalldEntry{Zone: zone, Port: p}
		out, err := a.dbus("zone.queryPort", "string:"+zone, "string:"+strconv.Itoa(p.Port), "string:"+p.Protocol)
		if err != nil {
			errs = errors.Join(errs, err)
			if ours(e) {
				keep = append(keep, e)
			}
			continue
		}
		open := dbusValue(out) == "true"
		switch {
		case open && ours(e):
			keep = append(keep, e)
		case open:
			// The user's: not recorded, so never removed
		default:
			if _, err := a.dbus("zone.addPort", "string:"+zone, "string:"+strconv.Itoa(p.Port), "string:"+p.Protocol, "int32:0"); err != nil {
				errs = errors.Join(errs, err)
				continue
			}
			keep = append(keep, e)
			changed = append(changed, "firewalld: "+zone+" "+p.String())
		}
	}
	for _, e := range entries {
		if slices.Contains(keep, e) {
			continue
		}
		if _, err := a.dbus("zone.removePort", "string:"+e.Zone, "string:"+strconv.Itoa(e.Port.Port), "string:"+e.Protocol); err != nil &&
			!strings.Contains(err.Error(), "NOT_ENABLED") && !strings.Contains(err.Error(), "INVALID_ZONE") {
			errs = errors.Join(errs, err)
			keep = append(keep, e)
			continue
		}
		changed = append(changed, "firewalld: removed "+e.Zone+" "+e.Port.String())
	}
	return changed, errors.Join(errs, a.saveFirewalldEntries(keep))
}

// privateZone is the firewalld zone a private port opens in: the
// WireGuard interface's, "" when that zone is trusted (everything from it
// is let in already). An interface in no zone is in the default one, which
// a private port can't open in: it would be open to the internet too.
func (a *Agent) privateZone(defaultZone string) (string, error) {
	out, err := a.dbus("zone.getZoneOfInterface", "string:"+wgnet.Interface)
	if err != nil {
		return "", err
	}
	zone := dbusValue(out)
	switch zone {
	case "trusted":
		return "", nil
	case "", defaultZone:
		return "", fmt.Errorf("%s is in firewalld's default zone (%s), where opening a private port would open it to the internet too: put %s in a zone of its own, e.g. firewall-cmd --permanent --zone=trusted --add-interface=%s && firewall-cmd --reload",
			wgnet.Interface, defaultZone, wgnet.Interface, wgnet.Interface)
	}
	return zone, nil
}

// recordPortsError keeps what the last apply said about the ports.
func (a *Agent) recordPortsError(err error) {
	if err == nil {
		os.Remove(a.portsErrorPath())
		return
	}
	writeFile(a.portsErrorPath(), []byte(err.Error()), 0o600)
}

// Ports reports the firewall, the saved config's ports and whether each is
// open now, and what's bound on the host.
func (a *Agent) Ports() (*wgnet.PortsReport, error) {
	r := &wgnet.PortsReport{Firewall: a.detectFirewall(), Ports: []wgnet.PortState{}}
	r.DBus = a.HasDBus()
	if b, err := os.ReadFile(a.portsErrorPath()); err == nil {
		r.Error = strings.TrimSpace(string(b))
	}
	c, err := a.Saved()
	if err != nil {
		return nil, err
	}
	var ports []wgnet.Port
	if c != nil {
		ports = c.Ports
	}
	if r.Firewall == wgnet.FirewallD {
		entries, err := a.firewalldEntries()
		if err != nil {
			return nil, err
		}
		zone := ""
		if r.DBus {
			if out, err := a.dbus("getDefaultZone"); err == nil {
				zone = dbusValue(out)
			}
		}
		for _, p := range ports {
			st := wgnet.PortState{Port: p}
			zone := zone
			if p.Private && zone != "" {
				z, err := a.privateZone(zone)
				if err != nil {
					r.Ports = append(r.Ports, st)
					continue
				}
				if z == "" {
					st.Open = true
					r.Ports = append(r.Ports, st)
					continue
				}
				zone = z
			}
			if zone != "" {
				out, err := a.dbus("zone.queryPort", "string:"+zone, "string:"+strconv.Itoa(p.Port), "string:"+p.Protocol)
				st.Open = err == nil && dbusValue(out) == "true"
				st.User = st.Open && !slices.Contains(entries, firewalldEntry{Zone: zone, Port: p})
			}
			r.Ports = append(r.Ports, st)
		}
	} else {
		for _, p := range ports {
			rule := lbChain([]wgnet.Port{p}, false).Rules[0]
			_, err := a.iptWith(a.IPTables, append([]string{"-C", wgnet.ChainLBInput}, rule...)...)
			open := err == nil
			if open {
				_, err = a.iptWith(a.IPTables, "-C", "INPUT", "-j", wgnet.ChainLBInput)
				open = err == nil
			}
			r.Ports = append(r.Ports, wgnet.PortState{Port: p, Open: open})
		}
	}
	if r.Listening, err = Listening(a.ProcNet); err != nil {
		return nil, err
	}
	return r, nil
}

// Listening reads the sockets bound on the host from procNet
// (/proc/net, which in a container on the host's network is the host's):
// TCP sockets listening, and every UDP socket.
func Listening(procNet string) ([]wgnet.Listener, error) {
	out := []wgnet.Listener{}
	seen := map[wgnet.Listener]bool{}
	for _, f := range []struct{ file, proto string }{{"tcp", "tcp"}, {"tcp6", "tcp"}, {"udp", "udp"}, {"udp6", "udp"}} {
		file, err := os.Open(filepath.Join(procNet, f.file))
		if errors.Is(err, os.ErrNotExist) {
			// No IPv6
			continue
		}
		if err != nil {
			return nil, err
		}
		sc := bufio.NewScanner(file)
		sc.Scan() // the header
		for sc.Scan() {
			fields := strings.Fields(sc.Text())
			if len(fields) < 4 {
				continue
			}
			// TCP_LISTEN is 0A
			if f.proto == "tcp" && fields[3] != "0A" {
				continue
			}
			addr, port, ok := parseProcAddr(fields[1])
			if !ok {
				continue
			}
			l := wgnet.Listener{Protocol: f.proto, Port: port, Address: addr}
			if !seen[l] {
				seen[l] = true
				out = append(out, l)
			}
		}
		file.Close()
		if err := sc.Err(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// parseProcAddr reads /proc/net's "0100007F:0035": the address as 32-bit
// words in host order (little-endian here), then the port.
func parseProcAddr(s string) (string, int, bool) {
	h, p, ok := strings.Cut(s, ":")
	if !ok {
		return "", 0, false
	}
	port, err := strconv.ParseUint(p, 16, 16)
	if err != nil {
		return "", 0, false
	}
	raw, err := hex.DecodeString(h)
	if err != nil || (len(raw) != 4 && len(raw) != 16) {
		return "", 0, false
	}
	for i := 0; i+4 <= len(raw); i += 4 {
		raw[i], raw[i+1], raw[i+2], raw[i+3] = raw[i+3], raw[i+2], raw[i+1], raw[i]
	}
	a, _ := netip.AddrFromSlice(raw)
	return a.Unmap().String(), int(port), true
}
