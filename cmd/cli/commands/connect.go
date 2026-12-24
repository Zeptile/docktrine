package commands

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/Zeptile/docktrine/internal/wgnet"
	"github.com/Zeptile/docktrine/internal/wgnet/connect"
	"github.com/spf13/cobra"
)

// How often the CLI renews its temporary device (it lasts 2 minutes on the
// server), and how long without a handshake before it looks the gateway up
// again.
var (
	leaseEvery = 30 * time.Second
	staleAfter = 3 * time.Minute
)

var connectFlags struct {
	ports []int
}

var connectCmd = &cobra.Command{
	Use:   "connect [app/environment[:port]]...",
	Short: "Open private services on local ports, without WireGuard or root",
	Long: `Runs WireGuard inside the CLI as a temporary device of yours and carries
local ports to private services, for as long as it runs:

  docktrine connect shop-db/prod                 # 127.0.0.1:5432
  docktrine connect shop-db/prod --port 15432    # 127.0.0.1:15432
  docktrine connect shop-db/prod cache/prod      # both, each on its own port
  docktrine connect shop-db/prod:5432            # only that port of it
  docktrine connect                              # pick from a list

A service is app/environment, or its name, <environment>.<app>.internal.
Each of its ports opens on 127.0.0.1 at the same number unless --port says
otherwise: give one --port per port opened, in the order they're listed.

It needs no root, no WireGuard app and no interface: only UDP out to the
gateway. The device opens what yours would: the private services of the
environments you have the Connect permission (apps.connect) on, and the
managed databases you have databases.connect on, by their name. It's
removed when the command ends (Ctrl-C), and within about 2 minutes if the
CLI is killed or its machine goes away; after a sleep, it comes back as a
new device.`,
	RunE: runConnect,
}

func init() {
	connectCmd.Flags().IntSliceVarP(&connectFlags.ports, "port", "p", nil,
		"Local port, one per port opened, in order (0: any free port)")
	rootCmd.AddCommand(connectCmd)
}

// connectService is a private service the caller may open.
type connectService struct {
	Name string `json:"name"`
	// A managed database's; it has no app
	Database    string `json:"database"`
	App         string `json:"app"`
	Environment string `json:"environment"`
	Address     string `json:"address"`
	Ports       []struct {
		Port     int    `json:"port"`
		Protocol string `json:"protocol"`
	} `json:"ports"`
}

func (s connectService) ref() string {
	if s.Database != "" {
		return s.Database
	}
	return s.App + "/" + s.Environment
}

func (s connectService) portList() string {
	var out []string
	for _, p := range s.Ports {
		out = append(out, fmt.Sprintf("%d/%s", p.Port, p.Protocol))
	}
	return strings.Join(out, ", ")
}

func runConnect(cmd *cobra.Command, args []string) error {
	var services []connectService
	if err := apiJSON("GET", "/network/services", nil, &services); err != nil {
		return err
	}
	if len(services) == 0 {
		return errors.New("there's no private service you may open: you need the Connect permission (apps.connect) on an environment whose docktrine.yaml has private:, or databases.connect on a managed database")
	}
	sort.Slice(services, func(i, j int) bool { return services[i].ref() < services[j].ref() })
	if len(args) == 0 {
		picked, err := pickServices(services, os.Stdin, os.Stderr)
		if err != nil {
			return err
		}
		args = picked
	}
	forwards, err := planForwards(services, args, connectFlags.ports)
	if err != nil {
		return err
	}
	for i, f := range forwards {
		if err := f.Listen(); err != nil {
			for _, g := range forwards[:i] {
				g.Close()
			}
			return fmt.Errorf("can't open %s locally (%w): give another with --port", f.Name, err)
		}
	}
	defer func() {
		for _, f := range forwards {
			f.Close()
		}
	}()

	s := &connectSession{out: os.Stderr}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	if err := s.add(ctx); err != nil {
		return err
	}
	defer s.remove()

	for _, f := range forwards {
		go f.Serve(s.dialByName(f), s.report)
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	for _, f := range forwards {
		fmt.Fprintf(w, "%s/%s\t→ %s\n", f.Local, f.Network, f.Name)
	}
	w.Flush()
	s.waitHandshake(ctx)
	fmt.Fprintln(os.Stderr, "Ctrl-C to close them and remove the device.")
	s.run(ctx)
	// A second Ctrl-C while removing the device ends at once; the server
	// removes it when its lease is up
	stop()
	fmt.Fprintln(os.Stderr)
	return nil
}

// pickServices lists the services and asks which to open.
func pickServices(services []connectService, in io.Reader, out io.Writer) ([]string, error) {
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "\tSERVICE\tNAME\tPORTS")
	for i, s := range services {
		fmt.Fprintf(w, "%d\t%s\t%s\t%s\n", i+1, s.ref(), s.Name, s.portList())
	}
	w.Flush()
	if len(services) == 1 {
		fmt.Fprintf(out, "Opening %s.\n", services[0].ref())
		return []string{services[0].ref()}, nil
	}
	if !stdinIsTerminal() && in == os.Stdin {
		return nil, errors.New(`give the services to open, e.g. "docktrine connect ` + services[0].ref() + `"`)
	}
	fmt.Fprint(out, "Open which? Numbers, e.g. \"1 3\": ")
	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && line == "" {
		return nil, errors.New("nothing picked")
	}
	var refs []string
	for _, f := range strings.FieldsFunc(line, func(r rune) bool { return r == ' ' || r == ',' || r == '\t' || r == '\n' || r == '\r' }) {
		n, err := strconv.Atoi(f)
		if err != nil || n < 1 || n > len(services) {
			return nil, fmt.Errorf("%q: pick numbers from 1 to %d", f, len(services))
		}
		refs = append(refs, services[n-1].ref())
	}
	if len(refs) == 0 {
		return nil, errors.New("nothing picked")
	}
	return refs, nil
}

