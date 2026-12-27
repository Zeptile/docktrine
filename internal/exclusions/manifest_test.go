package exclusions

import (
	"bytes"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/manifest"
	"gopkg.in/yaml.v3"
)

const head = `app: shop
image: shop
environments:
`

func ex(rule int, path string) Exclusion {
	return Exclusion{Rule: rule, Path: path, Message: "Rule " + strconv.Itoa(rule)}
}

// checkEdit checks that only whole lines were added, all in one place, and
// that the file says the same with the exclusions.
func checkEdit(t *testing.T, data []byte, env string, e *Edit) {
	t.Helper()
	if len(e.Added) == 0 {
		if !bytes.Equal(data, e.Data) {
			t.Error("nothing added, but the file changed")
		}
		return
	}
	newline := "\n"
	if bytes.Contains(data, []byte("\r\n")) {
		newline = "\r\n"
	}
	added := strings.Join(e.Lines, newline)
	before := bytes.SplitAfter(data, []byte("\n"))
	at := len(bytes.Join(before[:min(e.Line-1, len(before))], nil))
	want := string(data[:at]) + added + newline + string(data[at:])
	if at == len(data) && !bytes.HasSuffix(data, []byte("\n")) {
		want = string(data) + newline + added
	}
	if want != string(e.Data) {
		t.Errorf("not only lines were added:\n%s\nwant:\n%s", e.Data, want)
	}
	was, err := manifest.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	is, err := manifest.Parse(e.Data)
	if err != nil {
		t.Fatalf("broken: %v\n%s", err, e.Data)
	}
	n := 0
	if h := was.Environments[env].HTTP; h != nil && h.Firewall != nil {
		n = len(h.Firewall.Exclusions)
	}
	f := is.Environments[env].HTTP.Firewall
	if len(f.Exclusions) != n+len(e.Added) {
		t.Fatalf("%d exclusions, had %d, added %d", len(f.Exclusions), n, len(e.Added))
	}
	for i, x := range e.Added {
		if got := f.Exclusions[n+i]; got.Rule != x.Rule || got.Path != x.Path {
			t.Errorf("exclusion %d is %+v, want %+v", i, got, x)
		}
	}
	// Without them, it's the file it was
	f.Exclusions = f.Exclusions[:n]
	if n == 0 {
		f.Exclusions = nil
	}
	clear := is.Environments[env]
	if h := was.Environments[env].HTTP; h == nil {
		if clear.HTTP.Firewall = nil; !reflect.DeepEqual(clear.HTTP, &manifest.HTTPOptions{}) {
			t.Errorf("http has more: %+v", clear.HTTP)
		}
		clear.HTTP = nil
	} else if h.Firewall == nil {
		clear.HTTP.Firewall = nil
	}
	is.Environments[env] = clear
	if !reflect.DeepEqual(was, is) {
		t.Errorf("the rest changed:\n%s", e.Data)
	}
}

