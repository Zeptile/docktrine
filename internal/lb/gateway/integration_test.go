package gateway

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/client"
)

// TestAgainstDocker runs the manager against the real docktrine-lb image on
// Docker, with Pebble as the ACME CA: it deploys the container, gets a
// certificate, survives restarts, a removed container and an upgrade
// without reloading, keeps serving through a refused config, and reverts,
// goes to safe mode and resumes. lb/test-gateway.sh sets up the images,
// Pebble, a whoami backend named app, and the network, and runs it as root
// next to them with the Docker socket.
func TestAgainstDocker(t *testing.T) {
	image, image2 := os.Getenv("DOCKTRINE_LB_TEST_IMAGE"), os.Getenv("DOCKTRINE_LB_TEST_IMAGE2")
	network, prefix := os.Getenv("DOCKTRINE_LB_TEST_NETWORK"), os.Getenv("DOCKTRINE_LB_TEST_PREFIX")
	if image == "" || image2 == "" || network == "" || prefix == "" {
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
		// Put in the data volume by the script
		ACMERoots: "/data/pebble.minica.pem",
	}
	docker, err := client.NewClientWithOpts(client.WithHost(opts.DockerHost), client.WithAPIVersionNegotiation())
	if err != nil {
		t.Fatal(err)
	}
	_, db, _, _ := setup(t)
	turnOn(t, db)
	addRoute(t, db, "app.example.com")
	roots := pebbleRoots(t)

	versions := func() int { return len(history(t, New(db, opts, nil, nil))) }
	reconcile := func(m *Manager, cause string) {
		t.Helper()
		if err := m.Reconcile(ctx, cause); err != nil {
			t.Fatal(err)
		}
	}
	m := New(db, opts, nil, nil)

	// Deploys the container and loads the config
	reconcile(m, "route:1")
	serial := waitServed(t, opts.Container, "app.example.com", roots)
	t.Logf("deployed %s, served app.example.com with Pebble certificate %s", image, serial)
	st, err := m.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !st.InSync || st.ContainerState != "running" || st.Image != image || st.Mode != ModeLive {
		t.Fatalf("status %+v", st)
	}

	// Restarted: Caddy resumes its config, nothing to load
	if err := docker.ContainerRestart(ctx, opts.Container, container.StopOptions{}); err != nil {
		t.Fatal(err)
	}
	waitAdmin(t, m)
	reconcile(m, CauseReconcile)
	if n := versions(); n != 1 {
		t.Fatalf("reloaded after a restart: %d versions", n)
	}
	if s := waitServed(t, opts.Container, "app.example.com", roots); s != serial {
		t.Fatalf("new certificate after a restart: %s", s)
	}
	t.Log("restart: config resumed, same certificate, nothing reloaded")

	// Stopped (down during a deploy): started again by the next reconcile
	if err := docker.ContainerStop(ctx, opts.Container, container.StopOptions{}); err != nil {
		t.Fatal(err)
	}
	addRoute(t, db, "two.example.com")
	reconcile(m, "route:2")
	if n := versions(); n != 2 {
		t.Fatalf("%d versions after a deploy to a stopped instance", n)
	}
	waitServed(t, opts.Container, "two.example.com", roots)
	t.Log("stopped instance: started again and loaded the new route")

	// Removed: recreated from the volumes, no reload
	if err := docker.ContainerRemove(ctx, opts.Container, container.RemoveOptions{Force: true}); err != nil {
		t.Fatal(err)
	}
	reconcile(m, CauseReconcile)
	if n := versions(); n != 2 {
		t.Fatalf("reloaded after the container was removed: %d versions", n)
	}
	if s := waitServed(t, opts.Container, "app.example.com", roots); s != serial {
		t.Fatalf("new certificate after the container was recreated: %s", s)
	}
	t.Log("removed container: recreated, config and certificate resumed from /data")

	// Upgrade: a container swap to the new image, Caddy resumes from /data
	opts2 := opts
	opts2.Image = image2
	m = New(db, opts2, nil, nil)
	reconcile(m, CauseReconcile)
	if st, _ := m.Status(ctx); st.Image != image2 || !st.InSync {
		t.Fatalf("after the upgrade: %+v", st)
	}
	if n := versions(); n != 2 {
		t.Fatalf("reloaded on upgrade: %d versions", n)
	}
	if s := waitServed(t, opts.Container, "app.example.com", roots); s != serial {
		t.Fatalf("new certificate after the upgrade: %s", s)
	}
	t.Logf("upgraded to %s: same config, same certificate", image2)

	// A config Caddy refuses: recorded, and the old one keeps serving
	bad := opts2
	bad.ACMERoots = "/data/missing.pem"
	mBad := New(db, bad, nil, nil)
	addRoute(t, db, "three.example.com")
	err = mBad.Reconcile(ctx, "route:3")
	if err == nil {
		t.Fatal("a config Caddy refuses was reported as loaded")
	}
	t.Logf("refused: %v", err)
	if err := mBad.Reconcile(ctx, CauseReconcile); err != nil {
		t.Fatal(err)
	}
	h := history(t, m)
	if len(h) != 3 || h[0].Accepted == nil || *h[0].Accepted {
		t.Fatalf("history after a refusal: %+v", h)
	}
	waitServed(t, opts.Container, "two.example.com", roots)
	if st, _ := mBad.Status(ctx); st.Instance.Status != lb.InstanceRefused || st.InSync {
		t.Fatalf("status after a refusal: %+v", st)
	}

	// Revert to version 1: only app.example.com, pinned
	if _, err := m.Revert(ctx, 1, nil); err != nil {
		t.Fatal(err)
	}
	reconcile(m, CauseReconcile)
	if st, _ := m.Status(ctx); st.Mode != ModeReverted || !st.InSync {
		t.Fatalf("status after revert: %+v", st)
	}
	waitServed(t, opts.Container, "app.example.com", roots)
	if _, err := get(opts.Container, "two.example.com", roots); err == nil {
		t.Fatal("two.example.com still served after reverting to version 1")
	}
	t.Log("reverted to version 1 and pinned: the loop leaves it alone")

	// Safe mode: no system routes yet (step 4), so no app is served
	if _, err := m.SafeMode(ctx); err != nil {
		t.Fatal(err)
	}
	if body, err := get(opts.Container, "app.example.com", roots); err == nil && strings.Contains(body, "Name: app") {
		t.Fatal("an app is still served in safe mode")
	}
	if st, _ := m.Status(ctx); st.Mode != ModeSafe {
		t.Fatalf("mode %s", st.Mode)
	}
	t.Log("safe mode: apps down")

	// Resume: everything the routes say
	if err := m.Resume(ctx); err != nil {
		t.Fatal(err)
	}
	for _, host := range []string{"app.example.com", "two.example.com", "three.example.com"} {
		waitServed(t, opts.Container, host, roots)
	}
	if st, _ := m.Status(ctx); st.Mode != ModeLive || !st.InSync {
		t.Fatalf("status after resume: %+v", st)
	}
	for _, v := range history(t, m) {
		t.Logf("version %d: %s, accepted %v %s", v.ID, v.Cause, deref(v.Accepted), v.Error)
	}
}

