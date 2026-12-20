package commands

import (
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

// docktrine waf hold / accept: an environment's deploy hold and the risks
// accepted through it (/apps/:app/:env/hold).

var (
	holdHistory  bool
	acceptReason string
	acceptUntil  string
	acceptFor    string
	acceptRevoke bool
)

type riskAcceptance struct {
	VulnID     string     `json:"vuln_id"`
	Reason     string     `json:"reason"`
	AcceptedBy string     `json:"accepted_by"`
	AcceptedAt time.Time  `json:"accepted_at"`
	ExpiresAt  time.Time  `json:"expires_at"`
	RevokedBy  string     `json:"revoked_by"`
	RevokedAt  *time.Time `json:"revoked_at"`
}

func wafHoldCmd() *cobra.Command {
	c := &cobra.Command{Use: "hold <app> <env> [on|off]", Short: "See or set an environment's deploy hold",
		Args: cobra.RangeArgs(2, 3), RunE: wafHoldRun,
		Long: `With its deploy hold on, an environment refuses deploys (and rollbacks) of
images with a critical or exploited vulnerability that has a fix, the ones
"waf findings --alerting" lists, unless their risk is accepted with
"waf accept". The deploy fails before any container changes, and says
which CVEs and how to fix or accept them. Off by default.

Images that aren't in Docktrine's registry aren't scanned, so they pass.
A deploy waits up to 5 minutes for the scan of an image pushed just before.

  docktrine waf hold shop production
  docktrine waf hold shop production on
  docktrine waf hold shop production --history`}
	c.Flags().BoolVar(&holdHistory, "history", false, "Also acceptances that expired or were revoked in the last 90 days")
	return c
}

func wafHoldRun(cmd *cobra.Command, args []string) error {
	path := envPath(args[0], args[1]) + "/hold"
	var r struct {
		Enabled     bool             `json:"enabled"`
		ChangedBy   string           `json:"changed_by"`
		ChangedAt   *time.Time       `json:"changed_at"`
		Scanning    bool             `json:"scanning"`
		Acceptances []riskAcceptance `json:"acceptances"`
		History     []riskAcceptance `json:"history"`
	}
	if len(args) == 3 {
		var on bool
		switch strings.ToLower(args[2]) {
		case "on":
			on = true
		case "off":
		default:
			return fmt.Errorf("say on or off, not %q", args[2])
		}
		if err := apiJSON("PUT", path, map[string]bool{"enabled": on}, &r); err != nil {
			return err
		}
	} else {
		q := ""
		if holdHistory {
			q = "?history=true"
		}
		if wafJSON {
			var raw any
			if err := apiJSON("GET", path+q, nil, &raw); err != nil {
				return err
			}
			return printJSON(raw)
		}
		if err := apiJSON("GET", path+q, nil, &r); err != nil {
			return err
		}
	}
	if wafJSON {
		return printJSON(r)
	}
	state := "off"
	if r.Enabled {
		state = "on: deploys of images with critical or exploited vulnerabilities that have a fix are refused"
	}
	fmt.Printf("Deploy hold of %s/%s: %s", args[0], args[1], state)
	if r.ChangedAt != nil {
		fmt.Printf(" (set by %s, %s)", r.ChangedBy, r.ChangedAt.Local().Format("2006-01-02 15:04"))
	}
	fmt.Println()
	if r.Enabled && !r.Scanning {
		fmt.Println("Image scanning is off on this install, so the hold can't check anything.")
	}
	list := r.Acceptances
	if holdHistory {
		list = r.History
	}
	if len(list) == 0 {
		fmt.Println("No accepted risks.")
		return nil
	}
	fmt.Println("\nAccepted risks:")
	now := time.Now()
	for _, a := range list {
		state := "until " + a.ExpiresAt.Local().Format("2006-01-02 15:04")
		switch {
		case a.RevokedAt != nil:
			state = "revoked by " + a.RevokedBy + " " + a.RevokedAt.Local().Format("2006-01-02 15:04")
		case !a.ExpiresAt.After(now):
			state = "expired " + a.ExpiresAt.Local().Format("2006-01-02 15:04")
		}
		fmt.Printf("  %-18s %s, by %s: %s\n", a.VulnID, state, a.AcceptedBy, a.Reason)
	}
	return nil
}

func wafAcceptCmd() *cobra.Command {
	c := &cobra.Command{Use: "accept <app> <env> <CVE>...", Short: "Accept CVEs' risk so the deploy hold lets them through",
		Args: cobra.MinimumNArgs(3), RunE: wafAcceptRun,
		Long: `Lets an environment's deploy hold through images with these
vulnerabilities until the acceptance expires (a year at most). Who, why
and until when go in the audit log. Accepting a CVE again replaces its
acceptance; --revoke withdraws it.

  docktrine waf accept shop production CVE-2021-44228 --reason "JNDI lookups off, VP-0002 blocks" --for 14d
  docktrine waf accept shop production CVE-2024-1 CVE-2024-2 --reason "..." --until 2027-01-31
  docktrine waf accept shop production CVE-2021-44228 --revoke`}
	c.Flags().StringVar(&acceptReason, "reason", "", "Why the risk is accepted (required)")
	c.Flags().StringVar(&acceptUntil, "until", "", "Until this date (YYYY-MM-DD, end of day UTC) or RFC 3339 time")
	c.Flags().StringVar(&acceptFor, "for", "", "Or for this long, such as 30d or 12h")
	c.Flags().BoolVar(&acceptRevoke, "revoke", false, "Withdraw the acceptance instead")
	return c
}

func wafAcceptRun(cmd *cobra.Command, args []string) error {
	path := envPath(args[0], args[1]) + "/hold" + "/accept"
	ids := args[2:]
	if acceptRevoke {
		for _, id := range ids {
			if err := apiJSON("DELETE", path+"/"+url.PathEscape(id), nil, nil); err != nil {
				return err
			}
			fmt.Printf("%s is no longer accepted in %s/%s: its deploy hold refuses it again.\n", strings.ToUpper(id), args[0], args[1])
		}
		return nil
	}
	if acceptReason == "" {
		return fmt.Errorf("say why the risk is accepted with --reason")
	}
	if acceptUntil == "" && acceptFor == "" {
		return fmt.Errorf("say until when with --until (a date) or --for (such as 30d)")
	}
	var out []riskAcceptance
	body := map[string]any{"vuln_ids": ids, "reason": acceptReason, "until": acceptUntil, "for": acceptFor}
	if err := apiJSON("POST", path, body, &out); err != nil {
		return err
	}
	if wafJSON {
		return printJSON(out)
	}
	for _, a := range out {
		fmt.Printf("Accepted %s in %s/%s until %s.\n", a.VulnID, args[0], args[1], a.ExpiresAt.Local().Format("2006-01-02 15:04"))
	}
	return nil
}