// planForwards turns the services asked for into local ports: each port of
// each service at the same number on 127.0.0.1, or the next of ports.
func planForwards(services []connectService, refs []string, ports []int) ([]*connect.Forward, error) {
	var forwards []*connect.Forward
	seen := map[string]bool{}
	for _, ref := range refs {
		s, only, err := findService(services, ref)
		if err != nil {
			return nil, err
		}
		addr, err := netip.ParseAddr(s.Address)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", s.ref(), err)
		}
		matched := false
		for _, p := range s.Ports {
			if only != 0 && p.Port != only {
				continue
			}
			matched = true
			key := fmt.Sprintf("%s:%d/%s", s.Address, p.Port, p.Protocol)
			if seen[key] {
				continue
			}
			seen[key] = true
			network := "tcp"
			if p.Protocol == "udp" {
				network = "udp"
			}
			forwards = append(forwards, &connect.Forward{
				Name:    fmt.Sprintf("%s:%d", s.Name, p.Port),
				Network: network,
				Remote:  netip.AddrPortFrom(addr, uint16(p.Port)),
				Local:   netip.AddrPortFrom(netip.AddrFrom4([4]byte{127, 0, 0, 1}), uint16(p.Port)),
			})
		}
		if !matched {
			return nil, fmt.Errorf("%s has no port %d: it has %s", s.ref(), only, s.portList())
		}
	}
	if len(ports) > len(forwards) {
		return nil, fmt.Errorf("%d --port for %d port(s) opened", len(ports), len(forwards))
	}
	for i, p := range ports {
		if p < 0 || p > 65535 {
			return nil, fmt.Errorf("--port %d: 0 to 65535", p)
		}
		forwards[i].Local = netip.AddrPortFrom(forwards[i].Local.Addr(), uint16(p))
	}
	taken := map[string]string{}
	for _, f := range forwards {
		key := fmt.Sprintf("%d/%s", f.Local.Port(), f.Network)
		if other, ok := taken[key]; ok && f.Local.Port() != 0 {
			return nil, fmt.Errorf("%s and %s both want local port %s: give --port for each", other, f.Name, key)
		}
		taken[key] = f.Name
	}
	return forwards, nil
}

// findService finds app/environment, app alone when it has one service,
// or a name, each with an optional :port.
func findService(services []connectService, ref string) (connectService, int, error) {
	name, only := ref, 0
	if i := strings.LastIndex(ref, ":"); i >= 0 {
		p, err := strconv.Atoi(ref[i+1:])
		if err != nil || p < 1 || p > 65535 {
			return connectService{}, 0, fmt.Errorf("%q: the port after : is a number", ref)
		}
		name, only = ref[:i], p
	}
	var byApp []connectService
	for _, s := range services {
		if s.ref() == name || s.Name == name || s.Name == name+".internal" {
			return s, only, nil
		}
		if s.App == name {
			byApp = append(byApp, s)
		}
	}
	if len(byApp) == 1 {
		return byApp[0], only, nil
	}
	var refs []string
	for _, s := range byApp {
		refs = append(refs, s.ref())
	}
	if len(refs) > 1 {
		return connectService{}, 0, fmt.Errorf("%s has several private environments: give one of %s", name, strings.Join(refs, ", "))
	}
	return connectService{}, 0, fmt.Errorf("no private service %s you may open: \"docktrine connect\" lists them", name)
}

