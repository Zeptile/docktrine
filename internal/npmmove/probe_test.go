package npmmove

import (
	"strings"
	"testing"
)

func TestWorse(t *testing.T) {
	ok := func(s int) Answer { return Answer{Statuses: []int{s}} }
	to := func(s int, loc string) Answer { return Answer{Statuses: []int{s}, Location: loc} }
	down := Answer{Err: "connection refused"}
	const h = "app.example.com"
	for _, c := range []struct {
		name        string
		before, now Seen
		want        string
	}{
		{"same", Seen{HTTPS: ok(200), HTTP: to(301, "https://app.example.com/")}, Seen{HTTPS: ok(200), HTTP: to(308, "https://app.example.com/")}, ""},
		{"down", Seen{HTTPS: ok(200)}, Seen{HTTPS: down}, "no longer answers"},
		{"502", Seen{HTTPS: ok(200)}, Seen{HTTPS: ok(502)}, "502 instead of 200"},
		{"login gone", Seen{HTTPS: ok(401)}, Seen{HTTPS: ok(200)}, "200 instead of 401"},
		{"certificate", Seen{HTTPS: ok(200)}, Seen{HTTPS: Answer{Statuses: []int{200}, CertErr: "expired"}}, "certificate"},
		{"certificate was bad", Seen{HTTPS: Answer{Statuses: []int{200}, CertErr: "x"}}, Seen{HTTPS: ok(200)}, ""},
		{"broken before", Seen{HTTPS: ok(502)}, Seen{HTTPS: ok(504)}, ""},
		{"varies", Seen{HTTPS: Answer{Statuses: []int{200, 503}}}, Seen{HTTPS: ok(503)}, ""},
		{"redirect loop", Seen{HTTPS: ok(200), Public: ok(200)}, Seen{HTTPS: ok(200), Public: to(308, "https://app.example.com/")}, "public address"},
		{"other page", Seen{HTTPS: Answer{Statuses: []int{200}, Title: "Wiki"}}, Seen{HTTPS: Answer{Statuses: []int{200}, Title: "Photos"}}, "titled"},
		{"elsewhere", Seen{HTTPS: to(302, "https://login.example.com/")}, Seen{HTTPS: to(302, "https://other.example.com/")}, "redirects to"},
		{"HTTP only gets HTTPS", Seen{HTTP: ok(200), HTTPS: down}, Seen{HTTP: to(308, "https://app.example.com/"), HTTPS: ok(200)}, ""},
		{"HTTP only, HTTPS broken", Seen{HTTP: ok(200), HTTPS: down}, Seen{HTTP: to(308, "https://app.example.com/"), HTTPS: down}, "over HTTP"},
		{"HTTP only, down", Seen{HTTP: ok(200), HTTPS: down}, Seen{HTTP: down, HTTPS: down}, "port 80"},
	} {
		got := worse(h, c.before, c.now)
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}
