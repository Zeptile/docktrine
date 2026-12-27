package requests

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/exclusions"
)

var shop = Options{Hosts: []string{"shop.example.com", "api.example.com", "login.example.com"}}

func recorded(t *testing.T, browser string) []byte {
	t.Helper()
	f, err := os.Open("testdata/" + browser + ".har.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(z)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func read(t *testing.T, file string, o Options) *Result {
	t.Helper()
	res, err := Read(strings.NewReader(file), o)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// har is a recording of requests written as HAR has them.
func har(requests ...string) string {
	return `{"log":{"version":"1.2","entries":[{"request":` + strings.Join(requests, `},{"request":`) + `}]}}`
}

func quote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func post(contentType, body string) string {
	return fmt.Sprintf(`{"method":"POST","url":"https://shop.example.com/a","httpVersion":"h2","headers":[{"name":"content-type","value":%s}],"postData":{"text":%s}}`,
		quote(contentType), quote(body))
}

func sent(t *testing.T, res *Result) string {
	t.Helper()
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(res); err != nil {
		t.Fatal(err)
	}
	for _, q := range res.Requests {
		b.Write(q.BodyBase64)
	}
	return b.String()
}

// What the three browsers saved of the same clicks, by lb/labelled/record.mjs.
func TestRecordings(t *testing.T) {
	png := "\x89PNG\r\n\x1a\n\x00\xff\xfe\x80"
	for browser, want := range map[string]struct {
		o        Options
		protocol string
		unread   int
		inexact  int
	}{
		"chrome":  {shop, "HTTP/2.0", 0, 2},
		"firefox": {shop, "HTTP/2.0", 0, 0},
		"playwright": {Options{Hosts: shop.Hosts, Map: []Mapping{
			{"localhost:18005", "shop.example.com"}, {"localhost:18006", "api.example.com"}}}, "HTTP/1.1", 2, 0},
	} {
		t.Run(browser, func(t *testing.T) {
			file := recorded(t, browser)
			if n := bytes.Count(file, []byte("planted-")); n < 20 {
				t.Fatalf("only %d planted secrets in the recording", n)
			}
			res := read(t, string(file), want.o)
			out := sent(t, res)
			for _, bad := range []string{"planted", "localhost", ":authority"} {
				if strings.Contains(out, bad) {
					t.Errorf("%q is in what would be sent", bad)
				}
			}
			if len(res.Elsewhere) > 0 {
				t.Errorf("elsewhere: %v", res.Elsewhere)
			}
			if len(res.Unread) != want.unread {
				t.Errorf("unread: %v", res.Unread)
			}
			for _, u := range res.Unread {
				if u != (Unread{"POST /api/import", WhyNoBody}) {
					t.Errorf("unread: %v", u)
				}
			}
			// app.js, then app.js?v=2; the same page twice, unless the browser
			// asked another way the second time
			if res.Static != 1 {
				t.Errorf("%d static files left out", res.Static)
			}
			if res.Cookies == 0 || res.Secrets < 6 {
				t.Errorf("%d cookies and %d secrets", res.Cookies, res.Secrets)
			}
			inexact := 0
			got := map[string][]Request{}
			for _, q := range res.Requests {
				got[q.Name] = append(got[q.Name], q)
				if q.Protocol != want.protocol {
					t.Errorf("%s: protocol %q", q.Name, q.Protocol)
				}
				if q.Inexact {
					inexact++
				}
				for k, v := range q.Headers {
					low := strings.ToLower(k)
					if low == "cookie" || low == "connection" && want.protocol != "HTTP/1.1" {
						t.Errorf("%s has %s: %s", q.Name, k, v)
					}
					if (low == "origin" || low == "referer") && !strings.HasPrefix(v, "https://shop.example.com") {
						t.Errorf("%s has %s: %s", q.Name, k, v)
					}
				}
			}
			if inexact != want.inexact {
				t.Errorf("%d inexact bodies", inexact)
			}
			one := func(name string) Request {
				t.Helper()
				if len(got[name]) == 0 {
					t.Fatalf("no %s in %v", name, slices.Sorted(maps.Keys(got)))
				}
				return got[name][0]
			}
			// Written as the page sent them
			if b := one("PUT /api/profile").Body; b != `{"name":"Ana é"}` {
				t.Errorf("profile: %s", b)
			}
			if b := one("POST /api/reviews").Body; b != `{"html":"<p style=\"color:teal\"><b>Loved it</b></p>"}` {
				t.Errorf("review: %s", b)
			}
			support := got["POST /api/support"]
			if len(support) != 2 || support[0].Body != "message=The+page+says+%3Cscript%3E+failed%3B+50%25+%26+more+%2B+%C3%A9" ||
				support[1].Body != `{"user":{"name":"Ana","newPassword":"redacted"},"note":"hello"}` {
				t.Errorf("support: %+v", support)
			}
			if q := one("POST /login"); q.Body != "email=ana%40example.com&password=redacted" || q.Target != "/login?next=/account" {
				t.Errorf("login: %+v", q)
			}
			if !slices.ContainsFunc(got["GET /api/search"], func(q Request) bool {
				return q.Target == "/api/search?q=student%20union%20select%20classes%20from%20monday"
			}) {
				t.Errorf("search: %+v", got["GET /api/search"])
			}
			page := one("GET /index.html")
			if page.Target != "/index.html?access_token=redacted&page=2" {
				t.Errorf("page: %s", page.Target)
			}
			auth := 0
			for k, v := range page.Headers {
				switch strings.ToLower(k) {
				case "authorization":
					auth++
					if v != "Bearer redacted" {
						t.Errorf("authorization: %s", v)
					}
				case "x-api-key":
					auth++
					if v != "redacted" {
						t.Errorf("x-api-key: %s", v)
					}
				}
			}
			if auth != 2 {
				t.Errorf("page: %v", page.Headers)
			}
			if browser == "playwright" {
				return
			}
			up := got["POST /api/import"]
			if len(up) != 2 {
				t.Fatalf("uploads: %+v", up)
			}
			form, blob := up[0].Body+string(up[0].BodyBase64), up[1].Body+string(up[1].BodyBase64)
			if !strings.Contains(form, "name=\"apiKey\"\r\n\r\nredacted\r\n") || !strings.Contains(form, "name=\"title\"\r\n\r\nMy cat\r\n") ||
				!strings.Contains(form, "filename=\"cat.png\"\r\nContent-Type: image/png\r\n\r\n") {
				t.Errorf("form: %q", form)
			}
			if browser == "firefox" && (!strings.Contains(form, "\r\n\r\n"+png+"\r\n--") || blob != png || up[1].BodyBase64 == nil) {
				t.Errorf("binary bodies: %q, %q", form, blob)
			}
		})
	}
}

// A secret in every place a recording can have one.
func TestPlantedSecrets(t *testing.T) {
	const jwt = "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJwbGFudGVkIn0.planted-Sig0-xxxxxxx"
	const machine = "planted0a1b2c3d4e5f6"
	esc := strings.NewReplacer(":", "%3A", "/", "%2F", "?", "%3F", "=", "%3D", "&", "%26", `"`, "%22", "{", "%7B", "}", "%7D").Replace
	part := func(head, v string) string {
		return "--XX\r\nContent-Disposition: form-data; " + head + "\r\n\r\n" + v + "\r\n--XX--\r\n"
	}
	deep := `{"password":"planted-1"}`
	for range 5 {
		deep = `{"a":` + quote(deep) + `}`
	}
	for range 3 {
		deep = `{"a":` + quote(deep) + `}`
	}
	get := func(url, headers string) string {
		return `{"method":"GET","url":` + quote(url) + `,"headers":[` + headers + `]}`
	}
	h := func(name, value string) string {
		return get("https://shop.example.com/a", `{"name":`+quote(name)+`,"value":`+quote(value)+`}`)
	}
	const form, js, multi = "application/x-www-form-urlencoded", "application/json", "multipart/form-data; boundary=XX"
	for name, request := range map[string]string{
		"query":                       get("https://shop.example.com/a?x=1&token=planted-1", ""),
		"query, name encoded":         get("https://shop.example.com/a?user%5Bpass%77ord%5D=planted-1", ""),
		"query, in an address":        get("https://shop.example.com/a?next="+esc("https://b.example.com/c?api_key=planted-1"), ""),
		"query, in JSON":              get("https://shop.example.com/a?v="+esc(`{"clientSecret":"planted-1"}`), ""),
		"query, OAuth":                get("https://shop.example.com/cb?code="+machine+"&state="+machine, ""),
		"query, signed address":       get("https://shop.example.com/a?X-Amz-Credential=planted-1&X-Amz-Signature="+machine, ""),
		"query, no name":              get("https://shop.example.com/a?"+jwt, ""),
		"query, bad encoding":         get("https://shop.example.com/a?token=planted%zz", ""),
		"user and password":           get("https://planted-user:planted-1@shop.example.com/a", ""),
		"fragment":                    get("https://shop.example.com/a#access_token=planted-1", ""),
		"path parameter":              get("https://shop.example.com/a;jsessionid=planted-1/b", ""),
		"path, after a name":          get("https://shop.example.com/reset-password/"+machine, ""),
		"path, token":                 get("https://shop.example.com/a/"+jwt+"/b", ""),
		"websocket":                   get("wss://shop.example.com/ws?token=planted-1", ""),
		"cookie":                      h("Cookie", "a=planted-1"),
		"cookie, HTTP/2":              h("cookie", "a=planted-1"),
		"pseudo-header":               h(":path", "/a?token=planted-1"),
		"authorization":               h("Authorization", "Bearer planted-1"),
		"authorization, no scheme":    h("authorization", "planted-1"),
		"authorization, digest":       h("Authorization", `Digest username="planted", response="planted-1"`),
		"proxy authorization":         h("Proxy-Authorization", "Basic planted-1"),
		"key header":                  h("X-Api-Key", "planted-1"),
		"key header, other name":      h("Ocp-Apim-Subscription-Key", "planted-1"),
		"session header":              h("X-Session", "planted-1"),
		"csrf header":                 h("X-XSRF-TOKEN", "planted-1"),
		"unnamed header with JWT":     h("X-Goog-Thing", jwt),
		"header with pairs":           h("X-Config", "a=1; token=planted-1"),
		"header with JSON":            h("X-Data", `{"token":"planted-1"}`),
		"referer":                     h("Referer", "https://shop.example.com/a?token=planted-1"),
		"referer, fragment":           h("Referer", "https://shop.example.com/a#id_token=planted-1"),
		"referer, path":               h("Referer", "https://shop.example.com/reset-password/"+machine),
		"referer, user":               h("Referer", "https://ana:planted-1@shop.example.com/"),
		"page header":                 h("HX-Current-URL", "/a?token=planted-1"),
		"websocket protocol":          h("Sec-WebSocket-Protocol", "graphql-ws, "+machine),
		"form":                        post(form, "a=1&password=planted%261&b=2"),
		"form, nested name":           post(form, "user[password_confirmation]=planted-1"),
		"form, JSON inside":           post(form, "payload="+esc(`{"a":[{"token":"planted-1"}]}`)),
		"form, sent as text":          post("text/plain", "a=1&password=planted-1"),
		"form, no type":               post("", "a=1&password=planted-1"),
		"JSON":                        post(js, `{"a":{"apiKey":"planted-1"}}`),
		"JSON, escaped":               post(js, `{"pass\u0077ord":"\u0070lanted-1"}`),
		"JSON, all under a name":      post(js, `{"credentials":{"user":"planted-1","more":["planted-2",{"x":"planted-3"}]}}`),
		"JSON, name and value":        post(js, `{"fields":[{"value":"planted-1","name":"password"}]}`),
		"JSON, text in value":         post(js, `{"fields":[{"value":"{\"token\":\"planted-1\"}","name":"password"}]}`),
		"JSON, repeated member":       post(js, `{"token":"planted-1","token":"planted-2"}`),
		"JSON, in text":               post(js, `{"a":"{\"secret\":\"planted-1\"}"}`),
		"JSON, far inside":            post(js, deep),
		"JSON, address":               post(js, `{"url":"https://a.example.com/?token=planted-1"}`),
		"JSON, database address":      post(js, `{"url":"postgres://ana:planted-1@db/shop"}`),
		"JSON, vague name":            post(js, `{"key":"`+machine+`"}`),
		"JSON, list":                  post(js, `[["a",{"pin":"planted-1"}]]`),
		"JSON, as text":               post("text/plain;charset=UTF-8", `{"token":"planted-1"}`),
		"JSON, cut short":             post(js, `{"token":"planted-1","a":{"password":"planted-2","b`),
		"JSON lines":                  post("application/x-ndjson", "{\"token\":\"planted-1\"}\n{\"token\":\"planted-2\"}\n"),
		"GraphQL":                     post(js, `{"query":"mutation { login(user: \"ana\", password: \"planted-1\") { id } }"}`),
		"GraphQL, variables":          post(js, `{"query":"mutation ($p: String!) { a(p: $p) }","variables":{"newPassword":"planted-1"}}`),
		"GraphQL, not in JSON":        post("application/graphql", `mutation { login(password: "planted-1") { id } }`),
		"private key":                 post(js, `{"a":"-----BEGIN RSA PRIVATE KEY-----\nplanted\n-----END RSA PRIVATE KEY-----"}`),
		"XML":                         post("text/xml", `<a><wsse:Password Type="x">planted-1</wsse:Password><b token="planted-2"/></a>`),
		"XML, CDATA":                  post("text/xml", `<password><![CDATA[planted-1]]></password>`),
		"settings file":               post("text/plain", "A=1\nDB_PASSWORD=planted-1\nexport API_TOKEN='planted-2'\n"),
		"upload, field":               post(multi, part(`name="password"`, "planted-1")),
		"upload, JSON in a field":     post(multi, part(`name="operations"`, `{"variables":{"token":"planted-1"}}`)),
		"upload, secret file":         post(multi, part(`name="privateKey"; filename="a"`, "planted-1")),
		"upload, JSON file":           post(multi, part(`name="file"; filename="a.json"`, `{"token":"planted-1"}`)),
		"upload, wrong boundary":      post("multipart/form-data; boundary=YY", part(`name="password"`, "planted-1")),
		"upload, no type":             post("", part(`name="password"`, "planted-1")),
		"upload, before the parts":    post(multi, "planted-1\r\n"+part(`name="a"`, "1")),
		"upload, after the parts":     post(multi, part(`name="a"`, "1")+"planted-1"),
		"upload, a part's header":     post(multi, "--XX\r\nX-Token: planted-1\r\nContent-Disposition: form-data; name=\"a\"\r\n\r\n1\r\n--XX--\r\n"),
		"compressed":                  `{"method":"POST","url":"https://shop.example.com/a","headers":[{"name":"Content-Encoding","value":"gzip"}],"postData":{"text":"planted-1"}}`,
		"parameters only":             `{"method":"POST","url":"https://shop.example.com/a","headers":[],"postData":{"mimeType":"application/x-www-form-urlencoded","params":[{"name":"password","value":"planted-1"}]}}`,
		"parameters of an upload":     `{"method":"POST","url":"https://shop.example.com/a","headers":[],"postData":{"mimeType":"multipart/form-data; boundary=XX","params":[{"name":"password","value":"planted-1"},{"name":"f","fileName":"a.txt","value":"token=planted-2"}]}}`,
		"base64 body":                 `{"method":"POST","url":"https://shop.example.com/a","headers":[],"postData":{"encoding":"base64","text":"` + base64.StdEncoding.EncodeToString([]byte(`{"token":"planted-1"}`)) + `"}}`,
		"what's parsed out":           `{"method":"GET","url":"https://shop.example.com/a","headers":[],"cookies":[{"name":"a","value":"planted-1"}],"queryString":[{"name":"token","value":"planted-1"}],"comment":"planted-1"}`,
		"malformed: header":           h("X-A", "1\r\nCookie: planted-1"),
		"malformed: method":           `{"method":"GET /planted-1","url":"https://shop.example.com/a","headers":[]}`,
		"left out: other host":        get("https://other.example.net/a?token=planted-1", ""),
		"left out: no body":           `{"method":"POST","url":"https://shop.example.com/a?token=planted-1","headers":[{"name":"Content-Length","value":"9"}]}`,
		"left out: not a web address": get("data:text/plain,planted-1", ""),
	} {
		t.Run(name, func(t *testing.T) {
			res := read(t, har(request), shop)
			// The placeholder says something was found; JWTs also have the
			// word in base64
			out := sent(t, res)
			if strings.Contains(out, "planted") || strings.Contains(out, "cGxhbnRl") || strings.Contains(out, "BsYW50ZW") {
				t.Errorf("sent: %s", out)
			}
			if len(res.Requests)+len(res.Unread)+len(res.Elsewhere)+res.NotHTTP != 1 {
				t.Errorf("neither kept nor counted: %s", out)
			}
			if strings.HasPrefix(name, "upload") && strings.Contains(name, "parts") && len(res.Unread) != 1 {
				t.Errorf("sent: %s", out)
			}

			// Saved, then read again: the same, with nothing left to replace
			var saved bytes.Buffer
			if err := Write(&saved, res.Requests); err != nil {
				t.Fatal(err)
			}
			again := read(t, saved.String(), shop)
			for i := range again.Requests {
				again.Requests[i].Inexact = res.Requests[i].Inexact
			}
			if len(res.Requests) > 0 && !reflect.DeepEqual(again.Requests, res.Requests) || again.Secrets != 0 {
				t.Errorf("read again, %d replaced:\n%+v\n%+v", again.Secrets, res.Requests, again.Requests)
			}
		})
	}

	// Around the request: answers, pages, and what browsers add
	file := `{"log":{"pages":[{"title":"planted-1"}],"entries":[{"_initiator":{"url":"planted-1"},"_webSocketMessages":[{"data":"planted-1"}],
		"request":` + get("https://shop.example.com/a", "") + `,"response":{"content":{"text":"planted-1"},"headers":[{"name":"Set-Cookie","value":"planted-1"}]}}],"comment":"planted-1"}}`
	if out := sent(t, read(t, file, shop)); strings.Contains(out, "planted") {
		t.Errorf("sent: %s", out)
	}
}

// What isn't a secret is sent as it was written, since the firewall may trip
// on just that.
func TestUntouched(t *testing.T) {
	for _, body := range []struct{ kind, text string }{
		{"application/json", ` { "b" : 1.50e2, "a":"\u0041\/<b>" ,"a": [ ] , "html":"<p onclick=\"a('b')\">"}  `},
		{"application/json", `{"code":"if (a == 1) { return \"x\" }","key":"title","state":"open","session":"Morning yoga","shipping":"x","compass":"n"}`},
		{"application/json", `{"hasPassword":true,"token":null,"secret":"","note":"my password: it doesn't work"}`},
		{"application/json", `{"url":"https://a.example.com/b?c=d&e=%20f+g#h","path":"/etc/passwd"}`},
		{"application/x-www-form-urlencoded", "q=rock'n'roll+or+%2780s%27+%3d+fun&&x&y=&=z&bad=%zz&u=%2Fa%3Fb%3D1"},
		{"text/plain", "bash: /etc/profile: line 4: export: not valid; cat /etc/hosts looks fine"},
		{"text/xml", `<?xml version="1.0"?><a b="c">d</a>`},
		{"multipart/form-data; boundary=XX", "--XX\r\nContent-Disposition: form-data; name=\"f\"; filename=\"a\\b.txt\"\r\nContent-Type: text/plain\r\n\r\nSELECT 1;\r\n\r\n--X\r\n--XX\r\nContent-Disposition: form-data; name=\"n\"\r\n\r\n\r\n--XX--\r\n"},
	} {
		res := read(t, har(post(body.kind, body.text)), shop)
		if len(res.Requests) != 1 || res.Requests[0].Body != body.text || res.Secrets != 0 {
			t.Errorf("%q became\n%+v", body.text, res)
		}
	}
	for _, target := range []string{"/", "/a/../b//c?d", "/%zz?q=a|b[]=%27", "/api/orders/123?sort=-key&code=SUMMER25", "/a;v=1/b?x=1;y=2", "/cgi-bin/.%2e/etc/passwd"} {
		res := read(t, har(`{"method":"GET","url":"https://shop.example.com`+target+`","headers":[]}`), shop)
		if len(res.Requests) != 1 || res.Requests[0].Target != target || res.Secrets != 0 {
			t.Errorf("%s became %+v", target, res)
		}
	}
	for k, v := range map[string]string{
		"User-Agent": "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36", "Sec-CH-UA": `"Chromium";v="159", "Not/A)Brand";v="8"`,
		"Accept": "text/html;q=0.9,*/*;q=0.8", "Access-Control-Request-Headers": "authorization,x-api-key", "Sec-WebSocket-Key": "dGhlIHNhbXBsZSBub25jZQ==",
	} {
		res := read(t, har(`{"method":"GET","url":"https://shop.example.com/","headers":[{"name":`+quote(k)+`,"value":`+quote(v)+`}]}`), shop)
		if res.Requests[0].Headers[k] != v || res.Secrets != 0 {
			t.Errorf("%s: %s became %v", k, v, res.Requests[0].Headers)
		}
	}
}

// The patches' corpus of ordinary traffic is a list as people write them.
func TestCorpus(t *testing.T) {
	b, err := os.ReadFile("../../lb/patches/corpus/ordinary.json")
	if err != nil {
		t.Fatal(err)
	}
	var want struct{ Requests []Request }
	if err := json.Unmarshal(b, &want); err != nil {
		t.Fatal(err)
	}
	res := read(t, string(b), Options{Hosts: []string{"*.example.com", "shop.example.com"}})
	if res.Kind != KindList || len(res.Requests) != len(want.Requests) || len(res.Unread) > 0 {
		t.Fatalf("%d of %d requests; unread %v, elsewhere %v", len(res.Requests), len(want.Requests), res.Unread, res.Elsewhere)
	}
	// Of all their targets and bodies, only what's a secret changed
	changed := map[string]int{}
	for i, q := range res.Requests {
		if q.Name != want.Requests[i].Name || q.Method != want.Requests[i].Method {
			t.Errorf("%d: %s", i, q.Name)
		}
		if q.Target != want.Requests[i].Target || q.Body != want.Requests[i].Body {
			changed[q.Name] = strings.Count(q.Target+q.Body, placeholder)
		}
	}
	if want := map[string]int{"Rails form": 2, "Laravel Livewire": 1}; !maps.Equal(changed, want) {
		t.Errorf("changed: %v", changed)
	}
}

func TestHostsAndMap(t *testing.T) {
	get := func(url string) string {
		return `{"method":"GET","url":"` + url + `","httpVersion":"http/1.1","headers":[{"name":"Host","value":"x"},{"name":"Origin","value":"http://localhost:5173"},{"name":"Referer","value":"http://localhost:5173/a?b"},{"name":"X-From","value":"http://localhost:9999/"}]}`
	}
	file := har(get("http://localhost:5173/1"), get("http://localhost:3000/2"), get("https://SHOP.example.com:443/3"), get("https://shop.example.com:8443/4"),
		get("https://a.dev.example.com/5"), get("https://a.b.dev.example.com/6"), get("https://dev.example.com/7"), get("blob:https://shop.example.com/8"),
		get("http://localhost:3000/9"), get("chrome-extension://abc/a.js"), get("https://shop.example.com.evil.example.net/"), get("https://shop.example.com?q=10"))
	o := Options{Hosts: []string{"Shop.example.com", "*.dev.example.com"}}
	m, err := ParseMapping("http://LOCALHOST:5173/=shop.example.com")
	if err != nil || m != (Mapping{"localhost:5173", "shop.example.com"}) {
		t.Fatal(m, err)
	}
	o.Map = []Mapping{m}
	res := read(t, file, o)
	var got []string
	for _, q := range res.Requests {
		got = append(got, q.Headers["Host"]+q.Target)
		if q.Headers["Origin"] != "https://shop.example.com" || q.Headers["Referer"] != "https://shop.example.com/a?b" ||
			q.Headers["X-From"] != "http://localhost:9999/" {
			t.Errorf("%v", q.Headers)
		}
	}
	if want := []string{"shop.example.com/1", "shop.example.com/3", "shop.example.com:8443/4", "a.dev.example.com/5", "shop.example.com/?q=10"}; !slices.Equal(got, want) {
		t.Errorf("got %v", got)
	}
	if want := map[string]int{"localhost:3000": 2, "a.b.dev.example.com": 1, "dev.example.com": 1, "shop.example.com.evil.example.net": 1}; !maps.Equal(res.Elsewhere, want) || res.NotHTTP != 2 {
		t.Errorf("elsewhere: %v, not HTTP: %d", res.Elsewhere, res.NotHTTP)
	}

	for _, bad := range []string{"", "localhost:5173", "=shop.example.com", "localhost=", "a b=c", "localhost:5173/app=shop.example.com"} {
		if m, err := ParseMapping(bad); err == nil {
			t.Errorf("%q is %v", bad, m)
		}
	}
	for _, bad := range []Options{
		{},
		{Hosts: o.Hosts, Map: []Mapping{{"localhost", "other.example.com"}}},
		{Hosts: o.Hosts, Map: []Mapping{{"localhost", "shop.example.com"}, {"localhost", "a.dev.example.com"}}},
	} {
		if _, err := Read(strings.NewReader(file), bad); err == nil {
			t.Errorf("%+v is fine", bad)
		}
	}
}

func TestRepeatsAndStatic(t *testing.T) {
	get := func(target, referer string) string {
		return `{"method":"GET","url":"https://shop.example.com` + target + `","headers":[{"name":"Referer","value":"https://shop.example.com/` + referer + `"}]}`
	}
	res := read(t, har(
		get("/a", ""), get("/a", ""), get("/a", "b"), // One repeat
		get("/js/a.js", ""), get("/js/b.js?v=1", "c"), get("/js/c.JS", ""), // Two of a kind
		get("/js/a.css", ""), get("/css/a.js", ""), // Another extension, another directory
		get("/js/..%2fa.js", ""), get("/js/d.js?q=<script>", ""), get("/js/.git/d.js", ""), get("/js/%5Bid%5D.js", ""), // Odd ones
		get("/data.json", ""), get("/other.json", ""),
	), shop)
	if res.Repeats != 1 || res.Static != 2 || len(res.Requests) != 11 {
		t.Errorf("%d repeats, %d static, %d kept: %s", res.Repeats, res.Static, len(res.Requests), sent(t, res))
	}
	// A list is what someone wrote, all of it
	res = read(t, `[{"method":"GET","target":"/a.js"},{"method":"GET","target":"/a.js"},{"method":"GET","target":"/b.js"}]`, shop)
	if len(res.Requests) != 3 {
		t.Errorf("%d of the list", len(res.Requests))
	}
}

// Requests whose path had a secret still fold into an exclusion that covers
// the real ones.
func TestPathPlaceholderIsAnID(t *testing.T) {
	res := read(t, har(`{"method":"GET","url":"https://shop.example.com/reset-password/a1B2c3D4e5F6g7H8/new","headers":[]}`), shop)
	path := res.Requests[0].Target
	if got := exclusions.Fold([]string{path})[path]; path != "/reset-password/"+pathPlaceholder+"/new" || got != "/reset-password/" {
		t.Errorf("%s folds to %s", path, got)
	}
}

func TestLists(t *testing.T) {
	res := read(t, "\xef\xbb\xbf"+`{"about":{"any":["thing"]},"requests":[
		{"method":"POST","target":"/a b","headers":{"host":"API.example.com","Content-Length":"99"},"body_base64":"iVBORw==","protocol":"HTTP/3.0"},
		{"name":"mine","method":"GET","target":"/"}]}`, shop)
	want := []Request{
		{Name: "POST /a%20b", Method: "POST", Target: "/a%20b", Headers: map[string]string{"Host": "api.example.com"}, BodyBase64: []byte("\x89PNG"), Protocol: "HTTP/3.0"},
		{Name: "mine", Method: "GET", Target: "/", Headers: map[string]string{"Host": "shop.example.com"}},
	}
	if !reflect.DeepEqual(res.Requests, want) {
		t.Errorf("got %+v", res.Requests)
	}
	for file, why := range map[string]string{
		`[{"method":"GET"}]`: "request 1 (no name): needs a method and a target",
		`[{"name":"x","method":"GET","target":"/"},{"method":"GET","path":"/"}]`:     `request 2: json: unknown field "path"`,
		`[{"name":"x","method":"GET","target":"a"}]`:                                 "request 1 (x): it isn't a valid request",
		`[{"name":"x","method":"GET","target":"/","protocol":"h2"}]`:                 "protocol must be",
		`[{"name":"x","method":"GET","target":"/","body":"a","body_base64":"YQ=="}]`: "not both",
		`[{"name":"x","method":"GET","target":"/","headers":{"A":"b\nc"}}]`:          "valid request",
		`[{"method":"GET","target":"/"}`:                                             "request 2: unexpected end",
	} {
		if _, err := Read(strings.NewReader(file), shop); err == nil || !strings.Contains(err.Error(), why) {
			t.Errorf("%s: %v", file, err)
		}
	}
	if _, err := Read(strings.NewReader(`[{"method":"GET","target":"/"}]`), Options{Hosts: []string{"*.example.com"}}); err == nil {
		t.Error("a list without a host, for a wildcard only")
	}
}

func TestNeitherKind(t *testing.T) {
	for _, file := range []string{"", "openapi: 3.1.0\npaths: {}\n", `"x"`, "3", "{}", `{"openapi":"3.1.0","paths":{}}`, `{"log":[]}`, `{"log":{"version":"1.2"}}`, `{"requests":{}}`, "PK\x03\x04"} {
		if _, err := Read(strings.NewReader(file), shop); !errors.Is(err, ErrUnknown) {
			t.Errorf("%q: %v", file, err)
		}
	}
	whole := har(`{"method":"GET","url":"https://shop.example.com/","headers":[]}`)
	for n := len(`{"log":{`); n < len(whole)-1; n++ {
		if res, err := Read(strings.NewReader(whole[:n]), shop); err == nil {
			t.Errorf("cut after %q: %+v", whole[:n], res)
		}
	}
}

func TestLimits(t *testing.T) {
	var many []string
	for i := range MaxRequests + 5 {
		many = append(many, fmt.Sprintf(`{"method":"GET","url":"https://shop.example.com/%d","headers":[]}`, i))
	}
	// A repeat isn't one more
	res := read(t, har(append(many, many[0])...), shop)
	if len(res.Requests) != MaxRequests || len(res.Unread) != 5 || res.Repeats != 1 || res.Unread[0] != (Unread{"GET /1000", WhyLimit}) {
		t.Errorf("%d kept, %d repeats, unread %v", len(res.Requests), res.Repeats, res.Unread)
	}

	// In size as sent: < is six bytes there
	big := strings.Repeat("<", 1<<20)
	res = read(t, har(post("text/plain", big), post("text/plain", big+"1"), post("text/plain", strings.Repeat("a", MaxBytes+1)), post("text/plain", "b")), shop)
	if b, _ := json.Marshal(res.Requests); len(res.Requests) != 2 || len(res.Unread) != 2 || len(b) > MaxBytes {
		t.Errorf("%d kept, unread %v", len(res.Requests), res.Unread)
	}

	// In depth: brackets, text in text, and a file that's nothing but
	for name, body := range map[string]string{
		"arrays":     strings.Repeat("[", 1e6) + strings.Repeat("]", 1e6),
		"objects":    strings.Repeat(`{"a":`, 2e5) + `{"token":"planted"}` + strings.Repeat("}", 2e5),
		"unfinished": strings.Repeat(`{"token":"planted","a":`, 1e5),
	} {
		res := read(t, har(post("application/json", body)), shop)
		if len(res.Requests) != 1 || strings.Contains(res.Requests[0].Body, "planted") {
			t.Errorf("%s: %d kept, unread %v", name, len(res.Requests), res.Unread)
		}
	}
	if _, err := Read(strings.NewReader(`{"log":{"x":`+strings.Repeat("[", 1e6)), shop); err == nil {
		t.Error("a deep file is fine")
	}
	if _, err := readUpTo(1<<20, io.MultiReader(strings.NewReader(`{"log":{"x":"`), endless{}), shop); !errors.Is(err, errTooBig) {
		t.Errorf("an endless file: %v", err)
	}
}

type endless struct{}

func (endless) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'a'
	}
	return len(p), nil
}

