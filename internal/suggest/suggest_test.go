package suggest

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
)

// route collects events: every request gets an ID of its own.
type route struct {
	events []database.WAFEvent
	n      int
}

// ask is one request: from whom, how, and the rules it matched. It has a
// session, 5 ordinary requests before it, and the app answers 200, but for
// what change says.
func (r *route) ask(client, method, path string, change func(*database.WAFEvent), rules ...int) {
	r.n++
	for _, rule := range rules {
		status, ok, credentials := 200, 5, true
		e := database.WAFEvent{Gateway: "gateway", RequestID: fmt.Sprint(r.n), Time: time.Unix(int64(r.n), 0).UTC(),
			Client: client, Method: method, Path: path, RuleID: rule, Message: fmt.Sprint("rule ", rule),
			Action: lb.ActionWouldBlock, Status: &status, ClientOK: &ok, Credentials: &credentials}
		if rule == 943110 || rule == 943120 {
			e.Variable = "ARGS_NAMES:json.sessionId"
		}
		if change != nil {
			change(&e)
		}
		r.events = append(r.events, e)
	}
}

// customers has n visitors ask for the same.
func (r *route) customers(n int, method, path string, change func(*database.WAFEvent), rules ...int) {
	for i := range n {
		r.ask(fmt.Sprintf("203.0.113.%d", i+1), method, path, change, rules...)
	}
}

func contentType(v string) func(*database.WAFEvent) {
	return func(e *database.WAFEvent) { e.Value = v }
}

func status(n int) func(*database.WAFEvent) {
	return func(e *database.WAFEvent) { e.Status = &n }
}

func brief(list []Suggestion) string {
	var out []string
	for _, s := range list {
		x := fmt.Sprintf("%s %d %s", s.Answer, s.Rule, s.Path)
		if s.Exclusion != nil && *s.Exclusion != (lb.FirewallExclusion{Rule: s.Rule, Path: s.Path}) {
			x += fmt.Sprintf(" but offers %+v", *s.Exclusion)
		}
		out = append(out, x)
	}
	return strings.Join(out, ", ")
}

