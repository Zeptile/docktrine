package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/lb/gateway"
	"github.com/spf13/cobra"
)

// The local admin socket, where the installer puts Docktrine's data
const defaultLBSocket = "/opt/docktrine/data/" + gateway.LocalSocketName

var (
	lbSocket string
	lbJSON   bool
)

var lbCmd = &cobra.Command{
	Use:   "lb",
	Short: "See and repair the load balancer, on the gateway",
	Long: `See and repair the load balancer from a shell on the gateway, through
Docktrine's local admin socket: no login, and nothing goes through the load
balancer, so these work when a bad config locks everyone out of the UI.
Run them as root (the socket is mode 0600).

  docktrine lb status           # what runs, and whether it's what Docktrine wants
  docktrine lb history          # the configs loaded, newest first
  docktrine lb revert 41        # load version 41 again, and pause
  docktrine lb pause            # keep what runs now; route changes wait
  docktrine lb resume           # load what the routes say again
  docktrine lb safe-mode        # only Docktrine and the registry, then pause
  docktrine lb bans             # the visitors banned now
  docktrine lb unban 203.0.113.9   # lift a ban, or --all of them`,
}

func init() {
	lbCmd.PersistentFlags().StringVar(&lbSocket, "socket", "", "Docktrine's local admin socket (default $DOCKTRINE_LB_SOCKET or "+defaultLBSocket+")")
	lbCmd.PersistentFlags().BoolVar(&lbJSON, "json", false, "Print the raw JSON")
	unban := &cobra.Command{Use: "unban [address]", Short: "Lift a visitor's ban, or --all of them", Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			q, err := unbanQuery(args)
			if err != nil {
				return err
			}
			var l banLifted
			if err := lbCall("POST", "/unban?"+q, &l); err != nil {
				return err
			}
			printLifted(l)
			return nil
		}}
	unban.Flags().BoolVar(&wafBan.all, "all", false, "Lift every ban")
	lbCmd.AddCommand(
		&cobra.Command{Use: "bans", Short: "List the visitors banned now", Args: cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				var bans []lb.Ban
				if err := lbCall("GET", "/bans", &bans); err != nil {
					return err
				}
				if len(bans) == 0 {
					fmt.Println("Nobody is banned.")
					return nil
				}
				w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
				fmt.Fprintln(w, "ADDRESS\tUNTIL\tREASON\tREQUEST ID")
				for _, b := range bans {
					fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", b.Address, b.Until.Local().Format("2006-01-02 15:04"), orDash(b.Reason), b.RequestID)
				}
				return w.Flush()
			}},
		unban,
		&cobra.Command{Use: "status", Short: "Show the load balancer's state", Args: cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				var st gateway.Status
				if err := lbCall("GET", "/status", &st); err != nil {
					return err
				}
				printLBStatus(&st)
				return nil
			}},
		&cobra.Command{Use: "history", Short: "List the configs loaded, newest first", Args: cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				var h []database.LBConfigVersion
				if err := lbCall("GET", "/history?limit=30", &h); err != nil {
					return err
				}
				printLBHistory(h)
				return nil
			}},
		&cobra.Command{Use: "revert <version>", Short: "Load an older config and pause the reconcile loop", Args: cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				if _, err := strconv.ParseInt(args[0], 10, 64); err != nil {
					return fmt.Errorf("version must be a number, from docktrine lb history")
				}
				return lbAction("/revert?version="+args[0], "Reverted to version "+args[0])
			}},
		&cobra.Command{Use: "pause", Short: "Keep the running config; route changes wait until resume", Args: cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error { return lbAction("/pause", "Paused") }},
		&cobra.Command{Use: "safe-mode", Short: "Load only the system routes (Docktrine and the registry), then pause", Args: cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error { return lbAction("/safe-mode", "Safe mode on") }},
		&cobra.Command{Use: "resume", Short: "Load what the routes render, and start reconciling again", Args: cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				var st gateway.Status
				if err := lbCall("POST", "/resume", &st); err != nil {
					return err
				}
				printLBStatus(&st)
				return nil
			}},
	)
	rootCmd.AddCommand(lbCmd)
}

func lbSocketPath() string {
	if lbSocket != "" {
		return lbSocket
	}
	if v := os.Getenv("DOCKTRINE_LB_SOCKET"); v != "" {
		return v
	}
	return defaultLBSocket
}

// lbCall sends a request to the local admin socket and decodes the answer
// into out, or prints it with --json.
func lbCall(method, path string, out any) error {
	socket := lbSocketPath()
	c := &http.Client{
		// Loading a config waits for Caddy, which can take a while
		Timeout: 2 * time.Minute,
		Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		}},
	}
	req, err := http.NewRequest(method, "http://docktrine"+path, nil)
	if err != nil {
		return err
	}
	resp, err := c.Do(req)
	if err != nil {
		if os.IsPermission(err) || strings.Contains(err.Error(), "permission denied") {
			return fmt.Errorf("can't open %s: run this as root on the gateway", socket)
		}
		return fmt.Errorf("can't reach Docktrine's local admin socket at %s (is the server running, and is this the gateway? --socket sets the path): %w", socket, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(body, &e) == nil && e.Error != "" {
			return fmt.Errorf("%s", e.Error)
		}
		return fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(body)))
	}
	if lbJSON {
		var pretty bytes.Buffer
		if json.Indent(&pretty, body, "", "  ") == nil {
			body = pretty.Bytes()
		}
		os.Stdout.Write(body)
		os.Exit(0)
	}
	return json.Unmarshal(body, out)
}

