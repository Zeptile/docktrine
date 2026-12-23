package alerts

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
)

// Formats of a webhook: what it POSTs. FormatJSON is signed.
const (
	FormatJSON    = "json"
	FormatDiscord = "discord"
	FormatSlack   = "slack"
	FormatNtfy    = "ntfy"
)

var Formats = []string{FormatJSON, FormatDiscord, FormatSlack, FormatNtfy}

// The headers of a signed message.
const (
	HeaderID        = "Docktrine-Message-Id"
	HeaderTimestamp = "Docktrine-Timestamp"
	HeaderSignature = "Docktrine-Signature"
)

// Most changes a JSON message carries; the rest are counted in omitted.
const maxChanges = 100

// Sign is the signature of a body sent at timestamp (Unix seconds):
// HMAC-SHA256 with the channel's signing key over "<timestamp>.<body>".
func Sign(key, timestamp string, body []byte) string {
	h := hmac.New(sha256.New, []byte(key))
	h.Write([]byte(timestamp + "."))
	h.Write(body)
	return "v1=" + hex.EncodeToString(h.Sum(nil))
}

// Payload is the JSON format's body.
type Payload struct {
	// The same on every attempt, for the receiver to drop repeats
	ID    string    `json:"id"`
	Kind  string    `json:"kind"`
	Title string    `json:"title"`
	At    time.Time `json:"at"`
	// Docktrine's address, when it knows it
	Docktrine string                 `json:"docktrine,omitempty"`
	Changes   []database.AlertChange `json:"changes"`
	// How many more changes the burst had
	Omitted int `json:"omitted,omitempty"`
}

var ntfyTopic = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// prepareWebhook checks a webhook. The whole URL is a secret: with Discord,
// Slack and ntfy, knowing it is enough to post. Its server goes in the
// settings, to show.
func prepareWebhook(settings, secrets map[string]string) (map[string]string, error) {
	// Worked out below, and sent back by clients that edit what they read
	delete(settings, "host")
	for k := range settings {
		if k != "format" {
			return nil, fmt.Errorf("unknown setting %q: a webhook has format", k)
		}
	}
	for k := range secrets {
		if !slices.Contains([]string{"url", "token", "signing_key"}, k) {
			return nil, fmt.Errorf("unknown secret %q: a webhook has url, token (ntfy) and signing_key (json)", k)
		}
	}
	format := settings["format"]
	if format == "" {
		format = FormatJSON
		settings["format"] = format
	}
	if !slices.Contains(Formats, format) {
		return nil, fmt.Errorf("unknown format %q: use %s", format, strings.Join(Formats, ", "))
	}
	if secrets["url"] == "" {
		return nil, errors.New("url is required")
	}
	// The errors never quote it
	u, err := url.Parse(secrets["url"])
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Hostname() == "" || u.Fragment != "" || len(secrets["url"]) > 2000 {
		return nil, errors.New("url isn't an http(s) address like https://alerts.example.com/hook")
	}
	if a, err := netip.ParseAddr(u.Hostname()); err == nil && lb.IsMetadata(a) {
		return nil, errLinkLocal
	}
	if format == FormatNtfy {
		if !ntfyTopic.MatchString(strings.Trim(u.Path, "/")) || u.RawQuery != "" {
			return nil, errors.New("url isn't an ntfy topic's address like https://ntfy.example.com/my-topic")
		}
	} else if secrets["token"] != "" {
		return nil, errors.New("token is only for ntfy")
	}
	if strings.ContainsFunc(secrets["token"], func(r rune) bool { return r <= ' ' || r > '~' }) {
		return nil, errors.New("token has characters a token never has")
	}
	settings["host"] = u.Scheme + "://" + u.Host
	if format != FormatJSON {
		if secrets["signing_key"] != "" {
			return nil, errors.New("signing_key is only for the json format: " + format + " doesn't check signatures")
		}
		return nil, nil
	}
	if key := secrets["signing_key"]; key != "" {
		if len(key) < 16 {
			return nil, errors.New("signing_key is too short: at least 16 characters, or leave it out for one made here")
		}
		return nil, nil
	}
	b := make([]byte, 32)
	rand.Read(b)
	secrets["signing_key"] = hex.EncodeToString(b)
	return map[string]string{"signing_key": secrets["signing_key"]}, nil
}

