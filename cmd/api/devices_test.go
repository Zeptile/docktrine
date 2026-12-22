package main

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/cmd/api/handlers"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/wgnet"
	"github.com/Zeptile/docktrine/internal/wgnet/hub"
)

func TestDevices(t *testing.T) {
	s := newServer(t)
	_, devKey, _ := wgnet.GenerateKey()
	add := `{"name": "phone", "public_key": "` + devKey + `"}`

	// Not before the gateway joined
	if code, body := s.do("viewer", "POST", "/api/network/devices", add); code != 409 || !strings.Contains(body, "gateway") {
		t.Fatal(code, body)
	}
	_, gwKey, _ := wgnet.GenerateKey()
	if err := s.db.AddNetworkMember(&wgnet.Member{Kind: wgnet.KindGateway, PublicKey: gwKey}); err != nil {
		t.Fatal(err)
	}

	// Anyone adds their own; the answer is the config without the private key
	code, body := s.do("viewer", "POST", "/api/network/devices", add)
	if code != 201 {
		t.Fatal(code, body)
	}
	var added handlers.AddedDevice
	if err := json.Unmarshal([]byte(body), &added); err != nil {
		t.Fatal(err)
	}
	cfg := added.Config
	if added.Device.Owner != "viewer" || added.Device.Name != "phone" || added.Device.ExpiresAt == nil || added.Device.ExpiresSoon ||
		cfg.Address != "10.88.0.254/32" || cfg.GatewayKey != gwKey || cfg.Endpoint != "wg.example.com:51820" ||
		len(cfg.AllowedIPs) != 1 || cfg.AllowedIPs[0] != "10.88.0.0/24" || strings.Contains(body, devKey) {
		t.Fatalf("%s", body)
	}
	events, _ := s.db.ListAudit(database.AuditFilter{Limit: 1})
	if e := events[0]; e.Action != "network.device.add" || e.Target != "device:viewer/phone" || e.Actor != "viewer" || e.Detail["address"] != "10.88.0.254" {
		t.Errorf("audit: %+v", e)
	}
	id := strconv.FormatInt(added.Device.ID, 10)

	for _, bad := range []string{add, `{"name": "Phone", "public_key": "` + devKey + `"}`, `{"name": "tab", "public_key": "x"}`} {
		if code, body := s.do("viewer", "POST", "/api/network/devices", bad); code != 409 && code != 400 {
			t.Errorf("%s: %d %s", bad, code, body)
		}
	}
	// An ownerless key has no devices
	bot, err := s.db.CreateAPIKey("bot", nil)
	if err != nil {
		t.Fatal(err)
	}
	s.keys["bot"] = bot.Key
	if code, _ := s.do("bot", "POST", "/api/network/devices", `{"name": "x", "public_key": "`+gwKey+`"}`); code != 400 {
		t.Error("ownerless key added a device:", code)
	}

	list := func(who, query string, want int) {
		t.Helper()
		code, body := s.do(who, "GET", "/api/network/devices"+query, "")
		var out []handlers.NetworkDevice
		json.Unmarshal([]byte(body), &out)
		if want < 0 {
			if code != 403 {
				t.Errorf("%s%s: %d %s, want 403", who, query, code, body)
			}
			return
		}
		if code != 200 || len(out) != want {
			t.Errorf("%s%s: %d %s, want %d devices", who, query, code, body, want)
		}
	}
	list("viewer", "", 1)
	list("deployer", "", 0)
	list("deployer", "?all=true", -1)
	list("admin", "?all=true", 1)
	list("bot", "?all=true", 1)

	// Someone else's: 403 for who sees the network, 404 for others
	if code, _ := s.do("deployer", "POST", "/api/network/devices/"+id+"/renew", ""); code != 403 {
		t.Error("deployer renewed viewer's device:", code)
	}
	if code, _ := s.do("scoped", "DELETE", "/api/network/devices/"+id, ""); code != 404 {
		t.Error("scoped removed viewer's device:", code)
	}
	if code, body := s.do("admin", "POST", "/api/network/devices/"+id+"/renew", ""); code != 200 {
		t.Error("admin renew:", code, body)
	}
	events, _ = s.db.ListAudit(database.AuditFilter{Limit: 1})
	if e := events[0]; e.Action != "network.device.renew" || e.Target != "device:viewer/phone" || e.Detail["after"] == nil {
		t.Errorf("audit: %+v", e)
	}

	// The expiry warning: the owner and network.manage see it
	if err := s.db.OpenAlert(hub.AlertDevice, "viewer/phone", database.AlertWarning, "expires in 3 days"); err != nil {
		t.Fatal(err)
	}
	for who, want := range map[string]bool{"viewer": true, "deployer": false, "admin": true} {
		_, body := s.do(who, "GET", "/api/alerts", "")
		if got := strings.Contains(body, "viewer/phone"); got != want {
			t.Errorf("%s sees the device alert: %v", who, got)
		}
	}

	// The setting
	if code, _ := s.do("deployer", "PATCH", "/api/network/", `{"device_expiry_days": 30}`); code != 403 {
		t.Error("deployer changed the setting:", code)
	}
	for _, bad := range []string{`{}`, `{"device_expiry_days": -1}`} {
		if code, _ := s.do("admin", "PATCH", "/api/network/", bad); code != 400 {
			t.Errorf("%s: %d", bad, code)
		}
	}
	if code, body := s.do("admin", "PATCH", "/api/network/", `{"device_expiry_days": 30}`); code != 200 || !strings.Contains(body, `"device_expiry_days":30`) {
		t.Error(code, body)
	}

	// Removed by its owner; a user's removal takes theirs
	if code, _ := s.do("viewer", "DELETE", "/api/network/devices/"+id, ""); code != 204 {
		t.Error("remove:", code)
	}
	list("admin", "?all=true", 0)
	if code, body := s.do("deployer", "POST", "/api/network/devices", add); code != 201 {
		t.Fatal(code, body)
	}
	u, _ := s.db.GetUserByUsername("deployer")
	if code, body := s.do("admin", "DELETE", "/api/users/"+strconv.FormatInt(u.ID, 10), ""); code != 204 {
		t.Fatal(code, body)
	}
	list("admin", "?all=true", 0)
}
