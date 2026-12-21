package distribution

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/registry"
	"github.com/gofiber/fiber/v2"
	_ "github.com/mattn/go-sqlite3"
)

type testRegistry struct {
	t     *testing.T
	app   *fiber.App
	db    *database.DB
	store *registry.Store
}

func newTestRegistry(t *testing.T) *testRegistry {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("CONFIG_PATH", dir)
	db, err := database.NewDatabaseConnection()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	signer, err := registry.LoadSigner(dir)
	if err != nil {
		t.Fatal(err)
	}
	store, err := registry.Open(db, filepath.Join(dir, "registry"), signer)
	if err != nil {
		t.Fatal(err)
	}
	app := fiber.New(fiber.Config{StreamRequestBody: true, BodyLimit: 1 << 10})
	New(db, store, "https://docktrine.example.com").Mount(app)
	return &testRegistry{t: t, app: app, db: db, store: store}
}

// key makes an API key for a new user with a role on a scope.
func (r *testRegistry) key(username, role, scope string) string {
	r.t.Helper()
	u, _, err := r.db.CreateUser(username, "", []database.NewGrant{{Role: role, Scope: scope}}, nil, "test")
	if err != nil {
		r.t.Fatal(err)
	}
	k, err := r.db.CreateAPIKey(username+" key", &u.ID)
	if err != nil {
		r.t.Fatal(err)
	}
	return k.Key
}

type client struct {
	r     *testRegistry
	user  string
	pass  string
	token string
}

func (r *testRegistry) client(pass string) *client {
	return &client{r: r, user: "someone", pass: pass}
}

// do sends a request the way Docker does: on a 401 it gets a token for
// the challenge's scope and tries again.
func (c *client) do(method, path string, body []byte, header map[string]string) *http.Response {
	c.r.t.Helper()
	for attempt := 0; ; attempt++ {
		req := httptest.NewRequest(method, path, bytes.NewReader(body))
		req.Host = "docktrine.example.com"
		for k, v := range header {
			req.Header.Set(k, v)
		}
		if c.token != "" {
			req.Header.Set("Authorization", "Bearer "+c.token)
		}
		res, err := c.r.app.Test(req, -1)
		if err != nil {
			c.r.t.Fatal(err)
		}
		if res.StatusCode != 401 || attempt > 0 || c.pass == "" {
			return res
		}
		challenge := res.Header.Get("WWW-Authenticate")
		scope := ""
		if i := strings.Index(challenge, `scope="`); i >= 0 {
			scope = challenge[i+7:]
			scope = scope[:strings.Index(scope, `"`)]
		}
		if !strings.Contains(challenge, `realm="https://docktrine.example.com/v2/token"`) {
			c.r.t.Fatalf("challenge %q doesn't point at the token endpoint", challenge)
		}
		c.token = c.getToken(scope)
	}
}

func (c *client) getToken(scope string) string {
	c.r.t.Helper()
	req := httptest.NewRequest("GET", "/v2/token?service=docktrine.example.com&scope="+scope, nil)
	req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(c.user+":"+c.pass)))
	res, err := c.r.app.Test(req, -1)
	if err != nil {
		c.r.t.Fatal(err)
	}
	if res.StatusCode != 200 {
		return ""
	}
	var out struct {
		Token string `json:"token"`
	}
	json.NewDecoder(res.Body).Decode(&out)
	return out.Token
}

// refused: a 403, or a 401 for a token that can't have the scope
func refused(res *http.Response) bool {
	return res.StatusCode == 403 || (res.StatusCode == 401 && strings.Contains(res.Header.Get("WWW-Authenticate"), "insufficient_scope"))
}

