package deploy

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/Zeptile/docktrine/internal/wgnet"
)

// The scheduler: which nodes an environment's replicas run on. Pinned
// nodes first, then the replicas it already has (a redeploy moves
// nothing), then the least loaded candidates. Intermittent nodes get extra
// replicas on top. Deploys use it, and the keeper (keeper.go) to find what
// a lost node left to do. Design: "Scheduling" and "Losing a node".

// Placed is one replica as the scheduler places it.
type Placed struct {
	Ordinal int    `json:"ordinal"`
	Server  string `json:"server"`
	Pinned  bool   `json:"pinned"`
	// On an intermittent node, on top of the count
	Extra bool `json:"extra,omitempty"`
	// Not running there yet
	New bool `json:"new"`
}

// Schedule is where an environment's replicas go.
type Schedule struct {
	// Every replica it will have, by ordinal
	Replicas []Placed `json:"replicas"`
	// Replicas it has now that stop (scaling down, or a pin that moved)
	Remove []Placed `json:"remove"`
	// Replicas on nodes that are lost or asleep whose place is taken, or
	// that it no longer wants: their containers go when the node is back
	Lost []Placed `json:"lost,omitempty"`
	// Replicas on nodes that are lost or asleep with nothing in their
	// place: they're brought up to date when the node is back
	Waiting []Placed `json:"waiting,omitempty"`
	// How many replicas no node can take now
	Short int `json:"short,omitempty"`
	// Nodes the scheduler could have added, and why the others couldn't
	Candidates []string          `json:"candidates"`
	Skipped    map[string]string `json:"skipped,omitempty"`
	// Every node whoever deploys may use, whatever its state now
	allowed []string
}

// Servers are the nodes of the schedule, by ordinal.
func (s *Schedule) Servers() []string {
	out := []string{}
	for _, p := range s.Replicas {
		out = append(out, p.Server)
	}
	return out
}

// Describe is the schedule for a log line or a dry run.
func (s *Schedule) Describe() string {
	var parts []string
	for _, p := range s.Replicas {
		w := fmt.Sprintf("%d on %s", p.Ordinal, p.Server)
		if p.Pinned {
			w += " (pinned)"
		}
		if p.Extra {
			w += " (extra)"
		}
		if p.New {
			w += " (new)"
		}
		parts = append(parts, w)
	}
	out := "replicas " + strings.Join(parts, ", ")
	for _, l := range []struct {
		what string
		list []Placed
	}{{"stopping", s.Remove}, {"replaced, their node is away:", s.Lost}, {"waiting for their node:", s.Waiting}} {
		var names []string
		for _, p := range l.list {
			names = append(names, fmt.Sprintf("%d on %s", p.Ordinal, p.Server))
		}
		if len(names) > 0 {
			out += "; " + l.what + " " + strings.Join(names, ", ")
		}
	}
	if s.Short > 0 {
		out += fmt.Sprintf("; %d short", s.Short)
	}
	return out
}

// pins are the nodes a spec pins replicas to.
func pins(spec *manifest.Spec) []string {
	if len(spec.Nodes) > 0 {
		return spec.Nodes
	}
	if spec.Node != "" {
		return []string{spec.Node}
	}
	return nil
}

// replicated says whether a deploy goes through the replicas' path: the
// spec asks for more than one (or extra ones), or the environment has more
// than one now (scaling back to one), lost ones included.
func replicated(spec *manifest.Spec, existing []database.Replica) bool {
	n := 0
	for _, r := range existing {
		if r.State != database.ReplicaStopped {
			n++
		}
	}
	return spec.ReplicaKeys().Replicated() || n > 1
}

// live are the replicas that run, or are meant to: a failed one too,
// whose node the next deploy tries again.
func live(rs []database.Replica) []database.Replica {
	out := []database.Replica{}
	for _, r := range rs {
		switch r.State {
		case database.ReplicaStopped, database.ReplicaLost:
			continue
		}
		out = append(out, r)
	}
	return out
}

// placing is who schedules, and what they know about the nodes.
type placing struct {
	// Which nodes whoever deploys may use (nil: any)
	allowed func(string) bool
	// The keeper: it never fails, and only moves what a node took down
	keeper bool
	// The replica's place is open: its node is lost
	gone func(database.Replica) bool
	// Why a node can't take a replica now, or "" (nil: no reason)
	ready func(string) string
	// The node a replacement failed on last: tried after the others
	avoid string
}

