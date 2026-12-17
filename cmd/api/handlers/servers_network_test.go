package handlers

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/wgnet"
	"github.com/Zeptile/docktrine/internal/wgnet/hub"
	"github.com/gofiber/fiber/v2"
	_ "github.com/mattn/go-sqlite3"
)

// A node on the WireGuard network hears of a new ingress port, for its
// firewall; when it can't, nothing changes. Other nodes aren't called.
func TestUpdateNodePushesItsFirewall(t *testing.T) {
	t.Setenv("CONFIG_PATH", t.TempDir())
	db, err := database.NewDatabaseConnection()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	opts := hub.OptionsFromEnv()
	opts.DockerHost = "tcp://127.0.0.1:1"
	h := &Handler{db: db, network: hub.New(db, opts, nil)}
	app := fiber.New()
	app.Use(as(principal(access.RoleAdmin)))
	app.Put("/nodes/:name", h.UpdateServer)
	put := func(name, body string) int {
		req := httptest.NewRequest("PUT", "/nodes/"+name, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		res, err := app.Test(req, 30000)
		if err != nil {
			t.Fatal(err)
		}
		return res.StatusCode
	}
	// Nothing listens on port 1: a call to the node fails at once
	for _, name := range []string{"plain", "member"} {
		if err := db.CreateServer(&database.Server{Name: name, Host: "tcp://127.0.0.1:1", IngressHost: "10.88.0.16", IngressPort: 8880}); err != nil {
			t.Fatal(err)
		}
	}
	s, _ := db.GetServerByName("member")
	_, key, _ := wgnet.GenerateKey()
	if err := db.CreateNetwork(&wgnet.Network{CIDR: "10.88.0.0/16", ListenPort: 51820, Endpoint: "wg.test", MTU: 1420, Keepalive: 25, Enabled: true}, []byte("k")); err != nil {
		t.Fatal(err)
	}
	if err := db.AddNetworkMember(&wgnet.Member{Kind: wgnet.KindNode, ServerID: &s.ID, Address: "10.88.0.16", PublicKey: key, Status: wgnet.StatusUp}); err != nil {
		t.Fatal(err)
	}
	if got := put("plain", `{"ingress_port":9000}`); got != 200 {
		t.Errorf("plain node: %d", got)
	}
	if got := put("member", `{"description":"x"}`); got != 200 {
		t.Errorf("a description needs no call: %d", got)
	}
	if got := put("member", `{"ingress_port":9000}`); got != 502 {
		t.Errorf("member whose node doesn't answer: %d", got)
	}
	if s, _ := db.GetServerByName("member"); s.IngressPort != 8880 || s.Description != "x" {
		t.Errorf("not put back: %+v", s)
	}
}
