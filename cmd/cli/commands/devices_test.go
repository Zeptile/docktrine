package commands

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/wgnet"
)

// devices add writes the network's DNS into the config, unless --no-dns.
func TestDevicesAddDNS(t *testing.T) {
	setHome(t.TempDir(), t.Setenv)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := wgnet.Network{CIDR: "10.88.0.0/16", Endpoint: "wg.example.com", ListenPort: 51820, MTU: 1420, Keepalive: 25}
		_, gw, _ := wgnet.GenerateKey()
		json.NewEncoder(w).Encode(map[string]any{
			"device": map[string]any{"id": 1, "name": "laptop", "address": "10.88.255.254"},
			"config": wgnet.NewDeviceConfig(n, "10.88.255.254", gw),
		})
	}))
	defer srv.Close()
	t.Setenv("DOCKTRINE_API_URL", srv.URL)
	t.Setenv("DOCKTRINE_API_KEY", "k")

	dir := t.TempDir()
	with, without := filepath.Join(dir, "with.conf"), filepath.Join(dir, "without.conf")
	mustRun(t, "", "network", "devices", "add", "laptop", "--out", with)
	mustRun(t, "", "network", "devices", "add", "laptop", "--out", without, "--no-dns")
	if b, _ := os.ReadFile(with); !strings.Contains(string(b), "\nDNS = 10.88.0.1\n") {
		t.Errorf("no DNS:\n%s", b)
	}
	if b, _ := os.ReadFile(without); strings.Contains(string(b), "DNS") || !strings.Contains(string(b), "AllowedIPs = 10.88.0.0/16") {
		t.Errorf("--no-dns:\n%s", b)
	}
}
