package lb

import (
	"encoding/json"
	"strings"
	"testing"
)

// Two private services on 5432 and a public route on 5432: each service on
// its own gateway port, none of them opened by the firewall.
func TestServicesRender(t *testing.T) {
	db := GeneratedServiceRoute("shop-db", "prod", 1, KindTCP, 5432, "10.88.255.254:5432", 20000, "10.88.0.17:40000")
	db.Backends = append(db.Backends, Backend{Address: "10.88.0.18:40000"})
	db.Options.Health = &Health{}
	other := GeneratedServiceRoute("blog-db", "prod", 2, KindTCP, 5432, "10.88.255.253:5432", 20001, "10.88.0.18:40001")
	dns := GeneratedServiceRoute("dns", "prod", 3, KindUDP, 53, "10.88.255.252:53", 20002, "10.88.0.17:40002")
	public := l4Route(4, "public-db", KindTCP, 5432, "10.88.0.17:40003")
	routes := []Route{db, other, dns, public}
	for i := range routes {
		if err := Validate(&routes[i]); err != nil {
			t.Fatalf("%s: %v", routes[i].Name, err)
		}
	}
	for i, r := range routes {
		if err := CheckConflicts(r, append(append([]Route{}, routes[:i]...), routes[i+1:]...)); err != nil {
			t.Errorf("%s: %v", r.Name, err)
		}
	}

	// Network off: nothing redirects to them, so they aren't loaded
	s := DefaultSettings()
	out, err := Render(routes, nil, s)
	if err != nil {
		t.Fatal(err)
	}
	if p, _ := ConfigServicePorts(out); len(p) != 0 {
		t.Errorf("network off: services on %v", p)
	}

	s.Network = "10.88.0.0/16"
	out, err = Render(routes, nil, s)
	if err != nil {
		t.Fatal(err)
	}
	if p, _ := ConfigPorts(out); strings.Join(p, " ") != "tcp/5432" {
		t.Errorf("ports %v: the firewall opens services' ports", p)
	}
	if p, _ := ConfigServicePorts(out); strings.Join(p, " ") != "tcp/20000 tcp/20001 udp/20002" {
		t.Errorf("service ports %v", p)
	}
	var cfg struct {
		Apps struct {
			Layer4 struct {
				Servers map[string]json.RawMessage
			}
		}
	}
	if err := json.Unmarshal(out, &cfg); err != nil {
		t.Fatal(err)
	}
	servers := cfg.Apps.Layer4.Servers
	if len(servers) != 4 {
		t.Fatalf("servers %v", servers)
	}
	svc := string(servers["tcp-20000-service"])
	for _, want := range []string{`"tcp/:20000"`, `10.88.0.17:40000`, `10.88.0.18:40000`, `"health_checks"`} {
		if !strings.Contains(svc, want) {
			t.Errorf("tcp-20000-service lacks %s: %s", want, svc)
		}
	}
	// The agent's rules decide who gets in: no match of Caddy's own
	if strings.Contains(svc, "remote_ip") || strings.Contains(svc, "local_ip") {
		t.Errorf("tcp-20000-service matches clients: %s", svc)
	}
	if !strings.Contains(string(servers["udp-20002-service"]), `"udp/:20002"`) || !strings.Contains(string(servers["tcp-5432"]), `"tcp/:5432"`) {
		t.Errorf("servers %s", out)
	}
	if !strings.Contains(DescribeRoutes(routes[:1]), "private 10.88.255.254:5432/tcp (gateway port 20000)") {
		t.Errorf("described as %q", DescribeRoutes(routes[:1]))
	}
}

func TestServiceValidation(t *testing.T) {
	service := func() Route {
		return GeneratedServiceRoute("db", "prod", 1, KindTCP, 5432, "10.88.255.254:5432", 20000, "10.88.0.17:40000")
	}
	for name, change := range map[string]func(*Route){
		"custom":       func(r *Route) { r.Source, r.EnvironmentID = SourceCustom, nil },
		"port":         func(r *Route) { r.ListenPort = 5432 },
		"address":      func(r *Route) { r.Options.Service = "db.internal:5432" },
		"no port":      func(r *Route) { r.Options.Service = "10.88.255.254" },
		"private":      func(r *Route) { r.Options.Private = true },
		"allow":        func(r *Route) { r.Options.AllowIPs = []string{"10.88.0.0/16"} },
		"tls":          func(r *Route) { r.TLS, r.Hostnames = TLSPassthrough, []string{"db.example.com"} },
		"http":         func(r *Route) { r.Kind, r.ListenPort, r.Hostnames = KindHTTP, 0, []string{"db.example.com"} },
		"proxy header": func(r *Route) { r.Options.ProxyProtocol = ProxyProtocolV2 },
	} {
		r := service()
		change(&r)
		if err := Validate(&r); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}

	// A public route can't take a service's gateway port
	r := service()
	public := l4Route(2, "public", KindTCP, 20000, "10.0.0.5:5432")
	if err := CheckConflicts(public, []Route{r}); err == nil {
		t.Error("a public route took a service's gateway port")
	}
}
