package console

import (
	"testing"
	"time"
)

func TestLeftover(t *testing.T) {
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	ours := map[string]string{LabelConsoleInstance: "abc"}
	theirs := map[string]string{LabelConsoleInstance: "xyz"}
	recent, old := now.Add(-time.Minute), now.Add(-DefaultMaxDuration-time.Minute)

	cases := []struct {
		name     string
		instance string
		labels   map[string]string
		created  time.Time
		want     bool
	}{
		{"ours", "abc", ours, recent, true},
		{"another installation's, recent", "abc", theirs, recent, false},
		{"unlabelled, recent", "abc", map[string]string{}, recent, false},
		{"another installation's, older than any session", "abc", theirs, old, true},
		{"no fingerprint claims nothing recent", "", map[string]string{LabelConsoleInstance: ""}, recent, false},
	}
	for _, c := range cases {
		if got := leftover(c.instance, c.labels, c.created, now); got != c.want {
			t.Errorf("%s: leftover = %v, want %v", c.name, got, c.want)
		}
	}
}
