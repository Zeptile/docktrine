package commands

import (
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/spf13/cobra"
)

// docktrine waf bans, ban, unban and ban-settings: the visitors the gateway
// refuses for a while (/firewall/bans), and when it does (PATCH
// /lb/settings, bans). docktrine lb bans and unban do it on the server.

type banView struct {
	Address   string    `json:"address"`
	Since     time.Time `json:"since"`
	Until     time.Time `json:"until"`
	Count     int       `json:"count"`
	Reason    string    `json:"reason"`
	RouteName string    `json:"route_name"`
	RequestID string    `json:"request_id"`
	Manual    bool      `json:"manual"`
	CreatedBy string    `json:"created_by"`
	Pending   bool      `json:"pending"`
}

type banList struct {
	Settings lb.BanSettings `json:"settings"`
	Unused   string         `json:"unused"`
	Bans     []banView      `json:"bans"`
	Total    int            `json:"total"`
}

type banLifted struct {
	Lifted  int64 `json:"lifted"`
	Pending bool  `json:"pending"`
}

var wafBan struct {
	length  time.Duration
	reason  string
	all     bool
	limit   int
	on, off bool
	hits    int
	window  time.Duration
	first   time.Duration
	longest time.Duration
	allow   []string
	noAllow bool
	own     bool
}

func wafBanCmds() []*cobra.Command {
	list := &cobra.Command{Use: "bans [address or request ID]", Short: "The visitors banned now, and when visitors are", Args: cobra.MaximumNArgs(1), RunE: wafBansCmd}
	list.Flags().IntVar(&wafBan.limit, "limit", 200, "At most this many, 1 to 1000")

	ban := &cobra.Command{Use: "ban <address>", Short: "Refuse an address for some time", Args: cobra.ExactArgs(1),
		Long: `Refuses an IPv4 address, or an IPv6 address's /64, on every hostname bans
apply to, in place of the ban it has. Bans have to be on.

  docktrine waf ban 203.0.113.9 --for 48h --reason "scraper"`,
		RunE: func(cmd *cobra.Command, args []string) error {
			var b banView
			body := map[string]any{"address": args[0], "for": wafBan.length.String(), "reason": wafBan.reason}
			if err := apiJSON("POST", "/firewall/bans", body, &b); err != nil {
				return err
			}
			if wafJSON {
				return printJSON(b)
			}
			fmt.Printf("%s is banned until %s.\n", b.Address, b.Until.Local().Format("2006-01-02 15:04:05"))
			if b.Pending {
				fmt.Println("The gateway doesn't answer: it's refused once it does.")
			}
			return nil
		}}
	ban.Flags().DurationVar(&wafBan.length, "for", 24*time.Hour, "How long, 1m to 8760h")
	ban.Flags().StringVar(&wafBan.reason, "reason", "", "Why, for whoever reads the list")

	unban := &cobra.Command{Use: "unban [address]", Short: "Lift a ban, or --all of them", Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			q, err := unbanQuery(args)
			if err != nil {
				return err
			}
			var l banLifted
			if err := apiJSON("DELETE", "/firewall/bans?"+q, nil, &l); err != nil {
				return err
			}
			if wafJSON {
				return printJSON(l)
			}
			printLifted(l)
			return nil
		}}
	unban.Flags().BoolVar(&wafBan.all, "all", false, "Lift every ban")

	set := &cobra.Command{Use: "ban-settings", Short: "Turn bans on or off, and change when visitors are banned", Args: cobra.NoArgs, RunE: wafBanSettingsCmd,
		Long: `Bans refuse a visitor for a while everywhere on the gateway, once rate
limits or the firewall refused so many of its requests: --hits in any
--window. The first ban lasts --first, each next one twice as long, up to
--longest. Requests that were only logged don't count. Without flags, prints
the settings.

--allow is who's never refused, addresses and CIDRs: the list is replaced.
Behind a CDN, list it in docktrine waf proxies first, or its addresses are
the ones that get banned.

  docktrine waf ban-settings --on --allow 203.0.113.9 --dry-run
  docktrine waf ban-settings --hits 50 --window 5m --longest 72h
  docktrine waf ban-settings --off`}
	f := set.Flags()
	f.BoolVar(&wafBan.on, "on", false, "Turn bans on")
	f.BoolVar(&wafBan.off, "off", false, "Turn bans off: nobody is refused")
	f.IntVar(&wafBan.hits, "hits", 0, "Refused requests that make a ban, 2 to 10000")
	f.DurationVar(&wafBan.window, "window", 0, "The time they're counted over, 1m to 24h")
	f.DurationVar(&wafBan.first, "first", 0, "The first ban's length, 1m or more")
	f.DurationVar(&wafBan.longest, "longest", 0, "The most a ban gets to, up to 720h")
	f.StringSliceVar(&wafBan.allow, "allow", nil, "Addresses and CIDRs never refused, repeatable; replaces the list")
	f.BoolVar(&wafBan.noAllow, "no-allow", false, "Empty the allowlist")
	f.BoolVar(&wafBan.own, "own-hostnames", false, "Refuse on Docktrine's own hostnames too; =false to leave them out again")
	f.BoolVar(&wafDryRun, "dry-run", false, "Only say what would change")
	set.MarkFlagsMutuallyExclusive("on", "off")
	set.MarkFlagsMutuallyExclusive("allow", "no-allow")
	return []*cobra.Command{list, ban, unban, set}
}

