// Package nodechecks judges how well a node keeps a container that was taken
// over, from what was read on it (deploy.ReadNode) and what Docktrine knows
// of it. What can't be told is unknown, never fine. Design:
// docs/containers.md, "The checks".
package nodechecks

import (
	"cmp"
	"fmt"
	"net/netip"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/manifest"
)

const (
	OK      = "ok"
	Warning = "warning"
	// Serious: it raises an alert
	Failed  = "failed"
	Unknown = "unknown"
)

// Check is one thing that was looked at.
type Check struct {
	ID string `json:"id"`
	// ok, warning, failed (serious, with an alert) or unknown
	Status string `json:"status"`
	Title  string `json:"title"`
	Detail string `json:"detail,omitempty"`
	// What to do about it
	Fix string `json:"fix,omitempty"`
}

// Report is the checks of one machine.
type Report struct {
	// The node's name; empty for a gateway that isn't a node
	Node string `json:"node"`
	// The machine Docktrine runs on, which has checks of its own
	Gateway bool      `json:"gateway"`
	At      time.Time `json:"at"`
	// The day the known versions of Docker and runc are from
	VersionsDate string `json:"versions_date"`
	// Why the machine's Docker couldn't be asked
	Error  string  `json:"error,omitempty"`
	Checks []Check `json:"checks"`
}

// Facts is what was read on a machine. Err and HostErr say why a part of it
// is missing.
type Facts struct {
	// Its Docker doesn't answer
	Err error

	// As Docker says it, e.g. "Ubuntu 24.04.3 LTS"
	OS     string
	Docker string
	// The build is Docker's own, not a distribution's
	DockerOwn bool
	Runc      string
	// Docker's security options, as in "name=seccomp,profile=builtin"
	Options  []string
	Warnings []string

	// Read inside a container with Docker's settings for both
	InsideErr error
	// As in /proc/self/status: 0 is none, 2 a filter
	Seccomp string
	// AppArmor's profile or SELinux's label of the container
	Label         string
	Kernel        string
	KernelVersion string

	// Read from the machine's files
	HostErr error
	// SELinux's enforce: 1 or 0, "" when it can't be read
	Enforce string
	// nil when there's no list
	Kernels        []string
	RebootRequired bool
	SSH            SSHFiles
}

// Setup is what Docktrine set up on a node.
type Setup struct {
	Node string
	// not installed, or how the ingress reaches Docker (deploy.Socket…)
	Ingress string
	// The node's own ports: closed, open, or "" when PortsErr says why not
	Ports    string
	PortsErr error
	// Whether they're meant to be closed, and whether they can be
	PortsClosed, Member bool
	Minimum             string
	// Environments that run below it
	Below    []string
	BelowErr error
}

// Gateway is what's only looked at on the machine Docktrine runs on.
type Gateway struct {
	// Docktrine runs in a container
	Container bool
	// That container, and the load balancer's, were found and read
	OwnErr error
	// The addresses Docktrine's port is published on, without the port
	Published []string
	// Docktrine's container is on the host's network
	HostNetwork bool
	// Its containers that run with more than they need
	Loose []string
	// Apps' environments and other containers that run there
	Apps, Others []string
	AppsErr      error
	// The secrets key comes from the environment; its file is there
	KeyFromEnv, KeyFile bool
}

// Judge turns what was read into checks. setup and gateway may be nil.
func Judge(f Facts, setup *Setup, gateway *Gateway, now time.Time) []Check {
	return known.judge(f, setup, gateway, now)
}

func (t versionTable) judge(f Facts, setup *Setup, gateway *Gateway, now time.Time) []Check {
	out := []Check{}
	if f.Err != nil {
		const why = "The node's Docker doesn't answer."
		for _, c := range [][2]string{{"docker", "Docker's version"}, {"runc", "runc's version"}, {"docker-api", "Whether Docker's API is open to the network"},
			{"seccomp", "Whether containers have a seccomp filter"}, {"lsm", "Whether AppArmor or SELinux holds containers"},
			{"kernel", "How old the kernel is"}, {"reboot", "Whether an update waits for a reboot"}} {
			title := c[1] + " isn't known"
			out = append(out, Check{ID: c[0], Status: Unknown, Title: title, Detail: why})
		}
	} else {
		out = append(out, t.versionCheck("docker", "Docker", f.Docker, t.Docker, false, !f.DockerOwn, now),
			t.versionCheck("runc", "runc", f.Runc, t.Runc, true, !f.DockerOwn, now),
			apiCheck(f), seccompCheck(f), labelCheck(f), kernelCheck(f, now), rebootCheck(f))
	}
	if strings.HasPrefix(f.OS, "NixOS") {
		for i, c := range out {
			if fix := nixosFixes[c.ID]; fix != "" && c.Fix != "" {
				out[i].Fix = fix
			}
		}
	}
	if setup != nil {
		out = append(out, setupChecks(*setup)...)
	}
	if gateway != nil {
		out = append(out, gatewayChecks(f, *gateway)...)
	}
	return out
}

