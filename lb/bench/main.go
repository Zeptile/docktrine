// Command bench is the Go half of lb/bench/bench.sh: it loads configs into
// docktrine-lb the way Docktrine does (lb.Render, then the admin socket)
// and times them, and sets Nginx Proxy Manager up for the baseline. It runs
// in a container on the benchmark's network.
//
//	bench apply -routes N            render N routes, load them, print the time
//	bench live                       time from render to a new route answering
//	bench npm                        log in to NPM, upload a certificate, add bench.test
//	bench serve                      a TCP echo and sink (bench-l4.sh's backend)
//	bench l4                         load plain TCP routes to them
//	bench tcp -addr A -mode M        connection setup, round trips or throughput
//	bench load -url U                GETs until stdin closes, failures counted (failover.sh)
//	bench heap                       the load balancer's heap and resident memory (bench-waf.sh)
//	bench events                     the firewall's event count and rules (bench-waf.sh)
package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"flag"
	"fmt"
	"io"
	"math/big"
	"mime/multipart"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/lb"
)

func main() {
	if len(os.Args) < 2 {
		fail("usage: bench apply|live|npm|serve|l4|tcp|load|heap|events [flags]")
	}
	var err error
	switch os.Args[1] {
	case "apply":
		err = apply(os.Args[2:])
	case "live":
		err = live(os.Args[2:])
	case "npm":
		err = setupNPM(os.Args[2:])
	case "serve":
		err = serve(os.Args[2:])
	case "l4":
		err = l4(os.Args[2:])
	case "tcp":
		err = tcpBench(os.Args[2:])
	case "load":
		err = load(os.Args[2:])
	case "heap":
		err = heap(os.Args[2:])
	case "events":
		err = wafEvents(os.Args[2:])
	default:
		err = fmt.Errorf("unknown command %q", os.Args[1])
	}
	if err != nil {
		fail(err.Error())
	}
}

func fail(msg string) {
	fmt.Fprintln(os.Stderr, "bench:", msg)
	os.Exit(1)
}

// routes are bench.test plus n-1 others, all to backend, with HTTPS
func routes(n int, backend string, extra ...string) []lb.Route {
	var out []lb.Route
	add := func(host string) {
		out = append(out, lb.Route{ID: int64(len(out) + 1), Name: host, Kind: lb.KindHTTP,
			Hostnames: []string{host}, Backends: []lb.Backend{{Address: backend}},
			TLS: lb.TLSAuto, Source: lb.SourceCustom, Enabled: true})
	}
	add("bench.test")
	for i := 1; i < n; i++ {
		add(fmt.Sprintf("r%05d.bench.test", i))
	}
	for _, h := range extra {
		add(h)
	}
	return out
}

// addWAF puts a docktrine_waf handler after each route's
// docktrine_traffic, when WAF is set (detect or block): Docktrine doesn't
// render one yet. WAF_BODY_LIMIT sets its body limit; WAF_DISTINCT=1 gives
// every route a setting of its own (and so a WAF of its own), by giving
// each a body limit one byte apart.
func addWAF(c map[string]any) error {
	mode := os.Getenv("WAF")
	if mode == "" {
		return nil
	}
	limit := 128 << 10
	if s := os.Getenv("WAF_BODY_LIMIT"); s != "" {
		if _, err := fmt.Sscan(s, &limit); err != nil {
			return fmt.Errorf("WAF_BODY_LIMIT: %w", err)
		}
	}
	distinct := os.Getenv("WAF_DISTINCT") == "1"
	var walk func(v any)
	walk = func(v any) {
		switch v := v.(type) {
		case map[string]any:
			for k, x := range v {
				if hs, ok := x.([]any); ok && k == "handle" {
					var out []any
					for _, h := range hs {
						out = append(out, h)
						m, _ := h.(map[string]any)
						if m == nil || m["handler"] != "docktrine_traffic" {
							continue
						}
						route, _ := m["route"].(string)
						l := limit
						if distinct {
							var n int
							fmt.Sscan(route, &n)
							l += n
						}
						out = append(out, map[string]any{"handler": "docktrine_waf", "route": route, "mode": mode, "body_limit": l})
					}
					v[k] = out
				}
				walk(v[k])
			}
		case []any:
			for _, x := range v {
				walk(x)
			}
		}
	}
	walk(c)
	return nil
}

