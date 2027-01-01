package selfupdate

import (
	"errors"
	"os"
	"path/filepath"
	"time"
)

// Notice is what everyone signed in is told about an update that's about to
// stop Docktrine.
type Notice struct {
	Updating bool `json:"updating"`
	// Such as "Updating from v0.5.4 to v0.5.5 (nightly update)"
	Message string `json:"message,omitempty"`
	// When Docktrine stops, a little later if a deploy has to end first
	StopsAt *time.Time `json:"stops_at,omitempty"`
	// When this Docktrine started: another time than before means that it
	// was stopped since, also for a page that was asleep meanwhile
	StartedAt time.Time `json:"started_at"`
}

const (
	// An update that hasn't stopped Docktrine this long after it said it
	// would isn't coming: its updater was killed. Longer than the updater
	// waits for deploys (announce_stop in install-server.sh)
	noticeStale = 15 * time.Minute
	// An outcome older than this when Docktrine first sees it is no news
	outcomeStale = time.Hour
)

// Notice says whether an update is about to stop Docktrine.
func (s *Service) Notice(now time.Time) Notice {
	st, err := readJSON[Status](filepath.Join(s.dir, "status.json"))
	if err != nil || st.Outcome != "updating" || st.StopsAt == nil || now.After(st.StopsAt.Add(noticeStale)) {
		return Notice{StartedAt: s.started}
	}
	return Notice{Updating: true, Message: st.Message, StopsAt: st.StopsAt, StartedAt: s.started}
}

// Announce passes news in status.json to record, once each, also across
// restarts: that an update is about to stop Docktrine, and how it ended.
// Then it writes updates/announced, which the updater waits for before it
// stops Docktrine.
func (s *Service) Announce(now time.Time, record func(failed bool, message string) error) error {
	st, err := readJSON[Status](filepath.Join(s.dir, "status.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	message := st.Message
	switch st.Outcome {
	case "updating":
		// Without a time to stop it's still downloading, and may not happen
		if st.StopsAt == nil {
			return nil
		}
		message += ". Docktrine and deploys are unavailable for a few minutes. Apps keep running, but for a few seconds if the load balancer is replaced"
	case "updated", "failed", "rolled_back":
	default:
		return nil
	}

	key := st.Outcome + " " + st.At.UTC().Format(time.RFC3339)
	path := filepath.Join(s.dir, "announced")
	if s.announced == "" {
		if b, err := os.ReadFile(path); err == nil {
			s.announced = string(b)
		}
	}
	if s.announced == key+"\n" {
		return nil
	}
	if now.Sub(st.At) < outcomeStale {
		if err := record(st.Outcome == "failed" || st.Outcome == "rolled_back", message); err != nil {
			return err
		}
	}
	// Also in memory: a file that can't be written mustn't repeat the news
	s.announced = key + "\n"
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(s.announced), 0644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
