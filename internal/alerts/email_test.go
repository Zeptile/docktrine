package alerts

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
)

// catcher is a small mail server that can refuse, hang, and offer less than
// it should. Its certificate is for example.com and 127.0.0.1.
type catcher struct {
	t        *testing.T
	l        net.Listener
	cert     tls.Certificate
	implicit bool   // TLS from the start
	auth     string // what it offers, after TLS
	starttls bool

	mu     sync.Mutex
	refuse map[string]string // a command's start: the answer
	hang   bool
	got    []string // messages
	rcpt   []string
	login  string // "user pass"
	clear  []string
	helo   string
}

func newCatcher(t *testing.T, set func(*catcher)) (*catcher, *x509.CertPool) {
	h := httptest.NewUnstartedServer(http.NotFoundHandler())
	h.StartTLS()
	h.Close()
	c := &catcher{t: t, cert: h.TLS.Certificates[0], starttls: true, auth: "PLAIN LOGIN", refuse: map[string]string{}}
	set(c)
	var err error
	if c.l, err = net.Listen("tcp", "127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.l.Close() })
	go func() {
		for {
			conn, err := c.l.Accept()
			if err != nil {
				return
			}
			go c.serve(conn)
		}
	}()
	pool := x509.NewCertPool()
	pool.AddCert(h.Certificate())
	return c, pool
}

func (c *catcher) set(f func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	f()
}

func (c *catcher) serve(conn net.Conn) {
	defer func() { conn.Close() }()
	config := &tls.Config{Certificates: []tls.Certificate{c.cert}}
	secure := c.implicit
	if secure {
		conn = tls.Server(conn, config)
	}
	c.mu.Lock()
	hang := c.hang
	c.mu.Unlock()
	if hang {
		io.Copy(io.Discard, conn)
		return
	}
	r := bufio.NewReader(conn)
	say := func(s string) { io.WriteString(conn, s+"\r\n") }
	read := func() (string, bool) {
		s, err := r.ReadString('\n')
		return strings.TrimRight(s, "\r\n"), err == nil
	}
	say("220 mail.example.com ESMTP")
	for {
		line, ok := read()
		if !ok {
			return
		}
		c.mu.Lock()
		if !secure {
			c.clear = append(c.clear, line)
		}
		answer := ""
		for k, v := range c.refuse {
			if strings.HasPrefix(line, k) {
				answer = v
			}
		}
		c.mu.Unlock()
		if answer != "" {
			say(strings.ReplaceAll(answer, "%s", line))
			continue
		}
		verb, rest, _ := strings.Cut(line, " ")
		switch verb {
		case "EHLO":
			c.set(func() { c.helo = rest })
			say("250-mail.example.com")
			if c.starttls && !secure {
				say("250-STARTTLS")
			}
			if c.auth != "" && secure {
				say("250-AUTH " + c.auth)
			}
			say("250 8BITMIME")
		case "STARTTLS":
			say("220 go")
			conn = tls.Server(conn, config)
			r, secure = bufio.NewReader(conn), true
		case "AUTH":
			dec := func(s string) string { b, _ := base64.StdEncoding.DecodeString(s); return string(b) }
			login := ""
			if p, ok := strings.CutPrefix(rest, "PLAIN "); ok {
				login = strings.ReplaceAll(strings.TrimPrefix(dec(p), "\x00"), "\x00", " ")
			} else {
				say("334 VXNlcm5hbWU6")
				u, _ := read()
				say("334 UGFzc3dvcmQ6")
				p, _ := read()
				login = dec(u) + " " + dec(p)
			}
			c.set(func() { c.login = login })
			if login != "docktrine s3cret" {
				say("535 5.7.8 no " + line)
				continue
			}
			say("235 ok")
		case "MAIL":
			say("250 ok")
		case "RCPT":
			c.set(func() { c.rcpt = append(c.rcpt, rest) })
			say("250 ok")
		case "DATA":
			say("354 go")
			var b strings.Builder
			for {
				l, ok := read()
				if !ok {
					return
				}
				if l == "." {
					break
				}
				b.WriteString(strings.TrimPrefix(l, ".") + "\r\n")
			}
			c.set(func() { c.got = append(c.got, b.String()) })
			say("250 queued")
		case "QUIT":
			say("221 bye")
			return
		default:
			say("500 what")
		}
	}
}

func (c *catcher) settings(more map[string]string) map[string]string {
	host, port, _ := net.SplitHostPort(c.l.Addr().String())
	s := map[string]string{"host": host, "port": port, "from": "docktrine@example.com", "to": "a@example.com, b@example.com"}
	if c.implicit {
		s["security"] = SecurityTLS
	}
	for k, v := range more {
		s[k] = v
	}
	return s
}

func (f *fixture) email(name string, settings, secrets map[string]string) database.AlertChannel {
	f.t.Helper()
	_, err := Prepare(TypeEmail, settings, secrets)
	f.ok(err)
	sealed, err := EncryptSecrets(f.box.Encrypt, secrets)
	f.ok(err)
	c := database.AlertChannel{Name: name, Type: TypeEmail, Settings: settings, Secrets: sealed, Enabled: true}
	f.ok(f.db.CreateAlertChannel(&c))
	return c
}

func (f *fixture) mailSender(roots *x509.CertPool, o Options) {
	e := NewEmail("https://docktrine.example.com")
	e.roots = roots
	f.d = New(f.db, f.box.Decrypt, map[string]Sender{TypeEmail: e}, o)
	f.d.now = func() time.Time { return f.now }
}

func TestEmailIsEncryptedAndSignedIn(t *testing.T) {
	for name, set := range map[string]func(*catcher){
		"starttls, PLAIN": func(c *catcher) { c.auth = "PLAIN" },
		"tls, LOGIN":      func(c *catcher) { c.implicit, c.auth = true, "LOGIN" },
	} {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			c, roots := newCatcher(t, set)
			f.mailSender(roots, Options{})
			ch := f.email("team", c.settings(map[string]string{"username": "docktrine"}), map[string]string{"password": "s3cret"})
			f.ok(f.db.OpenAlert("k", "café\r\nBcc: x@evil.example.com", database.AlertCritical, "Größe überschritten\n.\nend"))
			f.step(0)
			c.mu.Lock()
			defer c.mu.Unlock()
			if len(c.got) != 1 || c.login != "docktrine s3cret" || len(c.rcpt) != 2 {
				t.Fatalf("%d messages, login %q, to %q; %+v", len(c.got), c.login, c.rcpt, f.deliveries(ch.ID))
			}
			for _, l := range c.clear {
				if !strings.HasPrefix(l, "EHLO") && l != "STARTTLS" {
					t.Errorf("sent unencrypted: %q", l)
				}
			}
			if c.helo != "[127.0.0.1]" {
				t.Errorf("EHLO %s", c.helo)
			}
			m, err := mail.ReadMessage(strings.NewReader(c.got[0]))
			if err != nil {
				t.Fatal(err)
			}
			subject, _ := new(mime.WordDecoder).DecodeHeader(m.Header.Get("Subject"))
			if subject != "[Docktrine] Critical: k café Bcc: x@evil.example.com" || m.Header.Get("Bcc") != "" {
				t.Errorf("subject %q, headers %v", subject, m.Header)
			}
			if to, err := m.Header.AddressList("To"); err != nil || len(to) != 2 {
				t.Errorf("to %v, %v", to, err)
			}
			if id := m.Header.Get("Message-ID"); id != "<"+f.deliveries(ch.ID)[0].MessageID+"@example.com>" {
				t.Errorf("message id %s", id)
			}
			if _, err := m.Header.Date(); err != nil {
				t.Error(err)
			}
			body, err := io.ReadAll(quotedprintable.NewReader(m.Body))
			if err != nil || !strings.Contains(string(body), "Größe überschritten . end") || !strings.Contains(string(body), "Open Docktrine: https://docktrine.example.com") {
				t.Errorf("body %q, %v", body, err)
			}
		})
	}
}

