package selfupdate

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNoticeAndAnnounce(t *testing.T) {
	data := t.TempDir()
	dir := filepath.Join(data, "updates")
	os.MkdirAll(dir, 0755)
	now := time.Date(2026, 12, 31, 8, 0, 0, 0, time.UTC)
	status := func(outcome string, at time.Time, more string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "status.json"), []byte(fmt.Sprintf(
			`{"at":%q,"outcome":%q,"message":"msg %s","version":"v0.5.4","by":"nightly update"%s}`,
			at.Format(time.RFC3339), outcome, outcome, more)), 0644); err != nil {
			t.Fatal(err)
		}
	}
	s := New(data, "v0.5.4")
	var said []string
	announce := func(want ...string) {
		t.Helper()
		said = nil
		// Twice: the second time there's no news
		for range 2 {
			if err := s.Announce(now, func(failed bool, m string) error {
				said = append(said, fmt.Sprint(failed, " ", m))
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		}
		if len(said) != len(want) {
			t.Fatalf("announced %q, want %q", said, want)
		}
		for i := range want {
			if !strings.HasPrefix(said[i], want[i]) {
				t.Errorf("announced %q, want %q", said[i], want[i])
			}
		}
	}

	announce() // no updater
	status("waiting", now, "")
	announce()
	status("updating", now, "") // still downloading
	announce()
	if s.Notice(now).Updating {
		t.Error("a notice before the update is certain")
	}

	stops := now.Add(time.Minute)
	status("updating", now, `,"stops_at":"`+stops.Format(time.RFC3339)+`"`)
	announce("false msg updating. Docktrine and deploys are unavailable")
	if b, _ := os.ReadFile(filepath.Join(dir, "announced")); string(b) != "updating 2026-12-31T08:00:00Z\n" {
		t.Errorf("the updater waits for its line, got %q", b)
	}
	if n := s.Notice(now); !n.Updating || !n.StopsAt.Equal(stops) || n.Message != "msg updating" {
		t.Errorf("notice: %+v", n)
	}
	if s.Notice(stops.Add(noticeStale + time.Second)).Updating {
		t.Error("the notice of an updater that was killed stays")
	}

	// The new release, after the restart
	before := s.Notice(now).StartedAt
	time.Sleep(time.Millisecond)
	s = New(data, "v0.5.5")
	if at := s.Notice(now).StartedAt; before.IsZero() || !at.After(before) {
		t.Errorf("started at %v, and before the restart at %v", at, before)
	}
	announce()
	status("updated", now.Add(2*time.Minute), "")
	announce("false msg updated")
	if s.Notice(now).Updating {
		t.Error("a notice after the update")
	}
	s = New(data, "v0.5.5")
	announce()
	status("rolled_back", now.Add(3*time.Minute), "")
	announce("true msg rolled_back")
	status("failed", now.Add(-2*time.Hour), "")
	announce() // old news
}