// NixOS writes the files that the other fixes name from its configuration
var nixosFixes = map[string]string{
	"docker-api": "Remove the tcp:// address from virtualisation.docker (listenOptions, or hosts in daemon.settings) in the node's NixOS configuration, and run nixos-rebuild switch. Docktrine reaches a node over SSH.",
	"seccomp":    "Remove seccomp-profile from virtualisation.docker.daemon.settings in the node's NixOS configuration and run nixos-rebuild switch, which restarts Docker. If it isn't there, the kernel lacks CONFIG_SECCOMP_FILTER.",
	// Docker looks for /sbin/apparmor_parser, which NixOS doesn't have, and
	// without it gives containers no profile
	"lsm": "There's nothing to do: on NixOS, Docker doesn't put containers under AppArmor, also with security.apparmor.enable on.",
}

// APIWarnings are the ones Docker gives about its API being open to the
// network: whoever reaches it is root on the node.
func APIWarnings(warnings []string) []string {
	out := []string{}
	for _, w := range warnings {
		if strings.Contains(strings.ToLower(w), "api is accessible on") {
			out = append(out, strings.TrimSpace(strings.TrimPrefix(w, "WARNING:")))
		}
	}
	return out
}

func apiCheck(f Facts) Check {
	c := Check{ID: "docker-api", Status: OK, Title: "Docker's API isn't open to the network"}
	if open := APIWarnings(f.Warnings); len(open) > 0 {
		c.Status, c.Title = Failed, "Docker's API is open to the network"
		// The rest is links to its documentation
		says, _, _ := strings.Cut(open[0], "\n")
		c.Detail = "Whoever reaches it is root on the node. Docker says: " + says
		c.Fix = "Remove the tcp:// address from Docker's settings (hosts in /etc/docker/daemon.json, or -H in its service). Docktrine reaches a node over SSH."
	}
	return c
}

func seccompCheck(f Facts) Check {
	const fix = "Remove seccomp-profile from /etc/docker/daemon.json and restart Docker, which restarts the node's containers. If it isn't there, the kernel lacks CONFIG_SECCOMP_FILTER."
	c := Check{ID: "seccomp"}
	profile, on := "", false
	for _, o := range f.Options {
		if name, rest, _ := strings.Cut(o, ","); name == "name=seccomp" {
			on, profile = true, strings.TrimPrefix(rest, "profile=")
		}
	}
	switch {
	case !on || profile == "unconfined" || f.InsideErr == nil && f.Seccomp == "0":
		c.Status, c.Title, c.Fix = Failed, "Containers have no seccomp filter", fix
		c.Detail = "They may make every system call the kernel has, also those that ways out of a container begin with."
	case f.InsideErr != nil || f.Seccomp != "2":
		c.Status, c.Title = Unknown, "Whether containers have a seccomp filter isn't known"
		c.Detail = "Docker says so, but it couldn't be read inside one" + because(f.InsideErr)
	case profile != "builtin" && profile != "default":
		c.Status, c.Title = Unknown, "Containers have a seccomp filter that isn't Docker's"
		c.Detail = fmt.Sprintf("Docker takes it from %s. What it refuses isn't known.", profile)
	default:
		c.Status, c.Title = OK, "Containers have Docker's seccomp filter"
	}
	return c
}

