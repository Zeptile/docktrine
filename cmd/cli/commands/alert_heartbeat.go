package commands

import (
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/spf13/cobra"
)

type heartbeatView struct {
	On           bool       `json:"on"`
	Host         string     `json:"host,omitempty"`
	EveryMinutes int        `json:"every_minutes,omitempty"`
	LastAttempt  *time.Time `json:"last_attempt,omitempty"`
	LastSuccess  *time.Time `json:"last_success,omitempty"`
	NextPing     *time.Time `json:"next_ping,omitempty"`
	Failures     int        `json:"failures,omitempty"`
	Failing      bool       `json:"failing"`
	LastError    string     `json:"last_error,omitempty"`
}

// outcome is how the ping that was just made went.
func (h *heartbeatView) outcome() error {
	if h.LastError != "" {
		return fmt.Errorf("the ping didn't reach %s: %s. It's tried again every minute", h.Host, h.LastError)
	}
	fmt.Printf("%s took the ping.\n", h.Host)
	return nil
}

func init() {
	var asJSON bool
	heartbeat := &cobra.Command{
		Use:   "heartbeat",
		Short: "Ping a monitor elsewhere, so it notices when this server is gone",
		Long: `Docktrine can't send an alert when its own server is down. With a heartbeat it
GETs a URL every few minutes instead, and a monitor outside, such as
Healthchecks or Uptime Kuma, tells you when the pings stop. Needs alerts.manage.

  docktrine alerts heartbeat                 # how the pings go
  docktrine alerts heartbeat set             # asks for the url
  docktrine alerts heartbeat set --every 10
  docktrine alerts heartbeat ping
  docktrine alerts heartbeat off`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			var h heartbeatView
			if err := apiJSON("GET", "/alerts/heartbeat", nil, &h); err != nil {
				return err
			}
			if asJSON {
				return printJSON(h)
			}
			if !h.On {
				fmt.Println("Off: nothing outside notices when this server is gone. Turn it on with `docktrine alerts heartbeat set`.")
				return nil
			}
			fmt.Printf("Pings %s every %s.\n", h.Host, minutes(h.EveryMinutes))
			if h.LastSuccess != nil {
				fmt.Println("Last got through: " + ago(*h.LastSuccess))
			} else {
				fmt.Println("Hasn't got through yet.")
			}
			if h.LastError != "" {
				fmt.Printf("Failed %d in a row, the last with: %s\n", h.Failures, h.LastError)
			}
			return nil
		},
	}
	heartbeat.Flags().BoolVar(&asJSON, "json", false, "Print the raw JSON")

	var every int
	var newURL, fromStdin bool
	set := &cobra.Command{
		Use:   "set",
		Short: "Turn the heartbeat on or change it, and ping at once",
		Long: `Turn the heartbeat on or change it, and ping at once. Asks for the url, which is
a secret, or takes it from standard input:

  echo "url=$URL" | docktrine alerts heartbeat set --secrets-stdin

Once it's on, --every alone changes the schedule and keeps the url.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			body := map[string]any{}
			if cmd.Flags().Changed("every") {
				body["every_minutes"] = every
			}
			var h heartbeatView
			if err := apiJSON("GET", "/alerts/heartbeat", nil, &h); err != nil {
				return err
			}
			switch {
			case fromStdin:
				secrets, err := parseSecrets(os.Stdin)
				if err != nil {
					return err
				}
				if secrets["url"] == "" {
					return errors.New("standard input has no line url=...")
				}
				body["url"] = secrets["url"]
			case newURL || !h.On || len(body) == 0:
				url, err := askSecret("URL to ping (it won't show): ")
				if err != nil {
					return err
				}
				body["url"] = url
			}
			// Not into h: what the answer leaves out would stay
			var saved heartbeatView
			if err := apiJSON("PUT", "/alerts/heartbeat", body, &saved); err != nil {
				return err
			}
			fmt.Printf("Pinging %s every %s.\n", saved.Host, minutes(saved.EveryMinutes))
			return saved.outcome()
		},
	}
	set.Flags().IntVar(&every, "every", 5, "Minutes between pings, 1 to 1440")
	set.Flags().BoolVar(&newURL, "url", false, "Ask for a new url")
	set.Flags().BoolVar(&fromStdin, "secrets-stdin", false, "Read url=... from standard input")
	set.MarkFlagsMutuallyExclusive("url", "secrets-stdin")

	ping := &cobra.Command{
		Use: "ping", Short: "Ping now, and say whether it got through", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			var h heartbeatView
			if err := apiJSON("POST", "/alerts/heartbeat/ping", nil, &h); err != nil {
				return err
			}
			return h.outcome()
		},
	}
	var yes bool
	off := &cobra.Command{
		Use: "off", Short: "Stop the pings and forget the url", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if !yes && !confirm("Stop the pings? The monitor will report this server as down, unless it's paused there.") {
				return errors.New("cancelled")
			}
			if err := apiJSON("DELETE", "/alerts/heartbeat", nil, nil); err != nil {
				return err
			}
			fmt.Println("The heartbeat is off.")
			return nil
		},
	}
	off.Flags().BoolVarP(&yes, "yes", "y", false, "Don't ask")

	heartbeat.AddCommand(set, ping, off)
	alertsCmd.AddCommand(heartbeat)
}

func minutes(n int) string {
	if n == 1 {
		return "minute"
	}
	return fmt.Sprintf("%d minutes", n)
}
