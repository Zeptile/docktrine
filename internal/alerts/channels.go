package alerts

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Zeptile/docktrine/internal/database"
)

// Types of channel.
const (
	// POSTs to a URL
	TypeWebhook = "webhook"
	// Writes to addresses, over SMTP
	TypeEmail = "email"
)

// Senders are the types of channel this version has. dashboard is
// Docktrine's own address, for links in messages; empty leaves them out.
func Senders(dashboard string) map[string]Sender {
	return map[string]Sender{TypeWebhook: NewWebhook(dashboard), TypeEmail: NewEmail(dashboard)}
}

// Prepare checks a channel's settings and secrets before they're saved, and
// fills in what's worked out from them. It returns the secrets it made
// itself, to show once.
func Prepare(typ string, settings, secrets map[string]string) (made map[string]string, err error) {
	switch typ {
	case TypeWebhook:
		return prepareWebhook(settings, secrets)
	case TypeEmail:
		return nil, prepareEmail(settings, secrets)
	case "":
		return nil, errors.New("type is required: webhook or email")
	}
	return nil, fmt.Errorf("unknown type %q: use webhook or email", typ)
}

// MergeSecrets applies changes to a channel's saved secrets: an empty value
// removes one, and what isn't named stays. A secret that's sent along can't
// be pointed at another server without giving it again, or whoever may edit
// a channel could read it that way. settings are the channel's before and
// after the change.
func MergeSecrets(typ string, before, after, saved, changes map[string]string) (map[string]string, error) {
	out := maps.Clone(saved)
	if out == nil {
		out = map[string]string{}
	}
	for k, v := range changes {
		if v = strings.TrimSpace(v); v == "" {
			delete(out, k)
		} else {
			out[k] = v
		}
	}
	if typ == TypeWebhook && saved["token"] != "" && origin(out["url"]) != origin(saved["url"]) {
		if _, given := changes["token"]; !given {
			return nil, errors.New("the new url is on another server: give the token again, or an empty one to remove it")
		}
	}
	if _, given := changes["password"]; typ == TypeEmail && saved["password"] != "" && !given {
		if strings.TrimSpace(after["username"]) == "" {
			delete(out, "password")
		} else if !strings.EqualFold(before["host"], after["host"]) || before["port"] != after["port"] {
			return nil, errors.New("that's another mail server or port: give the password again")
		}
	}
	return out, nil
}

// CheckName checks a channel's name: one line that's easy to type.
func CheckName(name string) error {
	if name == "" || utf8.RuneCountInString(name) > 60 || strings.TrimSpace(name) != name || strings.ContainsFunc(name, unicode.IsControl) {
		return errors.New("name: 1 to 60 characters on one line, with no space at either end")
	}
	return nil
}

// Title is what a message is about, in a few words.
func Title(kind string, changes []database.AlertChange) string {
	if kind == database.AlertTest {
		return "Test message"
	}
	if kind == database.AlertChannelChanged {
		return "Alert channel changed"
	}
	if kind == database.AlertDocktrineUpdate {
		return "Docktrine update"
	}
	changes = latest(changes)
	if len(changes) == 1 {
		c := changes[0]
		switch c.Change {
		case database.AlertResolved:
			return fmt.Sprintf("Resolved: %s %s", c.Kind, c.Subject)
		case database.AlertWorsened:
			return fmt.Sprintf("Now %s: %s %s", c.Severity, c.Kind, c.Subject)
		case database.AlertHappened:
			return fmt.Sprintf("%s %s", c.Kind, c.Subject)
		}
		return fmt.Sprintf("%s: %s %s", capital(c.Severity), c.Kind, c.Subject)
	}
	count := map[string]int{}
	for _, c := range changes {
		count[c.Change]++
	}
	parts := []string{}
	for _, p := range []struct{ change, words string }{{database.AlertOpened, "opened"}, {database.AlertWorsened, "got worse"},
		{database.AlertResolved, "resolved"}, {database.AlertHappened, "events"}} {
		if n := count[p.change]; n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, p.words))
		}
	}
	return kind + ": " + strings.Join(parts, ", ")
}

// line is one change in a summary.
func line(c database.AlertChange) string {
	switch c.Change {
	case database.AlertResolved:
		return fmt.Sprintf("Resolved, %s: %s", c.Subject, c.Message)
	case database.AlertHappened:
		return fmt.Sprintf("%s: %s", c.Subject, c.Message)
	}
	return fmt.Sprintf("%s, %s: %s", capital(c.Severity), c.Subject, c.Message)
}

// worstFirst puts what needs someone at the top, so that cutting a message
// short drops what matters least.
func worstFirst(changes []database.AlertChange) []database.AlertChange {
	rank := func(c database.AlertChange) int {
		if c.Change == database.AlertResolved {
			return -1
		}
		return database.AlertRank(c.Severity)
	}
	out := slices.Clone(changes)
	slices.SortStableFunc(out, func(a, b database.AlertChange) int { return rank(b) - rank(a) })
	return out
}

// text is the body of a chat message: a line for each change, each through
// escape, in at most limit bytes. What doesn't fit is counted.
func text(m Message, limit int, escape func(string) string) string {
	if len(m.Changes) == 1 {
		return escape(cut(m.Changes[0].Message, limit/4))
	}
	// Room for the line that says how many are left out
	limit -= 40
	var b strings.Builder
	for i, c := range worstFirst(m.Changes) {
		l := "• " + escape(cut(line(c), 300)) + "\n"
		if b.Len()+len(l) > limit {
			fmt.Fprintf(&b, "and %d more", len(m.Changes)-i)
			break
		}
		b.WriteString(l)
	}
	return strings.TrimSpace(b.String())
}

// cut shortens s to n characters, on one line.
func cut(s string, n int) string {
	s = strings.Join(strings.Fields(strings.ToValidUTF8(s, "?")), " ")
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return strings.TrimSpace(string([]rune(s)[:n-1])) + "…"
}

func capital(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// worst is the severity of a message: its worst change that isn't a
// resolution, or "" when everything in it resolved.
func worst(m Message) string {
	if c := worstFirst(m.Changes); len(c) > 0 && c[0].Change != database.AlertResolved {
		return c[0].Severity
	}
	return ""
}
