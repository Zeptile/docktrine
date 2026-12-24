package selfupdate

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestNews(t *testing.T) {
	fetches, broken := 0, true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/feed":
			w.Write([]byte(`<link href="https://github.com/Zeptile/docktrine/releases/tag/v0.2.3"/>`))
		case "/v0.2.3/CHANGELOG.md":
			fetches++
			if broken {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			for _, v := range []string{"v0.2.4", "v0.2.3", "v0.2.2", "v0.2.1", "v0.2.0"} {
				w.Write([]byte("## " + v + " (2026-01-02)\n### New\n- a\n"))
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	s := New(t.TempDir(), "v0.2.1")
	s.feed, s.changelog = srv.URL+"/feed", srv.URL+"/%s/CHANGELOG.md"

	for range 2 {
		if _, err := s.News(context.Background()); err == nil {
			t.Fatal("no error from a broken GitHub")
		}
	}
	if fetches != 1 {
		t.Errorf("%d fetches in a row after a failure", fetches)
	}
	broken = false
	s.notes.at = time.Now().Add(-2 * notesRetry)
	for range 2 {
		news, err := s.News(context.Background())
		if err != nil || len(news) != 2 || news[0].Version != "v0.2.3" || news[1].Version != "v0.2.2" {
			t.Fatalf("%+v, %v", news, err)
		}
	}
	if fetches != 2 {
		t.Errorf("%d fetches", fetches)
	}

	s.current = "v0.2.3"
	if news, err := s.News(context.Background()); err != nil || news != nil {
		t.Errorf("up to date: %+v, %v", news, err)
	}
}
