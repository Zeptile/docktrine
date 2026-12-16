package deploy

import (
	"context"
	"slices"
	"testing"

	"github.com/Zeptile/docktrine/internal/lb"
)

func TestRerouteIngress(t *testing.T) {
	d, f, r := routerFixture(t)
	ctx := context.Background()
	router, _ := d.router()
	change, err := router.Routes(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	change.Commit()
	backend := func() string {
		routes, _ := d.db.ListLBEnvironmentRoutes(r.env.ID)
		return routes[0].Backends[0].Address
	}

	n, undo, err := d.RerouteIngress(ctx, "127.0.0.1:8081", "10.88.0.16:8880", "network:local")
	if err != nil || n != 1 {
		t.Fatalf("rerouted %d: %v", n, err)
	}
	if got := backend(); got != "10.88.0.16:8880" {
		t.Errorf("backend %s", got)
	}
	if !slices.Contains(f.applied, "network:local") {
		t.Errorf("applied %v", f.applied)
	}
	undo()
	if got := backend(); got != "127.0.0.1:8081" {
		t.Errorf("undone: %s", got)
	}
	// Nothing at that backend: nothing changes
	if n, _, err := d.RerouteIngress(ctx, "192.0.2.1:80", "10.88.0.16:8880", "x"); n != 0 || err != nil {
		t.Errorf("rerouted %d: %v", n, err)
	}

	// A refusal puts them back
	f.err = &lb.AdminError{Message: "bad"}
	if _, _, err := d.RerouteIngress(ctx, "127.0.0.1:8081", "10.88.0.16:8880", "x"); err == nil {
		t.Fatal("refused, but no error")
	}
	if got := backend(); got != "127.0.0.1:8081" {
		t.Errorf("after a refusal: %s", got)
	}
}

func TestIngressBinding(t *testing.T) {
	b := IngressBinding{Port: 8880, Binds: []string{"127.0.0.1"}, Trusted: []string{"127.0.0.1/32", "10.0.0.0/8"}}
	if b.Everywhere() || b.Bind() != "127.0.0.1" || !b.Trusts("10.88.0.1") || b.Trusts("192.168.1.1") {
		t.Errorf("%+v", b)
	}
	if got := splitBinds(" 127.0.0.1, 10.88.0.16,127.0.0.1,"); !slices.Equal(got, []string{"127.0.0.1", "10.88.0.16"}) {
		t.Errorf("splitBinds: %v", got)
	}
	if h, p, ok := sshHostPort("ssh://docktrine@10.88.0.16:2222"); !ok || h != "10.88.0.16" || p != 2222 {
		t.Errorf("sshHostPort: %s %d %v", h, p, ok)
	}
	if _, p, ok := sshHostPort("ssh://root@node"); !ok || p != 22 {
		t.Errorf("sshHostPort default: %d %v", p, ok)
	}
}
