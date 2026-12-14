package gateway

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/client"
	"github.com/docker/docker/pkg/stdcopy"
)

// TestTCPTLSAgainstDocker runs TLS for tcp routes against the real
// docktrine-lb image, with a Pebble that validates for real (HTTP-01 on
// port 80, names resolved by pebble-challtestsrv to the load balancer):
// Postgres behind termination with an automatic certificate, reached by
// psql 18 with sslmode=verify-full by SSLRequest and by direct TLS; a TLS
// service passed through by SNI on 443 next to an HTTP route and the NPM
// fall-through, and on another port next to a route ending TLS with an
// uploaded certificate; the PROXY protocol v1 and v2; certificate checks
// and alerts for tcp hostnames; and Connect. Its echo servers run in the
// test's own container (alias tester). lb/test-gateway.sh runs it.
func TestTCPTLSAgainstDocker(t *testing.T) {
	image, network, prefix := os.Getenv("DOCKTRINE_LB_TEST_IMAGE"), os.Getenv("DOCKTRINE_LB_TEST_NETWORK"), os.Getenv("DOCKTRINE_LB_TEST_PREFIX")
	if image == "" || network == "" || prefix == "" || os.Getenv("DOCKTRINE_LB_TEST_STRICT_PEBBLE") == "" {
		t.Skip("needs Docker, the docktrine-lb image, Postgres and a strict Pebble: see lb/test-gateway.sh")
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
	roots := pebbleRoots(t)
	rootPEM := pebbleRootPEM(t)

	// The backends: a TLS service (passed through) and a reader of PROXY
	// headers, here; Postgres in its own container
	backendCert, backendKey := shortCert(t, "secure.example.test", 300*24*time.Hour)
	pair, err := tls.X509KeyPair([]byte(backendCert), []byte(backendKey))
	if err != nil {
		t.Fatal(err)
	}
	tlsBackend, err := tls.Listen("tcp", ":9443", &tls.Config{Certificates: []tls.Certificate{pair}})
	if err != nil {
		t.Fatal(err)
	}
	defer tlsBackend.Close()
	go serve(tlsBackend, func(c net.Conn) {
		tc := c.(*tls.Conn)
		if tc.Handshake() == nil {
			fmt.Fprintf(c, "tls backend, sni %s\n", tc.ConnectionState().ServerName)
		}
	})
	proxyBackend, err := net.Listen("tcp", ":9001")
	if err != nil {
		t.Fatal(err)
	}
	defer proxyBackend.Close()
	go serve(proxyBackend, func(c net.Conn) { fmt.Fprintln(c, readProxyHeader(c)) })

	// An uploaded certificate for b, close to expiry
	bCert, bKey := shortCert(t, "b.example.test", 10*24*time.Hour)
	b, err := lb.ParseCertificate("b", bCert, bKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SaveLBCertificate(b, []byte("sealed:"+b.KeyPEM)); err != nil {
		t.Fatal(err)
	}

	s, _ := db.GetLBSettings()
	s.Router, s.NPMHTTP, s.NPMHTTPS = lb.RouterLB, "npm-http:8080", "npm:8443"
	if err := lb.ValidateSettings(s); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveLBSettings(s); err != nil {
		t.Fatal(err)
	}
	route := func(r lb.Route) *lb.Route {
		t.Helper()
		r.Source, r.Enabled = lb.SourceCustom, true
		if err := lb.Validate(&r); err != nil {
			t.Fatalf("%s: %v", r.Name, err)
		}
		if err := db.SaveLBRoute(&r); err != nil {
			t.Fatal(err)
		}
		return &r
	}
	addRoute(t, db, "app.example.test")
	pg := route(lb.Route{Name: "pg", Kind: lb.KindTCP, ListenPort: 5432, Hostnames: []string{"db.example.test"},
		TLS: lb.TLSAuto, Options: lb.Options{StartTLS: lb.StartTLSPostgres}, Backends: []lb.Backend{{Address: "postgres:5432"}}})
	route(lb.Route{Name: "secure", Kind: lb.KindTCP, ListenPort: 443, Hostnames: []string{"secure.example.test"},
		TLS: lb.TLSPassthrough, Backends: []lb.Backend{{Address: "tester:9443"}}})
	route(lb.Route{Name: "a", Kind: lb.KindTCP, ListenPort: 7443, Hostnames: []string{"a.example.test"},
		TLS: lb.TLSPassthrough, Backends: []lb.Backend{{Address: "tester:9443"}}})
	route(lb.Route{Name: "b", Kind: lb.KindTCP, ListenPort: 7443, Hostnames: []string{"b.example.test"},
		TLS: "certificate:" + itoa(b.ID), Options: lb.Options{ProxyProtocol: lb.ProxyProtocolV1}, Backends: []lb.Backend{{Address: "tester:9001"}}})
	route(lb.Route{Name: "v2", Kind: lb.KindTCP, ListenPort: 7002,
		Options: lb.Options{ProxyProtocol: lb.ProxyProtocolV2}, Backends: []lb.Backend{{Address: "tester:9001"}}})
	if err := m.Reconcile(ctx, CauseReconcile); err != nil {
		t.Fatal(err)
	}
	if st, _ := m.Status(ctx); st.Mode != ModeLive || !st.InSync {
		t.Fatalf("status %+v", st)
	}

	// Every name Pebble looks up is the load balancer
	lbIPs, err := net.LookupHost(lbHost)
	if err != nil {
		t.Fatal(err)
	}
	lbIP := lbIPs[0]
	setDefaultIP(t, lbIP)
	tester := ownIP(t, lbIP)

	// Postgres: Caddy gets db's certificate from Pebble, which checks
	// HTTP-01 on port 80 though only a tcp route has the name
	deadline := time.Now().Add(120 * time.Second)
	for {
		leaf, err := HandshakeLeaf(ctx, lbHost+":5432", "db.example.test", true)
		if err == nil && strings.Contains(leaf.Issuer.CommonName, "Pebble") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("db.example.test never got Pebble's certificate: %v", err)
		}
		time.Sleep(2 * time.Second)
	}
	for _, mode := range []string{"postgres", "direct"} {
		out := psql(t, network, lbIP, rootPEM, mode)
		if !strings.Contains(out, "through the gateway") {
			t.Fatalf("psql, sslnegotiation=%s: %s", mode, out)
		}
		t.Logf("psql 18 sslmode=verify-full sslnegotiation=%s: %s", mode, strings.TrimSpace(out))
	}
	if !lbLogged(t, lbHost, `"challenge_type":"http-01"`, "db.example.test") {
		t.Error("no HTTP-01 challenge for db.example.test in Caddy's log")
	}

	// 443: by SNI to the passed-through service, the HTTP route, and NPM
	// for the rest
	if got := tlsLine(t, lbHost+":443", "secure.example.test"); got != "tls backend, sni secure.example.test" {
		t.Fatalf("443 passthrough: %q", got)
	}
	if body, err := get(lbHost, "app.example.test", roots); err != nil || !strings.Contains(body, "Name: app") {
		// Pebble's certificate for app takes a moment too
		waitServed(t, lbHost, "app.example.test", roots)
	}
	if r := fetch(t, lbHost, "https", "other.example.test", "other.example.test"); r.err != nil || !strings.Contains(r.body, "Name: npm") {
		t.Fatalf("443, unknown SNI: not NPM's: %+v", r)
	}
	t.Log("443: secure.example.test passed through, app.example.test to the HTTP route, other names to NPM")

	// 7443: passthrough and an uploaded certificate by SNI; PROXY v1
	if got := tlsLine(t, lbHost+":7443", "a.example.test"); got != "tls backend, sni a.example.test" {
		t.Fatalf("7443 passthrough: %q", got)
	}
	conn, err := tls.Dial("tcp", lbHost+":7443", &tls.Config{ServerName: "b.example.test", InsecureSkipVerify: true})
	if err != nil {
		t.Fatal(err)
	}
	line, _ := bufio.NewReader(conn).ReadString('\n')
	leaf := conn.ConnectionState().PeerCertificates[0]
	conn.Close()
	if leaf.Subject.CommonName != "b.example.test" || !strings.HasPrefix(line, "v1 PROXY TCP4 "+tester+" ") {
		t.Fatalf("7443 b: certificate %s, %q", leaf.Subject.CommonName, line)
	}
	if c, err := tls.Dial("tcp", lbHost+":7443", &tls.Config{ServerName: "c.example.test", InsecureSkipVerify: true}); err == nil {
		c.Close()
		t.Fatal("7443: an unknown SNI should be closed")
	}
	t.Logf("7443: a passed through, b ended with the uploaded certificate, backend got %q", strings.TrimSpace(line))

	// 7002: plain, PROXY v2
	plain, err := net.DialTimeout("tcp", lbHost+":7002", 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	line, _ = bufio.NewReader(plain).ReadString('\n')
	plain.Close()
	if strings.TrimSpace(line) != "v2 from "+tester {
		t.Fatalf("7002: %q", line)
	}
	t.Logf("7002: backend got %q", strings.TrimSpace(line))

	// The certificate check reads tcp hostnames on their own port
	list, err := m.CheckCertificates(ctx)
	if err != nil {
		t.Fatal(err)
	}
	served := map[string]lb.ServedCertificate{}
	for _, c := range list {
		served[c.Hostname] = c
		t.Logf("checked %s on %d: issuer %q, uploaded %v, missing %v %s", c.Hostname, c.Port, c.Issuer, c.CertificateID, c.Missing, c.Error)
	}
	if c := served["db.example.test"]; c.Port != 5432 || c.Missing || !strings.Contains(c.Issuer, "Pebble") {
		t.Errorf("db.example.test: %+v", c)
	}
	if c := served["b.example.test"]; c.Port != 7443 || c.CertificateID == nil || *c.CertificateID != b.ID {
		t.Errorf("b.example.test: %+v", c)
	}
	if _, ok := served["secure.example.test"]; ok {
		t.Error("a passed-through hostname isn't the load balancer's to check")
	}
	alerts := openAlerts(t, db)
	if a, ok := alerts[AlertCertExpiry+" b.example.test"]; !ok {
		t.Fatalf("no expiry alert for b: %+v", alerts)
	} else {
		t.Logf("alert: %s", a.Message)
	}

	// Connect: the backend dialed, and the handshake through the gateway
	pc := m.Connect(ctx, pg, "")
	if len(pc.Backends) != 1 || !pc.Backends[0].OK || pc.Certificate == nil || pc.Certificate.Missing || !strings.Contains(pc.Certificate.Issuer, "Pebble") {
		t.Fatalf("connect: %+v %+v", pc, pc.Certificate)
	}
	broken := *pg
	broken.Backends = []lb.Backend{{Address: "postgres:1"}}
	if pc := m.Connect(ctx, &broken, ""); pc.Backends[0].OK {
		t.Fatalf("connect to a closed port: %+v", pc.Backends)
	}
	t.Logf("connect: backend %s in %d ms, TLS %v from %s", pc.Backends[0].Address, pc.Backends[0].Millis, pc.Certificate.Names, pc.Certificate.Issuer)
}

func serve(l net.Listener, handle func(net.Conn)) {
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		go func() {
			defer c.Close()
			_ = c.SetDeadline(time.Now().Add(10 * time.Second))
			handle(c)
		}()
	}
}

// readProxyHeader reads a PROXY protocol header: "v1 <the line>", or for
// v2 "v2 from <source address>".
func readProxyHeader(c net.Conn) string {
	r := bufio.NewReader(c)
	sig, err := r.Peek(12)
	if err != nil {
		return "no header: " + err.Error()
	}
	if bytes.HasPrefix(sig, []byte("PROXY ")) {
		line, _ := r.ReadString('\n')
		return "v1 " + strings.TrimSpace(line)
	}
	if !bytes.Equal(sig, []byte("\r\n\r\n\x00\r\nQUIT\n")) {
		return fmt.Sprintf("no header: %q", sig)
	}
	head := make([]byte, 16)
	if _, err := io.ReadFull(r, head); err != nil {
		return err.Error()
	}
	body := make([]byte, binary.BigEndian.Uint16(head[14:16]))
	if _, err := io.ReadFull(r, body); err != nil {
		return err.Error()
	}
	if head[13]>>4 != 1 || len(body) < 12 {
		return fmt.Sprintf("v2, family %x", head[13])
	}
	return "v2 from " + net.IP(body[0:4]).String()
}

// tlsLine does a TLS handshake as sni and reads one line.
func tlsLine(t *testing.T, address, sni string) string {
	t.Helper()
	conn, err := tls.DialWithDialer(&net.Dialer{Timeout: 5 * time.Second}, "tcp", address, &tls.Config{ServerName: sni, InsecureSkipVerify: true})
	if err != nil {
		t.Fatalf("%s as %s: %v", address, sni, err)
	}
	defer conn.Close()
	line, _ := bufio.NewReader(conn).ReadString('\n')
	return strings.TrimSpace(line)
}

func pebbleRootPEM(t *testing.T) string {
	t.Helper()
	c := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	resp, err := c.Get("https://pebble:15000/roots/0")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return string(b)
}

// setDefaultIP makes challtestsrv answer every A query with ip.
func setDefaultIP(t *testing.T, ip string) {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"ip": ip})
	resp, err := http.Post("http://challtestsrv:8055/set-default-ipv4", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("set-default-ipv4: %s", resp.Status)
	}
}