// Whatever a file has, reading it ends, and what comes out can be read again
// with nothing more to replace.
func FuzzRead(f *testing.F) {
	f.Add("application/json", `{"token":"a","b":[{"name":"password","value":1}]}`, "/a?token=b&c={}")
	f.Add("multipart/form-data; boundary=XX", "--XX\r\nContent-Disposition: form-data; name=\"a\"\r\n\r\n1\r\n--XX--\r\n", "/a;b=c/reset/x")
	f.Add("application/x-www-form-urlencoded", "a=%7B%22token%22%3A1%7D", "/a?u=%2Fb%3Ftoken%3Dc")
	f.Add("text/xml", "<token>a</token> password='b' key: c", "/")
	f.Fuzz(func(t *testing.T, kind, body, target string) {
		res, err := Read(strings.NewReader(har(`{"method":"POST","url":`+quote("https://shop.example.com/"+target)+`,"headers":[{"name":"Content-Type","value":`+quote(kind)+`}],"postData":{"text":`+quote(body)+`}}`)), shop)
		if err != nil || len(res.Requests) == 0 {
			return
		}
		var b bytes.Buffer
		Write(&b, res.Requests)
		again, err := Read(&b, shop)
		if err != nil || len(again.Requests) != 1 {
			t.Fatalf("%v: %+v", err, again)
		}
		if again.Secrets != 0 {
			t.Errorf("%d more:\n%+v\n%+v", again.Secrets, res.Requests, again.Requests)
		}
	})
}
