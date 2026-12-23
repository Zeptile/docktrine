package alerts

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/netip"
	"net/smtp"
	"net/textproto"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
)

// How an email channel's connection is encrypted. SecurityNone is for a
// relay on the same machine or network that has no certificate.
const (
	SecurityStartTLS = "starttls"
	SecurityTLS      = "tls"
	SecurityNone     = "none"
)

var Securities = []string{SecurityStartTLS, SecurityTLS, SecurityNone}

var defaultPorts = map[string]string{SecurityStartTLS: "587", SecurityTLS: "465", SecurityNone: "25"}

// Most addresses one channel writes to.
const maxRecipients = 20

var mailHost = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$`)

// prepareEmail checks an email channel. Only the password is a secret.
func prepareEmail(settings, secrets map[string]string) error {
	for k, v := range settings {
		if !slices.Contains([]string{"host", "port", "security", "from", "to", "username"}, k) {
			return fmt.Errorf("unknown setting %q: email has host, port, security, from, to and username", k)
		}
		if settings[k] = strings.TrimSpace(v); settings[k] == "" {
			delete(settings, k)
		}
	}
	for k := range secrets {
		if k != "password" {
			return fmt.Errorf("unknown secret %q: email has password", k)
		}
	}

	host := settings["host"]
	if host == "" {
		return errors.New("host is required: the mail server, like smtp.example.com")
	}
	if a, err := netip.ParseAddr(host); err == nil {
		if lb.IsMetadata(a) {
			return errLinkLocal
		}
	} else if !mailHost.MatchString(host) {
		return errors.New("host isn't a server's name like smtp.example.com; its port goes in port")
	}
	security := settings["security"]
	if security == "" {
		security = SecurityStartTLS
		if settings["port"] == defaultPorts[SecurityTLS] {
			security = SecurityTLS
		}
		settings["security"] = security
	}
	if !slices.Contains(Securities, security) {
		return fmt.Errorf("unknown security %q: use %s", security, strings.Join(Securities, ", "))
	}
	if settings["port"] == "" {
		settings["port"] = defaultPorts[security]
	}
	if n, err := strconv.Atoi(settings["port"]); err != nil || n < 1 || n > 65535 {
		return errors.New("port isn't a number from 1 to 65535")
	}

	if settings["from"] == "" {
		return errors.New("from is required: the address messages come from")
	}
	from, err := addresses(settings["from"])
	if err != nil {
		return fmt.Errorf("from %w", err)
	}
	if len(from) != 1 {
		return errors.New("from is one address")
	}
	settings["from"] = from[0]
	if settings["to"] == "" {
		return errors.New("to is required: the addresses to write to, separated by commas")
	}
	to, err := addresses(settings["to"])
	if err != nil {
		return fmt.Errorf("to %w", err)
	}
	if len(to) > maxRecipients {
		return fmt.Errorf("to has %d addresses, and %d is the most: use a mailing list", len(to), maxRecipients)
	}
	settings["to"] = strings.Join(to, ", ")

	username, password := settings["username"], secrets["password"]
	switch {
	case strings.ContainsFunc(username+password, func(r rune) bool { return r < ' ' || r == 0x7f }):
		return errors.New("username or password has characters they never have")
	case (username == "") != (password == ""):
		return errors.New("username and password go together: give both, or neither for a server that needs no sign-in")
	case password != "" && security == SecurityNone:
		return errors.New("security none would send the password unencrypted: use starttls or tls, or no username and password")
	}
	return nil
}

// addresses returns the bare addresses of a list, each once.
func addresses(list string) ([]string, error) {
	bad := errors.New("isn't made of addresses like ops@example.com, separated by commas")
	if strings.ContainsFunc(list, func(r rune) bool { return r < ' ' }) {
		return nil, bad
	}
	parsed, err := mail.ParseAddressList(list)
	if err != nil {
		return nil, bad
	}
	var out []string
	for _, a := range parsed {
		if strings.ContainsFunc(a.Address, func(r rune) bool { return r <= ' ' || r > '~' || strings.ContainsRune(`<>"`, r) }) {
			return nil, bad
		}
		if !slices.Contains(out, a.Address) {
			out = append(out, a.Address)
		}
	}
	return out, nil
}

// Email sends messages over SMTP.
type Email struct {
	dashboard string
	dialer    *net.Dialer
	now       func() time.Time
	// Nil is the system's; tests have their own
	roots *x509.CertPool
}

func NewEmail(dashboard string) *Email {
	return &Email{dashboard: dashboard, dialer: newDialer(), now: time.Now}
}