// render renders like Docktrine, with Caddy's own CA as the only issuer:
// the hostnames aren't real, and issuing isn't what's measured
// curves, when set, limits the key exchanges Caddy offers (e.g. x25519, to
// compare without its post-quantum default)
var curves []string

func render(rs []lb.Route) ([]byte, error) {
	s := lb.DefaultSettings()
	s.Router = lb.RouterLB
	// NO_TRAFFIC=1 leaves counting out, to compare
	s.Traffic = os.Getenv("NO_TRAFFIC") == ""
	// LIMITS=N gives every route N rate limits no benchmark reaches
	if n, _ := strconv.Atoi(os.Getenv("LIMITS")); n > 0 {
		s.RateLimits = true
		for i := range rs {
			for j := range n {
				rs[i].Options.RateLimits = append(rs[i].Options.RateLimits, lb.RateLimit{Path: "/products",
					Requests: 1_000_000, Per: lb.Duration(time.Duration(j+1) * time.Minute), Mode: lb.FirewallBlock})
			}
		}
	}
	config, err := lb.Render(rs, nil, s)
	if err != nil {
		return nil, err
	}
	var c map[string]any
	if err := json.Unmarshal(config, &c); err != nil {
		return nil, err
	}
	apps, _ := c["apps"].(map[string]any)
	tlsApp, _ := apps["tls"].(map[string]any)
	if tlsApp == nil {
		tlsApp = map[string]any{}
		apps["tls"] = tlsApp
	}
	tlsApp["automation"] = map[string]any{"policies": []any{
		map[string]any{"issuers": []any{map[string]any{"module": "internal"}}},
	}}
	if err := addWAF(c); err != nil {
		return nil, err
	}
	if len(curves) > 0 {
		httpApp, _ := apps["http"].(map[string]any)
		servers, _ := httpApp["servers"].(map[string]any)
		for _, srv := range servers {
			policies, _ := srv.(map[string]any)["tls_connection_policies"].([]any)
			for _, cp := range policies {
				cp.(map[string]any)["curves"] = curves
			}
		}
	}
	return json.Marshal(c)
}

func apply(args []string) error {
	fs := flag.NewFlagSet("apply", flag.ExitOnError)
	n := fs.Int("routes", 1, "routes to load")
	backend := fs.String("backend", "backend:80", "where every route goes")
	socket := fs.String("socket", lb.AdminSocket, "docktrine-lb's admin socket")
	curveList := fs.String("curves", "", "comma-separated key exchanges Caddy offers (default: Caddy's)")
	fs.Parse(args)
	if *curveList != "" {
		curves = strings.Split(*curveList, ",")
	}

	start := time.Now()
	config, err := render(routes(*n, *backend))
	if err != nil {
		return err
	}
	rendered := time.Since(start)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	loadStart := time.Now()
	if err := lb.NewAdminClient(*socket).Load(ctx, config); err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(map[string]any{
		"routes": *n, "bytes": len(config),
		"render_ms": ms(rendered), "load_ms": ms(time.Since(loadStart)),
	})
}

