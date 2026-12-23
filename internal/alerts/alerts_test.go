package alerts

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/secrets"
	_ "github.com/mattn/go-sqlite3"
)

// fake is a channel type that records what it's sent, by channel name.
type fake struct {
	mu      sync.Mutex
	got     map[string][]Message
	secrets map[string]string
	// Channels that refuse, and with what
	refuse map[string]error
	// Runs inside Send, before it answers
	during func(ctx context.Context, c database.AlertChannel) error
}

func (f *fake) Send(ctx context.Context, c database.AlertChannel, secrets map[string]string, m Message) error {
	if f.during != nil {
		if err := f.during(ctx, c); err != nil {
			return err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.refuse[c.Name]; err != nil {
		return err
	}
	f.got[c.Name] = append(f.got[c.Name], m)
	f.secrets = secrets
	return nil
}

type fixture struct {
	t    *testing.T
	db   *database.DB
	box  *secrets.Box
	fake *fake
	now  time.Time
	d    *Deliverer
}

func setup(t *testing.T, channels ...string) *fixture {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("CONFIG_PATH", dir)
	box, err := secrets.LoadBox(dir)
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, box: box, now: time.Now(), fake: &fake{got: map[string][]Message{}, refuse: map[string]error{}}}
	f.restart()
	t.Cleanup(func() { f.db.Close() })
	for _, name := range channels {
		sealed, err := EncryptSecrets(box.Encrypt, map[string]string{"key": "s3cret"})
		f.ok(err)
		f.ok(f.db.CreateAlertChannel(&database.AlertChannel{Name: name, Type: "fake", Secrets: sealed, Enabled: true}))
	}
	return f
}

// restart opens the database again, with a new deliverer.
func (f *fixture) restart() {
	f.t.Helper()
	if f.db != nil {
		f.db.Close()
	}
	db, err := database.NewDatabaseConnection()
	f.ok(err)
	f.db = db
	f.d = New(db, f.box.Decrypt, map[string]Sender{"fake": f.fake}, Options{})
	f.d.now = func() time.Time { return f.now }
}

func (f *fixture) ok(err error) {
	f.t.Helper()
	if err != nil {
		f.t.Fatal(err)
	}
}

// step runs the deliverer after some time passes, and once more for the
// alerts about channels.
func (f *fixture) step(after time.Duration) {
	f.t.Helper()
	f.now = f.now.Add(after)
	for range 2 {
		f.ok(f.d.step(context.Background()))
		f.d.wg.Wait()
	}
}

func (f *fixture) open(kind, subject, severity string) {
	f.t.Helper()
	f.ok(f.db.OpenAlert(kind, subject, severity, kind+" of "+subject))
}

func (f *fixture) deliveries(channel int64) []database.AlertDelivery {
	f.t.Helper()
	list, err := f.db.ListAlertDeliveries(channel, 100)
	f.ok(err)
	return list
}

func (f *fixture) channelAlerts() []string {
	f.t.Helper()
	list, err := f.db.ListAlerts(false, 0)
	f.ok(err)
	out := []string{}
	for _, a := range list {
		if a.Kind == database.AlertChannelFailing {
			out = append(out, a.Subject+": "+a.Message)
		}
	}
	return out
}

func TestStormBecomesOneSummary(t *testing.T) {
	f := setup(t, "ops")
	f.open("replica-down", "app 0", database.AlertWarning)
	f.step(0)
	for i := 1; i <= 50; i++ {
		f.open("replica-down", fmt.Sprintf("app %d", i), database.AlertWarning)
		f.step(time.Second)
	}
	// Another kind doesn't wait for this one
	f.open("cert-expiry", "a.example.com", database.AlertCritical)
	f.step(0)
	got := f.fake.got["ops"]
	if len(got) != 2 || len(got[0].Changes) != 1 || got[1].Kind != "cert-expiry" {
		t.Fatalf("during the storm: %+v", got)
	}
	if f.fake.secrets["key"] != "s3cret" {
		t.Errorf("secrets %v", f.fake.secrets)
	}

	// app 1 recovers and app 2 gets worse before the summary: it says so once
	f.open("replica-down", "app 2", database.AlertCritical)
	keep := []string{}
	for i := range 51 {
		if i != 1 {
			keep = append(keep, fmt.Sprintf("app %d", i))
		}
	}
	f.ok(f.db.ResolveAlerts("replica-down", keep))
	f.step(5 * time.Minute)
	f.step(5 * time.Minute)
	if got = f.fake.got["ops"]; len(got) != 3 {
		t.Fatalf("%d messages, want the first, the other kind and one summary", len(got))
	}
	changes := map[string]string{}
	for _, c := range got[2].Changes {
		changes[c.Subject] = c.Change + " " + c.Severity
	}
	if len(got[2].Changes) != 50 || changes["app 1"] != "resolved warning" || changes["app 2"] != "opened critical" || changes["app 50"] != "opened warning" {
		t.Errorf("the summary has %d changes: %v", len(got[2].Changes), changes)
	}
}

func TestEveryEventIsInTheSummary(t *testing.T) {
	f := setup(t, "ops")
	for i := range 3 {
		f.ok(f.db.RecordEvent("sign-in", "kim", database.AlertInfo, fmt.Sprint("failure ", i)))
	}
	f.step(0)
	if got := f.fake.got["ops"]; len(got) != 1 || len(got[0].Changes) != 3 {
		t.Errorf("sent %+v", got)
	}
}

func TestRestartLosesNothing(t *testing.T) {
	f := setup(t, "ops")
	// Queued, never looked at
	f.open("k", "1", database.AlertWarning)
	f.restart()

	// Stopped after the channel took the message, before that was recorded
	ctx, stop := context.WithCancel(context.Background())
	f.fake.during = func(ctx context.Context, c database.AlertChannel) error {
		dels := f.deliveries(c.ID)
		changes, err := f.db.AlertDeliveryChanges(dels[0].ID)
		if err != nil {
			return err
		}
		f.fake.got["ops"] = append(f.fake.got["ops"], Message{ID: dels[0].MessageID, Changes: changes})
		stop()
		return ctx.Err()
	}
	f.ok(f.d.step(ctx))
	f.d.wg.Wait()
	f.fake.during = nil
	// Waiting for the window, across the restart
	f.open("k", "2", database.AlertWarning)
	f.restart()

	f.step(0)
	if n := len(f.fake.got["ops"]); n != 1 {
		t.Fatalf("%d messages right after the restart, want the wait to hold", n)
	}
	f.step(30 * time.Second)
	f.step(5 * time.Minute)
	got := f.fake.got["ops"]
	if len(got) != 3 || got[0].ID == "" || got[0].ID != got[1].ID || got[2].ID == got[1].ID {
		t.Fatalf("want the first message twice with one ID, then the second: %+v", got)
	}
	if got[1].Changes[0].Subject != "1" || got[2].Changes[0].Subject != "2" {
		t.Errorf("sent %+v", got)
	}
	if a := f.channelAlerts(); len(a) != 0 {
		t.Errorf("a restart counted as the channel failing: %q", a)
	}
}

func TestRetriesBackOffAndAlert(t *testing.T) {
	f := setup(t, "ops", "spare")
	f.fake.refuse["ops"] = errors.New("503 from the channel")
	f.open("k", "1", database.AlertWarning)
	f.step(0)
	f.open("k", "2", database.AlertWarning)
	// Attempts at 0, 30s, 1m30 and 3m30
	channels, err := f.db.ListAlertChannels()
	f.ok(err)
	ops := channels[0].ID
	for _, tt := range []struct {
		after    time.Duration
		failures int
	}{{29 * time.Second, 1}, {time.Second, 2}, {59 * time.Second, 2}, {time.Second, 3}, {119 * time.Second, 3}, {time.Second, 4}} {
		f.step(tt.after)
		list := f.deliveries(ops)
		if len(list) != 1 || list[0].Failures != tt.failures {
			t.Fatalf("after %s: %+v, want %d failures", tt.after, list, tt.failures)
		}
		if a := f.channelAlerts(); (len(a) == 1) != (tt.failures >= 3) {
			t.Fatalf("after %d failures: alerts %q", tt.failures, a)
		}
	}
	if a := f.channelAlerts(); !strings.HasPrefix(a[0], "ops: ") || !strings.Contains(a[0], "503 from the channel") {
		t.Errorf("alert %q", a)
	}

	delete(f.fake.refuse, "ops")
	f.step(time.Hour)
	f.step(5 * time.Minute)
	if a := f.channelAlerts(); len(a) != 0 {
		t.Errorf("still failing: %q", a)
	}
	kinds := func(name string) (out []string) {
		for _, m := range f.fake.got[name] {
			for _, c := range m.Changes {
				out = append(out, c.Kind+" "+c.Change+" "+c.Subject)
			}
		}
		slices.Sort(out)
		return out
	}
	if got, want := kinds("ops"), []string{"k opened 1", "k opened 2"}; !slices.Equal(got, want) {
		t.Errorf("ops got %q, want %q: nothing about itself", got, want)
	}
	want := []string{"alert-channel opened ops", "alert-channel resolved ops", "k opened 1", "k opened 2"}
	if got := kinds("spare"); !slices.Equal(got, want) {
		t.Errorf("spare got %q, want %q", got, want)
	}
}

func TestGivesUpAfterADay(t *testing.T) {
	f := setup(t, "ops")
	f.fake.refuse["ops"] = errors.New("no")
	f.open("k", "1", database.AlertWarning)
	for range 30 {
		f.step(time.Hour)
	}
	channels, _ := f.db.ListAlertChannels()
	list := f.deliveries(channels[0].ID)
	if len(list) != 1 || list[0].Status != database.DeliveryFailed {
		t.Fatalf("deliveries %+v", list)
	}
	if a := f.channelAlerts(); len(a) != 1 || !strings.Contains(a[0], "gave up") {
		t.Errorf("alerts %q", a)
	}
	// The next one still goes, and says the channel works
	delete(f.fake.refuse, "ops")
	f.open("k", "2", database.AlertWarning)
	f.step(time.Second)
	if a := f.channelAlerts(); len(a) != 0 || len(f.fake.got["ops"]) != 1 {
		t.Errorf("alerts %q, sent %+v", a, f.fake.got["ops"])
	}
}

func TestTurningOffResolvesItsAlert(t *testing.T) {
	f := setup(t, "ops")
	f.fake.refuse["ops"] = errors.New("no")
	f.open("k", "1", database.AlertWarning)
	for range 4 {
		f.step(time.Hour)
	}
	if len(f.channelAlerts()) != 1 {
		t.Fatal("no alert")
	}
	channels, _ := f.db.ListAlertChannels()
	channels[0].Enabled = false
	f.ok(f.db.UpdateAlertChannel(&channels[0]))
	f.step(0)
	if a := f.channelAlerts(); len(a) != 0 {
		t.Errorf("a channel that's off has %q", a)
	}
}

// The real loop and clock: a channel that hangs times out and holds up no
// other.
func TestSlowChannelHoldsUpNoOther(t *testing.T) {
	f := setup(t, "slow", "quick")
	f.fake.during = func(ctx context.Context, c database.AlertChannel) error {
		if c.Name != "slow" {
			return nil
		}
		<-ctx.Done()
		return ctx.Err()
	}
	f.d = New(f.db, f.box.Decrypt, map[string]Sender{"fake": f.fake}, Options{
		Interval: 10 * time.Millisecond, Window: time.Millisecond, Timeout: 2 * time.Second, Backoff: time.Hour})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { f.d.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	quick := func() int {
		f.fake.mu.Lock()
		defer f.fake.mu.Unlock()
		return len(f.fake.got["quick"])
	}
	start := time.Now()
	for i := 1; i <= 3; i++ {
		f.open("k", fmt.Sprint(i), database.AlertWarning)
		for quick() < i {
			if time.Since(start) > 1500*time.Millisecond {
				t.Fatalf("quick got %d messages while slow hung", quick())
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	channels, _ := f.db.ListAlertChannels()
	for {
		if list := f.deliveries(channels[1].ID); len(list) == 1 && list[0].Failures == 1 {
			if !strings.Contains(list[0].LastError, "deadline") {
				t.Errorf("error %q", list[0].LastError)
			}
			return
		}
		if time.Since(start) > 10*time.Second {
			t.Fatal("the hanging attempt never timed out")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestUnknownTypeAndUnreadableSecrets(t *testing.T) {
	f := setup(t)
	f.ok(f.db.CreateAlertChannel(&database.AlertChannel{Name: "a", Type: "pigeon", Enabled: true}))
	f.ok(f.db.CreateAlertChannel(&database.AlertChannel{Name: "b", Type: "fake", Secrets: []byte("garbage"), Enabled: true}))
	f.open("k", "1", database.AlertWarning)
	f.step(0)
	channels, _ := f.db.ListAlertChannels()
	for i, want := range []string{"pigeon", "save them again"} {
		if list := f.deliveries(channels[i].ID); len(list) != 1 || !strings.Contains(list[0].LastError, want) {
			t.Errorf("%s: %+v", channels[i].Name, list)
		}
	}
}

func TestBackoff(t *testing.T) {
	d := New(nil, nil, nil, Options{})
	for n, want := range map[int]time.Duration{1: 30 * time.Second, 2: time.Minute, 7: 32 * time.Minute, 8: time.Hour, 500: time.Hour} {
		if got := d.backoff(n); got != want {
			t.Errorf("attempt %d: %s, want %s", n, got, want)
		}
	}
}
