package requests

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/exclusions"
)

const calledFrom = "https://shop.example.com"

func described(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("testdata/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func byName(res *Result) map[string]Request {
	out := map[string]Request{}
	for _, q := range res.Requests {
		out[q.Name] = q
	}
	return out
}

func TestDescription(t *testing.T) {
	res := read(t, described(t), Options{Hosts: shop.Hosts, From: calledFrom})
	got := byName(res)
	type made struct{ target, kind, body string }
	const photos = "/v2/classes/" + pathPlaceholder + "/photos/" + madeID + ".jpg"
	for name, want := range map[string]made{
		"POST /bookings": {"/v2/bookings", "application/json",
			`{"floor":1,"at":"2026-01-02T03:04:05Z","sessionId":"redacted","seat":4,"note":"","agreed":true}`},
		"GET /classes":                        {`/v2/classes?page=5&sort=by+day&tags=yoga&ids=3%2C4&filter%5Bfrom%5D=2026-01-02&filter%5Broom%5D%5Bfloor%5D=1&where=%7B%22a%22%3A%5B1%5D%7D`, "", ""},
		"DELETE /classes":                     {"/v2/classes?page=1", "", ""},
		"PUT /classes/{name}/photos/{id}.jpg": {photos, "image/png", madeFile},
		"PUT /classes/{name}/photos/{id}.jpg (value 2 of name)": {strings.Replace(photos, pathPlaceholder, "yoga", 1), "image/png", madeFile},
		"PUT /classes/{name}/photos/{id}.jpg (multipart/form-data)": {photos, "multipart/form-data; boundary=" + boundary,
			strings.ReplaceAll("--B\r\nContent-Disposition: form-data; name=\"photo\"; filename=\"file.bin\"\r\nContent-Type: image/png\r\n\r\n"+madeFile+
				"\r\n--B\r\nContent-Disposition: form-data; name=\"about\"\r\nContent-Type: application/json\r\n\r\n{\"floor\":1,\"at\":\"2026-01-02T03:04:05Z\"}"+
				"\r\n--B\r\nContent-Disposition: form-data; name=\"title\"\r\n\r\ntex\r\n--B--\r\n", "--B", "--"+boundary)},
		"QUERY /{kind}/reports": {"/v2/daily/reports", "application/x-www-form-urlencoded",
			"text=text&rooms=1&room=%7B%22floor%22%3A1%2C%22at%22%3A%222026-01-02T03%3A04%3A05Z%22%7D"},
		"QUERY /{kind}/reports (value 2 of kind)": {"/v2/weekly/reports", "application/x-www-form-urlencoded",
			"text=text&rooms=1&room=%7B%22floor%22%3A1%2C%22at%22%3A%222026-01-02T03%3A04%3A05Z%22%7D"},
		"QUERY /{kind}/reports (application/xml)": {"/v2/daily/reports", "application/xml",
			"<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<Room><floor>1</floor><at>2026-01-02T03:04:05Z</at></Room>"},
		"POST /payments":                         {"/v2/payments", "application/json", `{"card":"visa"}`},
		"POST /payments (application/json text)": {"/v2/payments", "application/json", `{"card":"other"}`},
		// The only form with a name that no example has
		"POST /payments (application/json form 2)": {"/v2/payments", "application/json", `{"iban":"text","api_token":"redacted"}`},
		// left is required, so the one inside takes the other way
		"POST /loops":                           {"/v2/loops", "application/json", `{"left":"text","parent":"text","all":["text"]}`},
		"POST /loops (application/json form 2)": {"/v2/loops", "application/json", `"text"`},
	} {
		q, ok := got[name]
		body := q.Body + string(q.BodyBase64)
		if have := (made{q.Target, q.Headers["Content-Type"], body}); !ok || have != want {
			t.Errorf("%s (%v)\n got %q\nwant %q", name, ok, have, want)
		}
		if q.Headers["Host"] != "api.example.com" || q.Headers["Referer"] != calledFrom+"/" || q.Headers["User-Agent"] == "" {
			t.Errorf("%s: headers %v", name, q.Headers)
		}
		delete(got, name)
	}
	if len(got) > 0 {
		t.Errorf("also made %v", slices.Collect(maps.Keys(got)))
	}
	if h := byName(res)["GET /classes"].Headers; h["X-Trace"] != "texttext" || h["X-Api-Key"] != placeholder || h["Cookie"] != "" || h["Origin"] != calledFrom {
		t.Errorf("headers %v", h)
	}
	if h := byName(res)["DELETE /classes"].Headers; h["X-Api-Key"] != "" {
		t.Errorf("a key where none is asked for: %v", h)
	}
	unread := []Unread{
		{"POST /rooms", "it refers to another file (rooms.yaml#/Room), which isn't read: bundle them into one"},
		{"GET /rooms", "it refers to #/components/parameters/Gone, which isn't in the file"},
		{"PUT /loops", errLoop.Error()},
		{"PATCH /loops", errLoop.Error()},
	}
	if !reflect.DeepEqual(res.Unread, unread) {
		t.Errorf("unread %v", res.Unread)
	}
	if res.Kind != KindDescription || res.Secrets != 0 || res.Cookies != 0 || res.Partial != 0 || len(res.Elsewhere) != 0 {
		t.Errorf("%+v", res)
	}

	// Saved, it's a list with the same requests
	var b strings.Builder
	if err := Write(&b, res.Requests); err != nil {
		t.Fatal(err)
	}
	if again := read(t, b.String(), shop); !reflect.DeepEqual(again.Requests, res.Requests) {
		t.Error("read again, the saved requests differ")
	}
}

// An exclusion for a made request has to cover the real ones.
func TestDescriptionPathsFold(t *testing.T) {
	for path, want := range map[string]string{
		"/orders/{id}":                 "/orders/",
		"/orders/{id}.json":            "/orders/",
		"/orders/{id}:cancel":          "/orders/",
		"/orders/{a}...{b}/diff":       "/orders/",
		"/orders/{undeclared}":         "/orders/",
		"/orders/{name}/x":             "/orders/",
		"/reset-password/{token}/done": "/reset-password/",
	} {
		file := `{"paths":{` + quote(path) + `:{"parameters":[
			{"in":"path","name":"id","schema":{"type":"integer"}},{"in":"path","name":"a","schema":{}},{"in":"path","name":"b"},
			{"in":"path","name":"token","schema":{"type":"string"}},{"in":"path","name":"name","schema":{"type":"string","example":"first"}}],
			"get":{}}},"openapi":"3.0.3"}`
		res := read(t, file, shop)
		if len(res.Requests) == 0 {
			t.Fatalf("%s: %+v", path, res)
		}
		target := res.Requests[0].Target
		if got := exclusions.Fold([]string{target})[target]; got != want {
			t.Errorf("%s: %s folds to %s", path, target, got)
		}
	}
}

func TestDescriptionServers(t *testing.T) {
	one := func(servers string, o Options) (host, target string, res *Result) {
		t.Helper()
		res = read(t, `{"openapi":"3.0.0",`+servers+`"paths":{"/a":{"get":{}}}}`, o)
		if len(res.Requests) == 0 {
			return "", "", res
		}
		return res.Requests[0].Headers["Host"], res.Requests[0].Target, res
	}
	local := Options{Hosts: shop.Hosts, Map: []Mapping{{"localhost:3000", "api.example.com"}}, From: "http://localhost:3000"}
	for _, c := range []struct {
		servers      string
		o            Options
		host, target string
	}{
		{"", shop, "shop.example.com", "/a"},
		{`"servers":[],`, shop, "shop.example.com", "/a"},
		{`"servers":[{"url":"/v1/"}],`, shop, "shop.example.com", "/v1/a"},
		{`"servers":[{"url":"./v1"}],`, shop, "shop.example.com", "/v1/a"},
		{`"servers":[{"url":"HTTPS://API.example.com:443"}],`, shop, "api.example.com", "/a"},
		{`"servers":[{"url":"http://localhost:3000/v1"}],`, local, "api.example.com", "/v1/a"},
		{`"servers":[{"url":"http://localhost:3000/v1"}],`, shop, "", ""},
	} {
		host, target, res := one(c.servers, c.o)
		if host != c.host || target != c.target {
			t.Errorf("%s: %s %s, %v", c.servers, host, target, res.Elsewhere)
		}
		if host == "" && res.Elsewhere["localhost:3000"] != 1 {
			t.Errorf("%s: elsewhere %v", c.servers, res.Elsewhere)
		}
		// The site is the API itself, so a GET has no Origin
		if c.o.From != "" && (res.Requests[0].Headers["Referer"] != "https://api.example.com/" || res.Requests[0].Headers["Origin"] != "") {
			t.Errorf("%s: headers %v", c.servers, res.Requests[0].Headers)
		}
	}
	if _, err := Read(strings.NewReader(`{"openapi":"3.0.0","paths":{"/a":{"get":{}}}}`), Options{Hosts: []string{"*.example.com"}}); err == nil {
		t.Error("a description without a host, for a wildcard only")
	}
}

// A real secret in an example goes the way of one in a recording.
func TestDescriptionSecrets(t *testing.T) {
	res := read(t, `{"openapi":"3.0.0","paths":{"/a":{"post":{
		"parameters":[{"in":"query","name":"access_token","example":"planted-1"},{"in":"header","name":"X-Auth","example":"planted-2"},
			{"in":"path","name":"token","examples":{"a":{"value":"planted-3"},"b":{"value":"planted-4"}}}],
		"requestBody":{"content":{"application/json":{"example":{"user":{"password":"planted-5"}}}}}}}}}`, shop)
	if out := sent(t, res); strings.Contains(out, "planted") || res.Secrets == 0 {
		t.Errorf("%d replaced\n%s", res.Secrets, out)
	}
}

func TestNotDescriptions(t *testing.T) {
	loop := "openapi: 3.0.0\npaths: {/a: {post: {requestBody: {content: {application/json: {example: &x {a: *x}}}}}}}\n"
	for file, why := range map[string]string{
		`{"swagger":"2.0","paths":{"/a":{"get":{}}}}`:           errSwagger.Error(),
		"info: {}\nswagger: '2.0'\n":                            errSwagger.Error(),
		"openapi: 4.0.0\n":                                      "OpenAPI 4.0.0",
		"openapi: 3.1.0\npaths: {}\n":                           "without any operation",
		`{"openapi":"3.1.0"}`:                                   "without any operation",
		"openapi: 3.1.0\npaths: [\n":                            "reading the API description: yaml",
		`{"openapi":"3.1.0","paths":{"/a":`:                     "unexpected EOF",
		`{"openapi":"3.1.0"} {}`:                                "something follows",
		`{"openapi":"3.1.0","x":` + strings.Repeat("[", 1e6):    "nested over",
		"openapi: 3.1.0\nx: " + strings.Repeat("[", 5000):       "reading the API description",
		"x: " + strings.Repeat("a", maxDescription) + "\nopen:": ErrUnknown.Error(),
	} {
		if _, err := Read(strings.NewReader(file), shop); err == nil || !strings.Contains(err.Error(), why) {
			t.Errorf("%.60q: %v", file, err)
		}
	}
	for _, start := range []string{`{"openapi":"3.1.0","x":"`, `{"x":"`, "openapi: 3.1.0\nx: "} {
		_, err := readUpTo(64<<20, io.MultiReader(strings.NewReader(start), endless{}), shop)
		if !errors.Is(err, errLarge) && !errors.Is(err, errTooBig) {
			t.Errorf("%q without an end: %v", start, err)
		}
	}
	// The value's a loop, so it's made up instead
	if res := read(t, loop, shop); len(res.Requests) != 1 {
		t.Errorf("%+v", res)
	}
}

// What a small file can grow into is bounded.
func TestDescriptionLimits(t *testing.T) {
	// Each schema has the next ten times: 10^30 values
	var b strings.Builder
	b.WriteString(`{"openapi":"3.0.0","paths":{"/a":{"post":{"requestBody":{"content":{"application/json":{"schema":{"$ref":"#/s/0"}}}}},
		"put":{"requestBody":{"content":{"application/json":{"schema":{"$ref":"#/r/0"}}}}}}},"s":{`)
	for _, list := range []string{"", "r"} {
		for i := range 30 {
			var members, required []string
			for j := range 10 {
				ref := "s"
				if list != "" {
					ref, required = "r", append(required, fmt.Sprintf(`"m%d"`, j))
				}
				members = append(members, fmt.Sprintf(`"m%d":{"$ref":"#/%s/%d"}`, j, ref, i+1))
			}
			fmt.Fprintf(&b, `"%d":{"properties":{%s},"required":[%s]},`, i, strings.Join(members, ","), strings.Join(required, ","))
		}
		b.WriteString(`"30":{}}`)
		if list == "" {
			b.WriteString(`,"r":{`)
		}
	}
	b.WriteString("}")
	start := time.Now()
	res := read(t, b.String(), shop)
	if len(res.Requests) != 1 || res.Partial != 1 || !strings.Contains(res.Requests[0].Body, `"m9"`) || strings.Count(res.Requests[0].Body, ":") > maxValues {
		t.Errorf("%+v", res)
	}
	if !reflect.DeepEqual(res.Unread, []Unread{{"PUT /a", errTooLarge.Error()}}) {
		t.Errorf("unread %v", res.Unread)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("took %s", d)
	}

	// Past the most one check takes, it's variations that are missing first
	paths := map[string]any{}
	for i := range MaxRequests - 1 {
		paths[fmt.Sprintf("/a%d", i)] = map[string]any{"get": map[string]any{
			"parameters": []any{map[string]any{"in": "query", "name": "q", "examples": map[string]any{"a": map[string]any{"value": 1}, "b": map[string]any{"value": 2}}}}}}
	}
	file, _ := json.Marshal(map[string]any{"openapi": "3.0.0", "paths": paths})
	res = read(t, string(file), shop)
	if len(res.Requests) != MaxRequests || len(res.Unread) != MaxRequests-2 {
		t.Errorf("%d kept, %d unread", len(res.Requests), len(res.Unread))
	}
	for _, u := range res.Unread {
		if !strings.HasSuffix(u.Name, "(value 2 of q)") || u.Why != WhyLimit {
			t.Fatalf("unread %v", u)
		}
	}
}

func TestParseOrigin(t *testing.T) {
	for s, want := range map[string]string{
		"https://shop.example.com": calledFrom, "https://Shop.example.com:443/": calledFrom, "shop.example.com": calledFrom,
		"http://localhost:5173": "http://localhost:5173",
		"":                      "", "https://": "", "ftp://a": "", "https://a/b": "", "https://a?b": "", "https://u:p@a": "", "a b": "",
	} {
		if got, err := ParseOrigin(s); got != want || (err != nil) != (want == "") {
			t.Errorf("%q: %q, %v", s, got, err)
		}
	}
}

// TestPublicDescriptions reads every file in DOCKTRINE_TEST_DESCRIPTIONS, a
// directory of real API descriptions: too large to keep here. Each operation
// has to be made or listed, whatever the file.
func TestPublicDescriptions(t *testing.T) {
	dir := os.Getenv("DOCKTRINE_TEST_DESCRIPTIONS")
	if dir == "" {
		t.Skip("DOCKTRINE_TEST_DESCRIPTIONS isn't set")
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*"))
	for _, name := range files {
		t.Run(filepath.Base(name), func(t *testing.T) {
			f, err := os.Open(name)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			start := time.Now()
			// Any host is the environment's
			res, err := Read(f, Options{Hosts: []string{"shop.example.com", "*.com", "*.io", "*.github.com", "*.stripe.com", "*.twilio.com", "*.openai.com", "*.swagger.io"}, From: calledFrom})
			if err != nil {
				t.Fatal(err)
			}
			took := time.Since(start)
			b, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			root, err := yamlTree(b)
			if b[0] == '{' {
				root, err = jsonTree(strings.NewReader(string(b)))
			}
			if err != nil {
				t.Fatal(err)
			}
			seen := map[string]bool{}
			for _, q := range res.Requests {
				seen[q.Name] = true
			}
			missing := 0
			for _, u := range res.Unread {
				seen[u.Name] = true
				if u.Why != WhyLimit {
					missing++
					t.Logf("%s: %s", u.Name, u.Why)
				}
			}
			ops := 0
			for path, item := range root.get("paths").fields {
				for _, m := range methods {
					if item.get(m) != nil {
						ops++
						if !seen[shorten(strings.ToUpper(m)+" "+path)] {
							t.Errorf("%s %s is neither made nor listed", m, path)
						}
					}
				}
			}
			t.Logf("%d operations: %d requests, %d past the limits, %d not made, %d partial, elsewhere %v, %s",
				ops, len(res.Requests), len(res.Unread)-missing, missing, res.Partial, res.Elsewhere, took.Round(time.Millisecond))
		})
	}
}

func FuzzDescription(f *testing.F) {
	b, err := os.ReadFile("testdata/openapi.yaml")
	if err != nil {
		f.Fatal(err)
	}
	f.Add(string(b))
	f.Add(`{"openapi":"3.0.0","paths":{"/a?b#c":{"post":{"requestBody":{"content":{"*/*":{"schema":{"$ref":"#"}}}}}}}}`)
	f.Fuzz(func(t *testing.T, file string) {
		res, err := Read(strings.NewReader(file), shop)
		if err != nil || len(res.Requests) == 0 {
			return
		}
		var b strings.Builder
		Write(&b, res.Requests)
		again, err := Read(strings.NewReader(b.String()), shop)
		if err != nil || len(again.Requests) != len(res.Requests) {
			t.Fatalf("%v: %+v", err, again)
		}
	})
}
