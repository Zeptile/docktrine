package alerts

import (
	"context"
	"crypto/hmac"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
)

// receiver is a webhook's other end: it checks the signature as the docs
// say to, drops repeats, and can refuse or hang.
type receiver struct {
	*httptest.Server
	key string

	mu     sync.Mutex
	mode   string
	calls  int
	seen   map[string]int
	bodies []string
	heads  []http.Header
	paths  []string
}

func newReceiver(t *testing.T, key string) *receiver {
	r := &receiver{key: key, seen: map[string]int{}}
	r.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		r.mu.Lock()
		mode := r.mode
		r.calls++
		r.mu.Unlock()
		switch mode {
		case "refuse":
			http.Error(w, "internal detail", http.StatusServiceUnavailable)
			return
		case "hang":
			<-req.Context().Done()
			return
		case "redirect":
			http.Redirect(w, req, "/elsewhere", http.StatusTemporaryRedirect)
			return
		case "garbage":
			c, _, _ := w.(http.Hijacker).Hijack()
			c.Write([]byte("SSH-2.0-internal\r\n"))
			c.Close()
			return
		}
		if r.key != "" {
			ts := req.Header.Get("Docktrine-Timestamp")
			sent, err := strconv.ParseInt(ts, 10, 64)
			if err != nil || time.Since(time.Unix(sent, 0)).Abs() > 5*time.Minute ||
				!hmac.Equal([]byte(req.Header.Get("Docktrine-Signature")), []byte(Sign(r.key, ts, body))) {
				http.Error(w, "bad signature", http.StatusUnauthorized)
				return
			}
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		r.seen[req.Header.Get("Docktrine-Message-Id")]++
		r.bodies = append(r.bodies, string(body))
		r.heads = append(r.heads, req.Header)
		r.paths = append(r.paths, req.URL.Path)
	}))
	t.Cleanup(r.Close)
	return r
}

func (r *receiver) set(mode string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.mode = mode
}

// webhook adds a channel as the API does.
func (f *fixture) webhook(name, format string, secrets map[string]string) database.AlertChannel {
	f.t.Helper()
	settings := map[string]string{"format": format}
	_, err := Prepare(TypeWebhook, settings, secrets)
	f.ok(err)
	sealed, err := EncryptSecrets(f.box.Encrypt, secrets)
	f.ok(err)
	c := database.AlertChannel{Name: name, Type: TypeWebhook, Settings: settings, Secrets: sealed, Enabled: true}
	f.ok(f.db.CreateAlertChannel(&c))
	return c
}

func (f *fixture) realSenders(o Options) {
	f.d = New(f.db, f.box.Decrypt, Senders("https://docktrine.example.com"), o)
	f.d.now = func() time.Time { return f.now }
}

func TestSignatureIsAsDocumented(t *testing.T) {
	// printf '1700000000.{"a":1}' | openssl dgst -sha256 -hmac 0123456789abcdef
	want := "v1=9eb18f493f8ec135d9eb2dad817c369bb4e9cbfa818657897a7437c1cd8c3a23"
	if got := Sign("0123456789abcdef", "1700000000", []byte(`{"a":1}`)); got != want {
		t.Errorf("signature %q, want %q", got, want)
	}
}

