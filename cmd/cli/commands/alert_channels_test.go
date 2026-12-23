package commands

import (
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
