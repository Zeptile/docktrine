// docktrine-wg is the agent that runs WireGuard on Docktrine's gateway and
// nodes. It runs in a container with the host's network and NET_ADMIN, and
// makes the kernel's wg0 in the host (or wireguard-go's, when the kernel
// has no WireGuard), so the tunnel outlives the container. Docktrine drives
// it with `docker exec`:
//
//	docktrine-wg               the daemon: apply the saved config, keep it applied
//	docktrine-wg apply         the member's config as JSON on stdin (idempotent)
//	docktrine-wg status        JSON: public key, interface, peers and handshakes
//	docktrine-wg ports         JSON: the firewall, the load balancer's ports and
//	                           whether each is open, and the host's bound sockets
//	docktrine-wg down [forget]  remove the interface, the firewall chains and
//	                           ports; forget: the key too, for a node that's
//	                           leaving the network for good
//	docktrine-wg overlaps CIDR the host's routes that CIDR would clash with
//	docktrine-wg probe HOST:PORT  JSON: the HTTP status HOST:PORT answers with,
//	                           from the host's network (the load balancer's path)
//	docktrine-wg rotate [switch]  a new key, then switching to it (rotate.go)
//	docktrine-wg sample [SECONDS] JSON: the connections between addresses seen
//	                           on the host's bridges for SECONDS (10), for
//	                           isolation's report (sample.go), and those
//	                           from bridges to the host itself (samplenode.go)
//	docktrine-wg socket [check] a mode of its own, in a container of its own:
//	                           the filter between a node's ingress and
//	                           Docker's socket (socket.go)
//	docktrine-wg names [check] another: Docker's DNS for an environment's
//	                           containers in gVisor (names.go)
//	docktrine-wg send          and another: a volume to where backups go,
//	                           encrypted (send.go)
//	docktrine-wg disk          and another: objects in a directory of the
//	                           node (disk.go)
//
// On a gateway with the network off, it runs for the load balancer's tcp
// and udp ports alone: a config with no interface, only ports.
//
// The private key is made on first use, in the state directory, and never
// leaves it. Design: docs/roadmap/load-balancer.md, "How members run
// WireGuard".
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Zeptile/docktrine/internal/wgnet"
)

// Set at build time
var version = "dev"

type execRunner struct{}