// In each, the lines marked with + are the ones Write adds.
func TestWrite(t *testing.T) {
	for name, text := range map[string]string{
		"no http": head + `  prod:
    node: n1
    hostnames: [shop.example.com]
    port: 80
+    http:
+      firewall:
+        exclusions:
+          # Rule 1
+          - { rule: 1, path: /a }
`,
		"no http, another environment after a comment": head + `  prod:
    node: n1
    hostnames: [shop.example.com]
    port: 80   # inside
    # still prod's
+    http:
+      firewall:
+        exclusions:
+          # Rule 1
+          - { rule: 1, path: /a }

  # For the team
  staging:
    node: n1
`,
		"http without firewall": head + `  prod:
    node: n1
    hostnames: [shop.example.com]
    http:
      max_body: 2GB
      headers:
        X-Frame-Options: DENY
+      firewall:
+        exclusions:
+          # Rule 1
+          - { rule: 1, path: /a }
    port: 80
`,
		"firewall without exclusions": head + `  prod:
    node: n1
    hostnames: [shop.example.com]
    http:
      firewall:
        mode: block   # since May
        over_limit: { uploads: pass }
+        exclusions:
+          # Rule 1
+          - { rule: 1, path: /a }
      max_body: 2GB
    port: 80
`,
		"exclusions": head + `  prod:
    node: n1
    hostnames: [shop.example.com]
    http:
      firewall:
        exclusions:   # false positives
          - rule: 942100
            # the search box
            path: "/search"
          # after
+          # Rule 1
+          - { rule: 1, path: /a }
        # VP-0001 isn't for us
        patches_off: [VP-0001]
    port: 80
`,
		"a list as far left as its key": head + `  prod:
    node: n1
    hostnames: [shop.example.com]
    http:
      firewall:
        exclusions:
        - rule: 942100
        - rule: 942110
          path: /b
+        # Rule 1
+        - { rule: 1, path: /a }
        # about the mode
        mode: block
    port: 80
`,
		"keys without a value": head + `  prod:
    node: n1
    hostnames: [shop.example.com]
    port: 80
    http:
      firewall:   # soon
        # nothing yet
+        exclusions:
+          # Rule 1
+          - { rule: 1, path: /a }

  staging:
    node: n1
`,
		"exclusions without a value": head + `  prod:
    node: n1
    hostnames: [shop.example.com]
    http:
      firewall:
        exclusions:
+          # Rule 1
+          - { rule: 1, path: /a }
        mode: block
    port: 80
`,
		"four spaces": `app: shop
image: shop
environments:
    prod:
        node: n1
        hostnames: [shop.example.com]
        port: 80
+        http:
+            firewall:
+                exclusions:
+                    # Rule 1
+                    - { rule: 1, path: /a }
`,
		"environments first, and quoted": `---
"environments":
  'prod':
    node: n1
    hostnames:
    - shop.example.com
    port: 80
+    http:
+      firewall:
+        exclusions:
+          # Rule 1
+          - { rule: 1, path: /a }
# What runs
app: shop
image: shop
`,
		"a block of text with a # at the end": head + `  prod:
    node: n1
    hostnames: [shop.example.com]
    port: 80
    env:
      SCRIPT: |
        echo hi
        # not a comment
+    http:
+      firewall:
+        exclusions:
+          # Rule 1
+          - { rule: 1, path: /a }
  # a comment
  staging:
    node: n1
`,
		"values over several lines": head + `  prod:
    node: n1
    port: 80
    hostnames: [
      shop.example.com,
    ]
    env:
      TEXT: "one

        # two"
+    http:
+      firewall:
+        exclusions:
+          # Rule 1
+          - { rule: 1, path: /a }
`,
		"another document after it": head + `  prod:
    node: n1
    hostnames: [shop.example.com]
    port: 80
+    http:
+      firewall:
+        exclusions:
+          # Rule 1
+          - { rule: 1, path: /a }
---
some: thing
`,
		"anchors elsewhere": head + `  prod:
    node: n1
    hostnames: [shop.example.com]
    port: 80
    env: &env
      A: b
+    http:
+      firewall:
+        exclusions:
+          # Rule 1
+          - { rule: 1, path: /a }
  staging:
    node: n1
    env: *env
`,
	} {
		t.Run(name, func(t *testing.T) {
			var in, want strings.Builder
			for line := range strings.Lines(text) {
				if added, ok := strings.CutPrefix(line, "+"); ok {
					want.WriteString(added)
				} else {
					in.WriteString(line)
					want.WriteString(line)
				}
			}
			for ending, change := range map[string]func(string) string{
				"LF":          func(s string) string { return s },
				"CRLF":        func(s string) string { return strings.ReplaceAll(s, "\n", "\r\n") },
				"no last one": func(s string) string { return strings.TrimSuffix(s, "\n") },
				"BOM":         func(s string) string { return "\ufeff" + s },
			} {
				data := []byte(change(in.String()))
				e, err := Write(data, "prod", []Exclusion{ex(1, "/a")})
				if err != nil {
					t.Errorf("%s: %v", ending, err)
					continue
				}
				if string(e.Data) != change(want.String()) {
					t.Errorf("%s: got\n%s\nwant\n%s", ending, e.Data, change(want.String()))
				}
				checkEdit(t, data, "prod", e)
				// Again, there's nothing to do
				again, err := Write(e.Data, "prod", []Exclusion{ex(1, "/a")})
				if err != nil || len(again.Added) != 0 || len(again.Had) != 1 || !bytes.Equal(again.Data, e.Data) {
					t.Errorf("%s: again: %+v, %v", ending, again, err)
				}
			}
		})
	}
}