func TestJudge(t *testing.T) {
	no, few := false, 2
	unknown := func(e *database.WAFEvent) { e.Status, e.ClientOK, e.Credentials = nil, nil, nil }
	for _, c := range []struct {
		name string
		make func(r *route)
		have []lb.FirewallExclusion
		want string
		// In the first one's reasons against
		why string
	}{
		{name: "three customers", make: func(r *route) { r.customers(3, "PATCH", "/api/profile", nil, 911100) },
			want: "likely 911100 /api/profile"},
		{name: "refused by the firewall", make: func(r *route) { r.customers(3, "PATCH", "/api/profile", status(0), 911100) },
			want: "likely 911100 /api/profile"},
		{name: "two", make: func(r *route) { r.customers(2, "PATCH", "/api/profile", nil, 911100) },
			want: "unclear 911100 /api/profile", why: "2 customers had a session, of the 3"},
		{name: "one, twice", make: func(r *route) {
			r.customers(1, "PATCH", "/api/profile", nil, 911100)
			r.customers(1, "PATCH", "/api/profile", nil, 911100)
		}, want: "left_alone 911100 /api/profile", why: "only 1 visitor"},
		{name: "one, three times", make: func(r *route) {
			for range 3 {
				r.customers(1, "PATCH", "/api/profile", nil, 911100)
			}
		}, want: "unclear 911100 /api/profile", why: "1 customer had a session"},
		{name: "without a session", make: func(r *route) {
			r.customers(5, "PATCH", "/api/profile", func(e *database.WAFEvent) { e.Credentials = &no }, 911100)
		}, want: "unclear 911100 /api/profile", why: "0 customers had a session"},
		{name: "who never used the app", make: func(r *route) {
			r.customers(9, "PATCH", "/api/profile", func(e *database.WAFEvent) { e.ClientOK = &few }, 911100)
		}, want: "left_alone 911100 /api/profile", why: "nobody who"},
		{name: "one network of IPv6", make: func(r *route) {
			for i := range 9 {
				r.ask(fmt.Sprintf("2001:db8:1:2::%d", i+1), "PATCH", "/api/profile", nil, 911100)
			}
		}, want: "unclear 911100 /api/profile", why: "1 customer had a session"},
		{name: "the app refuses it", make: func(r *route) { r.customers(4, "DELETE", "/nope", status(404), 911100) },
			want: "left_alone 911100 /nope", why: "the app refused 4 of 4 requests"},
		{name: "a value", make: func(r *route) { r.customers(9, "GET", "/search", nil, 942100) },
			want: "unclear 942100 /search", why: "look alike"},
		{name: "another rule in the same requests", make: func(r *route) { r.customers(4, "PATCH", "/api/profile", nil, 911100, 942100) },
			want: "unclear 911100 /api/profile, unclear 942100 /api/profile", why: "also matched 942100"},
		{name: "and the body limit", make: func(r *route) { r.customers(4, "PATCH", "/api/profile", nil, 911100, 0) },
			want: "left_alone 0 /api/profile, left_alone 911100 /api/profile", why: "body_limit"},
		{name: "two likely ones together", make: func(r *route) { r.customers(4, "PATCH", "/api/profile", nil, 911100, 943110) },
			want: "likely 911100 /api/profile, likely 943110 /api/profile"},
		{name: "a chain that isn't", make: func(r *route) {
			// 943110 needs 942100, so 911100, which needs 943110, goes too
			r.customers(4, "PATCH", "/a", nil, 911100, 943110)
			r.customers(4, "PATCH", "/a", nil, 943110, 942100)
		}, want: "unclear 943110 /a, unclear 911100 /a, unclear 942100 /a", why: "also matched 942100"},
		{name: "the other one is excluded already", make: func(r *route) { r.customers(4, "PATCH", "/api/profile", nil, 911100, 942100) },
			have: []lb.FirewallExclusion{{Rule: 942100, Path: "/api"}}, want: "likely 911100 /api/profile"},
		{name: "excluded already", make: func(r *route) { r.customers(4, "PATCH", "/api/profile", nil, 911100) },
			have: []lb.FirewallExclusion{{Rule: 911100}}, want: ""},
		{name: "excluded elsewhere", make: func(r *route) { r.customers(4, "PATCH", "/api/profile", nil, 911100) },
			have: []lb.FirewallExclusion{{Rule: 911100, Path: "/admin"}}, want: "likely 911100 /api/profile"},
		{name: "only logged", make: func(r *route) {
			r.customers(4, "PATCH", "/api/profile", func(e *database.WAFEvent) { e.Action = lb.ActionLogged }, 911100)
		}, want: ""},
		{name: "the whole route", make: func(r *route) { r.customers(4, "PATCH", "/", nil, 911100) },
			want: "unclear 911100 /", why: "the whole route"},
		{name: "all over the route", make: func(r *route) {
			for _, p := range []string{"/a", "/b", "/c", "/d", "/e", "/f"} {
				for i := range 4 {
					r.ask(fmt.Sprintf("203.0.113.%d%d", p[1]-'a'+1, i), "PATCH", p, nil, 911100)
				}
			}
		}, want: "unclear 911100 /a, unclear 911100 /b, unclear 911100 /c, unclear 911100 /d, unclear 911100 /e, unclear 911100 /f", why: "all over the route"},
		{name: "IDs", make: func(r *route) {
			for i, id := range []string{"8f3a", "77b0", "1c2d"} {
				r.ask(fmt.Sprintf("203.0.113.%d", i), "DELETE", "/api/bookings/"+id, nil, 911100)
			}
		}, want: "likely 911100 /api/bookings/"},
		{name: "a path under another", make: func(r *route) {
			r.customers(3, "PUT", "/api/profile", nil, 911100)
			r.customers(3, "PUT", "/api/profile/photo", nil, 911100)
		}, want: "likely 911100 /api/profile"},
		{name: "a gateway from before", make: func(r *route) { r.customers(4, "PATCH", "/api/profile", unknown, 911100) },
			want: "unclear 911100 /api/profile", why: "too old to say"},
		{name: "updated since", make: func(r *route) {
			r.customers(4, "PATCH", "/api/profile", unknown, 911100)
			r.customers(3, "PATCH", "/api/profile", nil, 911100)
		}, want: "likely 911100 /api/profile"},
		{name: "customers who also look for .env", make: func(r *route) {
			r.customers(4, "PATCH", "/api/profile", nil, 911100)
			r.customers(4, "GET", "/.env", nil, 930130)
		}, want: "left_alone 911100 /api/profile, left_alone 930130 /.env", why: "nobody who"},
		{name: "customers who match everywhere", make: func(r *route) {
			for _, p := range []string{"/a", "/b", "/c", "/d", "/e", "/f"} {
				r.customers(4, "PATCH", p, nil, 911100)
			}
		}, want: "left_alone 911100 /a, left_alone 911100 /b, left_alone 911100 /c, left_alone 911100 /d, left_alone 911100 /e, left_alone 911100 /f"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := &route{}
			c.make(r)
			got := Judge(r.events, c.have)
			if brief(got) != c.want {
				t.Fatalf("got  %s\nwant %s\n%+v", brief(got), c.want, got)
			}
			if c.why != "" && !strings.Contains(strings.Join(got[0].Against, "; "), c.why) {
				t.Errorf("against: %q, want %q", got[0].Against, c.why)
			}
			// The order they're read in changes nothing
			slices.Reverse(r.events)
			if again := Judge(r.events, c.have); brief(again) != c.want {
				t.Errorf("backwards: %s", brief(again))
			}
		})
	}
}

