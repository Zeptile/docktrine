package exclusions

import (
	"bufio"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestIsID(t *testing.T) {
	ids := []string{
		"7", "4711", "2024-05-17", "203.0.113.7",
		"3f2a9c1e-77b0-4c1d-9e2f-0a1b2c3d4e5f", "3F2A9C1E-77B0-4C1D-9E2F-0A1B2C3D4E5F", "3f2a9c1e77b04c1d9e2f0a1b2c3d4e5f",
		"01ARZ3NDEKTSV4RRFFQ69G5FAV",                // ULID
		"507f1f77bcf86cd799439011",                  // MongoDB
		"cjld2cjxh0000qzrmn831i7rn",                 // cuid
		"V1StGXR8_Z5jdHi6B-myT", "xKjQwPzRtLmNbVcD", // nanoid
		"dQw4w9WgXcQ", // YouTube
		"cus_NffrFeUfNV2Hib", "order-123456", "h467zg3r-ptqp", "3f2a9c1e-77b0",
		"da39a3ee5e6b4b0d3255bfef95601890afd80709", // SHA-1
		"app.4f9a8c7d.js",                          // a build's file
		"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U",
		"ann@example.com",
	}
	for _, s := range ids {
		if !isID(s) {
			t.Errorf("isID(%q) = false", s)
		}
	}
	for _, s := range []string{
		"", "api", "v1", "v2", "V10", "v1.2", "1.1", "4.18.2", "bookings", "oauth2", "oauth2-callback", "auth0", "s3", "mp3", "2fa", "3ds",
		"i18n", "l10n", "k8s", "h264", "base64", "sha256sum", "web3", "wp-login.php", "photo1.jpg", "step-3", "top-10-tips-for-2024",
		"getUserProfileSettings", "createOrUpdateBooking", "XMLHttpRequest", "internationalization", "privacy-policy-and-terms-of-service",
		"main.css", "site_map.xml", "MyLongControllerName", "über-uns", "予約", "@scope", "facade", "deadbeef", "*", "8f3a",
	} {
		if isID(s) {
			t.Errorf("isID(%q) = true", s)
		}
	}
}

// Random IDs of the usual kinds: few may be missed, since a missed one only
// means a path of its own.
func TestRandomIDs(t *testing.T) {
	var r *rand.Rand
	from := func(alphabet string, n int) string {
		b := make([]byte, n)
		for i := range b {
			b[i] = alphabet[r.IntN(len(alphabet))]
		}
		return string(b)
	}
	const small, capitals, digits = "abcdefghijklmnopqrstuvwxyz", "ABCDEFGHIJKLMNOPQRSTUVWXYZ", "0123456789"
	for name, k := range map[string]struct {
		make func() string
		min  int
	}{
		"number":  {func() string { return fmt.Sprint(r.IntN(1e9)) }, 1000},
		"uuid":    {func() string { return uuid.NewString() }, 1000},
		"hex 24":  {func() string { return from("0123456789abcdef", 24) }, 995},
		"hex 8":   {func() string { return from("0123456789abcdef", 8) }, 900},
		"base62":  {func() string { return from(small+capitals+digits, 22) }, 990},
		"nanoid":  {func() string { return from(small+capitals+digits+"_-", 21) }, 950},
		"base36":  {func() string { return from(small+digits, 25) }, 990},
		"youtube": {func() string { return from(small+capitals+digits+"_-", 11) }, 700},
	} {
		r = rand.New(rand.NewPCG(1, 2))
		n := 0
		for range 1000 {
			if isID(k.make()) {
				n++
			}
		}
		if n < k.min {
			t.Errorf("%s: %d of 1000 recognised, want %d", name, n, k.min)
		}
	}
}

func TestFold(t *testing.T) {
	for _, c := range []struct {
		paths, want string
	}{
		{"/api/bookings", "/api/bookings"},
		{"/api/bookings/42", "/api/bookings/"},
		{"/api/bookings/42/", "/api/bookings/"},
		{"/api/bookings/42/seats/7", "/api/bookings/"},
		// Short ones need each other
		{"/api/bookings/8f3a/seats", "/api/bookings/8f3a/seats"},
		{"/api/bookings/8f3a/seats /api/bookings/77b0/seats", "/api/bookings/ /api/bookings/"},
		{"/a/8f3a /a/77b0 /a/ab12 /a/face /a/mine", "/a/ /a/ /a/ /a/face /a/mine"},
		{"/a/8f3a /b/77b0", "/a/8f3a /b/77b0"},
		// Versions and names with a number aren't IDs, however many
		{"/api/v1/users /api/v2/users", "/api/v1/users /api/v2/users"},
		{"/auth/oauth2 /auth/saml2 /auth/web3", "/auth/oauth2 /auth/saml2 /auth/web3"},
		{"/42", "/"},
		{"/42/edit", "/"},
		{"/", "/"},
		{"/cart;jsessionid=0a1b", "/cart"},
		{"/;jsessionid=0a1b", "/"},
		{"/shop/;v=1/x", "/shop/"},
		{"/u/ann@example.com/photo", "/u/"},
		{"", ""}, {"*", "*"},
		{"/a//b", "/a//b"},
	} {
		paths := strings.Split(c.paths, " ")
		got := Fold(paths)
		for i, want := range strings.Split(c.want, " ") {
			if got[paths[i]] != want {
				t.Errorf("Fold(%s): %q gives %q, want %q", c.paths, paths[i], got[paths[i]], want)
			}
		}
	}
}

func refuse(rule int, paths ...string) []Refused {
	var out []Refused
	for _, p := range paths {
		out = append(out, Refused{Rule: rule, Message: fmt.Sprint("Rule ", rule), Path: p})
	}
	return out
}

// brief is an answer on a line: paths, + for joined, then the reasons.
func brief(list []Exclusion) string {
	var out []string
	for _, e := range list {
		s := e.Path
		if e.Joined {
			s += "+"
		}
		if e.Why != "" {
			s = "(" + e.Why + ")"
		}
		out = append(out, s)
	}
	return strings.Join(out, " ")
}

func TestFind(t *testing.T) {
	for _, c := range []struct {
		name, paths, want string
	}{
		{"one", "/api/bookings", "/api/bookings"},
		{"same twice", "/api/bookings /api/bookings", "/api/bookings"},
		{"ids", "/api/bookings/8f3a/seats /api/bookings/77b0/seats", "/api/bookings/"},
		{"with and without an id", "/api/bookings /api/bookings/42", "/api/bookings"},
		{"one starts with the other", "/search /searches", "/search"},
		{"apart", "/api/a /api/b /api/c /api/d /api/e", "/api/a /api/b /api/c /api/d /api/e"},
		{"joined", "/api/a /api/b /api/c /api/d /api/e /api/f", "/api/+"},
		{"the deepest first", "/api/x/a /api/x/b /api/x/c /api/y/a /api/y/b /api/z", "/api/x/+ /api/y/a /api/y/b /api/z"},
		{"only those of one segment", "/api/a /api/b /api/c /api/d /api/e /api/f /shop/a /shop/b", "/api/+ /shop/a /shop/b"},
		{"the whole route", "/ /42 /api/a", "/api/a (" + WhyRoute + ")"},
		{"everywhere", "/a /b /c /d /e /f", "(" + WhyEverywhere + ")"},
		{"characters", `/my%20file /a"b /a'b /a\b /a|b /a{b} /ok`, ""},
		{"dots", "/static/../css /a/./b /a//b /ok", "/ok (" + WhyDots + ")"},
		{"other languages", "/über-uns /予約", "/über-uns /予約"},
		{"cut by the gateway", "/" + strings.Repeat("a", 511) + "…", "(" + WhyLong + ")"},
		{"cut after an id", "/files/42/" + strings.Repeat("a", 500) + "…", "/files/"},
		{"not a path", "*", "(" + WhyCharacters + ")"},
	} {
		if c.name == "characters" {
			c.want = "/ok (" + WhyCharacters + ")"
		}
		if got := brief(Find(refuse(1, strings.Split(c.paths, " ")...), nil)); got != c.want {
			t.Errorf("%s: %s\n got %s\nwant %s", c.name, c.paths, got, c.want)
		}
	}
	// A space, and what a terminal would act on
	for _, p := range []string{"/a b", "/a\x1b[31m", "/a\u202eb", "/a\nb", "/a\u00a0b", "/a\xff"} {
		if got := brief(Find(refuse(1, p), nil)); got != "("+WhyCharacters+")" {
			t.Errorf("%q: %s", p, got)
		}
	}
	if got := Find(nil, []string{"/a"}); len(got) != 0 {
		t.Errorf("nothing refused: %v", got)
	}
}

func TestFindSays(t *testing.T) {
	refused := append(refuse(942100, "/search", "/search", "/api/bookings/42"), refuse(911100, "/api/bookings/43")...)
	seen := []string{"/search", "/searches", "/searching/x", "/sea", "/api/bookings/44", "/api/bookings/export", "/api/bookings"}
	want := []Exclusion{
		{Rule: 911100, Message: "Rule 911100", Path: "/api/bookings/", For: []string{"/api/bookings/43"}, Also: []string{"/api/bookings/export"}, Requests: 1},
		{Rule: 942100, Message: "Rule 942100", Path: "/api/bookings/", For: []string{"/api/bookings/42"}, Also: []string{"/api/bookings/export"}, Requests: 1},
		{Rule: 942100, Message: "Rule 942100", Path: "/search", For: []string{"/search"}, Also: []string{"/searches", "/searching/x"}, Requests: 2},
	}
	got := Find(refused, seen)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
	if x := got[2].LB(); x.Rule != 942100 || x.Path != "/search" {
		t.Errorf("LB: %+v", x)
	}
}

// Whatever is refused is offered or explained once, and what's offered covers
// it and isn't the whole route.
func checkFind(t *testing.T, refused []Refused, seen []string) []Exclusion {
	t.Helper()
	got := Find(refused, seen)
	said := map[string]bool{}
	requests := 0
	for _, e := range got {
		requests += e.Requests
		if (e.Path == "") == (e.Why == "") {
			t.Errorf("neither or both of a path and a reason: %+v", e)
		}
		if e.Path != "" && strings.Trim(e.Path, "/") == "" {
			t.Errorf("the whole route: %+v", e)
		}
		for _, p := range append(append([]string{}, e.For...), e.Also...) {
			if !strings.HasPrefix(p, e.Path) {
				t.Errorf("%q doesn't cover %q", e.Path, p)
			}
		}
		for _, p := range e.For {
			k := fmt.Sprint(e.Rule, p)
			if said[k] {
				t.Errorf("%d %q is there twice", e.Rule, p)
			}
			said[k] = true
		}
	}
	for _, r := range refused {
		if !said[fmt.Sprint(r.Rule, r.Path)] {
			t.Errorf("%d %q is missing", r.Rule, r.Path)
		}
	}
	if requests != len(refused) {
		t.Errorf("%d requests, want %d", requests, len(refused))
	}
	return got
}

// The events of lb/labelled: what the app's own visitors ran into.
func TestFindLabelled(t *testing.T) {
	f, err := os.Open("../../lb/labelled/events/detect.jsonl.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	var browser, all []Refused
	lines := bufio.NewScanner(z)
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		var e struct {
			Kind, Path string
			Rule       int  `json:"rule_id"`
			Would      bool `json:"would_block"`
		}
		if err := json.Unmarshal(lines.Bytes(), &e); err != nil {
			t.Fatal(err)
		}
		if !e.Would {
			continue
		}
		r := Refused{Rule: e.Rule, Path: e.Path}
		all = append(all, r)
		if e.Kind == "browser" {
			browser = append(browser, r)
		}
	}
	if len(browser) == 0 {
		t.Fatal("no events")
	}
	got := map[int]string{}
	for _, e := range checkFind(t, browser, nil) {
		got[e.Rule] = strings.TrimSpace(got[e.Rule] + " " + brief([]Exclusion{e}))
	}
	for rule, want := range map[int]string{
		911100: "/api/bookings/ /api/profile",
		920420: "/api/import /api/track",
		943110: "/api/bookings",
		942100: "/api/search",
		941100: "/api/reviews /api/support",
	} {
		if got[rule] != want {
			t.Errorf("%d: %s, want %s", rule, got[rule], want)
		}
	}
	checkFind(t, all, nil)
}

func TestFindRandom(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	words := []string{"api", "api", "api", "a", "ab", "bookings", "42", "8f3a", "77b0", "ab12", "", "..", "x y", "v1", "é", ";s=1", "z;s=1", "…"}
	for range 3000 {
		var refused []Refused
		var seen []string
		for range r.IntN(30) {
			p := ""
			for range 1 + r.IntN(5) {
				p += "/" + words[r.IntN(len(words))]
			}
			if r.IntN(3) == 0 {
				seen = append(seen, p)
			} else {
				refused = append(refused, Refused{Rule: 1 + r.IntN(2), Path: p})
			}
		}
		checkFind(t, refused, seen)
		if t.Failed() {
			t.Fatalf("%+v %q", refused, seen)
		}
	}
}

// As many events as Docktrine keeps, all on paths of their own: a scanner can
// do that.
func TestFindMany(t *testing.T) {
	letters := func(i int) string {
		return strings.NewReplacer("0", "a", "1", "b", "2", "c", "3", "d", "4", "e", "5", "f", "6", "g", "7", "h", "8", "i", "9", "j").Replace(fmt.Sprint(i))
	}
	var refused []Refused
	for i := range 100000 {
		refused = append(refused, Refused{Rule: 1, Path: "/api/" + letters(i/2) + strings.Repeat("/x", i%40) + "/" + letters(i)})
	}
	start := time.Now()
	got := Find(refused, nil)
	if took := time.Since(start); took > 20*time.Second {
		t.Errorf("took %s", took)
	} else {
		t.Log(took)
	}
	if brief(got) != "/api/+" {
		t.Errorf("got %d: %.200s", len(got), brief(got))
	}
}