// origin is a URL's scheme and server.
func origin(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Scheme + "://" + u.Host)
}

// Webhook sends messages by POST.
type Webhook struct {
	dashboard string
	client    *http.Client
	now       func() time.Time
}

// newDialer connects to what a channel or the heartbeat names, but not to
// addresses only this machine can reach.
func newDialer() *net.Dialer {
	return &net.Dialer{
		// The address it's about to connect to, whatever the name says
		Control: func(_, address string, _ syscall.RawConn) error {
			a, err := netip.ParseAddrPort(address)
			if err != nil || lb.IsMetadata(a.Addr()) || a.Addr().Unmap().IsMulticast() || a.Addr().Unmap().IsUnspecified() {
				return errLinkLocal
			}
			return nil
		},
	}
}

func newClient() *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			// No proxy: it would connect where newDialer's check can't see
			DialContext: newDialer().DialContext,
			// The name is looked up again for each message
			DisableKeepAlives:      true,
			MaxResponseHeaderBytes: 64 << 10,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func NewWebhook(dashboard string) *Webhook {
	return &Webhook{dashboard: dashboard, now: time.Now, client: newClient()}
}

func (w *Webhook) Send(ctx context.Context, c database.AlertChannel, secrets map[string]string, m Message) error {
	address, body, err := w.render(c.Settings["format"], secrets["url"], m)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, address, bytes.NewReader(body))
	if err != nil {
		return errors.New("its url isn't valid: save it again")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Docktrine")
	if token := secrets["token"]; token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if key := secrets["signing_key"]; key != "" {
		at := strconv.FormatInt(w.now().Unix(), 10)
		req.Header.Set(HeaderID, m.ID)
		req.Header.Set(HeaderTimestamp, at)
		req.Header.Set(HeaderSignature, Sign(key, at, body))
	}
	res, err := w.client.Do(req)
	if err != nil {
		return explain(err)
	}
	res.Body.Close()
	return answer(res.StatusCode)
}

// answer is the error of an HTTP status. The body isn't quoted: a channel
// would show whoever edits it what servers inside the network say.
func answer(status int) error {
	what := fmt.Sprintf("it answered %d %s", status, http.StatusText(status))
	switch {
	case status >= 200 && status < 300:
		return nil
	case status >= 300 && status < 400:
		what += ": redirects aren't followed, so use the address it ends up at"
	case status == 401 || status == 403:
		what += ": check its url, and any token or signing key"
	case status == 404 || status == 410:
		what += ": it may have been deleted, or its url is wrong"
	}
	return errors.New(strings.TrimSpace(what))
}

var errLinkLocal = errors.New("its address is link-local, multicast or a cloud's metadata service, which Docktrine doesn't send to")

// explain says why a request got no answer, without the URL.
func explain(err error) error {
	var dns *net.DNSError
	var op *net.OpError
	var cert *tls.CertificateVerificationError
	var record tls.RecordHeaderError
	var timeout net.Error
	switch {
	case errors.Is(err, errLinkLocal):
		return errLinkLocal
	case errors.Is(err, context.Canceled):
		return context.Canceled
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &timeout) && timeout.Timeout():
		return errors.New("it didn't answer in time")
	case errors.As(err, &dns):
		return fmt.Errorf("looking up its name: %s", dns.Err)
	case errors.As(err, &cert):
		return fmt.Errorf("its certificate isn't trusted: %v", cert.Err)
	// net/http says the latter in words only
	case errors.As(err, &record), strings.Contains(err.Error(), "server gave HTTP response to HTTPS client"):
		return errors.New("it doesn't speak HTTPS on that port")
	case errors.Is(err, syscall.ECONNREFUSED):
		return errors.New("it refused the connection")
	case errors.As(err, &op) && op.Op == "dial":
		return fmt.Errorf("couldn't connect: %v", op.Err)
	}
	return errors.New("the connection ended without a valid answer")
}

