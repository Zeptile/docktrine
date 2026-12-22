package docktrine

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func newPrivate(t *testing.T) *privateLists {
	t.Helper()
	old := thePrivate
	p := &privateLists{routes: map[string]*privateSet{}, file: filepath.Join(t.TempDir(), "private.json")}
	thePrivate = p
	t.Cleanup(func() { thePrivate = old })
	return p
}

func request(remote string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "https://app.example.com/", nil)
	r.RemoteAddr = remote
	return r
}

func TestPrivateMatcher(t *testing.T) {
	p := newPrivate(t)
	m := PrivateMatcher{Route: "12"}
	// No list yet: no one
	if m.Match(request("10.88.255.200:40000")) {
		t.Fatal("matched a route with no list")
	}
	p.set("12", PrivateList{Addresses: []string{"10.88.255.200"}}, true)
	for remote, want := range map[string]bool{
		"10.88.255.200:40000":        true,
		"[::ffff:10.88.255.200]:443": true,
		"10.88.255.201:40000":        false,
		"203.0.113.9:5000":           false,
		"garbage":                    false,
	} {
		if got := m.Match(request(remote)); got != want {
			t.Errorf("%s: %v, want %v", remote, got, want)
		}
	}
	// Another route's list doesn't count
	if (PrivateMatcher{Route: "13"}).Match(request("10.88.255.200:1")) {
		t.Error("route 13 matched route 12's device")
	}
	// A header can't pretend
	r := request("203.0.113.9:5000")
	r.Header.Set("X-Forwarded-For", "10.88.255.200")
	if m.Match(r) {
		t.Error("X-Forwarded-For was believed")
	}
	p.remove("12")
	if m.Match(request("10.88.255.200:40000")) {
		t.Error("matched after the list was dropped")
	}
}

func TestPrivateStateFile(t *testing.T) {
	p := newPrivate(t)
	p.set("12", PrivateList{Hash: "h", Addresses: []string{"10.88.255.200", "10.88.255.199"}}, true)
	data, err := os.ReadFile(p.file)
	if err != nil {
		t.Fatal(err)
	}
	var saved map[string]PrivateList
	if err := json.Unmarshal(data, &saved); err != nil || saved["12"].Hash != "h" || len(saved["12"].Addresses) != 2 {
		t.Fatalf("saved %s (%v)", data, err)
	}
	// A restarted Caddy loads it before any request
	t.Setenv("DOCKTRINE_PRIVATE_FILE", p.file)
	fresh := newPrivate(t)
	fresh.file = ""
	privateLoadOnce = sync.Once{}
	startPrivate()
	if !(PrivateMatcher{Route: "12"}).Match(request("10.88.255.199:1")) {
		t.Error("the restarted matcher doesn't know route 12's devices")
	}
}

func TestPrivateAdmin(t *testing.T) {
	newPrivate(t)
	privateLoadOnce.Do(func() {})
	a := &Admin{}
	rec := httptest.NewRecorder()
	if err := a.privateRoute(rec, httptest.NewRequest(http.MethodPut, "/docktrine/private/7", strings.NewReader(`{"hash":"x","addresses":["10.88.255.200"]}`))); err != nil || rec.Code != http.StatusNoContent {
		t.Fatalf("put: %v %d", err, rec.Code)
	}
	if err := a.privateRoute(httptest.NewRecorder(), httptest.NewRequest(http.MethodPut, "/docktrine/private/7", strings.NewReader(`{"addresses":["not an address"]}`))); err == nil {
		t.Error("a bad address was taken")
	}
	if err := a.privateRoute(httptest.NewRecorder(), httptest.NewRequest(http.MethodPut, "/docktrine/private/7", strings.NewReader(`{"addresses":[],"extra":1}`))); err == nil {
		t.Error("an unknown field was taken")
	}
	rec = httptest.NewRecorder()
	if err := a.privateList(rec, httptest.NewRequest(http.MethodGet, "/docktrine/private", nil)); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Routes map[string]PrivateList `json:"routes"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.Routes["7"].Hash != "x" {
		t.Fatalf("get: %s (%v)", rec.Body, err)
	}
	if err := a.privateRoute(httptest.NewRecorder(), httptest.NewRequest(http.MethodDelete, "/docktrine/private/7", nil)); err != nil {
		t.Fatal(err)
	}
	if (PrivateMatcher{Route: "7"}).Match(request("10.88.255.200:1")) {
		t.Error("matched after DELETE")
	}
}