// schedule places spec's replicas for a deploy. allowed says which nodes
// whoever deploys may use (nil: any). It changes nothing.
func (d *Deployer) schedule(spec *manifest.Spec, existing []database.Replica, allowed func(string) bool) (*Schedule, error) {
	return d.place(spec, existing, placing{allowed: allowed,
		gone: func(r database.Replica) bool { return r.LostAt != nil }})
}

func (d *Deployer) place(spec *manifest.Spec, existing []database.Replica, by placing) (*Schedule, error) {
	keys := spec.ReplicaKeys()
	wanted := keys.Wanted()
	servers, err := d.db.GetServers()
	if err != nil {
		return nil, err
	}
	members, err := d.db.ListNetworkMembers()
	if err != nil {
		return nil, err
	}
	load, err := d.db.ReplicaLoad()
	if err != nil {
		return nil, err
	}
	byName := map[string]*database.Server{}
	for i := range servers {
		byName[servers[i].Name] = &servers[i]
	}
	member := map[int64]*wgnet.Member{}
	for i := range members {
		if members[i].ServerID != nil {
			member[*members[i].ServerID] = &members[i]
		}
	}
	inGVisor := wantsSandbox(spec)
	// Why a node can't take a replica, or ""
	usable := func(s *database.Server) string {
		if by.allowed != nil && !by.allowed(s.Name) {
			return "you can't deploy there"
		}
		if len(spec.Hostnames) > 0 && (s.IngressHost == "" || s.IngressPort == 0) {
			return "no ingress_host/ingress_port"
		}
		// The gateway's own machine: the load balancer reaches it locally
		if !isLocalNode(s) {
			m := member[s.ID]
			switch {
			case m == nil && !keys.Replicated() && slices.Contains(pins(spec), s.Name):
				// Back to one replica on the node it names (a rollback to
				// before it had several, say): one needs no network
			case m == nil:
				return "not on the network"
			case m.Status != wgnet.StatusUp:
				return "network status " + m.Status
			}
		}
		if by.ready != nil {
			if why := by.ready(s.Name); why != "" {
				return why
			}
		}
		if inGVisor {
			return d.noSandbox(s)
		}
		return ""
	}
	// Intermittent nodes only take extra replicas
	intermittent := func(s *database.Server) bool {
		m := member[s.ID]
		return m != nil && m.Intermittent && !isLocalNode(s)
	}
	offNetwork := func(s *database.Server) bool {
		return keys.Replicated() && !isLocalNode(s) && member[s.ID] == nil
	}
	var labels map[string]string
	if spec.Placement != nil {
		labels = spec.Placement.Labels
	}
	unlabelled := func(s *database.Server) string {
		names := make([]string, 0, len(labels))
		for k := range labels {
			names = append(names, k)
		}
		sort.Strings(names)
		for _, k := range names {
			if s.Labels[k] != labels[k] {
				return fmt.Sprintf("no label %s=%s", k, labels[k])
			}
		}
		return ""
	}

	s := &Schedule{Replicas: []Placed{}, Remove: []Placed{}, Candidates: []string{}, Skipped: map[string]string{}}
	for i := range servers {
		if by.allowed == nil || by.allowed(servers[i].Name) {
			s.allowed = append(s.allowed, servers[i].Name)
		}
	}
	used := map[string]bool{}
	ordinals := map[int]bool{}
	current := map[string]database.Replica{}
	for _, r := range live(existing) {
		current[r.Server] = r
	}
	// Ordinals are unique among an environment's rows, so a new replica
	// doesn't take one that's about to stop, or that was lost: except on
	// the same node, where it takes that row over
	replaced := map[string]int{}
	for _, r := range existing {
		if r.State != database.ReplicaStopped {
			ordinals[r.Ordinal] = true
		}
		if r.State == database.ReplicaLost {
			replaced[r.Server] = r.Ordinal
		}
	}
	nextOrdinal := func() int {
		for n := 1; ; n++ {
			if !ordinals[n] {
				return n
			}
		}
	}
	place := func(server string, pinned, extra bool) {
		used[server] = true
		p := Placed{Server: server, Pinned: pinned, Extra: extra, New: true}
		if r, ok := current[server]; ok {
			p.Ordinal, p.New = r.Ordinal, false
		}
		s.Replicas = append(s.Replicas, p)
	}
	placedAs := func(r database.Replica) Placed {
		return Placed{Ordinal: r.Ordinal, Server: r.Server, Pinned: r.Pinned, Extra: r.Extra}
	}
	// Replicas whose place is open, and ones whose node may still be back
	// within the grace period, which keep theirs
	var open []database.Replica
	held := 0
	hold := func(r database.Replica) {
		used[r.Server] = true
		held++
		s.Waiting = append(s.Waiting, placedAs(r))
	}

	// A replica that runs stays through a node's hiccup (a stale
	// handshake, say): replacing it is for lost nodes only, and a deploy
	// that can't reach the node fails before anything changes. But it's
	// deployed or stopped here too, so it takes the same permission.
	if !by.keeper {
		for _, r := range live(existing) {
			if by.allowed != nil && byName[r.Server] != nil && !by.allowed(r.Server) {
				return nil, fmt.Errorf("replica %d runs on %s, where you can't deploy", r.Ordinal, r.Server)
			}
		}
	}

	// Pinned nodes, checked as the scheduler's own (but not by labels). A
	// pin whose node is lost gets a substitute until it's back.
	for _, name := range pins(spec) {
		srv := byName[name]
		if srv == nil {
			if resolved, err := d.db.ResolveServer(name); err == nil {
				srv = byName[resolved.Name]
			}
		}
		if srv == nil {
			if by.keeper {
				continue
			}
			return nil, fmt.Errorf("nodes: %s isn't a node here", name)
		}
		r, runs := current[srv.Name]
		if keys.Replicated() && intermittent(srv) && !(by.keeper && runs) {
			if by.keeper {
				continue
			}
			return nil, fmt.Errorf("nodes: %s is intermittent, so it can't hold one of the %d replicas: leave it out, and set placement.intermittent: extra to give it one on top", srv.Name, wanted)
		}
		if runs && keys.Replicated() && by.gone(r) && (by.keeper || usable(srv) != "") {
			open = append(open, r)
			continue
		}
		if runs && r.LostAt != nil && !by.gone(r) {
			hold(r)
			continue
		}
		if !runs || offNetwork(srv) || by.gone(r) {
			if why := usable(srv); why != "" {
				if _, was := replaced[srv.Name]; was && keys.Replicated() || by.keeper {
					continue
				}
				return nil, fmt.Errorf("nodes: %s can't take a replica: %s", srv.Name, why)
			}
		}
		place(srv.Name, true, false)
	}
	// Replicas it has stay where they are, lowest ordinals first
	kept := live(existing)
	sort.Slice(kept, func(i, j int) bool { return kept[i].Ordinal < kept[j].Ordinal })
	for _, r := range kept {
		if used[r.Server] || slices.ContainsFunc(open, func(o database.Replica) bool { return o.Server == r.Server }) {
			continue
		}
		srv := byName[r.Server]
		if srv != nil && intermittent(srv) && (r.Extra || !by.keeper && keys.Replicated()) {
			// Below, as an extra one
			continue
		}
		if srv == nil || by.gone(r) {
			open = append(open, r)
			continue
		}
		if len(s.Replicas)+held >= wanted {
			continue
		}
		if r.LostAt != nil {
			hold(r)
			continue
		}
		if offNetwork(srv) && !by.keeper {
			return nil, fmt.Errorf("replica %d runs on %s, which isn't on the network, so the gateway can't check it or reach it privately: move it over with `docktrine network join %s`", r.Ordinal, r.Server, r.Server)
		}
		place(r.Server, false, false)
	}
	// Then the least loaded candidates
	var candidates []*database.Server
	for i := range servers {
		srv := &servers[i]
		if used[srv.Name] {
			continue
		}
		why := usable(srv)
		if why == "" && intermittent(srv) {
			why = "intermittent (extra capacity only)"
		}
		if why == "" {
			why = unlabelled(srv)
		}
		if why != "" {
			s.Skipped[srv.Name] = why
			continue
		}
		candidates = append(candidates, srv)
		s.Candidates = append(s.Candidates, srv.Name)
	}
	sort.Slice(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if (a.Name == by.avoid) != (b.Name == by.avoid) {
			return b.Name == by.avoid
		}
		if load[a.Name] != load[b.Name] {
			return load[a.Name] < load[b.Name]
		}
		return a.Name < b.Name
	})
	for _, srv := range candidates {
		if len(s.Replicas)+held >= wanted {
			break
		}
		place(srv.Name, false, false)
	}

	open = slices.DeleteFunc(open, func(r database.Replica) bool { return used[r.Server] })
	if s.Short = wanted - len(s.Replicas) - held; s.Short > 0 && !by.keeper {
		// Short of a lost node's replica, a deploy goes on without it
		away := len(open)
		for server := range replaced {
			if !used[server] {
				away++
			}
		}
		if len(s.Replicas) == 0 || s.Short > away {
			return nil, fmt.Errorf("replicas: %d wanted but only %d nodes can take one%s", wanted, len(s.Replicas), s.describeSkipped())
		}
	}
	// A redeploy moves nothing, so it says so rather than fail halfway
	if inGVisor && !by.keeper {
		for _, p := range s.Replicas {
			if p.New || byName[p.Server] == nil {
				continue
			}
			if why := d.noSandbox(byName[p.Server]); why != "" {
				return nil, fmt.Errorf("replica %d runs on %s, which can't run it in gVisor: %s. Or name other nodes in nodes:", p.Ordinal, p.Server, why)
			}
		}
	}
	// With nothing in its place, a lost replica comes back with its node:
	// pinned ones first
	sort.SliceStable(open, func(i, j int) bool { return open[i].Pinned && !open[j].Pinned })
	for i, r := range open {
		used[r.Server] = true
		if i < s.Short && byName[r.Server] != nil {
			s.Waiting = append(s.Waiting, placedAs(r))
		} else {
			s.Lost = append(s.Lost, placedAs(r))
		}
	}

	// One more on every intermittent node that's awake
	if keys.Extra() {
		sort.Slice(servers, func(i, j int) bool { return servers[i].Name < servers[j].Name })
		for i := range servers {
			srv := &servers[i]
			if used[srv.Name] || !intermittent(srv) {
				continue
			}
			if why := unlabelled(srv); why != "" {
				s.Skipped[srv.Name] = why
				continue
			}
			r, runs := current[srv.Name]
			if why := usable(srv); why == "" {
				delete(s.Skipped, srv.Name)
				place(srv.Name, false, true)
			} else {
				s.Skipped[srv.Name] = why
				if runs {
					used[srv.Name] = true
					p := placedAs(r)
					p.Extra = true
					s.Waiting = append(s.Waiting, p)
				}
			}
		}
	}

	for i := range s.Replicas {
		p := &s.Replicas[i]
		if !p.New {
			continue
		}
		if n, ok := replaced[p.Server]; ok {
			p.Ordinal = n
			continue
		}
		p.Ordinal = nextOrdinal()
		ordinals[p.Ordinal] = true
	}
	sort.Slice(s.Replicas, func(i, j int) bool { return s.Replicas[i].Ordinal < s.Replicas[j].Ordinal })
	for _, r := range kept {
		if used[r.Server] {
			continue
		}
		if srv := byName[r.Server]; srv == nil || r.LostAt != nil || r.NodeStatus == wgnet.StatusAsleep {
			s.Lost = append(s.Lost, placedAs(r))
		} else {
			s.Remove = append(s.Remove, placedAs(r))
		}
	}
	sort.Slice(s.Remove, func(i, j int) bool { return s.Remove[i].Ordinal > s.Remove[j].Ordinal })
	return s, nil
}

func (s *Schedule) describeSkipped() string {
	if len(s.Skipped) == 0 {
		return ""
	}
	names := make([]string, 0, len(s.Skipped))
	for n := range s.Skipped {
		names = append(names, n)
	}
	sort.Strings(names)
	var parts []string
	for _, n := range names {
		parts = append(parts, n+": "+s.Skipped[n])
	}
	return " (" + strings.Join(parts, "; ") + ")"
}