// live: the time from rendering a config with a new route to the route
// answering through the load balancer, which is what a deploy waits for
// once it has written its route
func live(args []string) error {
	fs := flag.NewFlagSet("live", flag.ExitOnError)
	n := fs.Int("routes", 1, "routes already there")
	backend := fs.String("backend", "backend:80", "where every route goes")
	socket := fs.String("socket", lb.AdminSocket, "docktrine-lb's admin socket")
	target := fs.String("target", "lb:443", "the load balancer's HTTPS address")
	fs.Parse(args)

	host := fmt.Sprintf("new-%d.bench.test", time.Now().UnixNano())
	client := &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true, ServerName: host},
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, *target)
		},
		DisableKeepAlives: true,
	}}
	start := time.Now()
	config, err := render(routes(*n, *backend, host))
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := lb.NewAdminClient(*socket).Load(ctx, config); err != nil {
		return err
	}
	loaded := time.Since(start)
	for ctx.Err() == nil {
		resp, err := client.Get("https://" + host + "/")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == 200 {
				return json.NewEncoder(os.Stdout).Encode(map[string]any{
					"routes": *n, "loaded_ms": ms(loaded), "live_ms": ms(time.Since(start)),
				})
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	return fmt.Errorf("%s never answered", host)
}

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

// setupNPM adds bench.test to NPM as Docktrine would, with an uploaded
// certificate instead of Let's Encrypt, and HTTP/2 on
func setupNPM(args []string) error {
	fs := flag.NewFlagSet("npm", flag.ExitOnError)
	url := fs.String("url", "http://npm:81", "NPM's admin API")
	email := fs.String("email", "", "NPM user")
	password := fs.String("password", "", "its password")
	backend := fs.String("backend", "backend:80", "where bench.test goes")
	fs.Parse(args)

	host, portStr, err := net.SplitHostPort(*backend)
	if err != nil {
		return err
	}
	var port int
	fmt.Sscan(portStr, &port)

	// NPM takes a while to migrate its database on the first start
	var token string
	deadline := time.Now().Add(3 * time.Minute)
	for {
		var out struct{ Token string }
		err = call(*url+"/api/tokens", "", map[string]string{"identity": *email, "secret": *password}, &out)
		if err == nil && out.Token != "" {
			token = out.Token
			break
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("signing in to NPM: %v", err)
		}
		time.Sleep(2 * time.Second)
	}

	var cert struct{ ID int64 }
	if err := call(*url+"/api/nginx/certificates", token, map[string]any{"provider": "other", "nice_name": "bench"}, &cert); err != nil {
		return fmt.Errorf("creating the certificate: %w", err)
	}
	certPEM, keyPEM, err := selfSigned("bench.test")
	if err != nil {
		return err
	}
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	for name, data := range map[string][]byte{"certificate": certPEM, "certificate_key": keyPEM} {
		w, _ := mw.CreateFormFile(name, name+".pem")
		w.Write(data)
	}
	mw.Close()
	req, _ := http.NewRequest("POST", fmt.Sprintf("%s/api/nginx/certificates/%d/upload", *url, cert.ID), &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+token)
	if err := send(req, nil); err != nil {
		return fmt.Errorf("uploading the certificate: %w", err)
	}

	return call(*url+"/api/nginx/proxy-hosts", token, map[string]any{
		"domain_names": []string{"bench.test"}, "forward_scheme": "http",
		"forward_host": host, "forward_port": port, "certificate_id": cert.ID,
		"ssl_forced": false, "http2_support": true, "hsts_enabled": false, "hsts_subdomains": false,
		"block_exploits": false, "caching_enabled": false, "allow_websocket_upgrade": true,
		"access_list_id": 0, "advanced_config": "", "meta": map[string]any{}, "locations": []any{},
	}, nil)
}

func call(url, token string, in, out any) error {
	b, _ := json.Marshal(in)
	req, _ := http.NewRequest("POST", url, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	return send(req, out)
}

func send(req *http.Request, out any) error {
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return fmt.Errorf("%s %s: %d %s", req.Method, req.URL.Path, resp.StatusCode, b)
	}
	if out != nil {
		return json.Unmarshal(b, out)
	}
	return nil
}

func selfSigned(host string) ([]byte, []byte, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: host},
		DNSNames: []string{host}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, err
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), nil
}
