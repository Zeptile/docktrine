package alerts

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/logger"
)

const (
	heartbeatEvery    = 5
	heartbeatMaxEvery = 24 * 60
	// A failed ping is tried again sooner than the next is due
	heartbeatRetry = time.Minute
	// Failures in a row before the alert opens
	heartbeatFailAfter = 3
	heartbeatTimeout   = 15 * time.Second
)

// ErrNoHeartbeat means it's off.
var ErrNoHeartbeat = errors.New("the heartbeat is off: give a url to ping")

// Heartbeat pings a URL on a schedule, so that a monitor outside notices
// when this server is gone: nothing here can report that. Each ping is
// written to the database first, so they also stop when that breaks.
type Heartbeat struct {
	db      *database.DB
	encrypt func(string) ([]byte, error)
	decrypt func([]byte) (string, error)
	client  *http.Client
	now     func() time.Time
	// Held while a ping's outcome and the alert about it are written
	mu sync.Mutex
}

func NewHeartbeat(db *database.DB, encrypt func(string) ([]byte, error), decrypt func([]byte) (string, error)) *Heartbeat {
	return &Heartbeat{db: db, encrypt: encrypt, decrypt: decrypt, client: newClient(), now: time.Now}
}

// Run pings until ctx ends.
func (h *Heartbeat) Run(ctx context.Context) {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		if err := h.step(ctx); err != nil && ctx.Err() == nil {
			logger.Warn("Heartbeat: " + err.Error())
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// step pings if it's time to.
func (h *Heartbeat) step(ctx context.Context) error {
	b, err := h.db.GetHeartbeat()
	if err != nil || b == nil {
		return err
	}
	now := h.now()
	// After the clock was set back, the last ping may be in the future
	early := now.Before(NextPing(b)) && !b.LastAttempt.After(now)
	if early {
		return nil
	}
	return h.ping(ctx, b)
}

// NextPing is when the next ping is due.
func NextPing(b *database.Heartbeat) time.Time {
	if b.LastAttempt == nil {
		return time.Time{}
	}
	wait := time.Duration(b.EveryMinutes) * time.Minute
	if b.Failures > 0 {
		wait = min(wait, heartbeatRetry)
	}
	return b.LastAttempt.Add(wait)
}

// HeartbeatFailing is whether pings don't get through.
func HeartbeatFailing(b *database.Heartbeat) bool { return b.Failures >= heartbeatFailAfter }

// Ping pings now, and returns how it went.
func (h *Heartbeat) Ping(ctx context.Context) (*database.Heartbeat, error) {
	b, err := h.db.GetHeartbeat()
	if err != nil {
		return nil, err
	}
	if b == nil {
		return nil, ErrNoHeartbeat
	}
	if err := h.ping(ctx, b); err != nil {
		return nil, err
	}
	if b, err = h.db.GetHeartbeat(); err == nil && b == nil {
		err = ErrNoHeartbeat
	}
	return b, err
}

func (h *Heartbeat) ping(ctx context.Context, b *database.Heartbeat) error {
	if ok, err := h.db.StartHeartbeat(b.URL, h.now()); err != nil || !ok {
		return err
	}
	reason := ""
	if err := h.get(ctx, b); err != nil {
		if ctx.Err() != nil {
			// Cut short by a shutdown, which says nothing about the URL
			return nil
		}
		reason = err.Error()
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if ok, err := h.db.FinishHeartbeat(b.URL, reason, h.now()); err != nil || !ok {
		return err
	}
	return h.alert()
}

func (h *Heartbeat) get(ctx context.Context, b *database.Heartbeat) error {
	address, err := h.decrypt(b.URL)
	if err != nil {
		return errors.New("its url can't be read: save it again")
	}
	ctx, cancel := context.WithTimeout(ctx, heartbeatTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return errors.New("its url isn't valid: save it again")
	}
	req.Header.Set("User-Agent", "Docktrine")
	res, err := h.client.Do(req)
	if err != nil {
		return explain(err)
	}
	io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))
	res.Body.Close()
	return answer(res.StatusCode)
}

// alert opens the alert about pings that don't get through, or resolves it.
func (h *Heartbeat) alert() error {
	b, err := h.db.GetHeartbeat()
	if err != nil {
		return err
	}
	if b == nil || !HeartbeatFailing(b) {
		// Read first: most of the time there's none, and resolving writes
		alerts, err := h.db.ListAlerts(false, 0)
		if err != nil {
			return err
		}
		for _, a := range alerts {
			if a.Kind == database.AlertHeartbeat {
				return h.db.ResolveAlerts(database.AlertHeartbeat, nil)
			}
		}
		return nil
	}
	if err := h.db.ResolveAlerts(database.AlertHeartbeat, []string{b.Host}); err != nil {
		return err
	}
	return h.db.OpenAlert(database.AlertHeartbeat, b.Host, database.AlertWarning, fmt.Sprintf(
		"The heartbeat doesn't reach its monitor: %d pings in a row failed, the last with: %s. The monitor may report this server as down", b.Failures, b.LastError))
}

// Save sets the URL and how often it's pinged. An empty url or an every of
// 0 stays as it is, or is 5 minutes at first.
func (h *Heartbeat) Save(address string, every int) error {
	if every < 0 || every > heartbeatMaxEvery {
		return fmt.Errorf("every_minutes is from 1 to %d", heartbeatMaxEvery)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	saved, err := h.db.GetHeartbeat()
	if err != nil {
		return err
	}
	if address = strings.TrimSpace(address); address == "" {
		if saved == nil {
			return ErrNoHeartbeat
		}
		if every != 0 {
			_, err = h.db.SetHeartbeatInterval(every)
		}
		return err
	}
	host, err := checkHeartbeat(address)
	if err != nil {
		return err
	}
	if every == 0 {
		if every = heartbeatEvery; saved != nil {
			every = saved.EveryMinutes
		}
	}
	sealed, err := h.encrypt(address)
	if err != nil {
		return err
	}
	if err := h.db.SaveHeartbeat(sealed, host, every); err != nil {
		return err
	}
	return h.alert()
}

// Off stops the pings and forgets the URL.
func (h *Heartbeat) Off() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := h.db.DeleteHeartbeat(); err != nil {
		return err
	}
	return h.alert()
}

// checkHeartbeat returns the server of a URL to ping. Its errors never
// quote the URL.
func checkHeartbeat(address string) (string, error) {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Hostname() == "" || u.Fragment != "" || len(address) > 2000 {
		return "", errors.New("url isn't an http(s) address like https://monitor.example.com/ping/my-server")
	}
	if a, err := netip.ParseAddr(u.Hostname()); err == nil && lb.IsMetadata(a) {
		return "", errLinkLocal
	}
	return u.Scheme + "://" + u.Host, nil
}
