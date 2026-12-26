package hub

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/links"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/Zeptile/docktrine/internal/wgnet"
)

// ownNets gives the gateway's fake agent Docktrine's own networks.
type ownNets struct{ *fakeAgent }

func (ownNets) OwnNetworks(context.Context) ([]OwnNetwork, error) {
	return []OwnNetwork{{Name: "docktrine_default", Bridge: "br-own"}}, nil
}

func setupPorts(t *testing.T) *nodeSetup {
	ns := setupNodes(t)
	wait, every := portsCheckFor, portsCheckEvery
	portsCheckFor, portsCheckEvery = 50*time.Millisecond, 10*time.Millisecond
	t.Cleanup(func() { portsCheckFor, portsCheckEvery = wait, every })
	ns.self.reachable["10.88.0.16:2222"] = true
	return ns
}

func (ns *nodeSetup) isClosed(t *testing.T, name string) bool {
	t.Helper()
	s, err := ns.db.GetServerByName(name)
	if err != nil {
		t.Fatal(err)
	}
	return s.PortsClosed
}

func TestSetNodePorts(t *testing.T) {
	ns := setupPorts(t)
	ctx := context.Background()
	// Its agent does it, so it has to have one
	if _, err := ns.m.SetNodePorts(ctx, ns.server, true); !errors.Is(err, ErrNotMember) || ns.isClosed(t, "n1") {
		t.Fatalf("closed off the network: %v", err)
	}
	moved, err := ns.m.MoveNode(ctx, ns.server, nil)
	if err != nil {
		t.Fatal(err)
	}
	if ns.node.applied.NodePorts != nil {
		t.Fatal("closed by moving it")
	}
	deployedOn(t, ns.db, manifest.Spec{App: "shop", Environment: "prod", HostPorts: []string{"9100/tcp", "8125/udp"}}, "n1", "br-shop")
	deployedOn(t, ns.db, manifest.Spec{App: "other", Environment: "prod"}, "n1", "br-other")

	res, err := ns.m.SetNodePorts(ctx, moved, true)
	if err != nil || !res.Closed || len(res.Warnings) != 0 || !slices.Equal(res.Checked, []string{"Docker on n1"}) {
		t.Fatalf("%+v, %v", res, err)
	}
	want := []wgnet.BridgePort{{Bridge: "br-shop", Port: wgnet.Port{Protocol: "tcp", Port: 9100}}, {Bridge: "br-shop", Port: wgnet.Port{Protocol: "udp", Port: 8125}}}
	n := ns.node.applied.NodePorts
	if n == nil || n.Trial != 0 || !slices.Equal(n.Declared, want) || len(n.Public) != 0 || !ns.isClosed(t, "n1") {
		t.Fatalf("closed: %+v", n)
	}
	// In step: the loop has nothing to push
	if pushed, err := ns.m.SyncServices(ctx); err != nil || len(pushed) != 0 {
		t.Errorf("pushed again: %v, %v", pushed, err)
	}

	// While it deploys, what it's coming to as well
	other := manifest.Spec{App: "other", Environment: "prod", HostPorts: []string{"5432"}}
	ns.m.SetDeploying(refOf(other), envOf(other))
	if _, err := ns.m.SyncServices(ctx); err != nil || len(ns.node.applied.NodePorts.Declared) != 3 {
		t.Errorf("deploying: %+v, %v", ns.node.applied.NodePorts, err)
	}
	ns.m.SetDeploying(refOf(other), nil)
	if _, err := ns.m.SyncServices(ctx); err != nil || len(ns.node.applied.NodePorts.Declared) != 2 {
		t.Errorf("deployed: %+v, %v", ns.node.applied.NodePorts, err)
	}

	if res, err = ns.m.SetNodePorts(ctx, moved, false); err != nil || res.Closed || ns.node.applied.NodePorts != nil || ns.isClosed(t, "n1") {
		t.Fatalf("open: %+v, %v", res, err)
	}

	// Off the network, nothing closes them, and coming back doesn't either
	if _, err := ns.m.SetNodePorts(ctx, moved, true); err != nil {
		t.Fatal(err)
	}
	stored, _ := ns.db.GetServerByName("n1")
	back, err := ns.m.LeaveNode(ctx, stored, nil)
	if err != nil || back.PortsClosed || ns.isClosed(t, "n1") {
		t.Errorf("left closed: %+v, %v", back, err)
	}
}

