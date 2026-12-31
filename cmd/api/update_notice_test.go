package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/alerts"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/secrets"
	"github.com/Zeptile/docktrine/internal/selfupdate"
)

// What the updater on the host writes reaches the alert channels and
// everyone who's signed in, and the end of the update isn't held back by
// its start.
func TestUpdateIsAnnounced(t *testing.T) {
	s := newServer(t)
	got := make(chan database.AlertChange, 10)
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var m struct{ Changes []database.AlertChange }
		if err := json.NewDecoder(req.Body).Decode(&m); err != nil {
			t.Error(err)
		}
		for _, c := range m.Changes {
			got <- c
		}
	}))
	defer hook.Close()
	if code, text := s.do("admin", "POST", "/api/alerts/channels",
		`{"name": "ops", "type": "webhook", "kinds": ["docktrine-update"], "secrets": {"url": "`+hook.URL+`"}}`); code != 201 {
		t.Fatalf("%d %s", code, text)
	}
	box, err := secrets.LoadBox(database.DataPath())
	if err != nil {
		t.Fatal(err)
	}
	data := t.TempDir()
	os.MkdirAll(filepath.Join(data, "updates"), 0755)
	s.handler.SetSelfUpdate(selfupdate.New(data, "v0.5.4"))
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	s.handler.StartUpdateNews(ctx)
	// The window channels really have
	go alerts.New(s.db, box.Decrypt, alerts.Senders(""), alerts.Options{Interval: 10 * time.Millisecond}).Run(ctx)

	now := time.Now().UTC()
	status := func(line string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(data, "updates", "status.json"), []byte(line), 0644); err != nil {
			t.Fatal(err)
		}
	}
	arrives := func(severity, message string) {
		t.Helper()
		select {
		case c := <-got:
			if c.Kind != "docktrine-update" || c.Severity != severity || !strings.HasPrefix(c.Message, message) {
				t.Errorf("got %+v, want %s: %s", c, severity, message)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("%q didn't arrive", message)
		}
	}
	notice := func(want string) {
		t.Helper()
		if code, text := s.do("admin", "GET", "/api/system/notice", ""); code != 200 || !strings.Contains(text, want) {
			t.Errorf("notice: %d %s, want %s", code, text, want)
		}
	}

	notice(`"updating":false`)
	at := now.Format(time.RFC3339)
	status(`{"at":"` + at + `","outcome":"updating","message":"Updating from v0.5.4 to v0.5.5 (by hand)","version":"v0.5.4","by":"by hand","stops_at":"` +
		now.Add(time.Minute).Format(time.RFC3339) + `"}`)
	arrives("info", "Updating from v0.5.4 to v0.5.5 (by hand). Docktrine and deploys are unavailable")
	notice(`"updating":true`)
	status(`{"at":"` + at + `","outcome":"rolled_back","message":"v0.5.5 didn't become healthy","version":"v0.5.4","by":"by hand"}`)
	arrives("warning", "v0.5.5 didn't become healthy")
	notice(`"updating":false`)
}