func deref(b *bool) any {
	if b == nil {
		return nil
	}
	return *b
}

// pebbleRoots trusts the root Pebble issues from (it makes a new one each
// time it starts).
func pebbleRoots(t *testing.T) *x509.CertPool {
	c := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
	}}
	resp, err := c.Get("https://pebble:15000/roots/0")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	pem, _ := io.ReadAll(resp.Body)
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		t.Fatalf("Pebble's root: %s", pem)
	}
	return pool
}

// get asks the load balancer for host over HTTPS, checking its certificate
// against Pebble's root, and returns the body and the leaf's serial.
func get(lbHost, host string, roots *x509.CertPool) (string, error) {
	c := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{
		TLSClientConfig:   &tls.Config{RootCAs: roots, ServerName: host},
		DisableKeepAlives: true,
	}}
	req, _ := http.NewRequest("GET", "https://"+lbHost+"/", nil)
	req.Host = host
	resp, err := c.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		return string(body), &lb.AdminError{Status: resp.StatusCode, Message: string(body)}
	}
	return string(body) + "\nserial " + resp.TLS.PeerCertificates[0].SerialNumber.String(), nil
}

// waitServed waits until host is served by whoami with a certificate from
// Pebble, and returns the certificate's serial.
func waitServed(t *testing.T, lbHost, host string, roots *x509.CertPool) string {
	t.Helper()
	deadline := time.Now().Add(90 * time.Second)
	for {
		body, err := get(lbHost, host, roots)
		if err == nil && strings.Contains(body, "Name: app") {
			return body[strings.LastIndex(body, "serial ")+7:]
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s not served: %v %s", host, err, body)
		}
		time.Sleep(time.Second)
	}
}

func waitAdmin(t *testing.T, m *Manager) {
	t.Helper()
	if _, err := m.runningHash(context.Background(), true); err != nil {
		t.Fatal(err)
	}
}
