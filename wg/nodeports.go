package main

import (
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/wgnet"
)

// Closing the machine's own ports to its containers (design:
// docs/plans/container-security.md, "Reaching the node itself"). The chains
// go by Docker's bridges. The agent has no Docker socket: it tells them by
// Docker's own rules, and looks again every localInterval.
//
// The way back: a config on trial opens the ports again at its deadline,
// which is kept in a file. Only a new config from Docktrine changes that,
// so it holds when Docktrine can't reach the agent any more, and through
// restarts of the agent and the machine.

func (a *Agent) trialPath() string { return filepath.Join(a.Dir, "node-ports-trial") }

// startTrial sets the deadline of c's trial, if it is one. Only `apply` does:
// the daemon applying the same config again gives it no more time.
func (a *Agent) startTrial(c *wgnet.Config) error {
	if c.NodePorts == nil || c.NodePorts.Trial == 0 {
		if err := os.Remove(a.trialPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	until := a.now().Add(time.Duration(c.NodePorts.Trial) * time.Second)
	return writeFile(a.trialPath(), []byte(strconv.FormatInt(until.Unix(), 10)+"\n"), 0o600)
}

// trialOver says whether c was on trial and its time is up. Without a
// deadline to read, it is.
func (a *Agent) trialOver(c *wgnet.Config) bool {
	if c.NodePorts.Trial == 0 {
		return false
	}
	b, err := os.ReadFile(a.trialPath())
	if err != nil {
		return true
	}
	until, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	left := time.Unix(until, 0).Sub(a.now())
	// Further off than it ever was: the clock was set back
	return err != nil || left <= 0 || left > time.Duration(c.NodePorts.Trial+1)*time.Second
}

// nodePortChains are the chains for c.NodePorts as Docker's networks are now;
// none when the ports are open.
func (a *Agent) nodePortChains(c *wgnet.Config) ([]wgnet.Chain, error) {
	if c.NodePorts == nil || a.trialOver(c) {
		return nil, nil
	}
	on, err := a.bridges()
	if err != nil {
		return nil, err
	}
	v4, err := wgnet.NodePortChains(c, *on, false)
	if err != nil {
		return nil, err
	}
	v6, err := wgnet.NodePortChains(c, *on, true)
	return slices.Concat(v4, v6), err
}

// dockerBridge is the name Docker gives a network's bridge.
var dockerBridge = regexp.MustCompile(`^br-[0-9a-f]{12}$`)

// bridges finds the machine's bridges that the wildcard gets wrong.
func (a *Agent) bridges() (*wgnet.Bridges, error) {
	out, err := a.Run.Run(nil, "ip", "-o", "link", "show", "type", "bridge")
	if err != nil {
		return nil, fmt.Errorf("ip link: %s", strings.TrimSpace(out))
	}
	res := &wgnet.Bridges{Resolvers: a.resolvers()}
	var docker map[string]bool
	for _, line := range strings.Split(out, "\n") {
		// 5: br-lan: <BROADCAST,...
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		name, _, _ := strings.Cut(strings.TrimSuffix(f[1], ":"), "@")
		if name == "docker0" || dockerBridge.MatchString(name) {
			continue
		}
		if docker == nil {
			docker = a.dockerInterfaces()
		}
		switch {
		case docker[name] && !strings.HasPrefix(name, "br-"):
			res.Named = append(res.Named, name)
		case !docker[name] && strings.HasPrefix(name, "br-"):
			res.Foreign = append(res.Foreign, name)
		}
	}
	return res, nil
}

var quoted = regexp.MustCompile(`"([^"\s]+)"`)

// dockerInterfaces are the interfaces Docker has rules for, in iptables or
// in its own nftables tables.
func (a *Agent) dockerInterfaces() map[string]bool {
	found := map[string]bool{}
	out, _ := a.iptIn(a.IPTables, "", "-S")
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 4 || f[0] != "-A" || f[1] == "DOCKER-USER" {
			continue
		}
		// Older Docker has some in FORWARD, jumping to its chains
		if !strings.HasPrefix(f[1], "DOCKER") && !(f[1] == "FORWARD" && strings.HasPrefix(f[len(f)-1], "DOCKER")) {
			continue
		}
		for i := 2; i+1 < len(f); i++ {
			if f[i] == "-i" || f[i] == "-o" {
				found[f[i+1]] = true
			}
		}
	}
	for _, family := range []string{"ip", "ip6"} {
		if out, err := a.Run.Run(nil, "nft", "list", "table", family, "docker-bridges"); err == nil {
			for _, m := range quoted.FindAllStringSubmatch(out, -1) {
				found[m[1]] = true
			}
		}
	}
	return found
}

// resolvers are the machine's own addresses among its nameservers, but for
// loopback ones, which Docker doesn't give to containers.
func (a *Agent) resolvers() []netip.Addr {
	path := a.ResolvConf
	if path == "" {
		path = "/etc/resolv.conf"
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var own map[netip.Addr]bool
	var res []netip.Addr
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || f[0] != "nameserver" {
			continue
		}
		addr, err := netip.ParseAddr(f[1])
		if err != nil || addr.IsLoopback() || addr.Zone() != "" {
			continue
		}
		if own == nil {
			own = a.ownAddresses()
		}
		if own[addr] && !slices.Contains(res, addr) {
			res = append(res, addr)
		}
	}
	return res
}

func (a *Agent) ownAddresses() map[netip.Addr]bool {
	own := map[netip.Addr]bool{}
	out, err := a.Run.Run(nil, "ip", "-o", "addr", "show")
	if err != nil {
		return own
	}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		for i := 0; i+1 < len(f); i++ {
			if f[i] == "inet" || f[i] == "inet6" {
				if p, err := netip.ParsePrefix(f[i+1]); err == nil {
					own[p.Addr()] = true
				}
			}
		}
	}
	return own
}