func (execRunner) Run(stdin []byte, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func main() {
	log.SetFlags(0)
	dir := envOr("DOCKTRINE_WG_DIR", "/var/lib/docktrine-wg")
	a := &Agent{
		Dir:       dir,
		Run:       execRunner{},
		Userspace: os.Getenv("DOCKTRINE_WG_USERSPACE") == "1",
		ProcSys:   envOr("DOCKTRINE_WG_PROC_SYS", "/proc/sys"),
		ProcNet:   envOr("DOCKTRINE_WG_PROC_NET", "/proc/net"),
		// The installer's path; the container gets it only with firewalld
		DBusSocket: envOr("DOCKTRINE_WG_DBUS_SOCKET", "/run/dbus/system_bus_socket"),
	}
	cmd := "run"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	switch cmd {
	case "run", "status", "apply", "down", "overlaps", "rotate", "ports":
	case "version", "--version":
		fmt.Println(version)
		return
	case "socket":
		// Nothing to do with WireGuard, and no state (socket.go)
		if err := socketCommand(os.Args[2:]); err != nil {
			fail(err)
		}
		return
	case "names":
		// Nor this (names.go)
		if err := namesCommand(os.Args[2:]); err != nil {
			fail(err)
		}
		return
	case "send":
		// What went wrong is said already, in its own way
		if sendCommand() != nil {
			os.Exit(1)
		}
		return
	case "disk":
		// The same
		if diskCommand() != nil {
			os.Exit(1)
		}
		return
	case "sample":
		// Its own table, not the agent's state: no lock, so the daemon
		// keeps following local containers meanwhile
		seconds := 10
		if len(os.Args) == 3 {
			n, err := strconv.Atoi(os.Args[2])
			if err != nil || n < 1 || n > 60 {
				fail(fmt.Errorf("usage: docktrine-wg sample [SECONDS], 1 to 60"))
			}
			seconds = n
		} else if len(os.Args) > 3 {
			fail(fmt.Errorf("usage: docktrine-wg sample [SECONDS]"))
		}
		res, err := Sample(execRunner{}, a.ProcNet, time.Duration(seconds)*time.Second)
		if err != nil {
			fail(err)
		}
		for _, r := range a.resolvers() {
			res.Resolvers = append(res.Resolvers, r.String())
		}
		printJSON(res)
		return
	case "probe":
		// Touches no state, so it takes no lock
		if len(os.Args) != 3 {
			fail(fmt.Errorf("usage: docktrine-wg probe HOST:PORT"))
		}
		res, err := Probe(os.Args[2], 5*time.Second)
		if err != nil {
			fail(err)
		}
		printJSON(res)
		return
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q: run, apply, status, ports, down [forget], overlaps CIDR, probe HOST:PORT, rotate [switch], sample [SECONDS], socket [check], send, disk or version\n", cmd)
		os.Exit(2)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		fail(err)
	}
	a.IPTables = iptables(execRunner{})

	// One thing at a time: the daemon and a `docker exec` never interleave
	unlock, err := lock(dir)
	if err != nil {
		fail(err)
	}

	switch cmd {
	case "run":
		unlock()
		a.Log = func(s string) { log.Print(s) }
		daemon(a, dir)
	case "apply":
		defer unlock()
		// One JSON value, not up to EOF: through `docker exec` over SSH
		// (a node's Docker), closing stdin doesn't always reach the agent
		var in json.RawMessage
		if err := json.NewDecoder(os.Stdin).Decode(&in); err != nil {
			fail(fmt.Errorf("config: %w", err))
		}
		c, err := ParseConfig(in)
		if err != nil {
			fail(err)
		}
		if err := a.startTrial(c); err != nil {
			fail(err)
		}
		res, err := a.Apply(c)
		if err != nil {
			fail(err)
		}
		printJSON(res)
	case "status":
		defer unlock()
		st, err := a.GetStatus()
		if err != nil {
			fail(err)
		}
		printJSON(st)
	case "ports":
		defer unlock()
		r, err := a.Ports()
		if err != nil {
			fail(err)
		}
		printJSON(r)
	case "down":
		defer unlock()
		down := a.Down
		if len(os.Args) == 3 && os.Args[2] == "forget" {
			down = a.Forget
		} else if len(os.Args) != 2 {
			fail(fmt.Errorf("usage: docktrine-wg down [forget]"))
		}
		removed, err := down(wgnet.Interface)
		if err != nil {
			fail(err)
		}
		printJSON(map[string]any{"removed": nonNil(removed)})
	case "overlaps":
		defer unlock()
		if len(os.Args) != 3 {
			fail(fmt.Errorf("usage: docktrine-wg overlaps CIDR"))
		}
		routes, err := a.Overlaps(os.Args[2], wgnet.Interface)
		if err != nil {
			fail(err)
		}
		printJSON(map[string]any{"routes": routes})
	case "rotate":
		defer unlock()
		var res *RotateResult
		switch {
		case len(os.Args) == 2:
			res, err = a.Rotate()
		case len(os.Args) == 3 && os.Args[2] == "switch":
			res, err = a.ScheduleSwitch()
		default:
			err = fmt.Errorf("usage: docktrine-wg rotate [switch]")
		}
		if err != nil {
			fail(err)
		}
		printJSON(res)
	}
}

// daemon applies the saved config at start and then every interval, so a
// restarted host, or a peer or rule changed by hand, comes back to what
// Docktrine last applied. It exits on SIGTERM and leaves the interface up.
func daemon(a *Agent, dir string) {
	interval := 30 * time.Second
	if v, err := time.ParseDuration(os.Getenv("DOCKTRINE_WG_INTERVAL")); err == nil && v > 0 {
		interval = v
	}
	_, public, err := a.Key()
	if err != nil {
		fail(err)
	}
	log.Printf("docktrine-wg %s: public key %s, iptables %s", version, public, a.IPTables)
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM, syscall.SIGINT)
	lastErr := ""
	next, nextLocal := time.Now(), time.Now()
	dns := &dnsServer{ResolvConf: "/etc/resolv.conf", StatePath: a.dnsStatePath()}
	var dnsConfigAt time.Time
	for {
		// A key switch Docktrine asked for (rotate switch) runs as soon as
		// it's due, not on the next interval
		func() {
			if _, err := os.Stat(a.switchPath()); err != nil {
				return
			}
			unlock, err := lock(dir)
			if err != nil {
				log.Print(err)
				return
			}
			defer unlock()
			ran, err := a.RunSwitch(time.Sleep)
			if err != nil {
				log.Print(err.Error())
			}
			if ran {
				// Apply the config with the key it ended on
				next = time.Now()
			}
		}()
		syncDNS(a, dns, &dnsConfigAt)
		if time.Now().Before(next) {
			// Same-node services follow their containers between applies
			if time.Now().After(nextLocal) {
				nextLocal = time.Now().Add(localInterval)
				refresh(a, dir)
			}
			select {
			case <-stop:
				log.Print("stopping; the interface stays up")
				return
			case <-time.After(time.Second):
			}
			continue
		}
		next = time.Now().Add(interval)
		func() {
			unlock, err := lock(dir)
			if err != nil {
				log.Print(err)
				return
			}
			defer unlock()
			c, err := a.Saved()
			if err == nil && c != nil {
				_, err = a.Apply(c)
			}
			msg := ""
			if err != nil {
				msg = err.Error()
				// Soon again: an interface another agent still holds (a
				// swap of wireguard-go's container) is free in seconds
				next = time.Now().Add(min(interval, retryInterval))
			}
			// Logged once, not every interval
			if msg != lastErr {
				if msg != "" {
					log.Print("apply: " + msg)
				} else if lastErr != "" {
					log.Print("apply: ok again")
				}
				lastErr = msg
			}
		}()
	}
}