// ownIP is this container's address, as the load balancer at lbIP sees it.
func ownIP(t *testing.T, lbIP string) string {
	t.Helper()
	c, err := net.Dial("udp", lbIP+":9")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	return c.LocalAddr().(*net.UDPAddr).IP.String()
}

func dockerClient(t *testing.T) *client.Client {
	t.Helper()
	cli, err := client.NewClientWithOpts(client.WithHost("unix://"+database.LocalDockerSocket), client.WithAPIVersionNegotiation())
	if err != nil {
		t.Fatal(err)
	}
	return cli
}

// psql runs psql 18 in a container, connecting to db.example.test (the
// load balancer) with sslmode=verify-full against Pebble's root.
func psql(t *testing.T, netName, lbIP, rootPEM, negotiation string) string {
	t.Helper()
	ctx := context.Background()
	cli := dockerClient(t)
	defer cli.Close()
	conninfo := "host=db.example.test port=5432 user=postgres dbname=postgres sslmode=verify-full sslrootcert=/tmp/root.pem sslnegotiation=" + negotiation
	created, err := cli.ContainerCreate(ctx, &container.Config{
		Image: "postgres:18-alpine",
		Env:   []string{"PGPASSWORD=secret", "ROOT=" + rootPEM},
		Cmd: []string{"sh", "-c", `printf '%s' "$ROOT" > /tmp/root.pem && psql "` + conninfo +
			`" -tAc "select 'through the gateway, ' || version()"`},
	}, &container.HostConfig{ExtraHosts: []string{"db.example.test:" + lbIP}},
		&network.NetworkingConfig{EndpointsConfig: map[string]*network.EndpointSettings{netName: {}}}, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	defer cli.ContainerRemove(ctx, created.ID, container.RemoveOptions{Force: true})
	if err := cli.ContainerStart(ctx, created.ID, container.StartOptions{}); err != nil {
		t.Fatal(err)
	}
	waitC, errC := cli.ContainerWait(ctx, created.ID, container.WaitConditionNotRunning)
	select {
	case <-waitC:
	case err := <-errC:
		t.Fatal(err)
	case <-time.After(60 * time.Second):
		t.Fatal("psql didn't finish")
	}
	logs, err := cli.ContainerLogs(ctx, created.ID, container.LogsOptions{ShowStdout: true, ShowStderr: true})
	if err != nil {
		t.Fatal(err)
	}
	defer logs.Close()
	var out bytes.Buffer
	_, _ = stdcopy.StdCopy(&out, &out, logs)
	return out.String()
}

// lbLogged reports whether one line of the load balancer's log has every
// one of parts.
func lbLogged(t *testing.T, name string, parts ...string) bool {
	t.Helper()
	cli := dockerClient(t)
	defer cli.Close()
	logs, err := cli.ContainerLogs(context.Background(), name, container.LogsOptions{ShowStdout: true, ShowStderr: true})
	if err != nil {
		t.Fatal(err)
	}
	defer logs.Close()
	var out bytes.Buffer
	_, _ = stdcopy.StdCopy(&out, &out, logs)
	for _, line := range strings.Split(out.String(), "\n") {
		all := true
		for _, p := range parts {
			all = all && strings.Contains(line, p)
		}
		if all {
			return true
		}
	}
	return false
}