func labelCheck(f Facts) Check {
	c := Check{ID: "lsm"}
	label := strings.TrimSpace(f.Label)
	profile, mode, _ := strings.Cut(label, " ")
	switch {
	case f.InsideErr != nil:
		c.Status, c.Title = Unknown, "Whether AppArmor or SELinux holds containers isn't known"
		c.Detail = "It couldn't be read inside a container" + because(f.InsideErr)
	case mode == "(enforce)":
		c.Status, c.Title = OK, "AppArmor holds containers"
		c.Detail = "With the profile " + profile + "."
	case mode != "":
		c.Status, c.Title = Warning, "AppArmor only logs what containers do"
		c.Detail = fmt.Sprintf("The profile %s isn't enforced: %s.", profile, strings.Trim(mode, "()"))
		c.Fix = "Put it in enforce mode on the node: aa-enforce " + profile
	case strings.Contains(label, ":container_t:"):
		switch f.Enforce {
		case "1":
			c.Status, c.Title = OK, "SELinux holds containers"
		case "0":
			c.Status, c.Title = Warning, "SELinux only logs what containers do"
			c.Fix = "Set SELINUX=enforcing in /etc/selinux/config on the node, and restart it."
		default:
			c.Status, c.Title = Unknown, "Whether SELinux holds containers isn't known"
			c.Detail = "They have its label, but whether it's enforced couldn't be read" + because(f.HostErr)
		}
	default:
		// Docker can say that it's on while containers get none
		c.Status, c.Title = Warning, "Neither AppArmor nor SELinux holds containers"
		c.Detail = "One of the layers between a container and the node is missing. The others still hold."
		// Docker's selinux-enabled isn't advised: Docktrine's own containers
		// can't read what they mount with it
		c.Fix = "On Debian and Ubuntu, turn AppArmor on. On a distribution with SELinux there's nothing to do: leave Docker's selinux-enabled off, as Docktrine doesn't run with it yet."
	}
	return c
}

func kernelCheck(f Facts, now time.Time) Check {
	c := Check{ID: "kernel"}
	if f.InsideErr != nil || f.Kernel == "" {
		c.Status, c.Title = Unknown, "The kernel's version isn't known"
		c.Detail = "It couldn't be read" + because(f.InsideErr)
		return c
	}
	built, ok := kernelBuilt(f.KernelVersion)
	switch {
	case !ok:
		c.Status, c.Title = Unknown, "How old the kernel is isn't known"
		c.Detail = fmt.Sprintf("The node runs %s, which doesn't say when it was built.", f.Kernel)
	case now.Sub(built) > oldKernel:
		c.Status, c.Title = Warning, "The kernel is from "+built.Format(time.DateOnly)
		c.Detail = fmt.Sprintf("The node runs %s. Containers share it, and distributions fix it every few weeks.", f.Kernel)
		c.Fix = "Install the node's updates and restart it. If there are none, its distribution may not be supported any more."
	default:
		c.Status, c.Title = OK, "The kernel is from "+built.Format(time.DateOnly)
		c.Detail = fmt.Sprintf("The node runs %s. Whether its distribution has a newer one isn't looked up.", f.Kernel)
	}
	return c
}

func rebootCheck(f Facts) Check {
	c := Check{ID: "reboot"}
	newer, listed := "", false
	if f.Kernel != "" && f.HostErr == nil {
		newer, listed = newerKernel(f.Kernel, f.Kernels)
	}
	switch {
	case newer != "":
		c.Status, c.Title = Warning, "A kernel update waits for a reboot"
		c.Detail = fmt.Sprintf("The node runs %s, and has %s installed.", f.Kernel, newer)
		c.Fix = "Restart the node."
	case f.HostErr == nil && f.RebootRequired:
		c.Status, c.Title = Warning, "An update waits for a reboot"
		c.Detail = "The node has /run/reboot-required."
		c.Fix = "Restart the node."
	case !listed:
		c.Status, c.Title = Unknown, "Whether an update waits for a reboot isn't known"
		c.Detail = "The running kernel isn't among those in /lib/modules"
		if f.HostErr != nil {
			c.Detail = "The node's files couldn't be read"
		}
		c.Detail += because(f.HostErr)
	default:
		c.Status, c.Title = OK, "No kernel update waits for a reboot"
	}
	return c
}

// because ends a sentence.
func because(err error) string {
	if err == nil {
		return "."
	}
	return ": " + err.Error()
}

