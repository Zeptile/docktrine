package database

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/secrets"
	"github.com/Zeptile/docktrine/internal/wgnet"
)

func mustKey(t *testing.T) string {
	t.Helper()
	_, pub, err := wgnet.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	return pub
}

func TestNetwork(t *testing.T) {
	db, dir := openTestDB(t)

	// Off until created
	if n, err := db.GetNetwork(); n != nil || err != nil {
		t.Fatal(n, err)
	}
	if err := db.AddNetworkMember(&wgnet.Member{Kind: wgnet.KindDocktrine, PublicKey: mustKey(t)}); !errors.Is(err, ErrNoNetwork) {
		t.Fatal("added a member with no network:", err)
	}

	// Docktrine's key, encrypted like secrets
	box, err := secrets.LoadBox(dir)
	if err != nil {
		t.Fatal(err)
	}
	priv, pub, err := wgnet.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	enc, err := box.Encrypt(priv)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(enc), priv) {
		t.Fatal("key stored in the clear")
	}
	n := &wgnet.Network{Endpoint: "wg.example.com"}
	if err := db.CreateNetwork(n, enc); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateNetwork(&wgnet.Network{Endpoint: "wg.example.com"}, enc); !errors.Is(err, ErrNetworkExists) {
		t.Fatal("a second network:", err)
	}
	got, err := db.GetNetwork()
	if err != nil || got.CIDR != "10.88.0.0/16" || got.ListenPort != 51820 || got.Enabled || got.CreatedAt.IsZero() {
		t.Fatalf("%+v, %v", got, err)
	}
	if key, err := db.NetworkPrivateKey(box.Decrypt); err != nil || key != priv {
		t.Fatal("private key didn't round-trip:", err)
	}

	// The gateway and Docktrine take their fixed addresses, once each
	gw := &wgnet.Member{Kind: wgnet.KindGateway, PublicKey: mustKey(t)}
	if err := db.AddNetworkMember(gw); err != nil || gw.Address != "10.88.0.1" || gw.Status != wgnet.StatusJoining {
		t.Fatal(gw, err)
	}
	me := &wgnet.Member{Kind: wgnet.KindDocktrine, PublicKey: pub}
	if err := db.AddNetworkMember(me); err != nil || me.Address != "10.88.0.2" {
		t.Fatal(me, err)
	}
	if err := db.AddNetworkMember(&wgnet.Member{Kind: wgnet.KindGateway, PublicKey: mustKey(t)}); err == nil ||
		!strings.Contains(err.Error(), "already has a gateway") {
		t.Fatal("a second gateway:", err)
	}

	// Nodes from .16, one member per server, keys unique
	var nodes []*wgnet.Member
	for i := 0; i < 3; i++ {
		s := &Server{Name: "node" + string(rune('a'+i)), Host: "ssh://root@192.0.2.1"}
		if err := db.CreateServer(s); err != nil {
			t.Fatal(err)
		}
		m := &wgnet.Member{Kind: wgnet.KindNode, ServerID: &s.ID, PublicKey: mustKey(t)}
		if i == 2 {
			m.MTU, m.Intermittent = 1380, true
		}
		if err := db.AddNetworkMember(m); err != nil {
			t.Fatal(err)
		}
		nodes = append(nodes, m)
	}
	for i, want := range []string{"10.88.0.16", "10.88.0.17", "10.88.0.18"} {
		if nodes[i].Address != want {
			t.Errorf("node %d: %s, want %s", i, nodes[i].Address, want)
		}
	}
	if err := db.AddNetworkMember(&wgnet.Member{Kind: wgnet.KindNode, ServerID: nodes[0].ServerID, PublicKey: mustKey(t)}); err == nil ||
		!strings.Contains(err.Error(), "already on the network") {
		t.Fatal("a server twice:", err)
	}
	s := &Server{Name: "noded", Host: "ssh://root@192.0.2.4"}
	if err := db.CreateServer(s); err != nil {
		t.Fatal(err)
	}
	if err := db.AddNetworkMember(&wgnet.Member{Kind: wgnet.KindNode, ServerID: &s.ID, PublicKey: pub}); err == nil ||
		!strings.Contains(err.Error(), "that public key") {
		t.Fatal("a key twice:", err)
	}
	for _, bad := range []*wgnet.Member{
		{Kind: wgnet.KindNode, PublicKey: mustKey(t)},
		{Kind: wgnet.KindNode, ServerID: &s.ID, PublicKey: "nope"},
		{Kind: wgnet.KindNode, ServerID: &s.ID, PublicKey: mustKey(t), MTU: 100},
		{Kind: wgnet.KindDocktrine, ServerID: &s.ID, PublicKey: mustKey(t)},
		{Kind: "router", PublicKey: mustKey(t)},
	} {
		if err := db.AddNetworkMember(bad); err == nil {
			t.Errorf("added %+v", bad)
		}
	}

	members, err := db.ListNetworkMembers()
	if err != nil || len(members) != 5 {
		t.Fatal(len(members), err)
	}
	if members[0].Kind != wgnet.KindGateway || members[4].MTU != 1380 || !members[4].Intermittent {
		t.Errorf("members: %+v", members)
	}

	// The CIDR can't change now; the rest can
	got.CIDR = "10.99.0.0/16"
	if err := db.UpdateNetwork(got); err == nil || !strings.Contains(err.Error(), "can't change") {
		t.Fatal("changed the CIDR:", err)
	}
	got.CIDR, got.Endpoint, got.Enabled = "10.88.0.0/16", "wg2.example.com", true
	if err := db.UpdateNetwork(got); err != nil {
		t.Fatal(err)
	}
	if again, _ := db.GetNetwork(); again.Endpoint != "wg2.example.com" || !again.Enabled {
		t.Errorf("update not saved: %+v", again)
	}

	// Deleting the server removes its member and releases .16; the next
	// node takes .19, not .16
	if err := db.DeleteServer("nodea"); err != nil {
		t.Fatal(err)
	}
	if m, _ := db.GetNetworkMemberByServer(*nodes[0].ServerID); m != nil {
		t.Fatal("member outlived its server")
	}
	next := &wgnet.Member{Kind: wgnet.KindNode, ServerID: &s.ID, PublicKey: mustKey(t)}
	if err := db.AddNetworkMember(next); err != nil || next.Address != "10.88.0.19" {
		t.Fatal(next.Address, err)
	}
	var released time.Time
	if err := db.QueryRow(`SELECT last_used_at FROM network_addresses WHERE address = '10.88.0.16'`).Scan(&released); err != nil ||
		released.Before(nodes[0].CreatedAt.Add(-time.Second)) {
		t.Errorf("release not recorded: %v, %v", released, err)
	}
	if ok, err := db.RemoveNetworkMember(nodes[1].ID); !ok || err != nil {
		t.Fatal(ok, err)
	}

	// Status from what the gateway saw
	now := time.Now().UTC()
	hs := now.Add(-30 * time.Second)
	status, err := db.SetNetworkMemberSeen(nodes[2].ID, MemberSeen{LastHandshakeAt: &hs, Endpoint: "198.51.100.9:40001", RxBytes: 10, TxBytes: 20}, now)
	if err != nil || status != wgnet.StatusUp {
		t.Fatal(status, err)
	}
	// The gateway restarted and lost the handshake: the stored one ages
	status, err = db.SetNetworkMemberSeen(nodes[2].ID, MemberSeen{}, now.Add(time.Hour))
	if err != nil || status != wgnet.StatusAsleep {
		t.Fatal(status, err)
	}
	m, _ := db.GetNetworkMember(nodes[2].ID)
	if m.Endpoint != "198.51.100.9:40001" || m.LastHandshakeAt == nil || m.LastHandshakeAt.Sub(hs).Abs() > time.Millisecond {
		t.Errorf("seen not kept: %+v", m)
	}
	// Not intermittent any more: an hour quiet is down; asleep again once
	// marked; a fresh handshake is up either way
	if m, err := db.SetNetworkMemberIntermittent(nodes[2].ID, false, now.Add(time.Hour)); err != nil || m.Intermittent || m.Status != wgnet.StatusDown {
		t.Fatalf("cleared: %+v, %v", m, err)
	}
	if m, err := db.SetNetworkMemberIntermittent(nodes[2].ID, true, now.Add(time.Hour)); err != nil || !m.Intermittent || m.Status != wgnet.StatusAsleep {
		t.Fatalf("marked: %+v, %v", m, err)
	}
	if m, err := db.SetNetworkMemberIntermittent(nodes[2].ID, false, now); err != nil || m.Status != wgnet.StatusUp {
		t.Fatalf("fresh: %+v, %v", m, err)
	}
	if m, err := db.SetNetworkMemberIntermittent(nodes[2].ID, true, now.Add(time.Hour)); err != nil || m.Status != wgnet.StatusAsleep {
		t.Fatalf("marked again: %+v, %v", m, err)
	}
	if m, err := db.SetNetworkMemberIntermittent(999, true, now); m != nil || err != nil {
		t.Fatalf("missing member: %+v, %v", m, err)
	}
	if err := db.SetNetworkMemberConfigHash(nodes[2].ID, "abc"); err != nil {
		t.Fatal(err)
	}
	if m, _ := db.GetNetworkMember(nodes[2].ID); m.ConfigHash != "abc" {
		t.Error("config hash", m.ConfigHash)
	}

	// The tables and trigger survive a restart (CREATE ... IF NOT EXISTS)
	db.Close()
	db2, err := NewDatabaseConnection()
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	if members, err := db2.ListNetworkMembers(); err != nil || len(members) != 4 {
		t.Fatal(len(members), err)
	}
}

