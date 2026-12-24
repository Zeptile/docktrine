package selfupdate

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/Zeptile/docktrine/internal/changelog"
)

// The change log as of a release
const changelogURL = "https://raw.githubusercontent.com/Zeptile/docktrine/%s/CHANGELOG.md"

// How long until a failed look at a release's change log is tried again
const notesRetry = 5 * time.Minute

type notes struct {
	due      string
	releases []changelog.Release
	err      error
	at       time.Time
}

// News is the notes of the releases an update would bring: those after the
// running one, up to the due one. None when it's up to date.
func (s *Service) News(ctx context.Context) ([]changelog.Release, error) {
	due := s.overview(ctx, false).Due
	if due == "" {
		return nil, nil
	}
	s.notesMu.Lock()
	defer s.notesMu.Unlock()
	// A release's change log doesn't change, so it's read once
	if s.notes.due != due || (s.notes.err != nil && time.Since(s.notes.at) > notesRetry) {
		releases, err := s.fetchNotes(ctx, due)
		s.notes = notes{due, releases, err, time.Now()}
	}
	return s.notes.releases, s.notes.err
}

func (s *Service) fetchNotes(ctx context.Context, due string) ([]changelog.Release, error) {
	fail := func(why any) ([]changelog.Release, error) {
		return nil, fmt.Errorf("couldn't read the notes of %s from GitHub: %v", due, why)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf(s.changelog, due), nil)
	if err != nil {
		return fail(err)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return fail(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fail(resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return fail(err)
	}
	all, err := changelog.Parse(string(body))
	if err != nil {
		return fail(err)
	}
	cur, _ := parse(s.current)
	last, _ := parse(due)
	var news []changelog.Release
	for _, r := range all {
		if v, ok := parse(r.Version); ok && cur.less(v) && !last.less(v) {
			news = append(news, r)
		}
	}
	return news, nil
}