func setupChecks(s Setup) []Check {
	out := []Check{}
	in := Check{ID: "ingress"}
	install := "docktrine nodes ingress " + s.Node
	switch s.Ingress {
	case "not installed":
		in.ID = ""
	case "filtered":
		in.Status, in.Title = OK, "The ingress reads Docker through a filter"
	case "direct":
		in.Status, in.Title = Warning, "The ingress has Docker's own socket"
		in.Detail = "Whoever takes the ingress over is root on the node."
		in.Fix = "Install it again, which puts a filter in between: " + install
	case "stopped":
		in.Status, in.Title = Warning, "The filter between the ingress and Docker isn't running"
		in.Detail = "Known routes keep working, and new containers get none."
		in.Fix = "Install the ingress again: " + install
	default:
		in.Status, in.Title = Unknown, "How the ingress reaches Docker isn't known"
	}
	if in.ID != "" {
		out = append(out, in)
	}

	p := Check{ID: "host-ports"}
	switch {
	case !s.PortsClosed:
		p.Status, p.Title = Warning, "Containers reach the node's own ports"
		p.Detail = "What listens on the node itself, unless its firewall refuses it."
		p.Fix = fmt.Sprintf("See who connects with docktrine nodes host-ports %s, then close them.", s.Node)
		if !s.Member {
			p.Fix = "Move the node to the private network, whose agent can close them."
		}
	case s.PortsErr != nil:
		p.Status, p.Title = Unknown, "Whether the node's own ports are closed isn't known"
		p.Detail = "They're meant to be" + because(s.PortsErr)
	case s.Ports != "closed":
		p.Status, p.Title = Warning, "The node's own ports are open, and are meant to be closed"
		p.Detail = "Docktrine closes them the next time it reaches the node's agent."
		p.Fix = fmt.Sprintf("If it stays like this: docktrine nodes host-ports %s close", s.Node)
	default:
		p.Status, p.Title = OK, "The node's own ports are closed to containers"
		p.Detail = "But for what apps declare."
	}
	out = append(out, p)

	m := Check{ID: "minimum", Status: OK, Title: "Deploys below the " + s.Minimum + " profile need host access"}
	switch {
	case s.Minimum == manifest.ProfileDocker || s.Minimum == "":
		m.Status, m.Title = Warning, "The node has no minimum security profile"
		m.Detail = "Everyone who deploys to it may give a container all that Docker gives by default."
		m.Fix = fmt.Sprintf("See what's below one with docktrine nodes minimum %s --for default, then set it.", s.Node)
	case s.BelowErr != nil:
		m.Status, m.Title = Unknown, "What runs below the node's minimum isn't known"
		m.Detail = "The minimum is the " + s.Minimum + " profile" + because(s.BelowErr)
	case len(s.Below) > 0:
		m.Status, m.Title = Warning, "Some apps run below the node's minimum, or may"
		m.Detail = fmt.Sprintf("The minimum is the %s profile: %s.", s.Minimum, some(s.Below))
		m.Fix = "docktrine nodes minimum " + s.Node + " says what each has. docktrine security try moves one to a stricter profile."
	}
	return append(out, m)
}

// some is a list that stays short.
func some(names []string) string {
	const most = 8
	if len(names) > most {
		return fmt.Sprintf("%s and %d more", strings.Join(names[:most], ", "), len(names)-most)
	}
	return strings.Join(names, ", ")
}

func gatewayChecks(f Facts, g Gateway) []Check {
	return []Check{portCheck(f, g), sshCheck(f), besideCheck(f, g), keyCheck(g), looseCheck(f, g)}
}

func portCheck(f Facts, g Gateway) Check {
	c := Check{ID: "docktrine-port"}
	if err := cmp.Or(g.OwnErr, f.Err); err != nil && g.Container {
		c.Status, c.Title = Unknown, "Where Docktrine's port is open isn't known"
		c.Detail = "Its own container couldn't be read" + because(err)
		return c
	}
	open, inside := []string{}, []string{}
	if !g.Container || g.HostNetwork {
		open = append(open, "every address")
	}
	for _, a := range g.Published {
		ip, err := netip.ParseAddr(a)
		switch {
		case a == "" || err == nil && ip.IsUnspecified():
			open = append(open, "every address")
		case err == nil && ip.IsLoopback():
		case err == nil && (ip.IsPrivate() || ip.IsLinkLocalUnicast() || sharedRange.Contains(ip)):
			inside = append(inside, a)
		default:
			open = append(open, a)
		}
	}
	switch {
	case len(open) > 0:
		c.Status, c.Title = Failed, "Docktrine's port is open to everyone, past the proxy"
		c.Detail = fmt.Sprintf("It listens on %s, without TLS. A firewall outside the machine may still refuse it, which can't be seen from here.", strings.Join(uniq(open), ", "))
		c.Fix = "Set DOCKTRINE_LISTEN=127.0.0.1:3000 in Docktrine's .env, run docker compose up -d, and reach it through the load balancer or a proxy with TLS."
	case len(inside) > 0:
		c.Status, c.Title = OK, "Docktrine's port isn't open to everyone"
		c.Detail = fmt.Sprintf("It listens on %s, for the networks there.", strings.Join(uniq(inside), ", "))
	default:
		c.Status, c.Title = OK, "Docktrine is only reached through its proxy"
	}
	return c
}

// Carriers' and VPNs' own addresses (RFC 6598)
var sharedRange = netip.MustParsePrefix("100.64.0.0/10")

