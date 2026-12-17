package deploy

import (
	"net"
	"slices"
	"strconv"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
)

// States of a route's backend (BackendState.State).
const (
	BackendHealthy   = "healthy"
	BackendUnhealthy = "unhealthy"
	// Takes no new requests; the ones in flight finish
	BackendDraining = "draining"
	// The gateway can't be asked, or hasn't checked it or loaded it yet
	BackendUnknown = "unknown"
	// Nothing checks it: it gets its share whether it works or not
	BackendNotChecked = "not_checked"
)

// BackendReplica is the replica behind a backend of an app's route.
type BackendReplica struct {
	Ordinal int `json:"ordinal"`
	// What Docktrine means it to be doing: running, draining, lost, ...
	State string `json:"state"`
	// On an intermittent node, on top of the count
	Extra bool `json:"extra,omitempty"`
	// Its node on the WireGuard network: up, stale, down or asleep
	NodeStatus string `json:"node_status,omitempty"`
	Lost       bool   `json:"lost,omitempty"`
}

// BackendState is one of a route's backends as it is now.
type BackendState struct {
	// Empty for a replica that isn't in the gateway's list: it's starting,
	// stopped or lost
	Address string `json:"address,omitempty"`
	Weight  int    `json:"weight,omitempty"`
	// Only used when every main backend is down
	Backup bool   `json:"backup,omitempty"`
	State  string `json:"state"`
	// Why it's unhealthy or unknown, when that's known
	Error string `json:"error,omitempty"`
	// Whether new requests or connections go to it; null when unknown
	TakesTraffic *bool `json:"takes_traffic"`
	// Requests in flight (connections open, for tcp and udp) to its
	// address, from every route that has it; null when unknown
	InFlight *int `json:"in_flight"`
	// What it answered over the window; null when not measured
	Requests *uint64 `json:"requests"`
	Err5xx   *uint64 `json:"errors_5xx"`
	// The node it's on, when it's one of Docktrine's
	Node    string          `json:"node,omitempty"`
	Replica *BackendReplica `json:"replica,omitempty"`
}

// RouteTraffic is a route's traffic over the window. What isn't measured
// is null, never 0.
type RouteTraffic struct {
	Measured bool `json:"measured"`
	// Why it isn't
	Why string `json:"why,omitempty"`
	// The seconds it covers: 300, less just after a start
	Seconds  int     `json:"seconds"`
	Requests *uint64 `json:"requests"`
	Err4xx   *uint64 `json:"errors_4xx"`
	Err5xx   *uint64 `json:"errors_5xx"`
	// Time to the response's first byte, in milliseconds; also null with
	// no requests
	P50 *float64 `json:"p50_ms"`
	P95 *float64 `json:"p95_ms"`
	// tcp: connections; udp: sessions
	Connections *uint64 `json:"connections"`
}

// RouteState is an enabled route as it is now.
type RouteState struct {
	ID       int64          `json:"id"`
	Name     string         `json:"name"`
	Kind     string         `json:"kind"`
	Backends []BackendState `json:"backends"`
	Traffic  RouteTraffic   `json:"traffic"`
	// Whether its backups take the traffic, every main backend being down;
	// null when unknown, false without backups
	OnBackups *bool `json:"on_backups"`
	// Why the route runs without its backup backends, when it does
	BackupsUnused string `json:"backups_unused,omitempty"`
}

// RouteStates are the enabled routes' backends and traffic, from the
// gateway's last reading.
func (d *Deployer) RouteStates(live lb.LiveState) ([]RouteState, error) {
	routes, err := d.db.ListLBRoutes()
	if err != nil {
		return nil, err
	}
	shared := lb.SharedL4(routes)
	if routes, err = d.PrepareRoutes(routes); err != nil {
		return nil, err
	}
	where, err := d.newBackendPlaces()
	if err != nil {
		return nil, err
	}
	out := []RouteState{}
	for i := range routes {
		r := &routes[i]
		if !r.Enabled {
			continue
		}
		st := RouteState{ID: r.ID, Name: r.Name, Kind: r.Kind, Backends: backendStates(r, live, shared[r.ID]),
			Traffic: routeTraffic(r, live, shared[r.ID])}
		st.OnBackups = onBackups(st.Backends)
		if live.NoBackups && r.HasBackups() {
			st.BackupsUnused = BackupsUnused
		}
		where.place(r, &st)
		out = append(out, st)
	}
	return out, nil
}