func TestSignedWebhookRefusedThenSent(t *testing.T) {
	f := setup(t)
	r := newReceiver(t, "0123456789abcdef")
	f.realSenders(Options{Timeout: 200 * time.Millisecond})
	c := f.webhook("ops", FormatJSON, map[string]string{"url": r.URL + "/hook?key=s3cret", "signing_key": r.key})
	f.open("cert-expiry", "a.example.com", database.AlertCritical)

	last := func() database.AlertDelivery { return f.deliveries(c.ID)[0] }
	for i, tt := range []struct{ mode, want string }{
		{"refuse", "it answered 503 Service Unavailable"},
		{"hang", "it didn't answer in time"},
		{"redirect", "it answered 307 Temporary Redirect: redirects aren't followed, so use the address it ends up at"},
		{"garbage", "the connection ended without a valid answer"},
	} {
		r.set(tt.mode)
		f.step(time.Hour)
		if d := last(); d.Failures != i+1 || d.LastError != tt.want {
			t.Fatalf("%s: %d failures, %q", tt.mode, d.Failures, d.LastError)
		}
	}
	if r.calls != 4 {
		t.Errorf("%d requests, want one each: the redirect was followed", r.calls)
	}
	if a := f.channelAlerts(); len(a) != 1 || strings.Contains(a[0], "s3cret") || strings.Contains(a[0], "/hook") {
		t.Errorf("alerts %q", a)
	}

	r.set("")
	f.step(time.Hour)
	if d := last(); d.Status != database.DeliverySent {
		t.Fatalf("delivery %+v", d)
	}
	var p Payload
	f.ok(json.Unmarshal([]byte(r.bodies[0]), &p))
	if p.ID != last().MessageID || r.seen[p.ID] != 1 || p.Title != "Critical: cert-expiry a.example.com" ||
		p.Docktrine != "https://docktrine.example.com" || len(p.Changes) != 1 || p.Changes[0].Change != "opened" {
		t.Errorf("payload %s", r.bodies[0])
	}
	if a := f.channelAlerts(); len(a) != 0 {
		t.Errorf("still failing: %q", a)
	}

	// The wrong key is refused by the listener
	bad := f.webhook("bad", FormatJSON, map[string]string{"url": r.URL, "signing_key": "another-key-of-16"})
	d, err := f.d.Test(context.Background(), bad)
	f.ok(err)
	if d.Status != database.DeliveryFailed || !strings.HasPrefix(d.LastError, "it answered 401") {
		t.Errorf("with the wrong key: %+v", d)
	}
}

func TestTestMessages(t *testing.T) {
	f := setup(t)
	r := newReceiver(t, "")
	f.realSenders(Options{})
	c := f.webhook("ops", FormatDiscord, map[string]string{"url": r.URL})

	// A failed test isn't retried and opens no alert
	r.set("refuse")
	d, err := f.d.Test(context.Background(), c)
	f.ok(err)
	f.step(time.Hour)
	if d.Status != database.DeliveryFailed || r.calls != 1 || len(f.channelAlerts()) != 0 {
		t.Fatalf("%+v, %d calls, alerts %q", d, r.calls, f.channelAlerts())
	}

	// Given up on a real one: the test that gets through resolves its alert
	f.open("k", "1", database.AlertWarning)
	for range 30 {
		f.step(time.Hour)
	}
	if len(f.channelAlerts()) != 1 {
		t.Fatal("no alert after giving up")
	}
	d, err = f.d.Test(context.Background(), c)
	f.ok(err)
	f.step(0)
	if d.Status != database.DeliveryFailed || len(f.channelAlerts()) != 1 {
		t.Errorf("a failed test changed the alert: %q", f.channelAlerts())
	}
	r.set("")
	d, err = f.d.Test(context.Background(), c)
	f.ok(err)
	f.step(0)
	if d.Status != database.DeliverySent || len(f.channelAlerts()) != 0 {
		t.Errorf("%+v, alerts %q", d, f.channelAlerts())
	}
	if !strings.Contains(r.bodies[0], "This is a test") {
		t.Errorf("sent %s", r.bodies[0])
	}

	// One that's waiting goes right after a test that got through
	r.set("refuse")
	f.open("k", "2", database.AlertWarning)
	for range 3 {
		f.step(time.Hour)
	}
	r.set("")
	n := len(r.bodies)
	_, err = f.d.Test(context.Background(), c)
	f.ok(err)
	f.step(0)
	if len(r.bodies) != n+2 {
		t.Errorf("%d messages after the test, want it and the one waiting", len(r.bodies)-n)
	}
}

