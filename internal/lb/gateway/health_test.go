package gateway

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
)

// "Encrypted" in these tests: the bytes with a prefix
func testDecrypt(b []byte) (string, error) { return strings.TrimPrefix(string(b), "sealed:"), nil }

func openAlerts(t *testing.T, db *database.DB) map[string]database.Alert {
	t.Helper()
	alerts, err := db.ListAlerts(false, 0)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]database.Alert{}
	for _, a := range alerts {
		out[a.Kind+" "+a.Subject] = a
	}
	return out
}

func TestInstanceAndPendingAlerts(t *testing.T) {
	m, db, admin, _ := setup(t)
	ctx := context.Background()
	turnOn(t, db)
	addRoute(t, db, "a.example.com")
	if err := m.Reconcile(ctx, CauseReconcile); err != nil {
		t.Fatal(err)
	}
	m.updateAlerts()
	if a := openAlerts(t, db); len(a) != 0 {
		t.Fatalf("alerts with everything fine: %+v", a)
	}

	admin.down = true
	addRoute(t, db, "b.example.com")
	_ = m.Reconcile(ctx, CauseReconcile)
	// Written more than 5 minutes ago, after the last config that loaded,
	// and still not loaded
	m.syncedAt = time.Now().Add(-10 * time.Minute)
	if _, err := db.Exec(`UPDATE lb_routes SET updated_at = ? WHERE name = 'b.example.com'`, time.Now().Add(-6*time.Minute).UTC()); err != nil {
		t.Fatal(err)
	}
	m.updateAlerts()
	a := openAlerts(t, db)
	if got := a[AlertInstance+" gateway"]; got.Severity != database.AlertCritical || !strings.Contains(got.Message, "unreachable") {
		t.Errorf("instance alert %+v", got)
	}
	if got := a[AlertRoutesPending+" gateway"]; !strings.Contains(got.Message, "b.example.com") {
		t.Errorf("pending alert %+v", got)
	}

	admin.down = false
	if err := m.Reconcile(ctx, CauseReconcile); err != nil {
		t.Fatal(err)
	}
	m.updateAlerts()
	if a := openAlerts(t, db); len(a) != 0 {
		t.Fatalf("alerts after recovering: %+v", a)
	}
	all, _ := db.ListAlerts(true, 10)
	if len(all) != 2 || all[0].ResolvedAt == nil {
		t.Fatalf("resolved alerts %+v", all)
	}
}

// Certificate keys and the DNS token reach Caddy but never the history.
func TestSecretsStayOutOfHistory(t *testing.T) {
	m, db, admin, _ := setup(t)
	ctx := context.Background()
	m.SetDecrypt(testDecrypt)
	turnOn(t, db)
	cert, err := lb.ParseCertificate("dev", readTestdata(t, "dev-cert.pem"), readTestdata(t, "dev-key.pem"))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SaveLBCertificate(cert, []byte("sealed:"+cert.KeyPEM)); err != nil {
		t.Fatal(err)
	}
	const token = "0123456789abcdefghijABCDEFGHIJ0123456789"
	s, _ := db.GetLBSettings()
	s.DefaultCertificateID = &cert.ID
	s.DNSProvider, s.DNSWildcards = "cloudflare", []string{"*.apps.example.com"}
	s.DNSTokenSet = true
	if err := db.SaveLBSettings(s); err != nil {
		t.Fatal(err)
	}
	if err := db.SetLBDNSToken([]byte("sealed:" + token)); err != nil {
		t.Fatal(err)
	}
	addRoute(t, db, "a.dev.example.com")
	if err := m.Reconcile(ctx, CauseReconcile); err != nil {
		t.Fatal(err)
	}
	running := string(admin.running)
	if !strings.Contains(running, "PRIVATE KEY") || !strings.Contains(running, token) {
		t.Fatal("Caddy should get the key and the token")
	}
	// Pause records what runs: redacted too
	if _, err := m.Pause(ctx); err != nil {
		t.Fatal(err)
	}
	h := history(t, m)
	for _, v := range h {
		full, _ := m.Version(v.ID)
		if strings.Contains(full.ConfigJSON, "PRIVATE KEY") || strings.Contains(full.ConfigJSON, token) {
			t.Fatalf("version %d (%s) holds a secret", v.ID, v.Cause)
		}
		if !strings.Contains(full.ConfigJSON, "{docktrine.secret.dns_token}") {
			t.Fatalf("version %d (%s) lost its placeholder", v.ID, v.Cause)
		}
	}
	// Reverting to one fills the secrets back in, and stays in sync
	admin.running = nil
	if _, err := m.Revert(ctx, h[len(h)-1].ID, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(admin.running), token) {
		t.Fatal("a revert should load the token")
	}
	if st, err := m.Status(ctx); err != nil || !st.InSync {
		t.Fatalf("status %+v, %v", st, err)
	}
}

func readTestdata(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("../testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
