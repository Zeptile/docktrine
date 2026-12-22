package hub

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/wgnet"
)

func TestDevicesExpireAndWarn(t *testing.T) {
	m, db, gw := setup(t)
	ctx := context.Background()
	if _, err := m.Enable(ctx, wgnet.Network{Endpoint: "wg.test"}); err != nil {
		t.Fatal(err)
	}
	alice, _, err := db.CreateUser("alice", "", nil, nil, "test")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	_, key, _ := wgnet.GenerateKey()
	phone, err := db.AddNetworkDevice(alice.ID, "phone", key, false, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	peers := func() []string {
		keys := []string{}
		for _, p := range gw.applied.Peers {
			keys = append(keys, p.PublicKey)
		}
		return keys
	}
	devicesChain := func() bool {
		return slices.ContainsFunc(gw.applied.Firewall, func(c wgnet.Chain) bool { return c.Name == wgnet.ChainDevices })
	}
	if !slices.Contains(peers(), key) || !devicesChain() {
		t.Fatalf("the device isn't on the gateway: %v", peers())
	}
	// Far from expiring: no alert, and never a member alert
	m.networkAlerts(nil, now)
	if alerts, _ := db.ListAlerts(false, 10); len(alerts) != 0 {
		t.Fatalf("alerts: %+v", alerts)
	}

	// Six days left: warned
	soon := phone.ExpiresAt.Add(-6 * 24 * time.Hour)
	m.networkAlerts(nil, soon)
	alerts, _ := db.ListAlerts(false, 10)
	if len(alerts) != 1 || alerts[0].Kind != AlertDevice || alerts[0].Subject != "alice/phone" ||
		alerts[0].Severity != database.AlertWarning || !strings.Contains(alerts[0].Message, "expires in 6 days") {
		t.Fatalf("alerts: %+v", alerts)
	}

	// Past it: the gateway drops the peer, the alert says so
	db.Exec(`UPDATE network_devices SET expires_at = ? WHERE member_id = ?`, now.Add(-time.Minute).UTC(), phone.ID)
	if err := m.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(peers(), key) || devicesChain() {
		t.Fatalf("the expired device is still on the gateway: %v", peers())
	}
	if d, _ := db.GetNetworkDevice(phone.ID); d.Status != wgnet.StatusExpired {
		t.Fatal(d.Status)
	}
	m.networkAlerts(nil, now)
	if alerts, _ := db.ListAlerts(false, 10); len(alerts) != 1 || !strings.Contains(alerts[0].Message, "expired on") {
		t.Fatalf("alerts: %+v", alerts)
	}

	// Renewed: back with the same key, the alert resolved
	if _, err := db.RenewNetworkDevice(phone.ID, now); err != nil {
		t.Fatal(err)
	}
	if err := m.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(peers(), key) {
		t.Fatal("not back after renewal")
	}
	m.networkAlerts(nil, now)
	if alerts, _ := db.ListAlerts(false, 10); len(alerts) != 0 {
		t.Fatalf("alerts: %+v", alerts)
	}
	if DeviceAlertOwner("alice/phone") != "alice" {
		t.Error("owner")
	}
}