func lbAction(path, done string) error {
	var v database.LBConfigVersion
	if err := lbCall("POST", path, &v); err != nil {
		return err
	}
	fmt.Printf("%s: now running version %d (%s). The reconcile loop is paused; docktrine lb resume undoes it.\n", done, v.ID, v.Cause)
	return nil
}

func shortHash(h string) string {
	if len(h) > 12 {
		return h[:12]
	}
	if h == "" {
		return "-"
	}
	return h
}

func printLBStatus(st *gateway.Status) {
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	mode := st.Mode
	switch st.Mode {
	case gateway.ModeOff:
		mode = "off (the router setting is npm and NPM isn't behind it: Nginx Proxy Manager serves every hostname)"
	case gateway.ModePaused, gateway.ModeReverted, gateway.ModeSafe:
		if st.Pinned != nil {
			mode += fmt.Sprintf(" at version %d; route changes wait for docktrine lb resume", st.Pinned.ID)
		}
	}
	fmt.Fprintf(w, "Mode:\t%s\n", mode)
	if st.Mode != gateway.ModeOff {
		fmt.Fprintf(w, "Router:\t%s\n", st.Router)
	}
	if st.NPM != "" {
		fmt.Fprintf(w, "NPM:\tbehind the load balancer at %s; hostnames with no route go there\n", st.NPM)
	}
	image := st.Image
	if image == "" {
		image = "-"
	} else if st.WantImage != "" && image != st.WantImage {
		image += " (this version of Docktrine comes with " + st.WantImage + ")"
	}
	fmt.Fprintf(w, "Container:\t%s, %s\n", st.Container, st.ContainerState)
	fmt.Fprintf(w, "Image:\t%s\n", image)
	if st.Mode != gateway.ModeOff {
		sync := "yes"
		if !st.InSync {
			sync = "no"
		}
		fmt.Fprintf(w, "Config:\trunning %s, wanted %s, in sync: %s\n", shortHash(st.RunningHash), shortHash(st.WantHash), sync)
	}
	if st.Instance != nil {
		seen := "never"
		if st.Instance.LastSeenAt != nil {
			seen = st.Instance.LastSeenAt.Local().Format("2006-01-02 15:04:05")
		}
		fmt.Fprintf(w, "Status:\t%s, last seen %s\n", st.Instance.Status, seen)
	}
	if v := st.Last; v != nil {
		fmt.Fprintf(w, "Last load:\tversion %d, %s, %s, %s\n", v.ID, v.Cause, acceptedText(v), v.CreatedAt.Local().Format("2006-01-02 15:04:05"))
	}
	if st.Error != "" {
		fmt.Fprintf(w, "Error:\t%s\n", st.Error)
	}
	w.Flush()
	printLBPorts(st)
}

// printLBPorts lists the gateway ports tcp and udp routes listen on.
func printLBPorts(st *gateway.Status) {
	if len(st.Ports) == 0 {
		return
	}
	firewall := st.Firewall
	switch firewall {
	case "iptables":
		firewall = "iptables (ufw or none): Docktrine's DOCKTRINE-LB-INPUT chain, not listed by ufw status"
	case "firewalld":
		firewall = "firewalld: runtime ports in the default zone, not --permanent"
	case "unknown":
		firewall = "unknown (an nftables ruleset of your own): open the ports below in it yourself"
	case "":
		firewall = "not known yet"
	}
	fmt.Printf("\nPorts (firewall: %s; a cloud provider's firewall is yours to open):\n", firewall)
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "  PORT\tSTATE\tROUTES\tNOTE")
	for _, p := range st.Ports {
		note := p.Message
		if p.HeldBy != "" {
			note = "bound on " + p.HeldBy + "; " + note
		}
		port := p.Port
		if p.Private {
			port += " (private)"
		}
		fmt.Fprintf(w, "  %s\t%s\t%s\t%s\n", port, p.State, strings.Join(p.Routes, ", "), note)
	}
	w.Flush()
}

func acceptedText(v *database.LBConfigVersion) string {
	switch {
	case v.Accepted == nil:
		return "no answer"
	case *v.Accepted:
		return "accepted"
	default:
		return "refused"
	}
}

func printLBHistory(h []database.LBConfigVersion) {
	if len(h) == 0 {
		fmt.Println("No configs loaded yet.")
		return
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "VERSION\tWHEN\tCAUSE\tRESULT\tHASH\tERROR")
	for _, v := range h {
		msg := v.Error
		if len(msg) > 80 {
			msg = msg[:77] + "..."
		}
		fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\t%s\n", v.ID, v.CreatedAt.Local().Format("2006-01-02 15:04:05"),
			v.Cause, acceptedText(&v), shortHash(v.Hash), msg)
	}
	w.Flush()
}