func TestNetworkGatewayKeyAndDelete(t *testing.T) {
	db, _ := openTestDB(t)
	if err := db.CreateNetwork(&wgnet.Network{Endpoint: "wg.example.com", Enabled: true}, []byte("x")); err != nil {
		t.Fatal(err)
	}
	gw := &wgnet.Member{Kind: wgnet.KindGateway, PublicKey: mustKey(t)}
	if err := db.AddNetworkMember(gw); err != nil {
		t.Fatal(err)
	}
	other := &wgnet.Member{Kind: wgnet.KindDocktrine, PublicKey: mustKey(t)}
	if err := db.AddNetworkMember(other); err != nil {
		t.Fatal(err)
	}
	if err := db.SetNetworkMemberConfigHash(gw.ID, "abc"); err != nil {
		t.Fatal(err)
	}
	key := mustKey(t)
	if err := db.SetNetworkMemberPublicKey(gw.ID, key); err != nil {
		t.Fatal(err)
	}
	got, _ := db.GetNetworkMember(gw.ID)
	if got.PublicKey != key || got.ConfigHash != "" {
		t.Errorf("after a new key: %+v", got)
	}
	if err := db.SetNetworkMemberPublicKey(gw.ID, other.PublicKey); err == nil || !strings.Contains(err.Error(), "already has") {
		t.Errorf("took another member's key: %v", err)
	}
	if err := db.SetNetworkMemberPublicKey(gw.ID, "nope"); err == nil {
		t.Error("took a bad key")
	}

	if err := db.DeleteNetwork(); err != nil {
		t.Fatal(err)
	}
	if n, _ := db.GetNetwork(); n != nil {
		t.Error("network still there")
	}
	if m, _ := db.ListNetworkMembers(); len(m) != 0 {
		t.Errorf("members left: %+v", m)
	}
	// On again, with another CIDR: the old addresses don't follow it
	if err := db.CreateNetwork(&wgnet.Network{Endpoint: "wg.example.com", CIDR: "10.99.0.0/24"}, []byte("x")); err != nil {
		t.Fatal(err)
	}
	var n int
	db.QueryRow(`SELECT COUNT(*) FROM network_addresses`).Scan(&n)
	if n != 0 {
		t.Errorf("%d addresses left from the old network", n)
	}
}
