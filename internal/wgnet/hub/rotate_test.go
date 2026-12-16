package hub

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/wgnet"
)

// joinedNode moves the test node over and marks it up.
func joinedNode(t *testing.T, ns *nodeSetup) *wgnet.Member {
	t.Helper()
	ns.self.reachable["10.88.0.16:2222"] = true
	moved, err := ns.m.MoveNode(context.Background(), ns.server, nil)
	if err != nil {
		t.Fatal(err)
	}
	ns.server = moved
	member, _ := ns.db.GetNetworkMemberByServer(ns.server.ID)
	now := time.Now().UTC()
	if _, err := ns.db.SetNetworkMemberSeen(member.ID, database.MemberSeen{LastHandshakeAt: &now}, now); err != nil {
		t.Fatal(err)
	}
	member, _ = ns.db.GetNetworkMemberByServer(ns.server.ID)
	if member.Status != wgnet.StatusUp {
		t.Fatalf("status %s", member.Status)
	}
	return member
}

// gatewayPeers is the gateway's peers as the fake applied them.
func gatewayPeers(ns *nodeSetup) []string {
	keys := []string{}
	for _, p := range ns.gw.applied.Peers {
		keys = append(keys, p.PublicKey)
	}
	return keys
}

func TestRotateCommitsOnHandshake(t *testing.T) {
	ns := setupNodes(t)
	member := joinedNode(t, ns)
	old := member.PublicKey
	ctx := context.Background()

	// The gateway reports a handshake with whatever key it has for the node
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 200; i++ {
			time.Sleep(20 * time.Millisecond)
			if ns.node.next == "" {
				continue
			}
			ns.gw.peers = []map[string]any{{"public_key": ns.node.next, "latest_handshake": time.Now().Unix() + 1}}
			return
		}
	}()
	got, err := ns.m.RotateNode(ctx, ns.server)
	<-done
	if err != nil {
		t.Fatal(err)
	}
	if got.PublicKey == old || got.PublicKey != ns.node.next || got.Rotation() != "" || got.RotationError != "" {
		t.Fatalf("after: %+v", got)
	}
	if strings.Join(ns.node.calls, ",") == "" || !strings.Contains(strings.Join(ns.node.calls, ","), "rotate,rotate switch") {
		t.Errorf("node calls: %v", ns.node.calls)
	}
	if p := gatewayPeers(ns); len(p) < 1 || !contains(p, ns.node.next) || contains(p, old) {
		t.Errorf("gateway's peers: %v", p)
	}
}

func TestRotateFallsBack(t *testing.T) {
	ns := setupNodes(t)
	member := joinedNode(t, ns)
	old := member.PublicKey
	saved := RotationTimeout
	RotationTimeout = 2 * time.Second
	t.Cleanup(func() { RotationTimeout = saved })

	_, err := ns.m.RotateNode(context.Background(), ns.server)
	if err == nil || !strings.Contains(err.Error(), "old key back") {
		t.Fatalf("err %v", err)
	}
	// The next pass puts the old key back on the gateway
	if err := ns.m.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, _ := ns.db.GetNetworkMember(member.ID)
	if got.PublicKey != old || got.Rotation() != "" || got.RotationError == "" {
		t.Fatalf("after: %+v", got)
	}
	if p := gatewayPeers(ns); !contains(p, old) || contains(p, ns.node.next) {
		t.Errorf("gateway's peers: %v", p)
	}
}

func TestRotateWaitsForAsleepNode(t *testing.T) {
	ns := setupNodes(t)
	member := joinedNode(t, ns)
	long := time.Now().Add(-time.Hour).UTC()
	ns.db.SetNetworkMemberIntermittent(member.ID, true, time.Now())
	ns.db.SetNetworkMemberSeen(member.ID, database.MemberSeen{LastHandshakeAt: &long}, time.Now())
	// The gateway still reports the old handshake
	ns.gw.peers = []map[string]any{{"public_key": member.PublicKey, "latest_handshake": long.Unix()}}

	got, err := ns.m.RotateNode(context.Background(), ns.server)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != wgnet.StatusAsleep || got.Rotation() != wgnet.RotationPending {
		t.Fatalf("after: %+v", got)
	}
	for _, c := range ns.node.calls {
		if strings.HasPrefix(c, "rotate") {
			t.Fatalf("reached for an asleep node: %v", ns.node.calls)
		}
	}
	// Back up: the loop starts it
	ns.gw.peers = []map[string]any{{"public_key": member.PublicKey, "latest_handshake": time.Now().Unix()}}
	if err := ns.m.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	ns.m.startPendingRotations(context.Background())
	deadline := time.Now().Add(5 * time.Second)
	for {
		got, _ = ns.db.GetNetworkMember(member.ID)
		if got.Rotation() == wgnet.RotationSwitching || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got.Rotation() != wgnet.RotationSwitching || got.PendingPublicKey != ns.node.next {
		t.Fatalf("not started: %+v", got)
	}
}

func TestMemberAlerts(t *testing.T) {
	ns := setupNodes(t)
	member := joinedNode(t, ns)
	ctx := context.Background()
	long := time.Now().Add(-time.Hour).UTC()
	ns.db.SetNetworkMemberSeen(member.ID, database.MemberSeen{LastHandshakeAt: &long, Endpoint: "198.51.100.7:4000"}, time.Now())

	if err := ns.m.networkAlerts(nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	alerts, _ := ns.db.ListAlerts(false, 10)
	if len(alerts) != 1 || alerts[0].Kind != AlertMember || alerts[0].Subject != "n1" || alerts[0].Severity != database.AlertCritical ||
		!strings.Contains(alerts[0].Message, "198.51.100.7:4000") {
		t.Fatalf("alerts: %+v", alerts)
	}
	// Intermittent: asleep, and the alert resolves
	ns.db.SetNetworkMemberIntermittent(member.ID, true, time.Now())
	ns.m.networkAlerts(nil, time.Now())
	if alerts, _ := ns.db.ListAlerts(false, 10); len(alerts) != 0 {
		t.Fatalf("asleep node alerted: %+v", alerts)
	}

	// The hub's alert opens and resolves with the loop's error
	ns.m.networkAlerts(&AgentError{Command: "apply", Message: "bad"}, time.Now())
	alerts, _ = ns.db.ListAlerts(false, 10)
	if len(alerts) != 1 || alerts[0].Kind != AlertHub || !strings.Contains(alerts[0].Message, "bad") {
		t.Fatalf("alerts: %+v", alerts)
	}
	ns.m.networkAlerts(nil, time.Now())
	if alerts, _ := ns.db.ListAlerts(false, 10); len(alerts) != 0 {
		t.Fatalf("not resolved: %+v", alerts)
	}
	_ = ctx
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
