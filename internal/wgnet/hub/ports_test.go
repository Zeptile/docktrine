package hub

import (
	"context"
	"slices"
	"testing"

	"github.com/Zeptile/docktrine/internal/wgnet"
)

var (
	tcp5432 = wgnet.Port{Protocol: "tcp", Port: 5432}
	udp53   = wgnet.Port{Protocol: "udp", Port: 53}
)

func TestPortsWithTheNetworkOff(t *testing.T) {
	m, _, agent := setup(t)
	ctx := context.Background()

	// Nothing asked for: nothing touched
	if err := m.Reconcile(ctx); err != nil || agent.ensured != 0 {
		t.Fatalf("reconcile: %v, ensured %d", err, agent.ensured)
	}

	r, err := m.SetPorts(ctx, []wgnet.Port{udp53, tcp5432, tcp5432}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if agent.state != "running" || agent.applied == nil || agent.applied.HasInterface() {
		t.Fatalf("agent %s, applied %+v", agent.state, agent.applied)
	}
	if want := []wgnet.Port{tcp5432, udp53}; !slices.Equal(agent.applied.Ports, want) {
		t.Errorf("ports %v", agent.applied.Ports)
	}
	if r == nil || len(r.Ports) != 2 || !r.Ports[0].Open {
		t.Errorf("report %+v", r)
	}

	// Same ports: not applied again
	calls := len(agent.calls)
	if _, err := m.SetPorts(ctx, []wgnet.Port{tcp5432, udp53}, nil); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(agent.calls[calls:], "apply") {
		t.Errorf("applied again: %v", agent.calls[calls:])
	}
	// The loop keeps it running
	agent.state = "exited"
	if err := m.Reconcile(ctx); err != nil || agent.state != "running" {
		t.Fatalf("reconcile: %v, %s", err, agent.state)
	}

	// None left: rules down, container gone
	if r, err := m.SetPorts(ctx, nil, nil); err != nil || r != nil {
		t.Fatalf("%+v %v", r, err)
	}
	if agent.state != "" || agent.applied != nil || !slices.Contains(agent.calls, "down") {
		t.Errorf("agent %q, applied %+v, calls %v", agent.state, agent.applied, agent.calls)
	}
}

func TestPortsWithFirewalld(t *testing.T) {
	m, _, agent := setup(t)
	agent.firewall = wgnet.FirewallD
	r, err := m.SetPorts(context.Background(), []wgnet.Port{tcp5432}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if agent.recreated != 1 || !r.DBus || !r.Ports[0].Open {
		t.Errorf("recreated %d, report %+v", agent.recreated, r)
	}
	n := 0
	for _, c := range agent.calls {
		if c == "apply" {
			n++
		}
	}
	if n != 2 {
		t.Errorf("applied %d times, want 2 (before and after D-Bus)", n)
	}
}

func TestPortsWithTheNetworkOn(t *testing.T) {
	m, db, agent := setup(t)
	ctx := context.Background()
	if _, err := m.Enable(ctx, wgnet.Network{Endpoint: "wg.example.com"}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.SetPorts(ctx, []wgnet.Port{tcp5432}, nil); err != nil {
		t.Fatal(err)
	}
	if !agent.applied.HasInterface() || !slices.Equal(agent.applied.Ports, []wgnet.Port{tcp5432}) {
		t.Fatalf("applied %+v", agent.applied)
	}
	st, err := m.Status(ctx)
	if err != nil || !st.Hub.InSync {
		t.Fatalf("status: %+v %v", st.Hub, err)
	}

	// Docktrine restarts: the network's loop keeps the agent's ports until
	// the load balancer says which it wants
	m2 := New(db, m.opts, agent)
	if err := m2.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(agent.applied.Ports, []wgnet.Port{tcp5432}) {
		t.Fatalf("ports closed by a restart: %+v", agent.applied.Ports)
	}

	// The network goes off, the ports stay, without the interface
	if err := m2.Disable(ctx); err != nil {
		t.Fatal(err)
	}
	if agent.state != "running" || agent.applied.HasInterface() || !slices.Equal(agent.applied.Ports, []wgnet.Port{tcp5432}) {
		t.Errorf("after disable: %s %+v", agent.state, agent.applied)
	}
}