func digestOf(b []byte) string {
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// pushBlob uploads a blob in two chunks, as docker push does.
func (c *client) pushBlob(repo string, content []byte) string {
	c.r.t.Helper()
	d := digestOf(content)
	res := c.do("POST", "/v2/"+repo+"/blobs/uploads/", nil, nil)
	if res.StatusCode != 202 {
		c.r.t.Fatalf("start upload: %d %s", res.StatusCode, readAll(res))
	}
	loc := res.Header.Get("Location")
	half := len(content) / 2
	res = c.do("PATCH", loc, content[:half], map[string]string{"Content-Type": "application/octet-stream"})
	if res.StatusCode != 202 {
		c.r.t.Fatalf("patch: %d %s", res.StatusCode, readAll(res))
	}
	if got, want := res.Header.Get("Range"), fmt.Sprintf("0-%d", half-1); half > 0 && got != want {
		c.r.t.Errorf("Range = %q, want %q", got, want)
	}
	loc = res.Header.Get("Location")
	res = c.do("PATCH", loc, content[half:], nil)
	if res.StatusCode != 202 {
		c.r.t.Fatalf("patch 2: %d %s", res.StatusCode, readAll(res))
	}
	res = c.do("PUT", res.Header.Get("Location")+"?digest="+d, nil, nil)
	if res.StatusCode != 201 {
		c.r.t.Fatalf("finish upload: %d %s", res.StatusCode, readAll(res))
	}
	return d
}

func readAll(res *http.Response) string {
	b, _ := io.ReadAll(res.Body)
	return string(b)
}

func imageManifest(config string, configSize int, layers map[string]int) []byte {
	ls := []map[string]any{}
	for d, n := range layers {
		ls = append(ls, map[string]any{"mediaType": "application/vnd.oci.image.layer.v1.tar+gzip", "digest": d, "size": n})
	}
	m, _ := json.Marshal(map[string]any{
		"schemaVersion": 2,
		"mediaType":     registry.MediaTypeOCIManifest,
		"config":        map[string]any{"mediaType": "application/vnd.oci.image.config.v1+json", "digest": config, "size": configSize},
		"layers":        ls,
	})
	return m
}

// pushImage pushes a one-layer image and returns its manifest's digest.
func (c *client) pushImage(repo, tag, arch, layer string) string {
	c.r.t.Helper()
	config := []byte(`{"os":"linux","architecture":"` + arch + `","config":{}}`)
	cd := c.pushBlob(repo, config)
	ld := c.pushBlob(repo, []byte(layer))
	m := imageManifest(cd, len(config), map[string]int{ld: len(layer)})
	res := c.do("PUT", "/v2/"+repo+"/manifests/"+tag, m, map[string]string{"Content-Type": registry.MediaTypeOCIManifest})
	if res.StatusCode != 201 {
		c.r.t.Fatalf("put manifest: %d %s", res.StatusCode, readAll(res))
	}
	if res.Header.Get("Docker-Content-Digest") != digestOf(m) {
		c.r.t.Errorf("Docker-Content-Digest = %q, want %q", res.Header.Get("Docker-Content-Digest"), digestOf(m))
	}
	return digestOf(m)
}

func TestPushAndPull(t *testing.T) {
	r := newTestRegistry(t)
	admin := r.client(r.key("alex", "admin", "*"))

	// docker login: the version check, then a token for nothing in particular
	res := admin.do("GET", "/v2/", nil, nil)
	if res.StatusCode != 200 {
		t.Fatalf("GET /v2/ after login = %d", res.StatusCode)
	}
	if res.Header.Get("Docker-Distribution-API-Version") != "registry/2.0" {
		t.Error("missing Docker-Distribution-API-Version")
	}

	// A layer bigger than the API's body limit, streamed to disk
	big := strings.Repeat("layer data ", 1000)
	config := []byte(`{"os":"linux","architecture":"arm64","variant":"v8"}`)
	cd := admin.pushBlob("shop", config)
	ld := admin.pushBlob("shop", []byte(big))

	// Already there: HEAD says so with its size
	res = admin.do("HEAD", "/v2/shop/blobs/"+ld, nil, nil)
	if res.StatusCode != 200 || res.Header.Get("Content-Length") != fmt.Sprint(len(big)) {
		t.Fatalf("HEAD blob = %d, length %q", res.StatusCode, res.Header.Get("Content-Length"))
	}

	m := imageManifest(cd, len(config), map[string]int{ld: len(big)})
	res = admin.do("PUT", "/v2/shop/manifests/v1", m, map[string]string{"Content-Type": registry.MediaTypeOCIManifest})
	if res.StatusCode != 201 {
		t.Fatalf("put manifest: %d %s", res.StatusCode, readAll(res))
	}

	// Pull it back
	res = admin.do("GET", "/v2/shop/manifests/v1", nil, map[string]string{"Accept": registry.MediaTypeOCIManifest})
	if got := readAll(res); res.StatusCode != 200 || got != string(m) {
		t.Fatalf("get manifest = %d %q", res.StatusCode, got)
	}
	if res.Header.Get("Content-Type") != registry.MediaTypeOCIManifest {
		t.Errorf("Content-Type = %q", res.Header.Get("Content-Type"))
	}
	res = admin.do("HEAD", "/v2/shop/manifests/v1", nil, nil)
	if res.StatusCode != 200 || res.Header.Get("Docker-Content-Digest") != digestOf(m) ||
		res.Header.Get("Content-Length") != fmt.Sprint(len(m)) {
		t.Errorf("HEAD manifest = %d %q length %q", res.StatusCode, res.Header.Get("Docker-Content-Digest"), res.Header.Get("Content-Length"))
	}
	res = admin.do("GET", "/v2/shop/blobs/"+ld, nil, nil)
	if got := readAll(res); got != big {
		t.Fatalf("blob came back as %d bytes", len(got))
	}

	// Tags, catalog, and what the management API sees
	res = admin.do("GET", "/v2/shop/tags/list", nil, nil)
	if got := readAll(res); !strings.Contains(got, `"tags":["v1"]`) {
		t.Errorf("tags = %s", got)
	}
	res = admin.do("GET", "/v2/_catalog", nil, nil)
	if got := readAll(res); !strings.Contains(got, `"shop"`) {
		t.Errorf("catalog = %s", got)
	}
	tags, err := r.store.ListTags("shop")
	if err != nil || len(tags) != 1 {
		t.Fatalf("ListTags = %v, %v", tags, err)
	}
	if tags[0].PushedBy != "alex (alex key)" || len(tags[0].Platforms) != 1 || tags[0].Platforms[0] != "linux/arm64/v8" {
		t.Errorf("tag = %+v", tags[0])
	}
	if want := int64(len(m) + len(config) + len(big)); tags[0].Size != want {
		t.Errorf("size = %d, want %d", tags[0].Size, want)
	}

	// The push is in the audit log
	var n int
	r.db.QueryRow(`SELECT COUNT(*) FROM audit_events WHERE action = 'registry.push' AND target = 'image:shop:v1' AND outcome = 'ok'`).Scan(&n)
	if n != 1 {
		t.Errorf("%d push events in the audit log", n)
	}

	// A manifest whose layers aren't there is refused
	bad := imageManifest(cd, len(config), map[string]int{digestOf([]byte("missing")): 7})
	res = admin.do("PUT", "/v2/shop/manifests/v2", bad, map[string]string{"Content-Type": registry.MediaTypeOCIManifest})
	if res.StatusCode != 400 || !strings.Contains(readAll(res), "MANIFEST_BLOB_UNKNOWN") {
		t.Errorf("manifest with a missing layer: %d", res.StatusCode)
	}

	// A wrong digest is refused
	res = admin.do("POST", "/v2/shop/blobs/uploads/?digest="+digestOf([]byte("other")), []byte("content"), nil)
	if res.StatusCode != 400 || !strings.Contains(readAll(res), "DIGEST_INVALID") {
		t.Errorf("wrong digest: %d", res.StatusCode)
	}
}

func TestMultiPlatformAndMount(t *testing.T) {
	r := newTestRegistry(t)
	c := r.client(r.key("alex", "admin", "*"))
	amd := c.pushImage("shop", "amd64-only", "amd64", "amd layer")
	arm := c.pushImage("shop", "arm64-only", "arm64", "arm layer")

	index, _ := json.Marshal(map[string]any{
		"schemaVersion": 2,
		"mediaType":     registry.MediaTypeOCIIndex,
		"manifests": []map[string]any{
			{"mediaType": registry.MediaTypeOCIManifest, "digest": amd, "size": 1, "platform": map[string]string{"os": "linux", "architecture": "amd64"}},
			{"mediaType": registry.MediaTypeOCIManifest, "digest": arm, "size": 1, "platform": map[string]string{"os": "linux", "architecture": "arm64"}},
			{"mediaType": registry.MediaTypeOCIManifest, "digest": amd, "size": 1, "platform": map[string]string{"os": "unknown", "architecture": "unknown"}},
		},
	})
	res := c.do("PUT", "/v2/shop/manifests/latest", index, map[string]string{"Content-Type": registry.MediaTypeOCIIndex})
	if res.StatusCode != 201 {
		t.Fatalf("put index: %d %s", res.StatusCode, readAll(res))
	}
	tags, _ := r.store.ListTags("shop")
	for _, tag := range tags {
		if tag.Tag == "latest" && (!tag.Index || strings.Join(tag.Platforms, ",") != "linux/amd64,linux/arm64") {
			t.Errorf("index tag = %+v", tag)
		}
	}

	// An index's manifest can't be deleted on its own
	res = c.do("DELETE", "/v2/shop/manifests/"+amd, nil, nil)
	if res.StatusCode != 409 {
		t.Errorf("deleting a listed manifest = %d", res.StatusCode)
	}

	// Mount a layer into another repository
	layer := digestOf([]byte("amd layer"))
	// Docker asks for pull on the source too
	c.token = c.getToken("repository:shop/worker:pull,push&scope=repository:shop:pull")
	res = c.do("POST", "/v2/shop/worker/blobs/uploads/?mount="+layer+"&from=shop", nil, nil)
	if res.StatusCode != 201 {
		t.Fatalf("mount = %d %s", res.StatusCode, readAll(res))
	}
	res = c.do("HEAD", "/v2/shop/worker/blobs/"+layer, nil, nil)
	if res.StatusCode != 200 {
		t.Errorf("mounted blob = %d", res.StatusCode)
	}
	// ...but not a blob that's only somewhere else
	res = c.do("HEAD", "/v2/shop/worker/blobs/"+digestOf([]byte("arm layer")), nil, nil)
	if res.StatusCode != 404 {
		t.Errorf("blob of another repository = %d", res.StatusCode)
	}
}

func TestRegistryAccess(t *testing.T) {
	r := newTestRegistry(t)
	admin := r.client(r.key("alex", "admin", "*"))
	admin.pushImage("shop", "v1", "amd64", "shop layer")
	admin.pushImage("blog", "v1", "amd64", "blog layer")

	// No credentials: a challenge, for pulls and pushes alike
	anon := r.client("")
	for _, req := range []struct{ method, path string }{
		{"GET", "/v2/"},
		{"GET", "/v2/shop/manifests/v1"},
		{"POST", "/v2/shop/blobs/uploads/"},
		{"GET", "/v2/_catalog"},
	} {
		res := anon.do(req.method, req.path, nil, nil)
		if res.StatusCode != 401 || !strings.HasPrefix(res.Header.Get("WWW-Authenticate"), "Bearer realm=") {
			t.Errorf("%s %s without credentials = %d", req.method, req.path, res.StatusCode)
		}
	}

	// Wrong key: no token
	if tok := r.client("dkt_nope").getToken("repository:shop:pull"); tok != "" {
		t.Error("a revoked or made-up key got a token")
	}
	// Passwords aren't accepted
	if tok := r.client("hunter2hunter2").getToken("repository:shop:pull"); tok != "" {
		t.Error("a password got a token")
	}
	// A forged token is refused
	forged := r.client("")
	forged.token = "dkr.eyJzdWIiOiJ4IiwiYWNjZXNzIjpbeyJyZXBvIjoiKiIsImFjdGlvbnMiOlsiKiJdfV0sImV4cCI6OTk5OTk5OTk5OX0.AAAA"
	if res := forged.do("GET", "/v2/shop/manifests/v1", nil, nil); res.StatusCode != 401 {
		t.Errorf("forged token = %d", res.StatusCode)
	}

	// A viewer on app shop can pull shop, can't push it, and can't see blog
	viewer := r.client(r.key("vic", "viewer", "app:shop"))
	if res := viewer.do("GET", "/v2/shop/manifests/v1", nil, nil); res.StatusCode != 200 {
		t.Errorf("viewer pull = %d", res.StatusCode)
	}
	res := viewer.do("POST", "/v2/shop/blobs/uploads/", nil, nil)
	if body := readAll(res); !refused(res) || !strings.Contains(body, "registry.push") {
		t.Errorf("viewer push = %d %s", res.StatusCode, body)
	}
	viewer.token = ""
	if res := viewer.do("GET", "/v2/blog/manifests/v1", nil, nil); !refused(res) {
		t.Errorf("viewer pull of another app = %d", res.StatusCode)
	}
	viewer.token = ""
	if res := viewer.do("GET", "/v2/_catalog", nil, nil); !refused(res) {
		t.Errorf("catalog without pull everywhere = %d", res.StatusCode)
	}

	// A deployer on shop pushes to shop and shop/worker, but can't delete
	dep := r.client(r.key("dee", "deployer", "app:shop"))
	dep.pushImage("shop/worker", "v1", "amd64", "worker layer")
	dep.token = ""
	if res := dep.do("DELETE", "/v2/shop/manifests/v1", nil, nil); !refused(res) {
		t.Errorf("deployer delete = %d", res.StatusCode)
	}
	// Mounting from a repository it can't pull falls back to an upload
	dep.token = ""
	res = dep.do("POST", "/v2/shop/blobs/uploads/?mount="+digestOf([]byte("blog layer"))+"&from=blog", nil, nil)
	if res.StatusCode != 202 {
		t.Errorf("mount from a repository it can't pull = %d", res.StatusCode)
	}

	// Basic auth straight on /v2 works too
	req := httptest.NewRequest("GET", "/v2/shop/tags/list", nil)
	req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte("x:"+viewer.pass)))
	if res, _ := r.app.Test(req, -1); res.StatusCode != 200 {
		t.Errorf("basic auth on /v2 = %d", res.StatusCode)
	}

	// A deploy's credential pulls what it was made for
	builtin := registry.NewBuiltin(r.store, registry.Hosts{Port: "3000"})
	for _, tc := range []struct {
		repos []string
		repo  string
		want  bool
	}{
		{[]string{"shop"}, "shop", true}, {[]string{"shop"}, "shop/worker", false}, {[]string{"shop"}, "blog", false},
		{[]string{"shop/*"}, "shop/worker", true}, {[]string{"shop/*"}, "shop", true}, {[]string{"shop/*"}, "blog", false},
		{nil, "shop", false},
	} {
		c := r.client(builtin.PullCredential(tc.repos...))
		if res := c.do("GET", "/v2/"+tc.repo+"/manifests/v1", nil, nil); (res.StatusCode == 200) != tc.want {
			t.Errorf("credential for %v on %s = %d", tc.repos, tc.repo, res.StatusCode)
		}
	}

	// Node credentials pull anything, and push nothing
	node := r.client(builtin.PullCredential("*"))
	if res := node.do("GET", "/v2/blog/manifests/v1", nil, nil); res.StatusCode != 200 {
		t.Errorf("node pull = %d", res.StatusCode)
	}
	if res := node.do("POST", "/v2/blog/blobs/uploads/", nil, nil); !refused(res) {
		t.Errorf("node push = %d", res.StatusCode)
	}

	// Refusals are audited
	var n int
	r.db.QueryRow(`SELECT COUNT(*) FROM audit_events WHERE outcome = 'denied' AND via = 'registry'`).Scan(&n)
	if n == 0 {
		t.Error("refusals weren't audited")
	}
}

