package commands

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
)

func TestPutAway(t *testing.T) {
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		seen = append(seen, strings.TrimSpace(r.Method+" "+r.URL.RequestURI()+" "+string(body)))
		switch {
		case r.URL.Path == "/api/routes":
			json.NewEncoder(w).Encode([]map[string]any{{"id": 7, "name": "nas.example.com", "kind": "http"}})
		case r.URL.Path == "/api/firewall/suggestions":
			json.NewEncoder(w).Encode(appSuggestions())
		case r.Method == "DELETE":
			w.WriteHeader(204)
		default:
			io.WriteString(w, `{"rule": 911100}`)
		}
	}))
	defer srv.Close()
	t.Setenv("DOCKTRINE_API_URL", srv.URL)
	t.Setenv("DOCKTRINE_API_KEY", "k")
	setHome(t.TempDir(), t.Setenv)
	file := filepath.Join(t.TempDir(), "docktrine.yaml")
	if err := os.WriteFile(file, []byte(suggestManifest), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		args       []string
		last, says string
	}{
		{[]string{"prod", "911100:/a:b", "--reason", " a scanner "}, `POST /api/routes/3/firewall/put-away {"path":"/a:b","reason":"a scanner","rule":911100}`, "still refuses it"},
		{[]string{"nas.example.com", "911100:/a", "--reason", "x", "--since", "2026-12-18T10:00:00Z"}, `POST /api/routes/7/firewall/put-away {"path":"/a","reason":"x","rule":911100,"since":"2026-12-18T10:00:00Z"}`, "Put 911100:/a away"},
		{[]string{"prod", "911100:/a b", "--undo"}, "DELETE /api/routes/3/firewall/put-away?path=%2Fa+b&rule=911100", "isn't put away any more"},
	} {
		out, err := run(t, "", append([]string{"waf", "put-away", "--file", file}, c.args...)...)
		if err != nil || seen[len(seen)-1] != c.last {
			t.Errorf("%v: %v, asked %q", c.args, err, seen)
		}
		has(t, out, c.says)
	}
	seen = nil
	_, err := run(t, "", "waf", "put-away", "--file", file, "prod", "911100:/a")
	wantError(t, err, "--reason is required")
	_, err = run(t, "", "waf", "put-away", "--file", file, "prod", "911100", "--reason", "x")
	wantError(t, err, "rule and path")
	if len(seen) > 0 {
		t.Errorf("asked %q", seen)
	}
}

func TestSuggestListsPutAway(t *testing.T) {
	s := appSuggestions()
	s.PutAway = []database.WAFPutAway{{Rule: 911100, Path: "/api/import", Reason: "a scanner\x1b[2J", PutAwayBy: "dana", PutAwayAt: time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)}}
	_, out, _, err := runSuggest(t, s, suggestManifest, "prod")
	if err != nil {
		t.Fatal(err)
	}
	has(t, out, "1 put away as not the app's: --all lists them")
	_, out, _, _ = runSuggest(t, s, suggestManifest, "prod", "--all")
	has(t, out, "Put away:\n  911100:/api/import   by dana, 2026-12-20: a scanner?[2J\n")
}