func TestWriteByHand(t *testing.T) {
	const env = `  prod:
    node: n1
    hostnames: [shop.example.com]
    port: 80
`
	for name, c := range map[string]struct{ data, why string }{
		"environment on a line": {head + "  prod: { node: n1, hostnames: [shop.example.com], port: 80 }\n", "prod is written on one line"},
		"http on a line":        {head + env + "    http: { max_body: 2GB }\n", "http is written on one line"},
		"http on two lines":     {head + env + "    http: { max_body: 2GB,\n      private: false }\n", "http is written on one line"},
		"firewall on a line":    {head + env + "    http:\n      firewall: { mode: block }\n", "firewall is written on one line"},
		"exclusions on a line":  {head + env + "    http:\n      firewall:\n        exclusions: [{ rule: 5 }]\n", "exclusions is written on one line"},
		"no exclusions":         {head + env + "    http:\n      firewall:\n        exclusions: []\n", "exclusions is written on one line"},
		"null":                  {head + env + "    http: null\n", "http is written on one line"},
		"all JSON":              {`{"app": "shop", "image": "shop", "environments": {"prod": {"node": "n1", "port": 80, "hostnames": ["shop.example.com"]}}}`, "the file is written on one line"},
		"anchor on the environment": {head + strings.Replace(env, "prod:", "prod: &prod", 1) +
			"  staging:\n    <<: *prod\n    hostnames: [staging.example.com]\n", "prod is shared"},
		"anchor on http":                       {head + env + "    http: &http\n      max_body: 2GB\n", "http is shared"},
		"http from another":                    {head + "  staging:\n    node: n1\n    hostnames: [staging.example.com]\n    port: 80\n    http: &http\n      max_body: 2GB\n" + env + "    http: *http\n", "http is shared"},
		"merged":                               {head + "  staging: &base\n    node: n1\n    http: { max_body: 2GB }\n    hostnames: [staging.example.com]\n    port: 80\n  prod:\n    <<: *base\n    hostnames: [shop.example.com]\n", "prod takes keys from an anchor"},
		"text that keeps its last blank lines": {head + env + "    env:\n      A: |+\n        text\n\n\n", "would change something else"},
		"old line breaks":                      {strings.ReplaceAll(head+env, "\n", "\r"), "unusual line breaks"},
		"a line separator":                     {head + env + "    # a\u2028    ttl:\n", "unusual line breaks"},
	} {
		if _, err := manifest.Parse([]byte(c.data)); err != nil {
			t.Errorf("%s: not a docktrine.yaml: %v", name, err)
			continue
		}
		e, err := Write([]byte(c.data), "prod", []Exclusion{ex(1, "/a")})
		if !errors.Is(err, ErrByHand) || !strings.Contains(err.Error(), c.why) {
			t.Errorf("%s: %v, want %s", name, err, c.why)
			if e != nil {
				t.Logf("%s", e.Data)
			}
		}
	}
}

func TestWriteRefuses(t *testing.T) {
	data := []byte(head + "  prod:\n    node: n1\n    hostnames: [shop.example.com]\n    port: 80\n  worker:\n    node: n1\n")
	for _, c := range []struct {
		data []byte
		env  string
		add  Exclusion
		why  string
	}{
		{data, "staging", ex(1, "/a"), "no environment"},
		{data, "worker", ex(1, "/a"), "no hostnames"},
		{data, "prod", ex(1, ""), "whole route"},
		{data, "prod", ex(1, "/"), "whole route"},
		{data, "prod", ex(0, "/a"), "can't be added"},
		{data, "prod", ex(1, "/a\n- x"), "characters"},
		{data, "prod", ex(1, `/a"b`), "characters"},
		{[]byte("app: shop\n"), "prod", ex(1, "/a"), "exactly one of"},
	} {
		_, err := Write(c.data, c.env, []Exclusion{c.add})
		if err == nil || !strings.Contains(err.Error(), c.why) || errors.Is(err, ErrByHand) {
			t.Errorf("%s, %+v: %v, want %s", c.env, c.add, err, c.why)
		}
	}
}

