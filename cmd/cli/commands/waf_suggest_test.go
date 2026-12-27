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

	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/suggest"
)

const suggestManifest = `app: shop
image: shop:1
environments:
  prod: # live
    node: n1
    port: 8080
    hostnames: [api.example.com]
    http:
      firewall:
        mode: block
  staging:
    node: n1
    port: 8080
    hostnames: [staging.example.com]
  preview:
    node: n1
    port: 8080
    hostnames: ["{branch}.example.com"]
`

// runSuggest runs waf suggest against an API that answers with s, next to a
// docktrine.yaml, and returns what it asked, printed and left in the file.
func runSuggest(t *testing.T, s wafSuggestions, file string, args ...string) (query, out, after string, err error) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/routes":
			json.NewEncoder(w).Encode([]map[string]any{{"id": 7, "name": "nas.example.com", "kind": "http"}})
		case "/api/firewall/suggestions":
			query = r.URL.RawQuery
			json.NewEncoder(w).Encode(s)
		default:
			w.WriteHeader(404)
			io.WriteString(w, `{"error": "no `+r.URL.Path+`"}`)
		}
	}))
	defer srv.Close()
	t.Setenv("DOCKTRINE_API_URL", srv.URL)
	t.Setenv("DOCKTRINE_API_KEY", "k")
	setHome(t.TempDir(), t.Setenv)
	path := filepath.Join(t.TempDir(), "docktrine.yaml")
	if file != "" {
		if err := os.WriteFile(path, []byte(file), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	out, err = run(t, "", append([]string{"waf", "suggest", "--file", path}, args...)...)
	b, _ := os.ReadFile(path)
	return query, out, string(b), err
}

func likelyOne(rule int, path string) suggest.Suggestion {
	return suggest.Suggestion{Rule: rule, Message: "Method is not allowed by policy", Path: path, Answer: suggest.Likely,
		Exclusion: &lb.FirewallExclusion{Rule: rule, Path: path}, For: []string{"4 visitors"}, Requests: 15, Visitors: 4,
		Variables: []string{"REQUEST_METHOD"}, Paths: []string{path}, PathCount: 1}
}

func appSuggestions(list ...suggest.Suggestion) wafSuggestions {
	return wafSuggestions{RouteID: 3, RouteName: "shop/prod", App: "shop", Env: "prod", Mode: "block", Since: time.Now(), Events: 20,
		Exclusions: []lb.FirewallExclusion{}, Likely: len(list), LeftAlone: 14, Suggestions: list}
}

func has(t *testing.T, out string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(out, w) {
			t.Errorf("no %q in:\n%s", w, out)
		}
	}
}

func TestSuggestPrints(t *testing.T) {
	unclear := suggest.Suggestion{Rule: 942100, Path: "/search\x1b[2J", Answer: suggest.Unclear, Against: []string{"it looks at values"}, Requests: 1, Visitors: 1}
	s := appSuggestions(likelyOne(911100, "/api/profile"), unclear)
	s.Likely, s.Unclear, s.Unknown, s.OverLimit = 1, 1, 2, 1
	query, out, after, err := runSuggest(t, s, suggestManifest, "prod")
	if err != nil || query != "app=shop&env=prod" || after != suggestManifest {
		t.Fatalf("%v, asked %q\n%s", err, query, after)
	}
	has(t, out, "shop/prod, block", "1 suggestion, 1 unclear, 14 left alone", "911100 under /api/profile   likely the app's own   15 requests, 4 visitors",
		"Against   nothing", "2 requests came from a load balancer image", "1 request had a body over the limit", "--write does",
		"        exclusions:\n", "- { rule: 911100, path: /api/profile }", "Not in every environment of the file: preview, staging", "--all lists")
	if strings.Contains(out, "\x1b") || strings.Contains(out, "rule: 942100") {
		t.Errorf("printed a visitor's control characters, or an unclear one's lines:\n%s", out)
	}
}

func TestSuggestWrites(t *testing.T) {
	_, out, after, err := runSuggest(t, appSuggestions(likelyOne(911100, "/api/profile")), suggestManifest, "prod", "--write")
	want := strings.Replace(suggestManifest, "        mode: block\n", "        mode: block\n        exclusions:\n"+
		"          # Method is not allowed by policy\n          - { rule: 911100, path: /api/profile }\n", 1)
	if err != nil || after != want {
		t.Fatalf("%v\n%s\n%s", err, out, after)
	}
	has(t, out, "+           - { rule: 911100, path: /api/profile }", "Written")

	// Again: it's there, and only the deploy is missing
	_, out, again, err := runSuggest(t, appSuggestions(likelyOne(911100, "/api/profile")), after, "prod", "--write")
	if err != nil || again != after {
		t.Fatalf("%v\n%s", err, again)
	}
	has(t, out, "not deployed yet:\n  911100:/api/profile")
}