// retryInterval is how soon a failed apply is tried again.
const retryInterval = 2 * time.Second

// localInterval is how often the daemon looks for the containers of
// same-node services, which a deploy or a restart replaces.
const localInterval = 2 * time.Second

// refresh points same-node services at their containers as they are now, and
// has the chains on the node's own ports follow Docker's networks and a
// trial's end.
func refresh(a *Agent, dir string) {
	unlock, err := lock(dir)
	if err != nil {
		log.Print(err)
		return
	}
	defer unlock()
	changed, err := a.refreshLocal()
	for _, s := range changed {
		log.Print("local services: " + s)
	}
	// Logged once, not every interval
	msg := ""
	if err != nil {
		msg = err.Error()
	}
	if msg != "" && msg != lastLocalErr {
		log.Print("local services: " + msg)
	}
	lastLocalErr = msg

	changed, err = a.refreshNodePorts()
	for _, s := range changed {
		log.Print("the node's ports: " + s)
	}
	msg = ""
	if err != nil {
		msg = err.Error()
	}
	if msg != "" && msg != lastNodeErr {
		log.Print("the node's ports: " + msg)
	}
	lastNodeErr = msg
}

var lastNodeErr string

var lastLocalErr string

func lock(dir string) (func(), error) {
	f, err := os.OpenFile(dir+"/lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return func() { syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }, nil
}

// iptables picks the iptables whose rules the host uses, like Kubernetes'
// iptables-wrapper: rules made with the other one would sit in a table
// nothing reads. DOCKTRINE_WG_IPTABLES overrides it.
func iptables(r Runner) string {
	if v := os.Getenv("DOCKTRINE_WG_IPTABLES"); v != "" {
		return v
	}
	count := func(save string) int {
		out, err := r.Run(nil, save)
		if err != nil {
			return -1
		}
		return strings.Count(out, "\n-A ") + strings.Count(out, "\n:")
	}
	legacy, nft := count("iptables-legacy-save"), count("iptables-nft-save")
	if legacy > nft {
		return "iptables-legacy"
	}
	return "iptables-nft"
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func printJSON(v any) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		fail(err)
	}
	os.Stdout.Write(append(b, '\n'))
}

// fail prints the error for Docktrine to show, and exits 1.
func fail(err error) {
	fmt.Fprintln(os.Stderr, "docktrine-wg: "+err.Error())
	os.Exit(1)
}