func (e *Email) Send(ctx context.Context, c database.AlertChannel, secrets map[string]string, m Message) error {
	err := e.send(ctx, c, secrets["password"], m)
	// The connection is closed under it when ctx ends
	var partly *PartlyError
	if err != nil && ctx.Err() != nil && !errors.As(err, &partly) && !errors.Is(err, errNoGreeting) {
		return explain(ctx.Err())
	}
	return err
}

func (e *Email) send(ctx context.Context, c database.AlertChannel, password string, m Message) error {
	s := c.Settings
	from, err := addresses(s["from"])
	if err != nil || len(from) != 1 {
		return errors.New("its from address isn't valid: save it again")
	}
	to, err := addresses(s["to"])
	if err != nil {
		return errors.New("its to addresses aren't valid: save them again")
	}
	if !slices.Contains(Securities, s["security"]) {
		return fmt.Errorf("this version can't send with the security %q", s["security"])
	}

	conn, err := e.dialer.DialContext(ctx, "tcp", net.JoinHostPort(s["host"], s["port"]))
	if err != nil {
		return explain(err)
	}
	raw := conn
	defer raw.Close()
	stop := context.AfterFunc(ctx, func() { raw.Close() })
	defer stop()
	config := &tls.Config{ServerName: s["host"], RootCAs: e.roots}
	name := heloName(conn)
	if s["security"] == SecurityTLS {
		t := tls.Client(conn, config)
		if err := t.HandshakeContext(ctx); err != nil {
			return explainTLS(err, "use the security starttls if that's what the port takes")
		}
		conn = t
	}
	client, err := smtp.NewClient(conn, s["host"])
	if err != nil {
		if s["security"] != SecurityTLS && errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return errNoGreeting
		}
		return refused("to talk to Docktrine", err)
	}
	if err := client.Hello(name); err != nil {
		return refused("to talk to Docktrine", err)
	}
	if s["security"] == SecurityStartTLS {
		// Never without: someone in between could have taken the offer out
		if ok, _ := client.Extension("STARTTLS"); !ok {
			return errors.New("it doesn't offer STARTTLS on that port, and nothing is sent unencrypted: use the security tls, or another port")
		}
		if err := client.StartTLS(config); err != nil {
			var reply *textproto.Error
			if errors.As(err, &reply) {
				return refused("STARTTLS", err)
			}
			return explainTLS(err, "")
		}
	}
	if password != "" {
		if ok, _ := client.Extension("AUTH"); !ok {
			return errors.New("it takes no sign-in on that port: leave the username and password out, or use another port")
		}
		if err := client.Auth(&auth{username: s["username"], password: password}); err != nil {
			if errors.Is(err, errNoMechanism) {
				return errNoMechanism
			}
			return refused("the username and password", err)
		}
	}

	if err := client.Mail(from[0]); err != nil {
		return refusedAddress("messages from "+from[0], err)
	}
	var out []string
	var firstErr error
	for _, a := range to {
		if err := client.Rcpt(a); err != nil {
			err = refusedAddress("messages to "+a, err)
			var reply *textproto.Error
			if !errors.As(err, &reply) {
				return err
			}
			out = append(out, a)
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	if len(out) == len(to) {
		return firstErr
	}
	w, err := client.Data()
	if err != nil {
		return refused("the message", err)
	}
	if _, err := w.Write(e.render(from[0], to, c.Name, m)); err != nil {
		return refused("the message", err)
	}
	if err := w.Close(); err != nil {
		return refused("the message", err)
	}
	// It has the message: how the goodbye goes doesn't matter
	client.Quit()
	if len(out) > 0 {
		return &PartlyError{Reason: fmt.Sprintf("not to %s: %v", strings.Join(out, ", "), firstErr)}
	}
	return nil
}

// heloName is how Docktrine introduces itself: its address, as some servers
// refuse localhost and it may have no name of its own.
func heloName(conn net.Conn) string {
	a, err := netip.ParseAddrPort(conn.LocalAddr().String())
	if err != nil {
		return "localhost"
	}
	ip := a.Addr().Unmap().WithZone("")
	if ip.Is4() {
		return "[" + ip.String() + "]"
	}
	return "[IPv6:" + ip.String() + "]"
}

func explainTLS(err error, hint string) error {
	var record tls.RecordHeaderError
	if errors.As(err, &record) {
		msg := "it doesn't speak TLS on that port"
		if hint != "" {
			msg += ": " + hint
		}
		return errors.New(msg)
	}
	return explain(err)
}

// replyError is a server's refusal, in words that can be stored.
type replyError struct {
	msg   string
	reply *textproto.Error
}

func (e *replyError) Error() string { return e.msg }
func (e *replyError) Unwrap() error { return e.reply }

// refused says what the server refused. Only its code is quoted: some
// servers repeat what they didn't understand, a password included, and
// what isn't a mail server would show what it says.
func refused(what string, err error) error {
	var reply *textproto.Error
	if !errors.As(err, &reply) {
		var protocol textproto.ProtocolError
		if errors.As(err, &protocol) {
			return errors.New("it doesn't answer like a mail server")
		}
		return explain(err)
	}
	hint := ""
	switch {
	case reply.Code == 421 || reply.Code == 450 || reply.Code == 451 || reply.Code == 452:
		hint = ", for now"
	case reply.Code == 530:
		hint = ": it wants a username and password"
	case reply.Code == 534 || reply.Code == 535:
		hint = ": they may be wrong, or the service wants an app password"
	}
	return &replyError{msg: fmt.Sprintf("it refused %s with %d%s", what, reply.Code, hint), reply: reply}
}

func refusedAddress(what string, err error) error {
	err = refused(what, err)
	var r *replyError
	if errors.As(err, &r) && (r.reply.Code == 550 || r.reply.Code == 553 || r.reply.Code == 554) {
		r.msg += ": the address may not exist, or the server doesn't send for it"
	}
	return err
}

// What a port that's encrypted from the start does with the other kinds
var errNoGreeting = errors.New("it connected but didn't say hello in time: a port like 465 needs the security tls")

var errNoMechanism = errors.New("it offers no way to sign in that Docktrine knows (PLAIN or LOGIN)")

// auth signs in with PLAIN, or LOGIN for servers with only that. It's used
// over TLS only: prepareEmail refuses a password without, and so does this.
type auth struct {
	username, password string
	login              bool
	step               int
}

func (a *auth) Start(server *smtp.ServerInfo) (string, []byte, error) {
	if !server.TLS {
		return "", nil, errors.New("not encrypted")
	}
	has := func(name string) bool {
		return slices.ContainsFunc(server.Auth, func(s string) bool { return strings.EqualFold(s, name) })
	}
	if has("PLAIN") {
		return "PLAIN", []byte("\x00" + a.username + "\x00" + a.password), nil
	}
	if has("LOGIN") {
		a.login = true
		return "LOGIN", nil, nil
	}
	return "", nil, errNoMechanism
}

func (a *auth) Next(_ []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}
	a.step++
	switch {
	case a.login && a.step == 1:
		return []byte(a.username), nil
	case a.login && a.step == 2:
		return []byte(a.password), nil
	}
	return nil, errors.New("unexpected question")
}