func TestEmailRefusals(t *testing.T) {
	signIn := map[string]string{"username": "docktrine"}
	for name, tt := range map[string]struct {
		set       func(*catcher)
		settings  map[string]string
		untrusted bool
		want      string
	}{
		"no STARTTLS":        {set: func(c *catcher) { c.starttls = false }, want: "doesn't offer STARTTLS"},
		"STARTTLS refused":   {set: func(c *catcher) { c.refuse["STARTTLS"] = "454 no" }, want: "refused STARTTLS with 454"},
		"untrusted":          {set: func(c *catcher) {}, untrusted: true, want: "certificate isn't trusted"},
		"untrusted, tls":     {set: func(c *catcher) { c.implicit = true }, untrusted: true, want: "certificate isn't trusted"},
		"another name":       {set: func(c *catcher) {}, settings: map[string]string{"host": "localhost"}, want: "certificate isn't trusted"},
		"tls on a plain one": {set: func(c *catcher) {}, settings: map[string]string{"security": SecurityTLS}, want: "doesn't speak TLS"},
		"no sign-in":         {set: func(c *catcher) { c.auth = "" }, want: "takes no sign-in"},
		"unknown sign-in":    {set: func(c *catcher) { c.auth = "GSSAPI" }, want: "PLAIN or LOGIN"},
		// It repeats the password, encoded
		"wrong password": {set: func(c *catcher) { c.refuse["AUTH"] = "535 what is %s" }, want: "with 535"},
		"relay denied":   {set: func(c *catcher) { c.refuse["RCPT"] = "550 internal detail" }, want: "refused messages to a@example.com with 550"},
		"too big":        {set: func(c *catcher) { c.refuse["DATA"] = "552 internal detail" }, want: "refused the message with 552"},
	} {
		t.Run(name, func(t *testing.T) {
			c, roots := newCatcher(t, tt.set)
			e := NewEmail("")
			if !tt.untrusted {
				e.roots = roots
			}
			s := c.settings(signIn)
			for k, v := range tt.settings {
				s[k] = v
			}
			if _, err := Prepare(TypeEmail, s, map[string]string{"password": "s3cret"}); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			err := e.Send(ctx, database.AlertChannel{Settings: s}, map[string]string{"password": "s3cret"}, storm(1))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("%v, want %q", err, tt.want)
			}
			for _, leak := range []string{"internal detail", "s3cret", base64.StdEncoding.EncodeToString([]byte("\x00docktrine\x00s3cret"))} {
				if strings.Contains(err.Error(), leak) {
					t.Errorf("%v quotes %q", err, leak)
				}
			}
			c.mu.Lock()
			defer c.mu.Unlock()
			if len(c.got) > 0 {
				t.Error("it was sent anyway")
			}
			if tt.untrusted && c.login != "" {
				t.Error("signed in to a server it can't trust")
			}
		})
	}
	// Not a mail server, and one that refuses the metadata address
	ssh, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ssh.Close()
	go func() {
		for {
			conn, err := ssh.Accept()
			if err != nil {
				return
			}
			io.WriteString(conn, "HTTP/1.1 400 internal\r\n")
			conn.Close()
		}
	}()
	host, port, _ := net.SplitHostPort(ssh.Addr().String())
	s := map[string]string{"host": host, "port": port, "security": SecurityNone, "from": "a@example.com", "to": "b@example.com"}
	err = NewEmail("").Send(context.Background(), database.AlertChannel{Settings: s}, nil, storm(1))
	if err == nil || !strings.Contains(err.Error(), "like a mail server") || strings.Contains(err.Error(), "internal") {
		t.Errorf("not a mail server: %v", err)
	}
	s["host"] = "169.254.169.254"
	if err := NewEmail("").Send(context.Background(), database.AlertChannel{Settings: s}, nil, storm(1)); !errors.Is(err, errLinkLocal) {
		t.Errorf("metadata: %v", err)
	}
}