// connectSession is the temporary device behind the local ports: its id on
// the server and its tunnel, both replaced when the server lost it.
type connectSession struct {
	out io.Writer

	mu     sync.Mutex
	id     int64
	name   string
	tunnel *connect.Tunnel
	// What was last said, so a state is reported once
	failing   string
	lastError time.Time
	// The network's DNS's answers, by name, for dnsTTL
	looked map[string]lookedUp
}

// lookedUp is an answer of the network's DNS.
type lookedUp struct {
	addr netip.Addr
	at   time.Time
}

// dnsTTL is how long an answer is used: the network's DNS gives 30 s.
const dnsTTL = 30 * time.Second

// add makes a new temporary device: its key here, the rest from the
// server, and its tunnel.
func (s *connectSession) add(ctx context.Context) error {
	private, public, err := wgnet.GenerateKey()
	if err != nil {
		return err
	}
	suffix := make([]byte, 3)
	rand.Read(suffix)
	name := "connect-" + hex.EncodeToString(suffix)
	var res struct {
		Device device             `json:"device"`
		Config wgnet.DeviceConfig `json:"config"`
	}
	body := map[string]any{"name": name, "public_key": public, "temporary": true}
	if code, err := deviceCall(ctx, "POST", "/network/devices", body, &res); err != nil {
		if code == 0 {
			return err
		}
		return fmt.Errorf("adding a temporary device: %w", err)
	}
	t, err := connect.Start(ctx, res.Config, private, nil, func(format string, args ...any) {
		s.report(fmt.Errorf("WireGuard: "+format, args...))
	})
	if err != nil {
		deviceCall(context.Background(), "DELETE", "/network/devices/"+strconv.FormatInt(res.Device.ID, 10), nil, nil)
		return err
	}
	s.mu.Lock()
	old := s.tunnel
	s.id, s.name, s.tunnel = res.Device.ID, name, t
	s.mu.Unlock()
	if old != nil {
		old.Close()
	}
	fmt.Fprintf(s.out, "On the network as %s (%s), through %s.\n", name, t.Address(), t.Endpoint())
	return nil
}

func (s *connectSession) dial(ctx context.Context, network string, to netip.AddrPort) (net.Conn, error) {
	s.mu.Lock()
	t := s.tunnel
	s.mu.Unlock()
	return t.Dial(ctx, network, to)
}

// dialByName dials f's service by its .internal name, looked up with
// the network's DNS for each new connection, so a service that comes back
// at another address is followed. The address the API listed is the
// fallback: with no DNS (or no answer) it's dialed as it is.
func (s *connectSession) dialByName(f *connect.Forward) connect.Dialer {
	host := f.Name[:strings.LastIndex(f.Name, ":")]
	return func(ctx context.Context, network string, to netip.AddrPort) (net.Conn, error) {
		if addr, ok := s.lookup(ctx, host); ok {
			to = netip.AddrPortFrom(addr, to.Port())
		}
		return s.dial(ctx, network, to)
	}
}

