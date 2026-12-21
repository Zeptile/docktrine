package hub

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/Zeptile/docktrine/internal/wgnet"
)

// hasRule says whether the config's chain has a rule with all of parts.
func hasRule(c *wgnet.Config, chain string, parts ...string) bool {
	for _, ch := range c.Firewall {
		if ch.Name != chain {
			continue
		}
		for _, r := range ch.Rules {
			line := strings.Join(r, " ")
			if !slices.ContainsFunc(parts, func(p string) bool { return !strings.Contains(line, p) }) {
				return true
			}
		}
	}
	return false
}

// A service's rules are on the gateway while its route exists or Caddy
// still listens on its port; its port is never opened in the firewall. Its
// replica's node port is the node's Published, not a route's.
func TestGatewayServices(t *testing.T) {
	m, db, agent := setup(t)
	ctx := context.Background()
	if _, err := m.Enable(ctx, wgnet.Network{Endpoint: "wg.example.com"}); err != nil {
		t.Fatal(err)
	}
	env, err := db.UpsertEnvironment(&manifest.Spec{App: "db", Environment: "prod", Node: "n1", Image: "postgres"})
	if err != nil {
		t.Fatal(err)
	}
	svc := lb.GeneratedServiceRoute("db", "prod", env.ID, lb.KindTCP, 5432, "10.88.255.254:5432", 20000, "10.88.0.17:40000")
	svc.Backends = append(svc.Backends, lb.Backend{Address: "127.0.0.1:40001"})
	public := lb.GeneratedL4Route("db", "prod", env.ID, lb.KindTCP, 5432, "10.88.0.17:40002", "", nil, lb.Options{})
	if _, err := db.ReplaceLBEnvironmentRoutes(env.ID, []lb.Route{svc, public}); err != nil {
		t.Fatal(err)
	}
	tcp5432 := wgnet.Port{Protocol: "tcp", Port: 5432}
	svcPort := wgnet.Port{Protocol: "tcp", Port: 20000}

	served := func() bool {
		return hasRule(agent.applied, wgnet.ChainServiceNAT, "-d 10.88.255.254/32", "--dport 5432", "REDIRECT --to-ports 20000")
	}
	if _, err := m.SetPorts(ctx, []wgnet.Port{tcp5432}, []wgnet.Port{svcPort}); err != nil {
		t.Fatal(err)
	}
	if !served() || !hasRule(agent.applied, wgnet.ChainServiceBack, "-d 10.88.0.17/32", "--dport 40000", "DROP") {
		t.Fatalf("not served: %+v", agent.applied.Firewall)
	}
	// Nobody may open it yet
	if hasRule(agent.applied, wgnet.ChainServiceTCP, "ACCEPT") || !hasRule(agent.applied, wgnet.ChainServiceTCP, "--dport 20000", "DROP") {
		t.Errorf("someone may open it: %+v", agent.applied.Firewall)
	}
	if !slices.Equal(agent.applied.Ports, []wgnet.Port{tcp5432}) {
		t.Errorf("opened %+v", agent.applied.Ports)
	}

	// The node: the service's node port is Published, the route's a route
	routes, services, err := m.routePorts("10.88.0.17")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(routes, []wgnet.Port{{Protocol: "tcp", Port: 40002}}) || services == nil ||
		!slices.Equal(services.Published, []wgnet.Port{{Protocol: "tcp", Port: 40000}}) || services.Links == nil {
		t.Errorf("node: routes %+v, services %+v", routes, services)
	}
	// Another node gets the services' rules too, with nothing published
	if _, services, _ := m.routePorts("10.88.0.18"); services == nil || len(services.Published) != 0 {
		t.Errorf("other node: %+v", services)
	}

	// The route goes: the rules stay while Caddy still runs the port, then go
	if _, err := db.ReplaceLBEnvironmentRoutes(env.ID, []lb.Route{public}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.SetPorts(ctx, []wgnet.Port{tcp5432}, []wgnet.Port{svcPort}); err != nil {
		t.Fatal(err)
	}
	if !served() {
		t.Fatal("rules gone while Caddy listens")
	}
	if _, err := m.SetPorts(ctx, []wgnet.Port{tcp5432}, nil); err != nil {
		t.Fatal(err)
	}
	if served() || hasRule(agent.applied, wgnet.ChainServiceTCP, "--dport 20000") {
		t.Errorf("rules left: %+v", agent.applied.Firewall)
	}
	if _, services, _ := m.routePorts("10.88.0.17"); services != nil {
		t.Errorf("no service left, node still has %+v", services)
	}
}