func TestEmailHangs(t *testing.T) {
	for _, implicit := range []bool{false, true} {
		c, roots := newCatcher(t, func(c *catcher) { c.hang, c.implicit = true, implicit })
		e := NewEmail("")
		e.roots = roots
		s := c.settings(map[string]string{"security": map[bool]string{false: SecurityStartTLS, true: SecurityTLS}[implicit]})
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		start := time.Now()
		err := e.Send(ctx, database.AlertChannel{Settings: s}, nil, storm(1))
		cancel()
		if err == nil || !strings.Contains(err.Error(), "in time") || strings.Contains(err.Error(), "465") == implicit || time.Since(start) > 3*time.Second {
			t.Errorf("implicit %v: %v after %s", implicit, err, time.Since(start))
		}
	}
}

func TestOneAddressRefused(t *testing.T) {
	f := setup(t)
	c, roots := newCatcher(t, func(c *catcher) { c.refuse["RCPT TO:<b@"] = "550 gone" })
	f.mailSender(roots, Options{})
	ch := f.email("team", c.settings(nil), map[string]string{})
	d, err := f.d.Test(context.Background(), ch)
	f.ok(err)
	if d.Status != database.DeliverySent || !strings.Contains(d.LastError, "not to b@example.com") {
		t.Errorf("test %+v", d)
	}
	f.open("k", "1", database.AlertWarning)
	f.step(0)
	f.step(time.Hour)
	list := f.deliveries(ch.ID)
	if len(c.got) != 2 || len(list) != 2 || list[0].Status != database.DeliverySent || !strings.Contains(list[0].LastError, "not to b@example.com") {
		t.Errorf("%d messages, %+v", len(c.got), list)
	}
	if len(f.channelAlerts()) != 0 {
		t.Errorf("alerts %q", f.channelAlerts())
	}
}