// unbanQuery is which bans to lift: args' address, or --all.
func unbanQuery(args []string) (string, error) {
	if wafBan.all == (len(args) == 1) {
		return "", fmt.Errorf("give an address, or --all")
	}
	if wafBan.all {
		return "all=true", nil
	}
	return url.Values{"address": {args[0]}}.Encode(), nil
}

func printLifted(l banLifted) {
	switch l.Lifted {
	case 0:
		fmt.Println("No such ban.")
	case 1:
		fmt.Println("Lifted 1 ban.")
	default:
		fmt.Printf("Lifted %d bans.\n", l.Lifted)
	}
	if l.Pending {
		fmt.Println("The gateway doesn't answer: it goes on refusing until it does.")
	}
}

func wafBansCmd(cmd *cobra.Command, args []string) error {
	q := url.Values{"limit": {strconv.Itoa(wafBan.limit)}}
	if len(args) == 1 {
		q.Set("q", args[0])
	}
	var l banList
	if err := apiJSON("GET", "/firewall/bans?"+q.Encode(), nil, &l); err != nil {
		return err
	}
	if wafJSON {
		return printJSON(l)
	}
	printBanSettings(l.Settings)
	if l.Unused != "" {
		fmt.Println("Warning: " + l.Unused)
	}
	fmt.Println()
	if len(l.Bans) == 0 {
		fmt.Println("Nobody is banned.")
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "ADDRESS\tUNTIL\tBAN\tROUTE\tREASON\tREQUEST ID")
	for _, b := range l.Bans {
		count, reason := strconv.Itoa(b.Count), b.Reason
		if b.Manual {
			count = "manual"
			reason = strings.TrimPrefix(reason+", by "+b.CreatedBy, ", ")
		}
		if b.Pending {
			reason += " (not at the gateway yet)"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", b.Address, b.Until.Local().Format("2006-01-02 15:04"), count, orDash(b.RouteName), reason, b.RequestID)
	}
	if err := w.Flush(); err != nil {
		return err
	}
	if l.Total > len(l.Bans) {
		fmt.Printf("%d more: raise --limit.\n", l.Total-len(l.Bans))
	}
	return nil
}

func wafBanSettingsCmd(cmd *cobra.Command, args []string) error {
	var s struct {
		Bans lb.BanSettings `json:"bans"`
	}
	change := banChange(cmd)
	if len(change) > 0 {
		path := "/lb/settings"
		if wafDryRun {
			path += "?dry_run=true"
		}
		if err := apiJSON("PATCH", path, map[string]any{"bans": change}, &s); err != nil {
			return err
		}
	} else if err := apiJSON("GET", "/lb/settings", nil, &s); err != nil {
		return err
	}
	if wafJSON {
		return printJSON(s.Bans)
	}
	if len(change) > 0 && wafDryRun {
		fmt.Print("Would be: ")
	}
	printBanSettings(s.Bans)
	return nil
}

// banChange is the settings the flags change.
func banChange(cmd *cobra.Command) map[string]any {
	out, f := map[string]any{}, cmd.Flags()
	if f.Changed("on") {
		out["enabled"] = wafBan.on
	}
	if f.Changed("off") {
		out["enabled"] = !wafBan.off
	}
	if f.Changed("hits") {
		out["hits"] = wafBan.hits
	}
	for name, d := range map[string]time.Duration{"window": wafBan.window, "first": wafBan.first, "longest": wafBan.longest} {
		if f.Changed(name) {
			out[name] = d.String()
		}
	}
	if f.Changed("allow") || wafBan.noAllow {
		out["allow"] = append([]string{}, wafBan.allow...)
	}
	if f.Changed("own-hostnames") {
		out["own_hostnames"] = wafBan.own
	}
	return out
}

func printBanSettings(b lb.BanSettings) {
	short := func(d lb.Duration) string {
		s := time.Duration(d).String()
		if strings.HasSuffix(s, "m0s") {
			s = strings.TrimSuffix(s, "0s")
		}
		if strings.HasSuffix(s, "h0m") {
			s = strings.TrimSuffix(s, "0m")
		}
		return s
	}
	if !b.Enabled {
		fmt.Println("Bans are off: nobody is refused for what they did before.")
	} else {
		fmt.Println("Bans are on.")
	}
	fmt.Printf("A visitor with %d refused requests in %s is banned for %s, twice as long each time, up to %s.\n",
		b.Hits, short(b.Window), short(b.First), short(b.Longest))
	if len(b.Allow) > 0 {
		fmt.Printf("Never refused: %s\n", strings.Join(b.Allow, ", "))
	}
	if b.OwnHostnames {
		fmt.Println("Docktrine's own hostnames refuse them too; docktrine lb unban, on the server, lets you back in.")
	}
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
