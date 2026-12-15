package deploy

import (
	"fmt"
	"sort"
	"strings"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/Zeptile/docktrine/internal/wgnet"
)

// The scheduler: which nodes an environment's replicas run on. Pinned
// nodes first, then the replicas it already has (a redeploy moves
// nothing), then the least loaded candidates. Design: "Scheduling".

// Placed is one replica as the scheduler places it.
type Placed struct {
	Ordinal int    `json:"ordinal"`
	Server  string `json:"server"`
	Pinned  bool   `json:"pinned"`
	// Not running there yet
	New bool `json:"new"`
}

// Schedule is where an environment's replicas go.
type Schedule struct {
	// Every replica it will have, by ordinal
	Replicas []Placed `json:"replicas"`
	// Replicas it has now that stop (scaling down, or a pin that moved)
	Remove []Placed `json:"remove"`
	// Nodes the scheduler could have added, and why the others couldn't
	Candidates []string          `json:"candidates"`
	Skipped    map[string]string `json:"skipped,omitempty"`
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
		if p.New {
			w += " (new)"
		}
		parts = append(parts, w)
	}
	out := "replicas " + strings.Join(parts, ", ")
	if len(s.Remove) > 0 {
		var gone []string
		for _, p := range s.Remove {
			gone = append(gone, fmt.Sprintf("%d on %s", p.Ordinal, p.Server))
		}
		out += "; stopping " + strings.Join(gone, ", ")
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
// spec asks for more than one, or the environment runs more than one now
// (scaling back to one).
func replicated(spec *manifest.Spec, existing []database.Replica) bool {
	return spec.ReplicaKeys().Wanted() > 1 || len(live(existing)) > 1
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

// schedule places spec's replicas. allowed says which nodes whoever
// deploys may use (nil: any). It changes nothing.
func (d *Deployer) schedule(spec *manifest.Spec, existing []database.Replica, allowed func(string) bool) (*Schedule, error) {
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
	// Why a node can't take a replica, or ""
	usable := func(s *database.Server) string {
		if allowed != nil && !allowed(s.Name) {
			return "you can't deploy there"
		}
		if len(spec.Hostnames) > 0 && (s.IngressHost == "" || s.IngressPort == 0) {
			return "no ingress_host/ingress_port"
		}
		// The gateway's own machine: the load balancer reaches it locally
		if isLocalNode(s) {
			return ""
		}
		m := member[s.ID]
		if m == nil {
			return "not on the network"
		}
		if m.Status != wgnet.StatusUp {
			return "network status " + m.Status
		}
		return ""
	}

	s := &Schedule{Replicas: []Placed{}, Remove: []Placed{}, Candidates: []string{}}
	used := map[string]bool{}
	ordinals := map[int]bool{}
	current := map[string]database.Replica{}
	for _, r := range live(existing) {
		current[r.Server] = r
	}
	// Ordinals are unique among an environment's rows, so a new replica
	// doesn't take one that's about to stop, or that was lost
	for _, r := range existing {
		if r.State != database.ReplicaStopped {
			ordinals[r.Ordinal] = true
		}
	}
	nextOrdinal := func() int {
		for n := 1; ; n++ {
			if !ordinals[n] {
				return n
			}
		}
	}
	place := func(server string, pinned bool) {
		used[server] = true
		if r, ok := current[server]; ok {
			s.Replicas = append(s.Replicas, Placed{Ordinal: r.Ordinal, Server: server, Pinned: pinned})
			ordinals[r.Ordinal] = true
			return
		}
		s.Replicas = append(s.Replicas, Placed{Server: server, Pinned: pinned, New: true})
	}

	// A replica that runs stays through a node's hiccup (a stale
	// handshake, say): replacing it is for lost nodes only, and a deploy
	// that can't reach the node fails before anything changes. But it's
	// deployed or stopped here too, so it takes the same permission.
	for _, r := range live(existing) {
		if allowed != nil && !allowed(r.Server) {
			return nil, fmt.Errorf("replica %d runs on %s, where you can't deploy", r.Ordinal, r.Server)
		}
	}

	// Pinned nodes, checked as the scheduler's own (but not by labels)
	for _, name := range pins(spec) {
		srv := byName[name]
		if srv == nil {
			if resolved, err := d.db.ResolveServer(name); err == nil {
				srv = byName[resolved.Name]
			}
		}
		if srv == nil {
			return nil, fmt.Errorf("nodes: %s isn't a node here", name)
		}
		if _, runs := current[srv.Name]; !runs || wanted > 1 && !isLocalNode(srv) && member[srv.ID] == nil {
			if why := usable(srv); why != "" {
				return nil, fmt.Errorf("nodes: %s can't take a replica: %s", srv.Name, why)
			}
		}
		place(srv.Name, true)
	}
	// Replicas it has stay where they are, lowest ordinals first
	kept := live(existing)
	sort.Slice(kept, func(i, j int) bool { return kept[i].Ordinal < kept[j].Ordinal })
	for _, r := range kept {
		if len(s.Replicas) >= wanted || used[r.Server] {
			continue
		}
		srv := byName[r.Server]
		if srv == nil {
			continue
		}
		if wanted > 1 && !isLocalNode(srv) && member[srv.ID] == nil {
			return nil, fmt.Errorf("replica %d runs on %s, which isn't on the network, so the gateway can't check it or reach it privately: move it over with `docktrine network join %s`", r.Ordinal, r.Server, r.Server)
		}
		place(r.Server, false)
	}
	// Then the least loaded candidates
	var labels map[string]string
	if spec.Placement != nil {
		labels = spec.Placement.Labels
	}
	s.Skipped = map[string]string{}
	var candidates []*database.Server
	for i := range servers {
		srv := &servers[i]
		if used[srv.Name] {
			continue
		}
		why := usable(srv)
		if why == "" {
			if m := member[srv.ID]; m != nil && m.Intermittent {
				// placement.intermittent: extra comes with lost replicas
				why = "intermittent (extra capacity only)"
			}
		}
		if why == "" {
			for k, v := range labels {
				if srv.Labels[k] != v {
					why = fmt.Sprintf("no label %s=%s", k, v)
					break
				}
			}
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
		if load[a.Name] != load[b.Name] {
			return load[a.Name] < load[b.Name]
		}
		return a.Name < b.Name
	})
	for _, srv := range candidates {
		if len(s.Replicas) >= wanted {
			break
		}
		place(srv.Name, false)
	}
	if len(s.Replicas) < wanted {
		return nil, fmt.Errorf("replicas: %d wanted but only %d nodes can take one%s", wanted, len(s.Replicas), s.describeSkipped())
	}
	for i := range s.Replicas {
		if s.Replicas[i].New {
			s.Replicas[i].Ordinal = nextOrdinal()
			ordinals[s.Replicas[i].Ordinal] = true
		}
	}
	sort.Slice(s.Replicas, func(i, j int) bool { return s.Replicas[i].Ordinal < s.Replicas[j].Ordinal })
	for _, r := range kept {
		if !used[r.Server] {
			s.Remove = append(s.Remove, Placed{Ordinal: r.Ordinal, Server: r.Server, Pinned: r.Pinned})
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