// refreshNodePorts has the chains follow Docker's networks, and a trial's
// end, between applies. It only touches iptables when they change.
func (a *Agent) refreshNodePorts() ([]string, error) {
	c, err := a.Saved()
	if err != nil || c == nil || !c.HasInterface() || (c.NodePorts == nil && a.nodeKnown && a.node == nil) {
		return nil, err
	}
	chains, err := a.nodePortChains(c)
	if err != nil {
		return nil, err
	}
	same := func(x, y wgnet.Chain) bool { return x.IPv6 == y.IPv6 && x.Name == y.Name && sameRules(&x, &y) }
	if a.nodeKnown && slices.EqualFunc(a.node, chains, same) {
		return nil, nil
	}
	want, changed, warnings, err := a.putChains(chains)
	if err != nil {
		return changed, err
	}
	for _, bin := range []string{a.IPTables, a.ip6tables()} {
		if bin != a.IPTables && !a.hasIPv6(bin) {
			continue
		}
		removed, err := a.removeChainsWith(bin, "", func(name string) bool {
			return slices.Contains(nodeChains, name) && !want[chainID{bin, "", name}]
		})
		changed = append(changed, removed...)
		if err != nil {
			return changed, err
		}
	}
	a.node, a.nodeKnown = chains, len(warnings) == 0
	return changed, nil
}

var nodeChains = []string{wgnet.ChainNodeInput, wgnet.ChainNodeInputRules, wgnet.ChainNodeMetadata, wgnet.ChainNodeMetadataRules}

// nodePortsState is what the firewall has now, whatever c says: closed,
// trial or open.
func (a *Agent) nodePortsState(c *wgnet.Config) string {
	if _, err := a.iptWith(a.IPTables, "-C", "INPUT", "-j", wgnet.ChainNodeInput); err != nil {
		return "open"
	}
	if c != nil && c.NodePorts != nil && c.NodePorts.Trial > 0 {
		return "trial"
	}
	return "closed"
}