// render makes the message: plain text, which every mail program shows.
func (e *Email) render(from string, to []string, channel string, m Message) []byte {
	var b bytes.Buffer
	_, domain, _ := strings.Cut(from, "@")
	header := func(k, v string) { b.WriteString(k + ": " + v + "\r\n") }
	header("From", (&mail.Address{Name: "Docktrine", Address: from}).String())
	// One a line: a header's line has a longest length
	header("To", strings.Join(to, ",\r\n "))
	header("Subject", mime.QEncoding.Encode("utf-8", cut("[Docktrine] "+Title(m.Kind, m.Changes), 200)))
	header("Date", e.now().Format(time.RFC1123Z))
	// The same on every attempt: many servers drop repeats by it
	header("Message-ID", "<"+m.ID+"@"+domain+">")
	header("Auto-Submitted", "auto-generated")
	header("MIME-Version", "1.0")
	header("Content-Type", "text/plain; charset=utf-8")
	header("Content-Transfer-Encoding", "quoted-printable")
	b.WriteString("\r\n")

	q := quotedprintable.NewWriter(&b)
	fmt.Fprintln(q, text(m, 100_000, func(s string) string { return s }))
	if len(m.Changes) == 1 {
		if c := m.Changes[0]; c.Change != database.AlertResolved {
			fmt.Fprintf(q, "\nSeverity: %s", c.Severity)
		}
		fmt.Fprintf(q, "\nWhen: %s\n", m.Changes[0].At.UTC().Format("2006-01-02 15:04 UTC"))
	}
	if e.dashboard != "" {
		fmt.Fprintf(q, "\nOpen Docktrine: %s\n", e.dashboard)
	}
	fmt.Fprintf(q, "\n-- \nSent by Docktrine to the alert channel %s\n", cut(channel, 60))
	q.Close()
	return b.Bytes()
}