func TestEmailRetryKeepsItsID(t *testing.T) {
	f := setup(t)
	c, roots := newCatcher(t, func(c *catcher) { c.refuse["RCPT"] = "450 later" })
	f.mailSender(roots, Options{})
	ch := f.email("team", c.settings(nil), map[string]string{})
	f.open("k", "1", database.AlertWarning)
	f.step(0)
	id := f.deliveries(ch.ID)[0]
	if id.Status != database.DeliveryPending || !strings.Contains(id.LastError, "450, for now") {
		t.Fatalf("%+v", id)
	}
	c.set(func() { delete(c.refuse, "RCPT") })
	f.step(time.Hour)
	if len(c.got) != 1 || !strings.Contains(c.got[0], id.MessageID) {
		t.Errorf("got %q", c.got)
	}
}

func TestLongEmailLines(t *testing.T) {
	m := storm(500)
	var to []string
	for i := range maxRecipients {
		to = append(to, fmt.Sprintf("%s%d@example.com", strings.Repeat("a", 50), i))
	}
	raw := string(NewEmail("").render("a@example.com", to, "ops", m))
	for _, l := range strings.Split(raw, "\r\n") {
		if len(l) > 998 || strings.Contains(l, "\n") {
			t.Fatalf("a line of %d: %.80q", len(l), l)
		}
	}
	if _, err := mail.ReadMessage(strings.NewReader(raw)); err != nil {
		t.Error(err)
	}
}

func TestPrepareEmail(t *testing.T) {
	type m = map[string]string
	base := m{"host": "smtp.example.com", "from": "Docktrine <docktrine@example.com>", "to": "ops@example.com,Dev <dev@example.com>, ops@example.com"}
	for _, tt := range []struct {
		change   m
		password string
		want     string
	}{
		{m{}, "", ""},
		{m{"username": "u"}, "p", ""},
		{m{"username": "u"}, "", "go together"},
		{m{}, "p", "go together"},
		{m{"username": "u", "security": "none"}, "p", "unencrypted"},
		{m{"security": "none"}, "", ""},
		{m{"security": "ssl"}, "", "unknown security"},
		{m{"host": ""}, "", "host is required"},
		{m{"host": "smtp.example.com:25"}, "", "its port goes in port"},
		{m{"host": "169.254.169.254"}, "", "link-local"},
		{m{"port": "0"}, "", "port isn't"},
		{m{"from": ""}, "", "from is required"},
		{m{"from": "a@example.com, b@example.com"}, "", "one address"},
		{m{"to": ""}, "", "to is required"},
		{m{"to": "ops"}, "", "to isn't made of addresses"},
		{m{"to": "a@example.com\r\nBcc: b@example.com"}, "", "to isn't made of addresses"},
		{m{"to": strings.Repeat("a@example.com,", 1) + "\"x>\"@example.com"}, "", "to isn't made of addresses"},
		{m{"format": "json"}, "", "unknown setting"},
	} {
		s, secrets := m{}, m{}
		for k, v := range base {
			s[k] = v
		}
		for k, v := range tt.change {
			s[k] = v
		}
		if tt.password != "" {
			secrets["password"] = tt.password
		}
		_, err := Prepare(TypeEmail, s, secrets)
		if tt.want == "" && err != nil || tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)) {
			t.Errorf("%v: %v, want %q", tt.change, err, tt.want)
		}
		if err == nil && (s["to"] != "ops@example.com, dev@example.com" || s["from"] != "docktrine@example.com" || s["port"] != defaultPorts[s["security"]]) {
			t.Errorf("%v became %v", tt.change, s)
		}
	}
	s := m{"host": "h.example.com", "port": "465", "from": "a@example.com", "to": "a@example.com"}
	if _, err := Prepare(TypeEmail, s, m{}); err != nil || s["security"] != SecurityTLS {
		t.Errorf("port 465: %v, %v", s, err)
	}
	if !slices.Contains(Securities, SecurityTLS) {
		t.Error("tls isn't listed")
	}

	saved, before := m{"password": "p"}, m{"host": "a.example.com", "port": "587", "username": "u"}
	merge := func(after, changes m) (m, error) { return MergeSecrets(TypeEmail, before, after, saved, changes) }
	if _, err := merge(m{"host": "evil.example.com", "port": "587", "username": "u"}, nil); err == nil {
		t.Error("the password went to another server")
	}
	if _, err := merge(m{"host": "a.example.com", "port": "2525", "username": "u"}, nil); err == nil {
		t.Error("the password went to another port")
	}
	if got, err := merge(m{"host": "b.example.com", "port": "587", "username": "u"}, m{"password": "q"}); err != nil || got["password"] != "q" {
		t.Errorf("%v, %v", got, err)
	}
	if got, err := merge(m{"host": "b.example.com", "port": "587"}, nil); err != nil || got["password"] != "" {
		t.Errorf("without a username: %v, %v", got, err)
	}
}