// A scanner neither hides a customer's request nor widens its exclusion, and
// isn't counted as a customer.
func TestScannerOnTheSamePaths(t *testing.T) {
	r := &route{}
	r.customers(3, "PATCH", "/api/items/ab12/seat", nil, 911100)
	none := 0
	scan := func(e *database.WAFEvent) { e.ClientOK = &none }
	// Next to these, ab12 would look like an ID
	for _, p := range []string{"/api/items/8f3a/seat", "/api/items/77b0/seat", "/api/items/ab12/seat", "/api/items/ab12/seats"} {
		r.ask("198.51.100.1", "PATCH", p, scan, 911100, 942100)
	}
	got := Judge(r.events, nil)
	if got[0].Answer != Likely || got[0].Path != "/api/items/ab12/seat" || got[0].Customers != 3 || got[0].Sessions != 3 {
		t.Fatalf("%+v", got[0])
	}
	if !slices.Contains(got[0].Also, "/api/items/ab12/seats") {
		t.Errorf("also covers %q", got[0].Also)
	}
	for _, s := range got[1:] {
		if s.Answer != LeftAlone {
			t.Errorf("%s", brief([]Suggestion{s}))
		}
	}
}

func TestForm(t *testing.T) {
	for _, c := range []struct {
		rule                          int
		method, path, variable, value string
		want                          bool
	}{
		{911100, "PUT", "/api/profile", "", "", true},
		{911100, "PATCH", "/api/profile", "", "", true},
		{911100, "DELETE", "/api/profile", "", "", true},
		{911100, "TRACE", "/api/profile", "", "", false},
		{911100, "PUT", "/shell.jsp", "", "", false},
		{920420, "POST", "/t", "", "text/plain", true},
		{920420, "POST", "/t", "", "text/plain;charset=UTF-8", true},
		{920420, "POST", "/t", "", "application/x-ndjson", true},
		{920420, "POST", "/t", "", "text/plain; x=%{1+1}", false},
		{920420, "POST", "/t", "", "image/png", false},
		{920420, "POST", "/t", "", "%{(#a=1)}", false},
		{943110, "POST", "/b", "ARGS_NAMES:json.sessionId", "", true},
		{943120, "POST", "/b", "ARGS_NAMES:json.sessionId", "", true},
		{943110, "GET", "/b", "ARGS_NAMES:json.sessionId", "", false},
		{943110, "POST", "/b", "ARGS_NAMES:sessionid", "", false},
		{942100, "POST", "/b", "ARGS:json.q", "", false},
		{920170, "GET", "/b", "", "", false},
	} {
		e := database.WAFEvent{RuleID: c.rule, Method: c.method, Path: c.path, Variable: c.variable, Value: c.value}
		if form(&e) != c.want {
			t.Errorf("%+v", c)
		}
	}
}

func TestNever(t *testing.T) {
	for rule, want := range map[int]string{
		0: "body_limit", lb.RuleRateLimit: "rate limit", lb.RuleBan: "ban", 3000100: "virtual patch", 4000100: "virtual patch",
		913100: "User-Agent", 920440: "backup", 930120: "system", 930121: "system", 930130: ".env", 932170: "Shellshock",
		932171: "Shellshock", 944150: "Log4Shell", 944151: "Log4Shell", 944152: "Log4Shell", 1000: "not one of",
	} {
		if got := never(rule); !strings.Contains(got, want) {
			t.Errorf("%d: %q, want %q", rule, got, want)
		}
		// However many customers there are
		r := &route{}
		r.customers(9, "POST", "/x", contentType("text/plain"), rule)
		if s := Judge(r.events, nil); len(s) != 1 || s[0].Answer != LeftAlone {
			t.Errorf("%d: %s", rule, brief(s))
		}
	}
	for _, rule := range []int{911100, 920420, 942100, 943110, 200002} {
		if got := never(rule); got != "" {
			t.Errorf("%d: %q", rule, got)
		}
	}
}

// What matched is never in an answer: it can be someone's password.
func TestNoValues(t *testing.T) {
	r := &route{}
	r.customers(3, "POST", "/login", contentType("hunter2"), 942100, 920420)
	if out := fmt.Sprintf("%+v", Judge(r.events, nil)); strings.Contains(out, "hunter2") {
		t.Error(out)
	}
}

// A visitor's requests come from two gateways: the same ID isn't the same
// request.
func TestTwoGateways(t *testing.T) {
	r := &route{}
	r.customers(3, "PATCH", "/p", nil, 911100)
	other := &route{}
	other.customers(3, "GET", "/search", func(e *database.WAFEvent) { e.Gateway = "second" }, 942100)
	if got := brief(Judge(append(r.events, other.events...), nil)); got != "likely 911100 /p, unclear 942100 /search" {
		t.Error(got)
	}
}

func BenchmarkJudge(b *testing.B) {
	r := &route{}
	for i := range 100_000 {
		r.ask(fmt.Sprintf("10.%d.%d.%d", i>>12&255, i>>4&255, i&15), "PATCH", fmt.Sprintf("/api/%d/x%d", i%7, i%5000), nil, 911100)
	}
	for b.Loop() {
		Judge(r.events, nil)
	}
}
