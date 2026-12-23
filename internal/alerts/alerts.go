// Package alerts delivers alerts to channels: it groups what the database
// queued into messages, sends them, retries with backoff, and raises an
// alert about a channel that keeps failing. Delivery is at least once: a
// message sent again keeps its ID.
package alerts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/google/uuid"
)

// Message is what a channel sends: one change, or the summary of a burst
// of the same kind.
type Message struct {
	// The same on every attempt, for the receiver to drop repeats
	ID   string
	Kind string
	// When it was made; the changes have their own times
	At time.Time
	// One per subject, as it is after its last change
	Changes []database.AlertChange
}

// Sender sends messages for one type of channel. Its error is stored and
// shown, so it must hold no secret; Go's *url.Error, for one, quotes the
// address.
type Sender interface {
	Send(ctx context.Context, c database.AlertChannel, secrets map[string]string, m Message) error
}

// PartlyError is a message that was sent, but not to everyone: it isn't
// tried again, which would repeat it to those who have it.
type PartlyError struct{ Reason string }

func (e *PartlyError) Error() string { return e.Reason }

// EncryptSecrets makes the Secrets of a channel.
func EncryptSecrets(encrypt func(string) ([]byte, error), secrets map[string]string) ([]byte, error) {
	b, err := json.Marshal(secrets)
	if err != nil {
		return nil, err
	}
	return encrypt(string(b))
}

// Options are the deliverer's timings; zero values are the defaults.
type Options struct {
	// How often it looks at the queue (2s)
	Interval time.Duration
	// After a message, later changes of the same kind wait this long and
	// go as one summary (5m)
	Window time.Duration
	// The wait after the first failure (30s), doubled each time up to
	// MaxBackoff (1h)
	Backoff, MaxBackoff time.Duration
	// How long one attempt may take (15s)
	Timeout time.Duration
	// Failures of a message before the channel's alert opens (3)
	FailAfter int
	// How old a message gets before it's given up on (24h)
	GiveUp time.Duration
	// How long finished deliveries are kept (30 days)
	Keep time.Duration
}

func (o Options) withDefaults() Options {
	def := func(d *time.Duration, v time.Duration) {
		if *d == 0 {
			*d = v
		}
	}
	def(&o.Interval, 2*time.Second)
	def(&o.Window, 5*time.Minute)
	def(&o.Backoff, 30*time.Second)
	def(&o.MaxBackoff, time.Hour)
	def(&o.Timeout, 15*time.Second)
	def(&o.GiveUp, 24*time.Hour)
	def(&o.Keep, 30*24*time.Hour)
	if o.FailAfter == 0 {
		o.FailAfter = 3
	}
	return o
}

// Deliverer sends what's queued for the channels.
type Deliverer struct {
	db      *database.DB
	decrypt func([]byte) (string, error)
	senders map[string]Sender
	opts    Options
	now     func() time.Time

	mu sync.Mutex
	// Channels being sent to, so a slow one holds up no other
	busy map[int64]bool
	wg   sync.WaitGroup
}

// New makes a deliverer; senders are by channel type.
func New(db *database.DB, decrypt func([]byte) (string, error), senders map[string]Sender, opts Options) *Deliverer {
	return &Deliverer{db: db, decrypt: decrypt, senders: senders, opts: opts.withDefaults(), now: time.Now, busy: map[int64]bool{}}
}

