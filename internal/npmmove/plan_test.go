package npmmove

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/npm"
	_ "github.com/mattn/go-sqlite3"
)

// fakeNPM answers the paths the plan reads.
func fakeNPM(t *testing.T, visibility string, answers map[string]string) *npm.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/tokens":
			json.NewEncoder(w).Encode(map[string]string{"token": "t", "expires": "2099-01-01T00:00:00Z"})
		case r.URL.Path == "/api/users/me":
			w.Write([]byte(`{"permissions":{"visibility":"` + visibility + `"}}`))
		case answers[r.URL.Path] != "":
			w.Write([]byte(answers[r.URL.Path]))
		default:
			w.Write([]byte("[]"))
		}
	}))
	t.Cleanup(srv.Close)
	return npm.New(srv.URL, "a@example.com", "secret")
}

func plan(t *testing.T, visibility string, answers map[string]string) (*Plan, error) {
	t.Helper()
	t.Setenv("CONFIG_PATH", t.TempDir())
	db, err := database.NewDatabaseConnection()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	c := fakeNPM(t, visibility, answers)
	return buildPlan(context.Background(), db, deploy.New(db, nil, deploy.Config{NPM: c}), c, []string{"docktrine.example.com"})
}

func TestPlan(t *testing.T) {
	host := func(id, name, extra string) string {
		return `{"id":` + id + `,"domain_names":["` + name + `"],"enabled":true,"forward_scheme":"http","forward_host":"192.0.2.9","forward_port":8000,"certificate_id":1` + extra + `}`
	}
	p, err := plan(t, "all", map[string]string{
		"/api/nginx/certificates": `[{"id":1,"provider":"letsencrypt"},{"id":2,"provider":"other"}]`,
		"/api/nginx/access-lists": `[{"id":5,"clients":[]}]`,
		"/api/nginx/proxy-hosts": "[" + strings.Join([]string{
			host("1", "plain.example.com", ""),
			host("2", "conf.example.com", `,"advanced_config":"proxy_set_header X-Real-IP $remote_addr;"`),
			host("3", "loc.example.com", `,"locations":[{"path":"/a"}]`),
			host("4", "login.example.com", `,"access_list_id":5`),
			host("5", "tls.example.com", `,"forward_scheme":"https"`),
			host("6", "own.example.com", `,"certificate_id":2`),
			host("7", "name.example.com", `,"forward_host":"wiki"`),
			host("8", "*.wild.example.com", ""),
			host("9", "docktrine.example.com", `,"advanced_config":"client_max_body_size 0;"`),
			host("10", "off.example.com", `,"enabled":false`),
			host("11", "self.example.com", `,"forward_host":"127.0.0.1"`),
		}, ",") + "]",
		"/api/nginx/redirection-hosts": `[{"id":1,"domain_names":["old.example.com"],"enabled":1}]`,
		"/api/nginx/dead-hosts":        `[{"id":1,"domain_names":["gone.example.com"],"enabled":1}]`,
		"/api/nginx/streams":           `[{"id":1,"incoming_port":5432,"enabled":true}]`,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Blockers) != 0 {
		t.Errorf("blockers: %q", p.Blockers)
	}
	want := map[string]string{
		"plain.example.com": "", "conf.example.com": "nginx", "loc.example.com": "locations", "login.example.com": "access list",
		"tls.example.com": "HTTPS", "own.example.com": "uploaded", "name.example.com": "only Docker", "*.wild.example.com": "wildcard",
		"old.example.com": "redirection", "gone.example.com": "404", "self.example.com": "NPM's own container",
	}
	for _, h := range p.Hosts {
		n := h.Hostnames[0]
		if n == "docktrine.example.com" {
			if h.Class != ClassSystem {
				t.Errorf("%s is %s", n, h.Class)
			}
			continue
		}
		why, ok := want[n]
		delete(want, n)
		switch {
		case !ok:
			t.Errorf("unexpected host %s", n)
		case why == "" && h.Class != ClassMove:
			t.Errorf("%s: %s %v", n, h.Class, h.Reasons)
		case why != "" && (h.Class != ClassStay || len(h.Reasons) == 0 || !strings.Contains(h.Reasons[0].Why, why) || h.Reasons[0].Needs == ""):
			t.Errorf("%s: %s %v, want %q", n, h.Class, h.Reasons, why)
		}
	}
	if len(want) != 0 {
		t.Errorf("missing: %v", want)
	}
	if len(p.Streams) != 1 {
		t.Errorf("streams: %v", p.Streams)
	}
	s := &store{dir: t.TempDir()}
	if err := s.write("plan.json", p); err != nil {
		t.Fatal(err)
	}
	var moves, facts bytes.Buffer
	if err := movesStep(s, &moves); err != nil || moves.String() != "proxy-1 plain.example.com\n" {
		t.Errorf("moves: %v %q", err, moves.String())
	}
	if err := factsStep(s, &facts); err != nil || !strings.Contains(facts.String(), "stay=10\n") {
		t.Errorf("facts: %v %s", err, facts.String())
	}
}

func TestPlanBlocksRulesByAddress(t *testing.T) {
	for name, answers := range map[string]map[string]string{
		"access list": {
			"/api/nginx/access-lists": `[{"id":5,"clients":[{"address":"192.0.2.0/24","directive":"allow"}]}]`,
			"/api/nginx/proxy-hosts":  `[{"id":1,"domain_names":["a.example.com"],"enabled":true,"forward_scheme":"http","forward_host":"192.0.2.9","forward_port":80,"access_list_id":5}]`,
		},
		"nginx": {
			"/api/nginx/proxy-hosts": `[{"id":1,"domain_names":["a.example.com"],"enabled":true,"forward_scheme":"http","forward_host":"192.0.2.9","forward_port":80,"advanced_config":"allow 192.0.2.0/24; deny all;"}]`,
		},
		"location": {
			"/api/nginx/proxy-hosts": `[{"id":1,"domain_names":["a.example.com"],"enabled":true,"forward_scheme":"http","forward_host":"192.0.2.9","forward_port":80,"locations":[{"path":"/x","advanced_config":"deny 192.0.2.1;"}]}]`,
		},
	} {
		p, err := plan(t, "all", answers)
		if err != nil || len(p.Blockers) != 1 || !strings.Contains(p.Blockers[0], "a.example.com") {
			t.Errorf("%s: %v %+v", name, err, p)
		}
	}
	if _, err := plan(t, "user", nil); err == nil || !strings.Contains(err.Error(), "All items") {
		t.Errorf("a user that sees only its own hosts: %v", err)
	}
}

func TestHasIPRules(t *testing.T) {
	for conf, want := range map[string]bool{
		"deny all;":                                     false,
		"# allow 1.2.3.4;":                              false,
		"location /x { deny 192.0.2.1; }":               true,
		"if ($remote_addr = 192.0.2.1) { return 403; }": true,
		"proxy_set_header X-Real-IP $remote_addr;":      false,
		"add_header X-Allow 1;":                         false,
	} {
		if got := hasIPRules(conf); got != want {
			t.Errorf("%q: %v", conf, got)
		}
	}
}