// Where it can't write, it says why, fails, and the file stays as it was.
func TestSuggestWritesNothing(t *testing.T) {
	oneLine := strings.Replace(suggestManifest, "    http:\n      firewall:\n        mode: block\n", "    http: { firewall: { mode: block } }\n", 1)
	other := strings.Replace(suggestManifest, "app: shop", "app: blog", 1)
	custom := appSuggestions(likelyOne(911100, "/files"))
	custom.App, custom.Env, custom.RouteName = "", "", "nas.example.com"
	for _, c := range []struct {
		name, file, why string
		s               wafSuggestions
		args            []string
	}{
		{"a one-line map", oneLine, "add them by hand", appSuggestions(likelyOne(911100, "/a")), []string{"prod", "--write"}},
		{"another app's file", other, "is blog's, not shop's", appSuggestions(likelyOne(911100, "/a")), []string{"prod", "--app", "shop", "--write"}},
		{"no file", "", "nothing written", appSuggestions(likelyOne(911100, "/a")), []string{"prod", "--app", "shop", "--write"}},
		{"a custom route", suggestManifest, "isn't an app's route", custom, []string{"nas.example.com", "--write"}},
		{"json", suggestManifest, "don't go together", custom, []string{"prod", "--write", "--json"}},
	} {
		_, out, after, err := runSuggest(t, c.s, c.file, c.args...)
		if err == nil || !strings.Contains(err.Error(), c.why) || after != c.file {
			t.Errorf("%s: %v\n%s\n%s", c.name, err, out, after)
		}
	}
}

func TestSuggestMissingInFile(t *testing.T) {
	s := appSuggestions()
	s.Exclusions = []lb.FirewallExclusion{{Rule: 942100, Path: "/search"}, {Rule: 920420, Path: "/api/track"}, {Rule: 941100}}
	file := strings.Replace(suggestManifest, "        mode: block\n", "        mode: block\n        exclusions:\n          - { rule: 920420, path: /api }\n", 1)
	_, out, _, err := runSuggest(t, s, file, "prod")
	if err != nil {
		t.Fatal(err)
	}
	has(t, out, "the next deploy takes them away.\n  942100:/search\n  941100\n")
	if strings.Contains(out, "920420") {
		t.Errorf("a wider one covers it:\n%s", out)
	}
	_, out, _, err = runSuggest(t, s, file, "prod", "--json")
	var v struct {
		Missing []lb.FirewallExclusion `json:"missing_in_file"`
	}
	if json.Unmarshal([]byte(out), &v); err != nil || len(v.Missing) != 2 {
		t.Errorf("%v\n%s", err, out)
	}
	// Without the app's file, nothing can be said
	_, out, _, _ = runSuggest(t, s, "", "prod", "--app", "shop", "--json")
	has(t, out, `"missing_in_file": null`)
}

// A custom route gets commands, safe to paste whatever a visitor asked for.
func TestSuggestCustomRoute(t *testing.T) {
	s := appSuggestions(likelyOne(911100, "/files/"), likelyOne(911100, "/a$(reboot);b"))
	s.App, s.Env, s.RouteName = "", "", "nas.example.com"
	query, out, _, err := runSuggest(t, s, "", "nas.example.com", "--all", "--since", "2026-12-18T10:00:00Z")
	if err != nil || query != "all=true&route=7&since=2026-12-18T10%3A00%3A00Z" {
		t.Fatalf("%v, asked %q", err, query)
	}
	has(t, out, "docktrine waf exclude nas.example.com 911100:/files/\n", "docktrine waf exclude nas.example.com '911100:/a$(reboot);b'\n")
	if strings.Contains(out, "exclusions:") || strings.Contains(out, "--all lists") {
		t.Error(out)
	}
	s.RouteName = "my nas; ls"
	if _, out, _, _ = runSuggest(t, s, "", "nas.example.com"); !strings.Contains(out, "waf exclude 3 ") {
		t.Error(out)
	}
	_, _, _, err = runSuggest(t, s, suggestManifest, "nope")
	wantError(t, err, "no environment of that name")
	// Its own mistake is said, not that there's no such route
	_, _, _, err = runSuggest(t, s, suggestManifest+"nonsense: 1\n", "prod")
	wantError(t, err, "nonsense")
}

// A branch's preview is written for all of them.
func TestSuggestPreview(t *testing.T) {
	s := appSuggestions(likelyOne(911100, "/api/profile"))
	s.Env, s.RouteName = "preview-cart", "shop/preview-cart"
	query, out, after, err := runSuggest(t, s, suggestManifest, "preview", "--branch", "cart", "--write")
	if err != nil || query != "app=shop&env=preview-cart" || !strings.HasSuffix(after, "path: /api/profile }\n") {
		t.Fatalf("%v, asked %q\n%s\n%s", err, query, out, after)
	}
}