func uniq(list []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, s := range list {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func sshCheck(f Facts) Check {
	const fix = "Once a key works, set PasswordAuthentication no and KbdInteractiveAuthentication no in /etc/ssh/sshd_config, above any Include, and reload SSH."
	c := Check{ID: "ssh"}
	if f.Err != nil || f.HostErr != nil {
		c.Status, c.Title = Unknown, "Whether SSH takes passwords isn't known"
		c.Detail = "The machine's files couldn't be read" + because(f.HostErr)
		return c
	}
	switch f.SSH.passwords() {
	case sshPasswords:
		c.Status, c.Title, c.Fix = Warning, "SSH takes passwords", fix
		c.Detail = "Anyone who reaches it can guess one, and whoever is root here controls every node."
	case sshSomePasswords:
		c.Status, c.Title = Warning, "SSH takes passwords from some"
		c.Detail = "A Match block in its settings allows them."
		c.Fix = "Take that block out of /etc/ssh/sshd_config or sshd_config.d, or have it ask for a key."
	case sshNoPasswords:
		c.Status, c.Title = OK, "SSH doesn't take passwords"
	default:
		c.Status, c.Title = Unknown, "Whether SSH takes passwords isn't known"
		c.Detail = "Its settings include files that weren't read."
		if _, ok := f.SSH.Files[sshConfig]; !ok {
			c.Detail = "There's no " + sshConfig + " that can be read."
		}
		c.Fix = "On the machine, sshd -T | grep -i authentication says."
	}
	return c
}

func besideCheck(f Facts, g Gateway) Check {
	c := Check{ID: "beside"}
	switch {
	case f.Err != nil || g.AppsErr != nil:
		c.Status, c.Title = Unknown, "What else runs on this machine isn't known"
		if c.Detail = "Its containers couldn't be listed"; g.AppsErr != nil {
			c.Detail += because(g.AppsErr)
		} else {
			c.Detail += because(f.Err)
		}
	case len(g.Apps) > 0 || len(g.Others) > 0:
		c.Status, c.Title = Warning, "Apps run beside Docktrine"
		parts := []string{}
		if len(g.Apps) > 0 {
			parts = append(parts, some(g.Apps))
		} else {
			c.Title = "Other containers run beside Docktrine"
		}
		if len(g.Others) > 0 {
			parts = append(parts, "containers that aren't an app's: "+some(g.Others))
		}
		c.Detail = "Whoever gets out of one of them controls every node. Here: " + strings.Join(parts, "; ") + "."
		c.Fix = "With a second server, move them there. With one, there's nowhere else: give them the strict profile."
	default:
		c.Status, c.Title = OK, "No apps run beside Docktrine"
	}
	return c
}

func keyCheck(g Gateway) Check {
	c := Check{ID: "secrets-key"}
	switch {
	case g.KeyFromEnv && !g.KeyFile:
		c.Status, c.Title = OK, "The secrets key isn't kept beside the database"
	case g.KeyFromEnv:
		c.Status, c.Title = Warning, "An old secrets key is still beside the database"
		c.Detail = "Docktrine uses DOCKTRINE_SECRET_KEY, and data/secret.key may be the same key."
		c.Fix = "Keep a copy somewhere else, then remove data/secret.key."
	default:
		c.Status, c.Title = Warning, "The secrets key is kept beside the database"
		c.Detail = "A copy of data/, such as a backup, opens every secret in it."
		c.Fix = "Put what's in data/secret.key in DOCKTRINE_SECRET_KEY in .env, restart Docktrine, and remove the file. Keep a copy apart from the backups: without the key the secrets are lost."
	}
	return c
}

func looseCheck(f Facts, g Gateway) Check {
	c := Check{ID: "own-limits"}
	switch {
	case !g.Container:
		c.Status, c.Title = Unknown, "Docktrine doesn't run in a container"
		c.Detail = "What it may do is up to how it was started."
	case f.Err != nil || g.OwnErr != nil:
		c.Status, c.Title = Unknown, "What Docktrine's own containers may do isn't known"
		if g.OwnErr != nil {
			c.Detail = "They couldn't be read" + because(g.OwnErr)
		}
	case len(g.Loose) > 0:
		c.Status, c.Title = Warning, "Docktrine's own containers may do more than they need"
		c.Detail = "Without the limits they have now: " + strings.Join(g.Loose, ", ") + "."
		c.Fix = "For docktrine, add the lines in deploy/README.md to its compose file. docktrine-lb gets them when Docktrine restarts."
	default:
		c.Status, c.Title = OK, "Docktrine's own containers have only what they need"
	}
	return c
}