func TestChallengeBehindProxy(t *testing.T) {
	r := newTestRegistry(t)
	cases := []struct {
		host, proto, fwdHost, want string
	}{
		// DOCKTRINE_URL's own host is always https
		{"docktrine.example.com", "", "", `realm="https://docktrine.example.com/v2/token"`},
		{"localhost:3000", "", "", `realm="http://localhost:3000/v2/token"`},
		{"internal:3000", "https", "registry.lan", `realm="https://registry.lan/v2/token",service="registry.lan"`},
	}
	for _, tc := range cases {
		req := httptest.NewRequest("GET", "/v2/", nil)
		req.Host = tc.host
		if tc.proto != "" {
			req.Header.Set("X-Forwarded-Proto", tc.proto)
		}
		if tc.fwdHost != "" {
			req.Header.Set("X-Forwarded-Host", tc.fwdHost)
		}
		res, _ := r.app.Test(req, -1)
		if got := res.Header.Get("WWW-Authenticate"); !strings.Contains(got, tc.want) {
			t.Errorf("%s: challenge %q, want %q", tc.host, got, tc.want)
		}
	}
}

func TestGCKeepsReferencedBlobs(t *testing.T) {
	r := newTestRegistry(t)
	c := r.client(r.key("alex", "admin", "*"))
	keep := c.pushImage("shop", "v1", "amd64", "shared layer")
	c.pushImage("shop", "v2", "amd64", "v2 only layer")
	// An upload of a layer whose manifest hasn't arrived yet
	pending := c.pushBlob("shop", []byte("pushing right now"))

	// Within the grace period, nothing goes
	if res, err := r.store.GC(registry.GCOptions{Untagged: true}); err != nil || res.Blobs != 0 {
		t.Fatalf("GC during the grace period: %+v, %v", res, err)
	}

	// Remove v2's tag, then collect as if an hour had passed
	if err := r.store.DeleteTag("shop", "v2"); err != nil {
		t.Fatal(err)
	}
	r.store.Grace = -time.Minute
	res, err := r.store.GC(registry.GCOptions{Untagged: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.Manifests != 1 {
		t.Errorf("removed %d manifests, want v2's", res.Manifests)
	}
	// v2's manifest and layer (its config is v1's too), and the pending
	// blob, past the (negative) grace period with nothing referring to it
	if res.Blobs != 3 {
		t.Errorf("removed %d blobs, want 3", res.Blobs)
	}

	// v1 still pulls, whole
	if res := c.do("GET", "/v2/shop/manifests/v1", nil, nil); res.StatusCode != 200 {
		t.Fatalf("v1 after GC = %d", res.StatusCode)
	}
	if _, err := r.store.StatBlob("shop", digestOf([]byte("shared layer"))); err != nil {
		t.Errorf("v1's layer was collected: %v", err)
	}
	if _, err := r.store.StatBlob("shop", pending); err == nil {
		t.Error("an old unreferenced blob was kept")
	}
	_ = keep

	// Untagged images an environment runs by digest stay
	digest := c.pushImage("shop", "v3", "amd64", "v3 layer")
	r.store.DeleteTag("shop", "v3")
	res, _ = r.store.GC(registry.GCOptions{Untagged: true, Keep: map[string]bool{"shop@" + digest: true}})
	if res.Manifests != 0 {
		t.Errorf("removed a manifest an environment runs")
	}
	if _, err := r.store.StatBlob("shop", digestOf([]byte("v3 layer"))); err != nil {
		t.Errorf("a layer of a kept manifest was collected")
	}
}

func TestTokenPasswordGrant(t *testing.T) {
	r := newTestRegistry(t)
	key := r.key("alex", "deployer", "app:shop")
	form := "grant_type=password&service=x&client_id=containerd&username=alex&password=" + key + "&scope=repository:shop:pull,push"
	req := httptest.NewRequest("POST", "/v2/token", strings.NewReader(form))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, _ := r.app.Test(req, -1)
	var out struct {
		AccessToken string `json:"access_token"`
	}
	json.NewDecoder(res.Body).Decode(&out)
	claims, err := r.store.Signer().Verify(out.AccessToken)
	if res.StatusCode != 200 || err != nil || !claims.Allows("shop", registry.Push) {
		t.Fatalf("password grant = %d, %v", res.StatusCode, err)
	}

	req = httptest.NewRequest("POST", "/v2/token", strings.NewReader("grant_type=refresh_token&refresh_token=x"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if res, _ := r.app.Test(req, -1); res.StatusCode != 400 {
		t.Errorf("refresh grant = %d, want 400 so clients fall back to GET", res.StatusCode)
	}
}