func TestWriteSeveral(t *testing.T) {
	data := []byte(head + `  prod:
    node: n1
    hostnames: [shop.example.com]
    port: 80
    http:
      firewall:
        exclusions:
          - { rule: 1, path: /api }
          - rule: 2
  staging:
    node: n1
    hostnames: [staging.example.com]
    port: 80
    http: { firewall: { exclusions: [{ rule: 1 }, { rule: 2 }, { rule: 3 }, { rule: 4 }] } }
  test:
    node: n1
    hostnames: [test.example.com]
    port: 80
  worker:
    node: n1
`)
	odd := ex(4, "/a,b:c&d;e=(f)@é")
	odd.Message = "Two\nlines # and \x1b[31mmore\t" + strings.Repeat("x", 200)
	e, err := Write(data, "prod", []Exclusion{ex(1, "/api/bookings"), ex(2, "/x"), ex(3, "/x"), ex(3, "/x/y"), ex(3, "/w"), odd})
	if err != nil {
		t.Fatal(err)
	}
	checkEdit(t, data, "prod", e)
	if len(e.Added) != 3 || len(e.Had) != 3 {
		t.Errorf("added %+v, had %+v", e.Added, e.Had)
	}
	if !reflect.DeepEqual(e.Without, []string{"test"}) {
		t.Errorf("without: %v", e.Without)
	}
	want := []string{
		"          # Rule 3", "          - { rule: 3, path: /x }",
		"          # Rule 3", "          - { rule: 3, path: /w }",
		"          # Two lines # and [31mmore " + strings.Repeat("x", 94) + "…",
		`          - { rule: 4, path: "/a,b:c&d;e=(f)@é" }`,
	}
	if !reflect.DeepEqual(e.Lines, want) {
		t.Errorf("lines:\n%s\nwant\n%s", strings.Join(e.Lines, "\n"), strings.Join(want, "\n"))
	}
}

func TestSnippet(t *testing.T) {
	x := ex(943110, "/api/bookings")
	x.Message = ""
	want := `    http:
      firewall:
        exclusions:
          - { rule: 943110, path: /api/bookings }
`
	if got := Snippet([]Exclusion{x}); got != want {
		t.Errorf("got\n%s", got)
	}
	// Pasted under an environment as in the docs, it's what Write does
	data := head + "  prod:\n    node: n1\n    hostnames: [shop.example.com]\n    port: 80\n"
	add := []Exclusion{ex(1, "/a:b,c"), ex(2, "/d")}
	e, err := Write([]byte(data), "prod", add)
	if err != nil {
		t.Fatal(err)
	}
	if got := data + Snippet(add); got != string(e.Data) {
		t.Errorf("got\n%s\nwant\n%s", got, e.Data)
	}
}

// complete adds what an example leaves out of a docktrine.yaml, so that it's a
// whole one with hostnames, and keeps the rest as it's written.
func complete(s string) string {
	if strings.HasPrefix(s, "    ") {
		s = "environments:\n  prod:\n" + s
	}
	var doc yaml.Node
	if yaml.Unmarshal([]byte(s), &doc) != nil || len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return s
	}
	get := func(n *yaml.Node, key string) *yaml.Node {
		for i := 0; i+1 < len(n.Content); i += 2 {
			if n.Content[i].Value == key {
				return n.Content[i+1]
			}
		}
		return nil
	}
	root := doc.Content[0]
	envs := get(root, "environments")
	if envs == nil || envs.Kind != yaml.MappingNode {
		return s
	}
	lines := strings.SplitAfter(s, "\n")
	for i := 0; i < len(envs.Content); i += 2 {
		env := envs.Content[i+1]
		if env.Kind != yaml.MappingNode || env.Style&yaml.FlowStyle != 0 || get(env, "<<") != nil {
			continue
		}
		for _, d := range [][2]string{{"node", "n1"}, {"port", "80"}, {"hostnames", "[shop.example.com]"}, {"healthcheck", "/up"}} {
			if get(env, d[0]) == nil && (d[0] != "node" || get(env, "replicas") == nil && get(env, "nodes") == nil) {
				lines[envs.Content[i].Line-1] += strings.Repeat(" ", env.Content[0].Column-1) + d[0] + ": " + d[1] + "\n"
			}
		}
	}
	s = strings.Join(lines, "")
	if get(root, "app") == nil {
		s = "app: shop\n" + s
	}
	if get(root, "image") == nil && get(root, "build") == nil && get(root, "compose") == nil {
		if strings.Contains(s, " service: ") {
			s = "compose: compose.yml\nexpose: { service: web, port: 80 }\n" + s
		} else {
			s = "image: shop\n" + s
		}
	}
	return s
}

