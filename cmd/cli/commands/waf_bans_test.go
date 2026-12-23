package commands

import (
	"encoding/json"
	"testing"

	"github.com/spf13/cobra"
)

// Only the flags given change the settings.
func TestBanChange(t *testing.T) {
	for _, c := range []struct {
		args []string
		want string
	}{
		{nil, `{}`},
		{[]string{"--on"}, `{"enabled":true}`},
		{[]string{"--off"}, `{"enabled":false}`},
		{[]string{"--window", "5m", "--hits", "50"}, `{"hits":50,"window":"5m0s"}`},
		{[]string{"--allow", "203.0.113.9,2001:db8::/48"}, `{"allow":["203.0.113.9","2001:db8::/48"]}`},
		{[]string{"--no-allow", "--own-hostnames=false"}, `{"allow":[],"own_hostnames":false}`},
	} {
		wafBan.allow, wafBan.noAllow = nil, false
		var cmd *cobra.Command
		for _, x := range wafBanCmds() {
			if x.Name() == "ban-settings" {
				cmd = x
			}
		}
		if err := cmd.ParseFlags(c.args); err != nil {
			t.Fatal(err)
		}
		if got, _ := json.Marshal(banChange(cmd)); string(got) != c.want {
			t.Errorf("%v: %s", c.args, got)
		}
	}
}

func TestUnbanQuery(t *testing.T) {
	defer func() { wafBan.all = false }()
	if q, err := unbanQuery([]string{"2001:db8::/64"}); err != nil || q != "address=2001%3Adb8%3A%3A%2F64" {
		t.Errorf("%q %v", q, err)
	}
	if _, err := unbanQuery(nil); err == nil {
		t.Error("lifted nothing in particular")
	}
	wafBan.all = true
	if q, err := unbanQuery(nil); err != nil || q != "all=true" {
		t.Errorf("%q %v", q, err)
	}
	if _, err := unbanQuery([]string{"203.0.113.9"}); err == nil {
		t.Error("an address with --all")
	}
}