func (s *connectSession) lookup(ctx context.Context, host string) (netip.Addr, bool) {
	s.mu.Lock()
	t, hit := s.tunnel, s.looked[host]
	s.mu.Unlock()
	if hit.addr.IsValid() && time.Since(hit.at) < dnsTTL {
		return hit.addr, true
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	addr, err := t.Lookup(ctx, host)
	if err != nil {
		if !errors.Is(err, connect.ErrNoDNS) {
			s.report(fmt.Errorf("looking up %s with the network's DNS: %w; using its listed address", host, err))
		}
		return netip.Addr{}, false
	}
	s.mu.Lock()
	if s.looked == nil {
		s.looked = map[string]lookedUp{}
	}
	s.looked[host] = lookedUp{addr, time.Now()}
	s.mu.Unlock()
	return addr, true
}

// report says what went wrong, at most once a second.
func (s *connectSession) report(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if time.Since(s.lastError) < time.Second {
		return
	}
	s.lastError = time.Now()
	fmt.Fprintln(s.out, "  "+err.Error())
}

// say reports a state the first time it's reached; "" clears it.
func (s *connectSession) say(state, msg string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if state == s.failing {
		return
	}
	s.failing = state
	if msg != "" {
		fmt.Fprintln(s.out, msg)
	}
}

// waitHandshake waits for the gateway to know the device (it adds the
// peer within seconds), saying so.
func (s *connectSession) waitHandshake(ctx context.Context) {
	start := time.Now()
	said := false
	for ctx.Err() == nil {
		s.mu.Lock()
		t := s.tunnel
		s.mu.Unlock()
		if !t.LastHandshake().IsZero() {
			fmt.Fprintf(s.out, "Connected in %.1fs.\n", time.Since(start).Seconds())
			return
		}
		if !said && time.Since(start) > 3*time.Second {
			fmt.Fprintln(s.out, "Waiting for the gateway to answer...")
			said = true
		}
		select {
		case <-ctx.Done():
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// run keeps the device: renews its lease, makes a new one when the server
// lost it, and looks the gateway up again when it stops answering. It
// returns when ctx is done.
func (s *connectSession) run(ctx context.Context) {
	lease := time.NewTicker(leaseEvery)
	defer lease.Stop()
	check := time.NewTicker(10 * time.Second)
	defer check.Stop()
	stale := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-lease.C:
			s.renew(ctx)
		case <-check.C:
			s.mu.Lock()
			t := s.tunnel
			s.mu.Unlock()
			if t.Stale(staleAfter) {
				if !stale {
					fmt.Fprintln(s.out, "The gateway stopped answering: reconnecting...")
				}
				stale = true
				if moved, err := t.Reresolve(ctx, nil); err != nil {
					s.report(err)
				} else if moved {
					fmt.Fprintf(s.out, "The gateway moved to %s.\n", t.Endpoint())
				}
			} else if stale {
				stale = false
				fmt.Fprintln(s.out, "Connected again.")
			}
		}
	}
}

func (s *connectSession) renew(ctx context.Context) {
	s.mu.Lock()
	id, name := s.id, s.name
	s.mu.Unlock()
	rctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	code, err := deviceCall(rctx, "POST", "/network/devices/"+strconv.FormatInt(id, 10)+"/renew", nil, nil)
	cancel()
	switch {
	case ctx.Err() != nil:
	case err == nil:
		s.say("", "Docktrine answers again.")
	case code == http.StatusNotFound:
		// Its lease ran out (the machine slept) or someone removed it
		s.say("gone", fmt.Sprintf("Docktrine no longer has %s (it went to sleep, or was removed): adding a new device...", name))
		if err := s.add(ctx); err != nil {
			s.report(fmt.Errorf("adding a new device: %w; trying again in %s", err, leaseEvery))
			return
		}
		s.say("", "")
		s.waitHandshake(ctx)
	default:
		s.say("unreachable", fmt.Sprintf("Can't renew %s (%v): trying again every %s; it lasts 2 minutes after the last renewal.", name, err, leaseEvery))
	}
}

// remove takes the device off the network; a second Ctrl-C leaves it to
// its lease.
func (s *connectSession) remove() {
	s.mu.Lock()
	id, name, t := s.id, s.name, s.tunnel
	s.mu.Unlock()
	if t != nil {
		t.Close()
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	code, err := deviceCall(ctx, "DELETE", "/network/devices/"+strconv.FormatInt(id, 10), nil, nil)
	if err != nil && code != http.StatusNotFound {
		fmt.Fprintf(s.out, "Couldn't remove %s (%v): Docktrine removes it within 2 minutes.\n", name, err)
		return
	}
	fmt.Fprintf(s.out, "Removed %s.\n", name)
}

// deviceCall is apiJSON with a context and the status: a lease must not
// hang, and its 404 means the device is gone.
func deviceCall(ctx context.Context, method, path string, in, out any) (int, error) {
	var body io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return 0, err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, apiURL+path, body)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-API-Key", apiKey)
	req.Header.Set("User-Agent", userAgent())
	resp, err := apiClient.Do(req)
	if err != nil {
		return 0, unreachableError(baseURL, err)
	}
	defer resp.Body.Close()
	if err := handleError(resp); err != nil {
		return resp.StatusCode, err
	}
	if out != nil {
		return resp.StatusCode, json.NewDecoder(resp.Body).Decode(out)
	}
	return resp.StatusCode, nil
}