// backendStates judges each backend by what checks it, if anything does.
// shared is a tcp or udp route whose connections can't be told apart.
func backendStates(r *lb.Route, live lb.LiveState, shared bool) []BackendState {
	out := []BackendState{}
	id := strconv.FormatInt(r.ID, 10)
	gw := live.State
	// loaded: the gateway has the backend
	loaded := make([]bool, len(r.Backends))
	for i, b := range r.Backends {
		s := BackendState{Address: b.Address, Weight: max(b.Weight, 1), Backup: b.Backup, State: BackendUnknown}
		switch {
		case b.Backup && live.NoBackups:
			// Left out of the config
			no := false
			s.Error, s.TakesTraffic = BackupsUnused, &no
		case gw == nil:
			if live.Err != nil {
				s.Error = live.Err.Error()
			}
		case r.Kind == lb.KindHTTP && r.Dynamic:
			list := gw.Upstreams[id].Backends
			j := slices.IndexFunc(list, func(u lb.UpstreamBackendStatus) bool { return u.Address == b.Address })
			if j < 0 {
				break
			}
			u := list[j]
			loaded[i], s.InFlight = true, &u.InFlight
			switch {
			case u.Draining:
				s.State = BackendDraining
			case u.CheckedAt == nil:
			case u.Healthy:
				s.State = BackendHealthy
			default:
				s.State, s.Error = BackendUnhealthy, u.Error
			}
		case r.Kind == lb.KindHTTP:
			list := gw.Proxies[id]
			j := slices.IndexFunc(list, func(p lb.ProxyBackend) bool { return p.Address == b.Address })
			if j < 0 {
				break
			}
			loaded[i], s.InFlight = true, &list[j].InFlight
			checked := r.Options.Health != nil && r.Options.Health.Path != ""
			switch {
			case !list[j].Healthy:
				s.State = BackendUnhealthy
				if !checked {
					s.Error = "requests to it failed"
				}
			case checked:
				s.State = BackendHealthy
			default:
				// Passive checks only notice failures
				s.State = BackendNotChecked
			}
		default:
			// caddy-l4 only mentions a backend once it's used or checked
			c, seen := gw.L4[lb.L4Dial(r.Kind, b.Address)]
			loaded[i], s.InFlight = true, &c.Active
			checked := r.Kind == lb.KindTCP && r.Options.Health != nil
			switch {
			case !checked:
				s.State = BackendNotChecked
			case !seen || c.Healthy == nil:
				loaded[i] = false
			case *c.Healthy:
				s.State = BackendHealthy
			default:
				s.State = BackendUnhealthy
			}
		}
		out = append(out, s)
	}
	takesTraffic(r, out, loaded)
	if !live.NoBackups && r.HasBackups() {
		tiersTraffic(r, out)
	}
	for i := range out {
		if measured(r, live) && !shared {
			c := live.Routes[r.ID].Backends[out[i].Address]
			out[i].Requests = &c.Requests
			if r.Kind == lb.KindHTTP {
				out[i].Err5xx = &c.Err5xx
			}
		}
	}
	return out
}

// takesTraffic says which backends get new requests, as the gateway picks
// them: the ones that aren't out, and only the first with balance first. A
// dynamic route with none left tries them anyway (pool.candidates in
// lb/docktrine); a static one refuses.
func takesTraffic(r *lb.Route, backends []BackendState, loaded []bool) {
	usable := func(ok func(s string) bool) []int {
		var out []int
		for i := range backends {
			if loaded[i] && ok(backends[i].State) {
				out = append(out, i)
			}
		}
		return out
	}
	in := usable(func(s string) bool { return s != BackendUnhealthy && s != BackendDraining })
	if r.Dynamic {
		if len(in) == 0 {
			in = usable(func(s string) bool { return s != BackendDraining })
		}
		if len(in) == 0 {
			in = usable(func(string) bool { return true })
		}
	}
	if r.Options.Balance == lb.BalanceFirst && r.Options.Sticky == "" && len(in) > 1 {
		in = in[:1]
	}
	for i := range backends {
		if loaded[i] {
			takes := slices.Contains(in, i)
			backends[i].TakesTraffic = &takes
		}
	}
}

// tiersTraffic corrects takesTraffic for a route with backups: they get
// something only when every main backend is out, as TiersPolicy picks them
// (lb/docktrine/tiers.go).
func tiersTraffic(r *lb.Route, backends []BackendState) {
	if r.Kind == lb.KindTCP && r.Options.Health == nil {
		// Only failed connections take a backend out, and caddy-l4 doesn't
		// say which are: it could be either tier
		for i := range backends {
			backends[i].TakesTraffic = nil
		}
		return
	}
	takes, unknown := false, false
	for _, b := range backends {
		if !b.Backup {
			takes = takes || b.TakesTraffic != nil && *b.TakesTraffic
			unknown = unknown || b.TakesTraffic == nil
		}
	}
	for i := range backends {
		b := &backends[i]
		switch {
		case !b.Backup:
		case takes:
			no := false
			b.TakesTraffic = &no
		case unknown:
			b.TakesTraffic = nil
		}
	}
}

