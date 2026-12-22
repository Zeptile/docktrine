package database

import (
	"errors"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/wgnet"
)

func TestNetworkDevices(t *testing.T) {
	db, _ := openTestDB(t)
	alice, _, err := db.CreateUser("alice", "", nil, nil, "test")
	if err != nil {
		t.Fatal(err)
	}
	bob, _, err := db.CreateUser("bob", "", nil, nil, "test")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	if _, err := db.AddNetworkDevice(alice.ID, "phone", mustKey(t), false, now); !errors.Is(err, ErrNoNetwork) {
		t.Fatal("a device with no network:", err)
	}
	n := &wgnet.Network{CIDR: "10.88.0.0/24", Endpoint: "wg.example.com", Enabled: true}
	if err := db.CreateNetwork(n, []byte("x")); err != nil {
		t.Fatal(err)
	}
	if got, _ := db.GetNetwork(); got.DeviceExpiryDays != wgnet.DefaultDeviceExpiryDays || n.DeviceExpiryDays != wgnet.DefaultDeviceExpiryDays {
		t.Fatalf("expiry: %d, %d", got.DeviceExpiryDays, n.DeviceExpiryDays)
	}

	// From the top of the range, 90 days, intermittent
	phone, err := db.AddNetworkDevice(alice.ID, "phone", mustKey(t), false, now)
	if err != nil {
		t.Fatal(err)
	}
	if phone.Address != "10.88.0.254" || phone.Kind != wgnet.KindDevice || !phone.Intermittent || phone.Owner != "alice" ||
		phone.Status != wgnet.StatusJoining || phone.ExpiresAt == nil || !phone.ExpiresAt.Equal(now.Add(90*24*time.Hour)) {
		t.Fatalf("%+v", phone)
	}
	if _, err := db.AddNetworkDevice(alice.ID, "phone", mustKey(t), false, now); !errors.Is(err, ErrDeviceExists) {
		t.Fatal("same name twice:", err)
	}
	if _, err := db.AddNetworkDevice(alice.ID, "Bad Name", mustKey(t), false, now); err == nil {
		t.Fatal("bad name accepted")
	}
	if _, err := db.AddNetworkDevice(alice.ID, "laptop", phone.PublicKey, false, now); err == nil {
		t.Fatal("a key twice")
	}
	bobs, err := db.AddNetworkDevice(bob.ID, "phone", mustKey(t), false, now)
	if err != nil {
		t.Fatal(err)
	}
	if bobs.Address != "10.88.0.253" {
		t.Fatal(bobs.Address)
	}
	if list, _ := db.ListNetworkDevices(&alice.ID); len(list) != 1 || list[0].Name != "phone" {
		t.Fatalf("alice's: %+v", list)
	}
	if list, _ := db.ListNetworkDevices(nil); len(list) != 2 || list[1].Owner != "bob" {
		t.Fatalf("all: %+v", list)
	}

	// Expiry: nothing early, then both, once
	if got, _ := db.ExpireNetworkDevices(now.Add(89 * 24 * time.Hour)); len(got) != 0 {
		t.Fatal("expired early", got)
	}
	later := now.Add(91 * 24 * time.Hour)
	if got, _ := db.ExpireNetworkDevices(later); len(got) != 2 {
		t.Fatal("not expired", got)
	}
	if got, _ := db.ExpireNetworkDevices(later); len(got) != 0 {
		t.Fatal("expired twice", got)
	}
	// A handshake doesn't bring it back
	hs := later
	if st, err := db.SetNetworkMemberSeen(phone.ID, MemberSeen{LastHandshakeAt: &hs}, later); err != nil || st != wgnet.StatusExpired {
		t.Fatal(st, err)
	}
	// Renewing does, same address and key
	renewed, err := db.RenewNetworkDevice(phone.ID, later)
	if err != nil || renewed == nil {
		t.Fatal(renewed, err)
	}
	if renewed.Status != wgnet.StatusAsleep || renewed.Address != phone.Address || renewed.PublicKey != phone.PublicKey ||
		!renewed.ExpiresAt.Equal(later.Add(90*24*time.Hour)) {
		t.Fatalf("%+v", renewed)
	}
	if d, err := db.RenewNetworkDevice(9999, later); d != nil || err != nil {
		t.Fatal("renewed a missing device", d, err)
	}

	// Off: the devices that haven't expired never do; bob's stays expired
	if err := db.SetDeviceExpiry(-1); err == nil {
		t.Fatal("negative expiry")
	}
	if err := db.SetDeviceExpiry(0); err != nil {
		t.Fatal(err)
	}
	if d, _ := db.GetNetworkDevice(phone.ID); d.ExpiresAt != nil {
		t.Fatal("still expires", d.ExpiresAt)
	}
	if d, _ := db.GetNetworkDevice(bobs.ID); d.ExpiresAt == nil || d.Status != wgnet.StatusExpired {
		t.Fatalf("%+v", d)
	}
	if d, _ := db.RenewNetworkDevice(bobs.ID, later); d.ExpiresAt != nil || d.Status != wgnet.StatusAsleep {
		t.Fatalf("renewed with expiry off: %+v", d)
	}

	// Removing the member removes the device
	if ok, err := db.RemoveNetworkMember(bobs.ID); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if list, _ := db.ListNetworkDevices(nil); len(list) != 1 {
		t.Fatalf("%+v", list)
	}
	// Removing the user removes their devices and members
	if _, err := db.AddNetworkDevice(alice.ID, "laptop", mustKey(t), false, now); err != nil {
		t.Fatal(err)
	}
	if ok, err := db.DeleteUser(alice.ID); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if list, _ := db.ListNetworkDevices(nil); len(list) != 0 {
		t.Fatalf("%+v", list)
	}
	members, _ := db.ListNetworkMembers()
	for _, m := range members {
		if m.Kind == wgnet.KindDevice {
			t.Fatalf("a device member is left: %+v", m)
		}
	}
	// Their addresses aren't the next ones given out
	again, err := db.AddNetworkDevice(bob.ID, "tablet", mustKey(t), false, now)
	if err != nil {
		t.Fatal(err)
	}
	if again.Address == phone.Address || again.Address == bobs.Address {
		t.Fatalf("reused %s at once", again.Address)
	}
}
