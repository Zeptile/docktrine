package commands

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// Commands that share a flag's variable overwrite each other's default.
func TestAlertFlagsKeepTheirDefaults(t *testing.T) {
	var check func(c *cobra.Command)
	check = func(c *cobra.Command) {
		c.Flags().VisitAll(func(f *pflag.Flag) {
			if f.Value.String() != f.DefValue {
				t.Errorf("%s --%s is %q, its default %q", c.CommandPath(), f.Name, f.Value, f.DefValue)
			}
		})
		for _, sub := range c.Commands() {
			check(sub)
		}
	}
	check(alertsCmd)
}

func TestParseSecrets(t *testing.T) {
	got, err := parseSecrets(strings.NewReader("url = https://a.example.com/x?a=b\r\n\ntoken=\n"))
	if err != nil || got["url"] != "https://a.example.com/x?a=b" || got["token"] != "" || len(got) != 2 {
		t.Errorf("%v, %v", got, err)
	}
	if _, err := parseSecrets(strings.NewReader("https://a.example.com/s3cret")); err == nil || strings.Contains(err.Error(), "s3cret") {
		t.Errorf("a bare url: %v", err)
	}
}

func TestMailFlags(t *testing.T) {
	for in, want := range map[string][2]string{
		"smtp.example.com":     {"smtp.example.com", ""},
		"smtp.example.com:465": {"smtp.example.com", "465"},
		"192.0.2.1:25":         {"192.0.2.1", "25"},
		"2001:db8::1":          {"2001:db8::1", ""},
		"[2001:db8::1]:25":     {"2001:db8::1", "25"},
	} {
		got, err := (&mailFlags{smtp: in}).settings(&cobra.Command{})
		if err != nil || got["host"] != want[0] || got["port"] != want[1] {
			t.Errorf("%s: %v, %v", in, got, err)
		}
	}
	if _, err := (&mailFlags{smtp: "[2001:db8::1"}).settings(&cobra.Command{}); err == nil {
		t.Error("a half bracket was taken")
	}
}

// The answer to a save leaves last_error out when the ping got through: an
// earlier one's mustn't show instead.
func TestHeartbeatSetShowsThisPing(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			w.Write([]byte(`{"on": true, "host": "https://m.example.com", "every_minutes": 5, "failures": 3, "last_error": "it answered 503"}`))
			return
		}
		w.Write([]byte(`{"on": true, "host": "https://m.example.com", "every_minutes": 10}`))
	}))
	defer api.Close()
	t.Setenv("DOCKTRINE_API_URL", api.URL)
	t.Setenv("DOCKTRINE_API_KEY", "test")
	if out := mustRun(t, "", "alerts", "heartbeat", "set", "--every", "10"); !strings.Contains(out, "took the ping") || strings.Contains(out, "503") {
		t.Errorf("printed %s", out)
	}
}