// render makes a message's body, and the address it goes to.
func (w *Webhook) render(format, address string, m Message) (string, []byte, error) {
	var v any
	title := Title(m.Kind, m.Changes)
	switch format {
	case FormatJSON:
		p := Payload{ID: m.ID, Kind: m.Kind, Title: title, At: m.At.UTC(), Docktrine: w.dashboard, Changes: worstFirst(m.Changes)}
		if n := len(p.Changes) - maxChanges; n > 0 {
			p.Changes, p.Omitted = p.Changes[:maxChanges], n
		}
		for i := range p.Changes {
			p.Changes[i].Message = cut(p.Changes[i].Message, 2000)
		}
		v = p
	case FormatDiscord:
		v = w.discord(title, m)
	case FormatSlack:
		v = w.slack(title, m)
	case FormatNtfy:
		// JSON goes to the server's root, with the topic inside
		u, err := url.Parse(address)
		if err != nil {
			return "", nil, errors.New("its url isn't valid: save it again")
		}
		v = w.ntfy(strings.Trim(u.Path, "/"), title, m)
		u.Path, u.RawPath = "/", ""
		address = u.String()
	default:
		return "", nil, fmt.Errorf("this version can't send the format %q", format)
	}
	body, err := json.Marshal(v)
	return address, body, err
}

// Markdown that would change how a message reads, or hide a link's address.
var discordEscapes = strings.NewReplacer(`\`, `\\`, `*`, `\*`, `_`, `\_`, `~`, `\~`, "`", "\\`", `|`, `\|`, `[`, `\[`, `]`, `\]`, `<`, `\<`, `#`, `\#`)

func (w *Webhook) discord(title string, m Message) any {
	colors := map[string]int{"": 0x2E9E5B, database.AlertInfo: 0x5B7C99, database.AlertWarning: 0xD9902F}
	color, ok := colors[worst(m)]
	if !ok {
		color = 0xC8402F
	}
	embed := map[string]any{
		// Discord's limits: 256 and 4096
		"title":       cut(discordEscapes.Replace(cut(title, 120)), 250),
		"description": text(m, 4000, discordEscapes.Replace),
		"color":       color,
		"timestamp":   m.At.UTC().Format(time.RFC3339),
	}
	if w.dashboard != "" {
		embed["url"] = w.dashboard
	}
	return map[string]any{
		"username": "Docktrine",
		"embeds":   []any{embed},
		// Nobody is pinged by what an alert quotes
		"allowed_mentions": map[string]any{"parse": []string{}},
	}
}

// Slack's own three; without them, <!channel> would ping everyone.
var slackEscapes = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

func (w *Webhook) slack(title string, m Message) any {
	mark := map[string]string{"": ":white_check_mark:", database.AlertInfo: ":information_source:", database.AlertWarning: ":warning:"}[worst(m)]
	if mark == "" {
		mark = ":rotating_light:"
	}
	// Text only, which servers that copy Slack's webhooks also show
	t := mark + " *" + slackEscapes.Replace(cut(title, 200)) + "*\n" + text(m, 3500, slackEscapes.Replace)
	if w.dashboard != "" {
		t += "\n<" + w.dashboard + "|Open Docktrine>"
	}
	return map[string]any{"text": t, "unfurl_links": false, "unfurl_media": false}
}

func (w *Webhook) ntfy(topic, title string, m Message) any {
	tags := map[string]string{"": "white_check_mark", database.AlertInfo: "information_source", database.AlertWarning: "warning"}
	severity := worst(m)
	tag, ok := tags[severity]
	priority := 3
	if !ok {
		tag, priority = "rotating_light", 5
	}
	out := map[string]any{"topic": topic, "title": cut(title, 200), "priority": priority, "tags": []string{tag},
		// Past 4096 bytes ntfy makes the message an attachment
		"message": text(m, 3500, func(s string) string { return s })}
	if w.dashboard != "" {
		out["click"] = w.dashboard
	}
	return out
}
