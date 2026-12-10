package selfupdate

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestPick(t *testing.T) {
	releases := []string{"v1.0.0", "v0.3.0-rc.1", "v0.2.10", "v0.2.9", "v0.2.1", "v0.2.0"}
	cases := []struct{ current, due, major string }{
		{"v0.2.0", "v0.2.10", "v1.0.0"},
		{"v0.2.10", "", "v1.0.0"},
		{"v1.0.0", "", ""},
		{"v0.2.1-rc.1", "v0.2.10", "v1.0.0"},
		{"dev", "", ""},
	}
	for _, c := range cases {
		due, major := Pick(c.current, releases)
		if due != c.due || major != c.major {
			t.Errorf("Pick(%s) = %q, %q; want %q, %q", c.current, due, major, c.due, c.major)
		}
	}
}

func TestOverviewAndRequest(t *testing.T) {
	feed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`<feed><entry><link href="https://github.com/Zeptile/docktrine/releases/tag/v0.2.1"/></entry>
<entry><link href="https://github.com/Zeptile/docktrine/releases/tag/v0.2.0"/></entry></feed>`))
	}))
	defer feed.Close()
	data := t.TempDir()
	s := New(data, "v0.2.0")
	s.feed = feed.URL

	o := s.Overview(context.Background())
	if o.Due != "v0.2.1" || o.Updater || o.Requested {
		t.Errorf("without the updater: %+v", o)
	}
	if err := s.Request("ana"); err != ErrNoUpdater {
		t.Errorf("a request with no updater: %v", err)
	}

	os.MkdirAll(filepath.Join(data, "updates"), 0755)
	os.WriteFile(filepath.Join(data, "updates", "settings.json"), []byte(`{"enabled":true,"policy":"minor","manager":"systemd"}`), 0644)
	os.WriteFile(filepath.Join(data, "updates", "status.json"), []byte(`{"at":"2026-12-10T04:12:00Z","outcome":"current","message":"ok","version":"v0.2.0","by":"nightly update"}`), 0644)
	if err := s.Request("ana"); err != nil {
		t.Fatal(err)
	}
	o = s.Overview(context.Background())
	if !o.Updater || !o.Requested || o.Last == nil || o.Last.Outcome != "current" || !o.Settings.Enabled {
		t.Errorf("with the updater: %+v", o)
	}
}

// A release published after the last look shows up on Check, not Overview.
func TestCheckSeesNewRelease(t *testing.T) {
	var mu sync.Mutex
	tags := []string{"v0.2.1"}
	fetches := 0
	feed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		fetches++
		for _, tag := range tags {
			fmt.Fprintf(w, `<entry><link href="https://github.com/Zeptile/docktrine/releases/tag/%s"/></entry>`, tag)
		}
	}))
	defer feed.Close()
	s := New(t.TempDir(), "v0.2.1")
	s.feed = feed.URL

	if o := s.Overview(context.Background()); o.Due != "" {
		t.Fatalf("up to date at first: %+v", o)
	}
	mu.Lock()
	tags = append(tags, "v0.2.2")
	mu.Unlock()
	if o := s.Overview(context.Background()); o.Due != "" {
		t.Errorf("Overview should reuse its last look: %+v", o)
	}

	// A check right after the last look still reuses it
	if o := s.Check(context.Background()); o.Due != "" || fetches != 1 {
		t.Errorf("a check within %s: due %q after %d fetches", recheckForced, o.Due, fetches)
	}
	s.mu.Lock()
	s.checked = s.checked.Add(-recheckForced)
	s.mu.Unlock()
	if o := s.Check(context.Background()); o.Due != "v0.2.2" || fetches != 2 {
		t.Errorf("Check should look again: due %q after %d fetches", o.Due, fetches)
	}
}