// What answered before must still answer: here the ingress stops, once the
// ports are closed.
func TestSetNodePortsWayBack(t *testing.T) {
	ns := setupPorts(t)
	ctx := context.Background()
	moved, err := ns.m.MoveNode(ctx, ns.server, nil)
	if err != nil {
		t.Fatal(err)
	}
	moved.IngressHost, moved.IngressPort = "10.88.0.16", 8080
	if err := ns.db.UpdateServer(moved); err != nil {
		t.Fatal(err)
	}
	ns.gw.unreachable = map[string]bool{}
	trials := 0
	ns.node.onApply = func(c *wgnet.Config) {
		if c.NodePorts != nil {
			trials = c.NodePorts.Trial
		}
		ns.gw.unreachable["10.88.0.16:8080"] = c.NodePorts != nil
	}
	_, err = ns.m.SetNodePorts(ctx, moved, true)
	if !errors.Is(err, ErrCutOff) || !strings.Contains(err.Error(), "the ingress on n1 stopped answering") {
		t.Fatalf("error: %v", err)
	}
	if trials != 90 || ns.node.applied.NodePorts != nil || ns.isClosed(t, "n1") {
		t.Errorf("trial of %d s, left with %+v", trials, ns.node.applied.NodePorts)
	}

	// It can't be told either: it's the agent's to open them
	ns.node.onApply = func(c *wgnet.Config) {
		ns.m.connectNode = func(*database.Server) (NodeAgent, error) { return nil, errors.New("i/o timeout") }
	}
	_, err = ns.m.SetNodePorts(ctx, moved, true)
	if err == nil || errors.Is(err, ErrCutOff) || !strings.Contains(err.Error(), "by itself") || ns.isClosed(t, "n1") {
		t.Errorf("error: %v", err)
	}
	if n := ns.node.applied.NodePorts; n == nil || n.Trial != 90 {
		t.Errorf("the node was left with %+v", n)
	}
}

// On Docktrine's own machine: its networks are left out, the load balancer's
// public ports stay open, and what it reaches through the machine is checked.
func TestSetGatewayPorts(t *testing.T) {
	ns := setupPorts(t)
	ctx := context.Background()
	t.Setenv("DOCKTRINE_NPM_URL", "http://host.docker.internal:81")
	ns.m.runtime = ownNets{ns.gw}
	if _, err := ns.m.SetPorts(ctx, []wgnet.Port{{Protocol: "tcp", Port: 25565}, {Protocol: "tcp", Port: 6000, Private: true}}, nil); err != nil {
		t.Fatal(err)
	}
	local, err := ns.db.GetServerByName(database.LocalServerName)
	if err != nil || local == nil {
		t.Fatal(local, err)
	}
	down := map[string]bool{"host.docker.internal:80": true, "192.0.2.10:2222": true}
	ns.m.portsSwitch.dial = func(_ context.Context, addr string) error {
		if down[addr] {
			return errors.New("i/o timeout")
		}
		return nil
	}
	res, err := ns.m.SetNodePorts(ctx, local, true)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"Docktrine", "the load balancer from Docktrine", "Nginx Proxy Manager"}; !slices.Equal(res.Checked, want) {
		t.Errorf("checked %q", res.Checked)
	}
	n := ns.gw.applied.NodePorts
	public := []wgnet.Port{{Protocol: "tcp", Port: 80}, {Protocol: "tcp", Port: 443}, {Protocol: "tcp", Port: 25565}, {Protocol: "udp", Port: 443}}
	if n == nil || n.Trial != 0 || !slices.Equal(n.Public, public) || !slices.Equal(n.Except, []string{"br-own"}) || !ns.isClosed(t, local.Name) {
		t.Fatalf("closed: %+v", n)
	}
	if _, err := ns.m.SetNodePorts(ctx, local, false); err != nil || ns.gw.applied.NodePorts != nil {
		t.Fatalf("open: %+v, %v", ns.gw.applied.NodePorts, err)
	}
	// Docktrine no longer reaches NPM
	ns.gw.onApply = func(c *wgnet.Config) { down["host.docker.internal:81"] = c.NodePorts != nil }
	if _, err := ns.m.SetNodePorts(ctx, local, true); !errors.Is(err, ErrCutOff) || !strings.Contains(err.Error(), "Nginx Proxy Manager") {
		t.Errorf("error: %v", err)
	}
	if ns.gw.applied.NodePorts != nil || ns.isClosed(t, local.Name) {
		t.Errorf("left closed: %+v", ns.gw.applied.NodePorts)
	}
}

func refOf(s manifest.Spec) links.Ref { return links.Ref{App: s.App, Environment: s.Environment} }
func envOf(s manifest.Spec) *links.Environment {
	return &links.Environment{Ref: refOf(s), Uses: s.Uses, HostPorts: s.HostPorts}
}
