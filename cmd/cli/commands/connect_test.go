package commands

import (
	"encoding/json"
	"strings"
	"testing"
)

func testServices(t *testing.T) []connectService {
	t.Helper()
	var s []connectService
	err := json.Unmarshal([]byte(`[
		{"name": "prod.shop-db.internal", "app": "shop-db", "environment": "prod", "address": "10.88.0.250",
		 "ports": [{"port": 5432, "protocol": "tcp"}, {"port": 9187, "protocol": "tcp"}]},
		{"name": "prod.cache.internal", "app": "cache", "environment": "prod", "address": "10.88.0.249",
		 "ports": [{"port": 6379, "protocol": "tcp"}]},
		{"name": "dev.cache.internal", "app": "cache", "environment": "dev", "address": "10.88.0.248",
		 "ports": [{"port": 6379, "protocol": "tcp"}, {"port": 53, "protocol": "udp"}]}]`), &s)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestPlanForwards(t *testing.T) {
	s := testServices(t)
	plan := func(refs []string, ports []int) string {
		t.Helper()
		fs, err := planForwards(s, refs, ports)
		if err != nil {
			return "error: " + err.Error()
		}
		var out []string
		for _, f := range fs {
			out = append(out, f.Local.String()+"/"+f.Network+"="+f.Remote.String())
		}
		return strings.Join(out, " ")
	}
	for _, c := range []struct {
		refs  []string
		ports []int
		want  string
	}{
		{[]string{"shop-db/prod"}, nil, "127.0.0.1:5432/tcp=10.88.0.250:5432 127.0.0.1:9187/tcp=10.88.0.250:9187"},
		{[]string{"shop-db"}, []int{15432}, "127.0.0.1:15432/tcp=10.88.0.250:5432 127.0.0.1:9187/tcp=10.88.0.250:9187"},
		{[]string{"prod.shop-db.internal:5432"}, []int{0}, "127.0.0.1:0/tcp=10.88.0.250:5432"},
		{[]string{"prod.shop-db:9187"}, nil, "127.0.0.1:9187/tcp=10.88.0.250:9187"},
		{[]string{"cache/dev"}, nil, "127.0.0.1:6379/tcp=10.88.0.248:6379 127.0.0.1:53/udp=10.88.0.248:53"},
		{[]string{"cache/dev", "cache/prod"}, []int{16379, 1053, 26379}, "127.0.0.1:16379/tcp=10.88.0.248:6379 127.0.0.1:1053/udp=10.88.0.248:53 127.0.0.1:26379/tcp=10.88.0.249:6379"},
		// Asked twice: once
		{[]string{"cache/prod", "prod.cache.internal"}, nil, "127.0.0.1:6379/tcp=10.88.0.249:6379"},

		{[]string{"cache"}, nil, "error: cache has several private environments: give one of cache/prod, cache/dev"},
		{[]string{"blog/prod"}, nil, `error: no private service blog/prod you may open: "docktrine connect" lists them`},
		{[]string{"shop-db/prod:80"}, nil, "error: shop-db/prod has no port 80: it has 5432/tcp, 9187/tcp"},
		{[]string{"shop-db/prod:x"}, nil, `error: "shop-db/prod:x": the port after : is a number`},
		{[]string{"cache/dev", "cache/prod"}, nil, "error: dev.cache.internal:6379 and prod.cache.internal:6379 both want local port 6379/tcp: give --port for each"},
		{[]string{"cache/prod"}, []int{1, 2}, "error: 2 --port for 1 port(s) opened"},
		{[]string{"cache/prod"}, []int{70000}, "error: --port 70000: 0 to 65535"},
	} {
		if got := plan(c.refs, c.ports); got != c.want {
			t.Errorf("%v %v:\n got %s\nwant %s", c.refs, c.ports, got, c.want)
		}
	}
}

func TestPickServices(t *testing.T) {
	s := testServices(t)
	var out strings.Builder
	got, err := pickServices(s, strings.NewReader("1, 3\n"), &out)
	if err != nil || strings.Join(got, " ") != "shop-db/prod cache/dev" {
		t.Fatal(got, err)
	}
	if !strings.Contains(out.String(), "1  shop-db/prod  prod.shop-db.internal  5432/tcp, 9187/tcp") || !strings.Contains(out.String(), "Open which?") {
		t.Errorf("%s", out.String())
	}
	for _, bad := range []string{"4\n", "x\n", "\n", ""} {
		if got, err := pickServices(s, strings.NewReader(bad), &out); err == nil {
			t.Errorf("%q: %v", bad, got)
		}
	}
	// One service: no question
	out.Reset()
	got, err = pickServices(s[:1], strings.NewReader(""), &out)
	if err != nil || len(got) != 1 || !strings.Contains(out.String(), "Opening shop-db/prod.") {
		t.Fatal(got, err, out.String())
	}
}