func TestRefusedAddresses(t *testing.T) {
	w := NewWebhook("")
	send := func(url string) error {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		return w.Send(ctx, database.AlertChannel{Settings: map[string]string{"format": "slack"}}, map[string]string{"url": url}, Message{ID: "1", Kind: "k"})
	}
	for _, u := range []string{"http://169.254.169.254/latest/s3cret", "http://[fe80::1]/", "http://[::ffff:169.254.169.254]/",
		"http://[64:ff9b::a9fe:a9fe]/", "http://[fd00:ec2::254]/", "http://0.0.0.0:1/", "http://224.0.0.1/"} {
		if err := send(u); err != errLinkLocal {
			t.Errorf("%s: %v", u, err)
		}
	}
	// A name that points there: what's checked is the address, not the name
	tr := w.client.Transport.(*http.Transport)
	dial := tr.DialContext
	tr.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return dial(ctx, network, "169.254.169.254:80")
	}
	if err := send("http://alerts.example.com/s3cret"); err != errLinkLocal {
		t.Errorf("a name: %v", err)
	}
	tr.DialContext = dial

	// Refused, untrusted, plain HTTP on an HTTPS address, no such name
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := l.Addr().String()
	l.Close()
	untrusted := httptest.NewTLSServer(http.NotFoundHandler())
	defer untrusted.Close()
	plain := httptest.NewServer(http.NotFoundHandler())
	defer plain.Close()
	for u, want := range map[string]string{
		"http://" + closed + "/s3cret":                               "refused the connection",
		untrusted.URL + "/s3cret":                                    "certificate isn't trusted",
		strings.Replace(plain.URL, "http:", "https:", 1) + "/s3cret": "doesn't speak HTTPS",
		"http://nope.invalid/s3cret":                                 "looking up its name",
	} {
		if err := send(u); err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "s3cret") {
			t.Errorf("%s: %v, want %q", u, err, want)
		}
	}
}

// storm is a message of n changes, each with characters formats treat as
// their own.
func storm(n int) Message {
	m := Message{ID: "id", Kind: "replica-down", At: time.Unix(1700000000, 0)}
	for i := range n {
		sev := database.AlertWarning
		if i == n-1 {
			sev = database.AlertCritical
		}
		m.Changes = append(m.Changes, database.AlertChange{Change: "opened", Kind: "replica-down", Severity: sev, Subject: fmt.Sprint("app_", i),
			Message: "<!channel> @everyone [x](http://evil.example.com) *é*\n" + strings.Repeat("long ", 200)})
	}
	return m
}

func TestFormatsFitTheirLimits(t *testing.T) {
	w := NewWebhook("https://docktrine.example.com")
	get := func(format, url string, m Message) (string, map[string]any, []byte) {
		t.Helper()
		to, body, err := w.render(format, url, m)
		if err != nil {
			t.Fatal(err)
		}
		var v map[string]any
		if err := json.Unmarshal(body, &v); err != nil {
			t.Fatal(err)
		}
		return to, v, body
	}
	for _, n := range []int{1, 500} {
		m := storm(n)
		_, d, _ := get(FormatDiscord, "https://discord.example.com/x", m)
		embed := d["embeds"].([]any)[0].(map[string]any)
		desc := embed["description"].(string)
		if len(desc) > 4096 || len(embed["title"].(string)) > 256 || strings.Contains(desc, "[x](") || !strings.Contains(desc, `\[x\]`) {
			t.Errorf("discord, %d: %d bytes: %.200s", n, len(desc), desc)
		}
		if p := d["allowed_mentions"].(map[string]any)["parse"].([]any); len(p) != 0 {
			t.Errorf("discord pings %v", p)
		}
		_, s, _ := get(FormatSlack, "https://slack.example.com/x", m)
		if text := s["text"].(string); len(text) > 4000 || strings.Contains(text, "<!channel>") || !strings.Contains(text, "&lt;!channel&gt;") {
			t.Errorf("slack, %d: %d bytes: %.200s", n, len(text), text)
		}
		to, nt, _ := get(FormatNtfy, "https://ntfy.example.com/my-topic", m)
		if to != "https://ntfy.example.com/" || nt["topic"] != "my-topic" || len(nt["message"].(string)) > 4000 || nt["priority"] != 5.0 {
			t.Errorf("ntfy, %d: to %s: %v", n, to, nt)
		}
		_, j, _ := get(FormatJSON, "https://a.example.com", m)
		if changes := j["changes"].([]any); len(changes) != min(n, maxChanges) || changes[0].(map[string]any)["severity"] != "critical" {
			t.Errorf("json, %d: %d changes", n, len(changes))
		}
		if n == 500 && (j["omitted"] != 400.0 || !strings.Contains(desc, "Critical, app") || !strings.Contains(desc, " more")) {
			t.Errorf("omitted %v; discord: %.300s", j["omitted"], desc)
		}
	}
}

