// Package selfupdate shows and requests updates of Docktrine itself.
//
// Docktrine never replaces itself: the installer's updater does, on the
// host (scripts/install-server.sh, docktrine-update.service). They talk
// through files in data/updates, which both see:
//
//	settings.json  written by the installer: whether nightly updates are on
//	status.json    written by the updater: what its last run did
//	announced      written here: the last status everyone was told about
//	request        written here: update now (a path unit watches for it)
package selfupdate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const releasesFeed = "https://github.com/Zeptile/docktrine/releases.atom"

// Settings is what the installer set up.
type Settings struct {
	Enabled  bool   `json:"enabled"`
	Policy   string `json:"policy"`
	Schedule string `json:"schedule"`
	// systemd, cron or none
	Manager string `json:"manager"`
}

// Status is what the updater's last run did.
type Status struct {
	At time.Time `json:"at"`
	// current, waiting, updating, updated, failed or rolled_back
	Outcome string `json:"outcome"`
	Message string `json:"message"`
	Version string `json:"version"`
	By      string `json:"by"`
	// While updating, once it's certain: when Docktrine will be stopped
	StopsAt *time.Time `json:"stops_at,omitempty"`
}

// Overview is everything the UI shows about updating Docktrine.
type Overview struct {
	Current string `json:"current"`
	// The newest patch or minor release, if newer than Current: what an
	// update installs
	Due string `json:"due,omitempty"`
	// The newest release of all, when it's a new major version, which
	// only a manual upgrade installs
	Major string `json:"major,omitempty"`
	// The updater is set up on the host, so Update now works
	Updater   bool      `json:"updater"`
	Settings  *Settings `json:"settings,omitempty"`
	Last      *Status   `json:"last,omitempty"`
	Requested bool      `json:"requested"`
	CheckedAt time.Time `json:"checked_at,omitempty"`
	CheckErr  string    `json:"check_error,omitempty"`
}

// Service reads data/updates and the release feed.
type Service struct {
	dir     string
	current string
	started time.Time
	feed    string
	// Where a release's change log is, with %s for the release
	changelog string
	client    *http.Client

	mu       sync.Mutex
	releases []string
	checked  time.Time
	checkErr error

	// The last news Announce passed on, as in updates/announced
	announced string

	notesMu sync.Mutex
	notes   notes
}

func New(dataPath, current string) *Service {
	return &Service{
		dir: filepath.Join(dataPath, "updates"), current: current, feed: releasesFeed, changelog: changelogURL,
		started: time.Now().UTC(), client: &http.Client{Timeout: 20 * time.Second},
	}
}

// How long a look at the releases is reused
const recheck = 6 * time.Hour

// How long a look is reused even when asked to check now, so repeated
// clicks don't each go to GitHub
const recheckForced = 30 * time.Second

// Overview reads the updater's files and, at most every few hours, the
// releases on GitHub.
func (s *Service) Overview(ctx context.Context) Overview {
	return s.overview(ctx, false)
}

// Check is Overview with a fresh look at the releases, for when one was
// just published.
func (s *Service) Check(ctx context.Context) Overview {
	return s.overview(ctx, true)
}

func (s *Service) overview(ctx context.Context, force bool) Overview {
	o := Overview{Current: s.current}
	if settings, err := readJSON[Settings](filepath.Join(s.dir, "settings.json")); err == nil {
		o.Settings = settings
		o.Updater = settings.Manager == "systemd" || settings.Manager == "cron"
	}
	if status, err := readJSON[Status](filepath.Join(s.dir, "status.json")); err == nil {
		o.Last = status
	}
	if _, err := os.Stat(filepath.Join(s.dir, "request")); err == nil {
		o.Requested = true
	}

	releases, checked, err := s.list(ctx, force)
	o.CheckedAt = checked
	if err != nil {
		o.CheckErr = err.Error()
	}
	o.Due, o.Major = Pick(s.current, releases)
	return o
}

// ErrNoUpdater means nothing on the host would act on a request.
var ErrNoUpdater = errors.New("the updater isn't set up on this machine: run the Docktrine installer again to set it up, or upgrade with it")

// Request asks the updater to update now. by names who asked, for its
// status.
func (s *Service) Request(by string) error {
	settings, err := readJSON[Settings](filepath.Join(s.dir, "settings.json"))
	if err != nil || (settings.Manager != "systemd" && settings.Manager != "cron") {
		return ErrNoUpdater
	}
	if err := os.MkdirAll(s.dir, 0755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(s.dir, "request"), []byte(by+"\n"), 0644)
}

func (s *Service) list(ctx context.Context, force bool) ([]string, time.Time, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	reuse := recheck
	if force {
		reuse = recheckForced
	}
	if !s.checked.IsZero() && time.Since(s.checked) < reuse {
		return s.releases, s.checked, s.checkErr
	}
	releases, err := s.fetch(ctx)
	s.checked, s.checkErr = time.Now().UTC(), err
	if err == nil {
		s.releases = releases
	}
	return s.releases, s.checked, err
}

var tagLink = regexp.MustCompile(`/releases/tag/(v\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?)"`)

func (s *Service) fetch(ctx context.Context) ([]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.feed, nil)
	if err != nil {
		return nil, err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("couldn't read the releases from GitHub: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("couldn't read the releases from GitHub: %s", resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	releases := []string{}
	for _, m := range tagLink.FindAllStringSubmatch(string(body), -1) {
		releases = append(releases, m[1])
	}
	return releases, nil
}

// Pick finds, among releases, the update for current: due is the newest
// release with current's major version, if newer; major is the newest
// release of all, if its major version is newer. Pre-releases are left out.
// A current that isn't a release (a development build) gets neither.
func Pick(current string, releases []string) (due, major string) {
	cur, ok := parse(current)
	if !ok {
		return "", ""
	}
	var bestDue, bestAll *semver
	for _, r := range releases {
		v, ok := parse(r)
		if !ok || v.pre != "" {
			continue
		}
		if v.major == cur.major && cur.less(v) && (bestDue == nil || bestDue.less(v)) {
			copied := v
			bestDue = &copied
		}
		if v.major > cur.major && (bestAll == nil || bestAll.less(v)) {
			copied := v
			bestAll = &copied
		}
	}
	if bestDue != nil {
		due = bestDue.raw
	}
	if bestAll != nil {
		major = bestAll.raw
	}
	return due, major
}

type semver struct {
	major, minor, patch int
	pre                 string
	raw                 string
}

func parse(v string) (semver, bool) {
	raw := v
	v, ok := strings.CutPrefix(v, "v")
	if !ok {
		return semver{}, false
	}
	v, pre, _ := strings.Cut(v, "-")
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return semver{}, false
	}
	n := [3]int{}
	for i, p := range parts {
		x, err := strconv.Atoi(p)
		if err != nil || x < 0 {
			return semver{}, false
		}
		n[i] = x
	}
	return semver{n[0], n[1], n[2], pre, raw}, true
}

// less: a pre-release is older than its release
func (a semver) less(b semver) bool {
	if a.major != b.major {
		return a.major < b.major
	}
	if a.minor != b.minor {
		return a.minor < b.minor
	}
	if a.patch != b.patch {
		return a.patch < b.patch
	}
	return a.pre != "" && b.pre == ""
}

func readJSON[T any](path string) (*T, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var v T
	if err := json.Unmarshal(data, &v); err != nil {
		return nil, err
	}
	return &v, nil
}
