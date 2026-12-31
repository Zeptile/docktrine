package gateway

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/manifest"
)

// TestSideBySideAgainstDocker runs the migration against the real
// docktrine-lb image, with Pebble as the CA and two whoami containers as
// NPM (npm:8443 with TLS and its own certificate, npm-http:8080): with
// NPM behind the load balancer, every hostname falls through to it, still
// encrypted; the migration switch moves one hostname to the load balancer
// and back; once NPM is gone, hostnames with no route get unknown_host;
// and turned off, the container stops. lb/test-gateway.sh runs it.
func TestSideBySideAgainstDocker(t *testing.T) {
	image, network, prefix := os.Getenv("DOCKTRINE_LB_TEST_IMAGE"), os.Getenv("DOCKTRINE_LB_TEST_NETWORK"), os.Getenv("DOCKTRINE_LB_TEST_PREFIX")
	if image == "" || network == "" || prefix == "" {
		t.Skip("needs Docker, the docktrine-lb image and Pebble: see lb/test-gateway.sh")
	}
	ctx := context.Background()
	opts := Options{
		InstanceName:  "gateway",
		Image:         image,
		Container:     prefix + "-lb",
		DataVolume:    prefix + "-data",
		AdminVolume:   prefix + "-admin",
		Network:       network,
		AdminSocket:   lb.AdminSocket,
		DockerHost:    "unix://" + database.LocalDockerSocket,
		Interval:      time.Minute,
		ACMEDirectory: "https://pebble:14000/dir",
		ACMERoots:     "/data/pebble.minica.pem",
	}
	_, db, _, _ := setup(t)
	roots := pebbleRoots(t)
	m := New(db, opts, nil, nil)
	reconcile := func() {
		t.Helper()
		if err := m.Reconcile(ctx, CauseReconcile); err != nil {
			t.Fatal(err)
		}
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
	lbHost := opts.Container

	// notes/dev on the node "local", whose ingress is the whoami named
	// app, with its hostname on NPM (a proxy host)
	spec := &manifest.Spec{App: "notes", Environment: "dev", Node: "local", Image: "notes:1",
		Hostnames: []string{"notes.example.com"}}
	env, err := db.UpsertEnvironment(spec)
	if err != nil {
		t.Fatal(err)
	}
	local, err := db.GetServerByName("local")
	if err != nil || local == nil {
		t.Fatal(err)
	}
	local.IngressHost, local.IngressPort = "app", 80
	if err := db.UpdateServer(local); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveProxyHost(env.ID, "notes.example.com", 1); err != nil {
		t.Fatal(err)
	}
	d := deploy.New(db, nil, deploy.Config{})
	d.SetLoadBalancer(m)

	// The migration starts: NPM behind, deploys still go to it
	settings(func(s *lb.Settings) { s.NPMHTTP, s.NPMHTTPS = "npm-http:8080", "npm:8443" })
	reconcile()
	if st, _ := m.Status(ctx); st.Mode != ModeLive || !st.InSync || st.ContainerState != "running" {
		t.Fatalf("status %+v", st)
	}
	toNPM := func(host string) {
		t.Helper()
		r := fetch(t, lbHost, "https", host, host)
		if r.err != nil || !strings.Contains(r.body, "Name: npm") || r.leaf.Subject.CommonName != "nas.lab.example.com" {
			t.Fatalf("https %s: not NPM's: %+v", host, r)
		}
		r = fetch(t, lbHost, "http", host, host)
		if r.err != nil || !strings.Contains(r.body, "Name: npm-http") || !strings.Contains(r.body, "Host: "+host) {
			t.Fatalf("http %s: not NPM's: %+v", host, r)
		}
		// NPM's own ACME challenges reach it
		r = fetch(t, lbHost, "http", host+"/.well-known/acme-challenge/abc", host)
		if r.err != nil || !strings.Contains(r.body, "Name: npm-http") {
			t.Fatalf("challenge for %s: %+v", host, r)
		}
	}
	toNPM("notes.example.com")
	toNPM("other.example.com")
	if r := fetch(t, lbHost, "https", "notes.example.com", ""); r.err != nil || !strings.Contains(r.body, "Name: npm") {
		t.Fatalf("no SNI: not NPM's: %+v", r)
	}
	t.Log("side by side, no routes: TLS (with and without SNI), HTTP and ACME challenges pass to NPM; NPM's certificate")

	// Moved: Caddy gets a certificate, the next connection goes to it
	mv, err := d.MoveHostname(ctx, "notes.example.com", lb.RouterLB, false, true)
	if err != nil || !mv.Changed || !mv.Loaded {
		t.Fatalf("move: %+v %v", mv, err)
	}
	serial := waitServed(t, lbHost, "notes.example.com", roots)
	t.Logf("moved notes.example.com to the load balancer: served by app, Pebble certificate %s", serial)
	if r := fetch(t, lbHost, "http", "notes.example.com/x", "notes.example.com"); r.status != 308 || r.location != "https://notes.example.com/x" {
		t.Fatalf("http notes.example.com: %+v", r)
	}
	toNPM("other.example.com")
	t.Log("http://notes.example.com redirects to HTTPS; other.example.com still on NPM")

	// And back: NPM again
	if mv, err := d.MoveHostname(ctx, "notes.example.com", lb.RouterNPM, false, true); err != nil || !mv.Changed || !mv.Loaded {
		t.Fatalf("move back: %+v %v", mv, err)
	}
	toNPM("notes.example.com")
	t.Log("moved back: notes.example.com falls through to NPM again")

	// NPM gone, deploys on the load balancer: unknown_host
	move := func() {
		t.Helper()
		if _, err := d.MoveHostname(ctx, "notes.example.com", lb.RouterLB, false, true); err != nil {
			t.Fatal(err)
		}
	}
	move()
	settings(func(s *lb.Settings) { s.Router, s.NPMHTTP, s.NPMHTTPS = lb.RouterLB, "", "" })
	reconcile()
	waitServed(t, lbHost, "notes.example.com", roots)
	unknown := waitUnknown(t, lbHost, "other.example.com")
	if unknown.status != 404 || !slices.Contains(lb.UnknownHostBodies, unknown.body) || unknown.leaf.Subject.CommonName != "" ||
		len(unknown.leaf.DNSNames) != 1 || unknown.leaf.DNSNames[0] != lb.UnknownHostName {
		t.Fatalf("unknown host: %+v", unknown)
	}
	t.Logf("NPM gone, unknown_host 404: other.example.com gets %d %q, certificate for %v from %q",
		unknown.status, unknown.body, unknown.leaf.DNSNames, unknown.leaf.Issuer.CommonName)
	if r := fetch(t, lbHost, "http", "other.example.com", "other.example.com"); r.status != 404 || !slices.Contains(lb.UnknownHostBodies, r.body) {
		t.Fatalf("http unknown host: %+v", r)
	}
	if r := fetch(t, lbHost, "https", "notes.example.com", ""); r.err == nil {
		t.Fatalf("no SNI answered with nosni_default reject: %+v", r)
	} else {
		t.Logf("no SNI, nosni_default reject: %v", r.err)
	}
	// A known hostname's certificate, another Host header: still no app
	if r := fetch(t, lbHost, "https", "other.example.com", "notes.example.com"); r.status != 404 {
		t.Fatalf("Host header of no route: %+v", r)
	}

	settings(func(s *lb.Settings) { s.UnknownHost = lb.UnknownHostReject })
	reconcile()
	if r := fetch(t, lbHost, "https", "other.example.com", "other.example.com"); r.err == nil {
		t.Fatalf("unknown host answered with reject: %+v", r)
	} else {
		t.Logf("unknown_host reject, https: %v", r.err)
	}
	if r := fetch(t, lbHost, "http", "other.example.com", "other.example.com"); r.err == nil {
		t.Fatalf("http unknown host answered with reject: %+v", r)
	} else {
		t.Logf("unknown_host reject, http: %v", r.err)
	}
	waitServed(t, lbHost, "notes.example.com", roots)

	// Off: router npm and no NPM behind, so NPM can have 80 and 443 back
	settings(func(s *lb.Settings) { s.Router = lb.RouterNPM })
	reconcile()
	st, _ := m.Status(ctx)
	if st.Mode != ModeOff || st.ContainerState != "exited" {
		t.Fatalf("status after turning off: %+v", st)
	}
	t.Logf("turned off: %s %s", st.Container, st.ContainerState)
	for _, v := range history(t, m) {
		t.Logf("version %d: %s, accepted %v %s", v.ID, v.Cause, deref(v.Accepted), v.Error)
	}
}

type response struct {
	status   int
	body     string
	location string
	leaf     *x509.Certificate
	err      error
}

// fetch asks the load balancer for scheme://target with a Host header,
// sending sni (none when empty) and trusting any certificate.
func fetch(t *testing.T, lbHost, scheme, target, sni string) response {
	t.Helper()
	port := "80"
	if scheme == "https" {
		port = "443"
	}
	var leaf *x509.Certificate
	c := &http.Client{
		Timeout: 10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
		Transport: &http.Transport{
			DisableKeepAlives: true,
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, network, lbHost+":"+port)
			},
			DialTLSContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				raw, err := (&net.Dialer{}).DialContext(ctx, network, lbHost+":"+port)
				if err != nil {
					return nil, err
				}
				// An empty ServerName sends no SNI
				conn := tls.Client(raw, &tls.Config{ServerName: sni, InsecureSkipVerify: true})
				if err := conn.HandshakeContext(ctx); err != nil {
					raw.Close()
					return nil, err
				}
				leaf = conn.ConnectionState().PeerCertificates[0]
				return conn, nil
			},
		},
	}
	host, path, _ := strings.Cut(target, "/")
	req, _ := http.NewRequest("GET", scheme+"://"+host+"/"+path, nil)
	resp, err := c.Do(req)
	if err != nil {
		return response{err: err}
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return response{status: resp.StatusCode, body: string(body), location: resp.Header.Get("Location"), leaf: leaf}
}

// waitUnknown waits for Caddy's own CA to sign the certificate for
// hostnames with no route.
func waitUnknown(t *testing.T, lbHost, host string) response {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		r := fetch(t, lbHost, "https", host, host)
		if r.err == nil || time.Now().After(deadline) {
			return r
		}
		var opErr *net.OpError
		if !errors.As(r.err, &opErr) && !strings.Contains(r.err.Error(), "tls") {
			return r
		}
		time.Sleep(500 * time.Millisecond)
	}
}
