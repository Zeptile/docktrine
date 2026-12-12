package gateway

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
)

// TestCertificatesAgainstDocker runs the certificate features against the
// real docktrine-lb image with Pebble: an uploaded default certificate
// used for every hostname it covers (and connections without SNI), a
// pinned one close to expiry raising an alert that resolves when it's
// gone, ACME for the rest, the check reading what each hostname is
// served, and a DNS-01 config with a token Caddy accepts. Secrets reach
// Caddy but not the history. lb/test-gateway.sh runs it.
func TestCertificatesAgainstDocker(t *testing.T) {
	image, network, prefix := os.Getenv("DOCKTRINE_LB_TEST_IMAGE"), os.Getenv("DOCKTRINE_LB_TEST_NETWORK"), os.Getenv("DOCKTRINE_LB_TEST_PREFIX")
	if image == "" || network == "" || prefix == "" {
		t.Skip("needs Docker, the docktrine-lb image and Pebble: see lb/test-gateway.sh")
	}
	ctx := context.Background()
	lbHost := prefix + "-lb"
	opts := Options{
		InstanceName: "gateway", Image: image, Container: lbHost,
		DataVolume: prefix + "-data", AdminVolume: prefix + "-admin", Network: network,
		AdminSocket: lb.AdminSocket, DockerHost: "unix://" + database.LocalDockerSocket,
		Interval: time.Minute, ACMEDirectory: "https://pebble:14000/dir", ACMERoots: "/data/pebble.minica.pem",
		TLSAddress: lbHost + ":443",
	}
	_, db, _, _ := setup(t)
	m := New(db, opts, nil, nil)
	m.SetDecrypt(testDecrypt)
	upload := func(name, certPEM, keyPEM string) *lb.Certificate {
		t.Helper()
		c, err := lb.ParseCertificate(name, certPEM, keyPEM)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.SaveLBCertificate(c, []byte("sealed:"+c.KeyPEM)); err != nil {
			t.Fatal(err)
		}
		return c
	}
	settings := func(change func(s *lb.Settings)) {
		t.Helper()
		s, _ := db.GetLBSettings()
		change(&s)
		if err := lb.ValidateSettings(s); err != nil {
			t.Fatal(err)
		}
		if err := db.SaveLBSettings(s); err != nil {
			t.Fatal(err)
		}
	}
	reconcile := func() {
		t.Helper()
		if err := m.Reconcile(ctx, CauseReconcile); err != nil {
			t.Fatal(err)
		}
	}

	// Made here: the test binary runs in a container without the repo
	devCert, devKey := shortCert(t, "*.dev.example.com", 300*24*time.Hour)
	dev := upload("dev wildcard", devCert, devKey)
	soonCert, soonKey := shortCert(t, "soon.example.com", 10*24*time.Hour)
	soon := upload("soon", soonCert, soonKey)
	settings(func(s *lb.Settings) {
		s.Router = lb.RouterLB
		s.DefaultCertificateID = &dev.ID
		s.NoSNIDefault = lb.NoSNIDefault
	})
	addRoute(t, db, "a.dev.example.com")
	addRoute(t, db, "b.example.com")
	pinned := addRoute(t, db, "soon.example.com")
	pinned.TLS = "certificate:" + itoa(soon.ID)
	if err := db.SaveLBRoute(pinned); err != nil {
		t.Fatal(err)
	}
	reconcile()

	// Pebble's certificate for b takes a moment
	var served map[string]lb.ServedCertificate
	deadline := time.Now().Add(60 * time.Second)
	for {
		list, err := m.CheckCertificates(ctx)
		if err != nil {
			t.Fatal(err)
		}
		served = map[string]lb.ServedCertificate{}
		for _, c := range list {
			served[c.Hostname] = c
		}
		if !served["b.example.com"].Missing || time.Now().After(deadline) {
			break
		}
		time.Sleep(time.Second)
	}
	for h, c := range served {
		t.Logf("%s: issuer %q, names %v, until %s, uploaded %v, missing %v %s", h, c.Issuer, c.Names, c.NotAfter.Format(time.DateOnly), c.CertificateID, c.Missing, c.Error)
	}
	if c := served["a.dev.example.com"]; c.CertificateID == nil || *c.CertificateID != dev.ID {
		t.Errorf("a.dev.example.com should get the default certificate: %+v", c)
	}
	if c := served["b.example.com"]; c.Missing || !strings.Contains(c.Issuer, "Pebble") {
		t.Errorf("b.example.com should get Pebble's: %+v", c)
	}
	if c := served["soon.example.com"]; c.CertificateID == nil || *c.CertificateID != soon.ID || !c.Expiring(time.Now()) {
		t.Errorf("soon.example.com should get its pinned, expiring certificate: %+v", c)
	}
	alerts := openAlerts(t, db)
	if a, ok := alerts[AlertCertExpiry+" soon.example.com"]; !ok || a.Severity != database.AlertWarning {
		t.Fatalf("no expiry alert: %+v", alerts)
	} else {
		t.Logf("alert: %s", a.Message)
	}
	if len(alerts) != 1 {
		t.Errorf("only the expiry alert should be open: %+v", alerts)
	}
	// Caddy got no certificate of its own for a hostname the default covers
	if r := fetch(t, lbHost, "https", "a.dev.example.com", "a.dev.example.com"); r.err != nil || r.leaf.Subject.CommonName != "*.dev.example.com" || !strings.Contains(r.body, "Name: app") {
		t.Fatalf("a.dev.example.com: %+v", r)
	}
	// No SNI: the default certificate, then the 404 page
	if r := fetch(t, lbHost, "https", "unknown.example.com", ""); r.err != nil || r.leaf.Subject.CommonName != "*.dev.example.com" || r.status != 404 {
		t.Fatalf("no SNI: %+v, certificate %v %v", r, r.leaf.Subject.CommonName, r.leaf.DNSNames)
	}
	t.Log("default certificate for covered hostnames and no SNI, Pebble for the rest, pinned one expiring: alert open")

	// Gone: the alert resolves by itself
	if err := db.DeleteLBRoute(pinned.ID); err != nil {
		t.Fatal(err)
	}
	reconcile()
	if _, err := m.CheckCertificates(ctx); err != nil {
		t.Fatal(err)
	}
	if a := openAlerts(t, db); len(a) != 0 {
		t.Fatalf("alerts after the route went: %+v", a)
	}
	t.Log("route removed: expiry alert resolved")

	// DNS-01 with a token: Caddy accepts the config (the token is fake, so
	// it never gets the wildcard; this checks the config and the secret)
	const token = "0123456789abcdefghijABCDEFGHIJ0123456789"
	if err := db.SetLBDNSToken([]byte("sealed:" + token)); err != nil {
		t.Fatal(err)
	}
	settings(func(s *lb.Settings) {
		s.DefaultCertificateID = nil
		s.DNSProvider, s.DNSTokenSet = "cloudflare", true
		s.DNSWildcards = []string{"*.apps.example.com"}
	})
	reconcile()
	last, _ := db.LatestLBConfigVersion(mustInstance(t, db).ID)
	if last.Accepted == nil || !*last.Accepted {
		t.Fatalf("the DNS-01 config: %+v", last)
	}
	if strings.Contains(last.ConfigJSON, token) || !strings.Contains(last.ConfigJSON, "{docktrine.secret.dns_token}") {
		t.Fatal("the history holds the token")
	}
	running, err := m.admin.Config(ctx)
	if err != nil || !strings.Contains(string(running), token) {
		t.Fatalf("Caddy should run with the token: %v", err)
	}
	if st, _ := m.Status(ctx); !st.InSync {
		t.Fatalf("status %+v", st)
	}
	for _, v := range history(t, m) {
		full, _ := m.Version(v.ID)
		if strings.Contains(full.ConfigJSON, "PRIVATE KEY") || strings.Contains(full.ConfigJSON, token) {
			t.Fatalf("version %d holds a secret", v.ID)
		}
	}
	t.Log("DNS-01 config accepted, token loaded into Caddy, history redacted, in sync")
}

func mustInstance(t *testing.T, db *database.DB) *database.LBInstance {
	t.Helper()
	inst, err := db.GetLBInstance("gateway")
	if err != nil || inst == nil {
		t.Fatal(err)
	}
	return inst
}

func itoa(n int64) string { return big.NewInt(n).String() }

// shortCert makes a self-signed certificate for name that expires in left.
func shortCert(t *testing.T, name string, left time.Duration) (string, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: name},
		DNSNames:     []string{name},
		NotBefore:    time.Now().Add(-80 * 24 * time.Hour),
		NotAfter:     time.Now().Add(left),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, _ := x509.MarshalPKCS8PrivateKey(key)
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
		string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}))
}