func TestTitles(t *testing.T) {
	c := func(id int64, change, subject, sev string) database.AlertChange {
		return database.AlertChange{AlertID: id, Change: change, Kind: "k", Subject: subject, Severity: sev}
	}
	for want, changes := range map[string][]database.AlertChange{
		"Warning: k a":            {c(1, "opened", "a", "warning")},
		"Now critical: k a":       {c(1, "worsened", "a", "critical")},
		"Resolved: k a":           {c(1, "opened", "a", "warning"), c(1, "resolved", "a", "warning")},
		"k a":                     {c(1, "event", "a", "info")},
		"k: 1 opened, 1 resolved": {c(1, "resolved", "a", "warning"), c(2, "opened", "b", "warning")},
	} {
		if got := Title("k", changes); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}

func TestPrepareAndMerge(t *testing.T) {
	type m = map[string]string
	for _, tt := range []struct {
		format  string
		secrets m
		want    string // in the error; "" passes
	}{
		{"json", m{"url": "https://a.example.com/x"}, ""},
		{"", m{"url": "http://192.168.1.5:8080/x", "signing_key": "0123456789abcdef"}, ""},
		{"json", m{"url": "https://a.example.com", "signing_key": "short"}, "too short"},
		{"json", m{"url": "https://a.example.com", "token": "t"}, "only for ntfy"},
		{"json", m{}, "url is required"},
		{"json", m{"url": "ftp://a.example.com/s3cret"}, "isn't an http(s)"},
		{"json", m{"url": "https://a b/s3cret\x7f"}, "isn't an http(s)"},
		{"json", m{"url": "http://169.254.169.254/"}, "link-local"},
		{"json", m{"url": "https://a.example.com", "password": "x"}, "unknown secret"},
		{"discord", m{"url": "https://a.example.com", "signing_key": "0123456789abcdef"}, "only for the json"},
		{"ntfy", m{"url": "https://ntfy.example.com/my-topic", "token": "tk_x"}, ""},
		{"ntfy", m{"url": "https://ntfy.example.com/"}, "isn't an ntfy topic"},
		{"ntfy", m{"url": "https://ntfy.example.com/a/b"}, "isn't an ntfy topic"},
		{"ntfy", m{"url": "https://ntfy.example.com/a", "token": "a\nb"}, "characters"},
		{"teams", m{"url": "https://a.example.com"}, "unknown format"},
	} {
		given := tt.secrets["signing_key"]
		settings := m{"format": tt.format, "host": "https://spoofed.example.com"}
		made, err := Prepare(TypeWebhook, settings, tt.secrets)
		if tt.want != "" {
			if err == nil || !strings.Contains(err.Error(), tt.want) || strings.Contains(err.Error(), "s3cret") {
				t.Errorf("%s %v: %v, want %q", tt.format, tt.secrets, err, tt.want)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", tt.format, err)
			continue
		}
		if origin(tt.secrets["url"]) != settings["host"] {
			t.Errorf("host %q of %q", settings["host"], tt.secrets["url"])
		}
		if signed := settings["format"] == FormatJSON; signed && given == "" && len(made["signing_key"]) != 64 || (!signed || given != "") && made != nil {
			t.Errorf("%s made %v", tt.format, made)
		}
	}

	saved := m{"url": "https://ntfy.example.com/a", "token": "tk"}
	if _, err := MergeSecrets(TypeWebhook, nil, nil, saved, m{"url": "https://evil.example.com/a"}); err == nil {
		t.Error("the token went to another server")
	}
	if _, err := MergeSecrets(TypeWebhook, nil, nil, saved, m{"url": "http://ntfy.example.com/a"}); err == nil {
		t.Error("the token went out unencrypted")
	}
	if got, err := MergeSecrets(TypeWebhook, nil, nil, saved, m{"url": "https://ntfy.example.com/b"}); err != nil || got["token"] != "tk" {
		t.Errorf("same server: %v, %v", got, err)
	}
	if got, err := MergeSecrets(TypeWebhook, nil, nil, saved, m{"url": "https://other.example.com/a", "token": ""}); err != nil || got["token"] != "" {
		t.Errorf("without the token: %v, %v", got, err)
	}
	if saved["token"] != "tk" {
		t.Error("the saved secrets were changed in place")
	}
}