// Run delivers until ctx ends.
func (d *Deliverer) Run(ctx context.Context) {
	t := time.NewTicker(d.opts.Interval)
	defer t.Stop()
	defer d.wg.Wait()
	var pruned time.Time
	for {
		if err := d.step(ctx); err != nil {
			logger.Warn("Alert delivery: " + err.Error())
		}
		if now := d.now(); now.Sub(pruned) >= time.Hour {
			pruned = now
			if err := d.db.PruneAlertDeliveries(now.Add(-d.opts.Keep)); err != nil {
				logger.Warn("Alert delivery: deleting old deliveries: " + err.Error())
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// step starts on what each channel is due, and updates the alerts about
// channels from what earlier attempts recorded.
func (d *Deliverer) step(ctx context.Context) error {
	channels, err := d.db.ListAlertChannels()
	if err != nil {
		return err
	}
	for _, c := range channels {
		if !c.Enabled {
			continue
		}
		d.mu.Lock()
		skip := d.busy[c.ID]
		d.busy[c.ID] = true
		d.mu.Unlock()
		if skip {
			continue
		}
		d.wg.Add(1)
		go func() {
			defer d.wg.Done()
			defer func() {
				d.mu.Lock()
				delete(d.busy, c.ID)
				d.mu.Unlock()
			}()
			if err := d.deliver(ctx, c); err != nil {
				logger.Warn(fmt.Sprintf("Alert delivery: channel %s: %v", c.Name, err))
			}
		}()
	}
	return d.failing(channels)
}

// deliver groups what waits for a channel and attempts what's due.
func (d *Deliverer) deliver(ctx context.Context, c database.AlertChannel) error {
	if err := d.db.GroupAlerts(c.ID, d.now(), d.opts.Window); err != nil {
		return err
	}
	due, err := d.db.DueAlertDeliveries(c.ID, d.now())
	if err != nil {
		return err
	}
	for _, del := range due {
		if ctx.Err() != nil {
			return nil
		}
		changes, err := d.db.AlertDeliveryChanges(del.ID)
		if err != nil {
			return err
		}
		if ok, err := d.db.StartAlertAttempt(del.ID, d.now().Add(d.backoff(del.Attempts+1))); err != nil {
			return err
		} else if !ok {
			continue
		}
		err = d.send(ctx, c, Message{ID: del.MessageID, Kind: del.Kind, At: del.CreatedAt, Changes: latest(changes)})
		if err != nil && ctx.Err() != nil {
			// Cut short by a shutdown, which says nothing about the channel
			return nil
		}
		reason, giveUp := "", false
		var partly *PartlyError
		if errors.As(err, &partly) {
			if err := d.db.FinishAlertAttempt(del.ID, "", false, d.now()); err != nil {
				return err
			}
			if err := d.db.NoteAlertDelivery(del.ID, partly.Reason); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			if reason = err.Error(); reason == "" {
				reason = "unknown error"
			}
			giveUp = d.now().Sub(del.CreatedAt) >= d.opts.GiveUp
		}
		if err := d.db.FinishAlertAttempt(del.ID, reason, giveUp, d.now()); err != nil {
			return err
		}
	}
	return nil
}

// Test sends a channel a test message now, also one that's off, and returns
// how it went. It isn't tried again.
func (d *Deliverer) Test(ctx context.Context, c database.AlertChannel) (*database.AlertDelivery, error) {
	at := d.now().UTC()
	m := Message{ID: uuid.NewString(), Kind: database.AlertTest, At: at, Changes: []database.AlertChange{{
		Change: database.AlertHappened, Kind: database.AlertTest, Subject: c.Name, Severity: database.AlertInfo,
		Message: "This is a test. Docktrine's alerts reach this channel.", At: at,
	}}}
	reason := ""
	err := d.send(ctx, c, m)
	var partly *PartlyError
	if errors.As(err, &partly) {
		del, err := d.db.RecordAlertTest(c.ID, m.ID, "", at, d.now())
		if err != nil {
			return nil, err
		}
		del.LastError = partly.Reason
		return del, d.db.NoteAlertDelivery(del.ID, partly.Reason)
	}
	if err != nil {
		if reason = err.Error(); reason == "" {
			reason = "unknown error"
		}
	}
	return d.db.RecordAlertTest(c.ID, m.ID, reason, at, d.now())
}

// Farewell tells where a channel went that it was changed or removed, so
// that nobody silences it unnoticed. c is the channel as it was. It's tried
// once, in the background: nothing waits for a server that may be gone.
func (d *Deliverer) Farewell(c database.AlertChannel, message string) {
	at := d.now().UTC()
	m := Message{ID: uuid.NewString(), Kind: database.AlertChannelChanged, At: at, Changes: []database.AlertChange{{
		Change: database.AlertHappened, Kind: database.AlertChannelChanged, Subject: c.Name, Severity: database.AlertWarning,
		Message: message, At: at,
	}}}
	go func() {
		if err := d.send(context.Background(), c, m); err != nil {
			logger.Warn("Alert channel " + c.Name + " wasn't told that it changed: " + err.Error())
		}
	}()
}

// Failing returns the channels messages don't get through to, by ID, with
// a delivery that shows it.
func (d *Deliverer) Failing() (map[int64]database.AlertDelivery, error) {
	return d.db.FailingAlertChannels(d.opts.FailAfter)
}

// Secrets decrypts a channel's secrets.
func (d *Deliverer) Secrets(c database.AlertChannel) (map[string]string, error) {
	secrets := map[string]string{}
	if len(c.Secrets) == 0 {
		return secrets, nil
	}
	plain, err := d.decrypt(c.Secrets)
	if err == nil {
		err = json.Unmarshal([]byte(plain), &secrets)
	}
	if err != nil {
		return nil, errors.New("its secrets can't be read: save them again")
	}
	return secrets, nil
}

func (d *Deliverer) send(ctx context.Context, c database.AlertChannel, m Message) error {
	sender := d.senders[c.Type]
	if sender == nil {
		return fmt.Errorf("this version can't send to channels of type %q", c.Type)
	}
	secrets, err := d.Secrets(c)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, d.opts.Timeout)
	defer cancel()
	return sender.Send(ctx, c, secrets, m)
}

// backoff is the wait after the nth attempt.
func (d *Deliverer) backoff(n int) time.Duration {
	wait := d.opts.Backoff
	for i := 1; i < n && wait < d.opts.MaxBackoff; i++ {
		wait *= 2
	}
	return min(wait, d.opts.MaxBackoff)
}

// latest keeps each subject's last change, in the order they last changed.
// An alert that opened and got worse in the same message just opened.
func latest(changes []database.AlertChange) []database.AlertChange {
	opened := map[int64]bool{}
	last := map[string]int{}
	for i, c := range changes {
		if c.Change == database.AlertOpened {
			opened[c.AlertID] = true
		}
		if c.Change != database.AlertHappened {
			last[c.Subject] = i
		}
	}
	out := []database.AlertChange{}
	for i, c := range changes {
		// Every event counts, also about the same subject
		if c.Change != database.AlertHappened && last[c.Subject] != i {
			continue
		}
		if c.Change == database.AlertWorsened && opened[c.AlertID] {
			c.Change = database.AlertOpened
		}
		out = append(out, c)
	}
	return out
}

// failing opens an alert for each channel that keeps failing, and resolves
// those of the channels that work again, or are off or gone.
func (d *Deliverer) failing(channels []database.AlertChannel) error {
	bad, err := d.Failing()
	if err != nil {
		return err
	}
	alerts, err := d.db.ListAlerts(false, 0)
	if err != nil {
		return err
	}
	// Messages of the open ones: only a change is written
	open := map[string]string{}
	for _, a := range alerts {
		if a.Kind == database.AlertChannelFailing {
			open[a.Subject] = a.Message
		}
	}
	var keep []string
	for _, c := range channels {
		del, ok := bad[c.ID]
		if !ok {
			continue
		}
		keep = append(keep, c.Name)
		msg := fmt.Sprintf("Alerts don't reach the channel %s: %d attempts at a message failed, the last with: %s", c.Name, del.Failures, del.LastError)
		if del.Status == database.DeliveryFailed {
			msg += ". Docktrine gave up on that message"
		}
		if open[c.Name] == msg {
			delete(open, c.Name)
			continue
		}
		delete(open, c.Name)
		if err := d.db.OpenAlert(database.AlertChannelFailing, c.Name, database.AlertCritical, msg); err != nil {
			return err
		}
	}
	if len(open) == 0 {
		return nil
	}
	return d.db.ResolveAlerts(database.AlertChannelFailing, keep)
}