// manifests are the docktrine.yaml files in the docs and the tests, whole or
// completed, and those that should have been but aren't one even then.
func manifests(t *testing.T) (found map[string]string, not []string) {
	t.Helper()
	const root = "../.."
	found = map[string]string{}
	try := func(where, s string) bool {
		_, err := manifest.Parse([]byte(s))
		if err == nil {
			found[where] = s
		}
		return err == nil
	}
	piece := func(where, s string) {
		whole, completed := try(where, s), complete(s)
		if completed != s {
			whole = try(where+" (completed)", completed) || whole
		}
		if !whole && strings.Contains(s, "environments:") {
			_, err := manifest.Parse([]byte(completed))
			not = append(not, where+": "+err.Error())
		}
	}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "node_modules" || d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		name := filepath.Base(path)
		switch {
		case strings.HasSuffix(name, ".md"):
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			for i, block := range strings.Split(string(data), "```") {
				if lang, body, ok := strings.Cut(block, "\n"); ok && i%2 == 1 && strings.HasPrefix(lang, "yaml") {
					piece(path+"#"+strconv.Itoa(i/2+1), body)
				}
			}
		case strings.HasSuffix(name, ".yaml"), strings.HasSuffix(name, ".yml"):
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			piece(path, string(data))
		case strings.HasSuffix(name, ".go") && !strings.Contains(path, "exclusions"):
			files := token.NewFileSet()
			f, err := parser.ParseFile(files, path, nil, 0)
			if err != nil {
				return err
			}
			ast.Inspect(f, func(n ast.Node) bool {
				if l, ok := n.(*ast.BasicLit); ok && l.Kind == token.STRING {
					if s, err := strconv.Unquote(l.Value); err == nil && strings.Contains(s, "\n") {
						piece(files.Position(l.Pos()).String(), s)
					}
				}
				return true
			})
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return found, not
}

func TestWriteEveryManifest(t *testing.T) {
	found, not := manifests(t)
	written := 0
	for where, text := range found {
		for _, crlf := range []bool{false, true} {
			data := []byte(text)
			if crlf {
				data = []byte(strings.ReplaceAll(text, "\n", "\r\n"))
			}
			m, err := manifest.Parse(data)
			if err != nil {
				t.Fatalf("%s: %v", where, err)
			}
			for env, e := range m.Environments {
				if len(e.Hostnames) == 0 {
					continue
				}
				edit, err := Write(data, env, []Exclusion{ex(943110, "/api/bookings"), ex(911100, "/api/é")})
				if errors.Is(err, ErrByHand) {
					t.Logf("%s, %s: %v", where, env, err)
					if !strings.Contains(err.Error(), "one line") && !strings.Contains(err.Error(), "anchor") {
						t.Errorf("%s, %s: %v\n%s", where, env, err, data)
					}
					continue
				}
				if err != nil {
					t.Errorf("%s, %s: %v", where, env, err)
					continue
				}
				checkEdit(t, data, env, edit)
				if t.Failed() {
					t.Fatalf("%s, %s", where, env)
				}
				written++
			}
		}
	}
	t.Logf("%d files, %d edits; %d aren't one", len(found), written, len(not))
	for _, where := range not {
		// Those of the tests are often wrong on purpose, or half a string
		if strings.Contains(where, "/docs/") || strings.Contains(where, "README") {
			t.Errorf("not a docktrine.yaml, even completed: %s", where)
		}
	}
	if len(found) < 50 || written < 80 {
		t.Errorf("only %d files and %d edits: aren't they found anymore?", len(found), written)
	}
}

// Whatever the file, Write adds lines and nothing else, or refuses.
func FuzzWrite(f *testing.F) {
	const env = "  prod:\n    node: n1\n    hostnames: [shop.example.com]\n    port: 80\n"
	for _, s := range []string{
		head + env,
		head + env + "    http:\n      firewall:\n        exclusions:\n          - rule: 5\n            path: /a\n        mode: block\n",
		head + env + "    http:\n      firewall:\n        exclusions:\n        - rule: 5\n      # c\n      max_body: 2GB\n  staging:\n    node: n1\n",
		head + env + "    env:\n      A: |\n        x\n        # y\n      B: >-\n        z\n\n    http:\n# c\n",
		"---\r\n" + strings.ReplaceAll(head+env, "\n", "\r\n") + "...\r\n---\r\na: b\r\n",
		head + "  a: &a\n    node: n1\n" + env + "    env: { A: \"b\n    c\" }\n",
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		e, err := Write(data, "prod", []Exclusion{ex(943110, "/api/bookings"), ex(5, "/b:c")})
		if err != nil {
			return
		}
		if len(e.Added) == 0 {
			if !bytes.Equal(e.Data, data) {
				t.Error("changed")
			}
			return
		}
		rest := bytes.SplitAfter(e.Data, []byte("\n"))
		rest = append(rest[:e.Line-1:e.Line-1], rest[min(len(rest), e.Line-1+len(e.Lines)):]...)
		if got := bytes.Join(rest, nil); !bytes.Equal(got, data) && !bytes.Equal(bytes.TrimRight(got, "\r\n"), data) {
			t.Errorf("not only lines were added to\n%q\n%q", data, e.Data)
		}
	})
}
