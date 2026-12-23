package alerts

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
)

func (f *fixture) heartbeat() *Heartbeat {
	h := NewHeartbeat(f.db, f.box.Encrypt, f.box.Decrypt)
	h.now = func() time.Time { return f.now }
	return h
}

func (f *fixture) heartbeatAlerts() []string {
	f.t.Helper()
	list, err := f.db.ListAlerts(false, 0)
	f.ok(err)
	out := []string{}
	for _, a := range list {
		if a.Kind == database.AlertHeartbeat {
			out = append(out, a.Subject+": "+a.Message)
		}
	}
	return out
}

func TestHeartbeatKeepsItsSchedule(t *testing.T) {
	f := setup(t)
	r := newReceiver(t, "")
	h := f.heartbeat()
	after := func(d time.Duration, want int) {
		t.Helper()
		f.now = f.now.Add(d)
		f.ok(h.step(context.Background()))
		if r.calls != want {
			t.Fatalf("%d pings, want %d", r.calls, want)
		}
	}
	after(0, 0) // off
	f.ok(h.Save(r.URL+"/s3cret", 0))
	after(0, 1)
	after(4*time.Minute, 1)
	after(time.Minute, 2)
	// A restart doesn't start the wait again, nor ping early
	f.restart()
	h = f.heartbeat()
	after(4*time.Minute, 2)
	after(time.Minute, 3)
	// Nor does a clock that's set back stop it
	after(-24*time.Hour, 4)
	after(time.Second, 4)
	f.ok(h.Save("", 1))
	after(time.Minute, 5)
	b, err := f.db.GetHeartbeat()
	f.ok(err)
	if b.EveryMinutes != 1 || b.LastSuccess == nil || b.Host != r.URL || strings.Contains(string(b.URL), "s3cret") {
		t.Errorf("%+v", b)
	}
	if r.paths[0] != "/s3cret" {
		t.Errorf("pinged %q", r.paths)
	}

	// A database that can't be written to stops the pings
	_, err = f.db.Exec(`PRAGMA query_only = ON`)
	f.ok(err)
	f.now = f.now.Add(time.Hour)
	if err := h.step(context.Background()); err == nil || r.calls != 5 {
		t.Errorf("%v, %d pings", err, r.calls)
	}
	_, err = f.db.Exec(`PRAGMA query_only = OFF`)
	f.ok(err)

	f.ok(h.Off())
	after(time.Hour, 5)
	if _, err := h.Ping(context.Background()); err != ErrNoHeartbeat {
		t.Errorf("a ping while off: %v", err)
	}
}

func TestHeartbeatFailures(t *testing.T) {
	f := setup(t)
	r := newReceiver(t, "")
	h := f.heartbeat()
	f.ok(h.Save(r.URL+"/s3cret", 30))
	r.set("refuse")
	step := func(d time.Duration) {
		t.Helper()
		f.now = f.now.Add(d)
		f.ok(h.step(context.Background()))
	}
	// Tried again every minute; the third in a row opens an alert
	step(0)
	step(time.Minute)
	if r.calls != 2 || len(f.heartbeatAlerts()) != 0 {
		t.Fatalf("%d pings, alerts %q", r.calls, f.heartbeatAlerts())
	}
	step(time.Minute)
	if a := f.heartbeatAlerts(); len(a) != 1 || !strings.Contains(a[0], "answered 503") || strings.Contains(a[0], "s3cret") || strings.Contains(a[0], "internal detail") {
		t.Fatalf("alerts %q", a)
	}
	r.set("redirect")
	b, err := h.Ping(context.Background())
	f.ok(err)
	if b.Failures != 4 || !strings.Contains(b.LastError, "redirects aren't followed") {
		t.Errorf("%+v", b)
	}
	r.set("")
	step(time.Minute)
	if b, _ = f.db.GetHeartbeat(); b.Failures != 0 || b.LastError != "" || len(f.heartbeatAlerts()) != 0 {
		t.Errorf("%+v, alerts %q", b, f.heartbeatAlerts())
	}

	// Another url, or none, is a new start
	for _, change := range []func() error{h.Off, func() error { return h.Save("http://127.0.0.1:1/x", 0) }} {
		f.ok(h.Save(r.URL, 5))
		r.set("refuse")
		for range 3 {
			_, err := h.Ping(context.Background())
			f.ok(err)
		}
		if len(f.heartbeatAlerts()) != 1 {
			t.Fatal("no alert")
		}
		f.ok(change())
		if len(f.heartbeatAlerts()) != 0 {
			t.Errorf("alerts %q", f.heartbeatAlerts())
		}
	}
}

// The url changes while a ping of the old one is on its way.
func TestHeartbeatForgetsAnOldPing(t *testing.T) {
	f := setup(t)
	h := f.heartbeat()
	f.ok(h.Save("http://127.0.0.1:1/x", 5))
	h.client.Transport = roundTrip(func(*http.Request) (*http.Response, error) {
		f.ok(h.Save("http://127.0.0.1:2/x", 5))
		return nil, context.DeadlineExceeded
	})
	f.ok(h.step(context.Background()))
	if b, _ := f.db.GetHeartbeat(); b.Failures != 0 || b.LastError != "" || b.LastAttempt != nil {
		t.Errorf("%+v", b)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (r roundTrip) RoundTrip(q *http.Request) (*http.Response, error) { return r(q) }

func TestHeartbeatRefuses(t *testing.T) {
	f := setup(t)
	h := f.heartbeat()
	for address, want := range map[string]string{
		"":                         "is off",
		"ftp://a.example.com/x":    "isn't an http(s)",
		"a.example.com/s3cret":     "isn't an http(s)",
		"http://169.254.169.254/x": "link-local",
	} {
		if err := h.Save(address, 5); err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "s3cret") {
			t.Errorf("%s: %v", address, err)
		}
	}
	for _, every := range []int{-1, 1441} {
		if err := h.Save("https://a.example.com/x", every); err == nil {
			t.Errorf("every %d minutes was taken", every)
		}
	}
}
