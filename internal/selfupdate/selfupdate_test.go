package selfupdate

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