// onBackups is whether a backup takes traffic, given each backend's
// TakesTraffic: nil when that isn't known of any backup.
func onBackups(backends []BackendState) *bool {
	on, unknown := false, false
	for _, b := range backends {
		if b.Backup {
			on = on || b.TakesTraffic != nil && *b.TakesTraffic
			unknown = unknown || b.TakesTraffic == nil
		}
	}
	if !on && unknown {
		return nil
	}
	return &on
}

func measured(r *lb.Route, live lb.LiveState) bool {
	if live.State == nil {
		return false
	}
	if r.Kind == lb.KindHTTP {
		_, ok := live.State.Traffic[strconv.FormatInt(r.ID, 10)]
		return ok
	}
	return true
}

func routeTraffic(r *lb.Route, live lb.LiveState, shared bool) RouteTraffic {
	t := live.Routes[r.ID]
	v := RouteTraffic{Seconds: int(live.Window.Seconds())}
	switch {
	case live.State == nil:
		v.Why = "the load balancer can't be asked"
		if live.Err != nil {
			v.Why = live.Err.Error()
		}
	case !measured(r, live):
		v.Why = "the load balancer hasn't loaded this route"
	case shared:
		v.Why = "another tcp or udp route has the same backend, and connections are counted per backend"
	case r.Kind != lb.KindHTTP:
		v.Measured, v.Connections = true, &t.Connections
	default:
		v.Measured = true
		v.Requests, v.Err4xx, v.Err5xx = &t.Requests, &t.Err4xx, &t.Err5xx
		v.P50, v.P95 = t.Latency.Quantile(0.5), t.Latency.Quantile(0.95)
	}
	return v
}

// backendPlaces finds the node, and for an app's route the replica, behind
// an address.
type backendPlaces struct {
	envs map[int64]*database.Environment
	// Nodes by their ingress's address, and by host
	ingress, hosts map[string]string
}

func (d *Deployer) newBackendPlaces() (*backendPlaces, error) {
	envs, err := d.db.ListEnvironments()
	if err != nil {
		return nil, err
	}
	if err := d.db.WithReplicas(envs); err != nil {
		return nil, err
	}
	servers, err := d.db.GetServers()
	if err != nil {
		return nil, err
	}
	members, err := d.db.ListNetworkMembers()
	if err != nil {
		return nil, err
	}
	p := &backendPlaces{envs: map[int64]*database.Environment{}, ingress: map[string]string{}, hosts: map[string]string{}}
	for i := range envs {
		p.envs[envs[i].ID] = &envs[i]
	}
	names := map[int64]string{}
	for i := range servers {
		s := &servers[i]
		names[s.ID] = s.Name
		if s.IngressHost != "" {
			p.ingress[ingressAddress(s)] = s.Name
			p.hosts[s.IngressHost] = s.Name
		}
		if isLocalNode(s) {
			p.hosts["127.0.0.1"] = s.Name
		}
	}
	for _, m := range members {
		if m.ServerID != nil && names[*m.ServerID] != "" {
			p.hosts[m.Address] = names[*m.ServerID]
		}
	}
	return p, nil
}

func (p *backendPlaces) place(r *lb.Route, st *RouteState) {
	var replicas []database.Replica
	if r.EnvironmentID != nil {
		if e := p.envs[*r.EnvironmentID]; e != nil {
			replicas = e.ReplicaList
		}
	}
	found := map[string]bool{}
	for i := range st.Backends {
		b := &st.Backends[i]
		if b.Node = p.ingress[b.Address]; b.Node == "" {
			if host, _, err := net.SplitHostPort(b.Address); err == nil {
				b.Node = p.hosts[host]
			}
		}
		for _, rep := range replicas {
			if rep.Server == b.Node {
				b.Replica, found[rep.Server] = backendReplica(rep), true
			}
		}
	}
	// Replicas with no backend: the gateway sends them nothing
	for _, rep := range replicas {
		if !found[rep.Server] {
			no := false
			st.Backends = append(st.Backends, BackendState{State: BackendUnknown, TakesTraffic: &no,
				Node: rep.Server, Replica: backendReplica(rep)})
		}
	}
}

func backendReplica(r database.Replica) *BackendReplica {
	return &BackendReplica{Ordinal: r.Ordinal, State: r.State, Extra: r.Extra, NodeStatus: r.NodeStatus, Lost: r.LostAt != nil}
}
