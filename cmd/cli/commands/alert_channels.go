package commands

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
)

type alertDeliveryView struct {
	Title       string     `json:"title"`
	Status      string     `json:"status"`
	Attempts    int        `json:"attempts"`
	LastError   string     `json:"last_error,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	NextAttempt time.Time  `json:"next_attempt"`
	FinishedAt  *time.Time `json:"finished_at,omitempty"`
}

type alertChannelView struct {
	ID           int64              `json:"id"`
	Name         string             `json:"name"`
	Type         string             `json:"type"`
	Settings     map[string]string  `json:"settings"`
	Kinds        []string           `json:"kinds"`
	MinSeverity  string             `json:"min_severity"`
	Enabled      bool               `json:"enabled"`
	SecretsSet   []string           `json:"secrets_set"`
	Failing      bool               `json:"failing"`
	LastDelivery *alertDeliveryView `json:"last_delivery,omitempty"`
	NewSecrets   map[string]string  `json:"new_secrets,omitempty"`
}

type alertChannelList struct {
	Channels []alertChannelView `json:"channels"`
	Kinds    []struct {
		Kind        string `json:"kind"`
		Description string `json:"description"`
	} `json:"kinds"`
}

// findChannel resolves a channel by name, or by ID if no name matches.
func findChannel(ref string) (*alertChannelView, error) {
	var list alertChannelList
	if err := apiJSON("GET", "/alerts/channels", nil, &list); err != nil {
		return nil, err
	}
	for i := range list.Channels {
		if list.Channels[i].Name == ref {
			return &list.Channels[i], nil
		}
	}
	for i := range list.Channels {
		if strconv.FormatInt(list.Channels[i].ID, 10) == ref {
			return &list.Channels[i], nil
		}
	}
	return nil, fmt.Errorf("no channel named %q (see `docktrine alerts channels`)", ref)
}

func (c *alertChannelView) path() string { return fmt.Sprintf("/alerts/channels/%d", c.ID) }

// state is a channel's last outcome in a few words.
func (c *alertChannelView) state() string {
	switch {
	case !c.Enabled:
		return "off"
	case c.Failing:
		return "failing"
	case c.LastDelivery == nil:
		return "nothing sent yet"
	}
	return c.LastDelivery.Status + " " + ago(c.LastDelivery.CreatedAt)
}

// parseSecrets reads name=value lines, for --secrets-stdin.
func parseSecrets(r io.Reader) (map[string]string, error) {
	out := map[string]string{}
	lines := bufio.NewScanner(io.LimitReader(r, 1<<16))
	for lines.Scan() {
		line := strings.TrimSpace(lines.Text())
		if line == "" {
			continue
		}
		name, value, ok := strings.Cut(line, "=")
		if !ok {
			// Not quoted: it may be the secret itself
			return nil, errors.New("--secrets-stdin takes lines like url=https://alerts.example.com/hook")
		}
		out[strings.TrimSpace(name)] = strings.TrimSpace(value)
	}
	return out, lines.Err()
}

func askSecret(prompt string) (string, error) {
	if !stdinIsTerminal() {
		return "", errors.New("there's no terminal to ask for the url on. Pipe it in with --secrets-stdin, as url=...")
	}
	v, err := readSecret(prompt)
	return strings.TrimSpace(v), err
}

func printNewSecrets(c alertChannelView) {
	if key := c.NewSecrets["signing_key"]; key != "" {
		fmt.Printf("Signing key, shown this once: %s\n", key)
		fmt.Println("The receiver checks each message's signature with it: see the Alerts guide.")
	}
}

func sendTest(c *alertChannelView) error {
	var d alertDeliveryView
	if err := apiJSON("POST", c.path()+"/test", nil, &d); err != nil {
		return err
	}
	if d.Status != "sent" {
		return fmt.Errorf("the test message didn't reach %s: %s", c.Name, d.LastError)
	}
	fmt.Printf("%s took the test message.\n", c.Name)
	return nil
}

func init() {
	var asJSON bool
	channels := &cobra.Command{
		Use:   "channels",
		Short: "Where alerts are sent: webhooks, Discord, Slack and ntfy",
		Long: `Where alerts are sent. Needs alerts.manage.

  docktrine alerts channels
  docktrine alerts channels add ops --format discord     # asks for the url
  docktrine alerts channels test ops
  docktrine alerts channels deliveries ops

The url is a secret: it's asked for, or piped in, and never shown again.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			var list alertChannelList
			if err := apiJSON("GET", "/alerts/channels", nil, &list); err != nil {
				return err
			}
			if asJSON {
				return printJSON(list.Channels)
			}
			if len(list.Channels) == 0 {
				fmt.Println("No channels: alerts only show in Docktrine. Add one with `docktrine alerts channels add`.")
				return nil
			}
			w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintln(w, "ID\tNAME\tFORMAT\tSERVER\tALERTS\tFROM\tLAST MESSAGE")
			for _, c := range list.Channels {
				kinds := "all"
				if len(c.Kinds) > 0 {
					kinds = strings.Join(c.Kinds, " ")
				}
				fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\t%s\t%s\n", c.ID, c.Name, c.Settings["format"], c.Settings["host"], kinds, c.MinSeverity, c.state())
			}
			return w.Flush()
		},
	}
	channels.Flags().BoolVar(&asJSON, "json", false, "Print the raw JSON")

	kinds := &cobra.Command{
		Use: "kinds", Short: "The kinds of alert a channel can choose from", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			var list alertChannelList
			if err := apiJSON("GET", "/alerts/channels", nil, &list); err != nil {
				return err
			}
			w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
			for _, k := range list.Kinds {
				fmt.Fprintf(w, "%s\t%s\n", k.Kind, k.Description)
			}
			return w.Flush()
		},
	}

	// Two for the severity: they have different defaults
	var format, severity, newSeverity, rename string
	var only []string
	var off, on, fromStdin, noTest, newURL, newToken, newKey, allKinds bool
	add := &cobra.Command{
		Use:   "add <name>",
		Short: "Add a channel and send it a test message",
		Long: `Add a channel and send it a test message. Asks for the url, which is
where the service told you to post (Discord and Slack: an incoming webhook;
ntfy: a topic's address), or takes it from standard input:

  echo "url=$URL" | docktrine alerts channels add ops --format slack --secrets-stdin

Lines can also be token=... (ntfy) and signing_key=... (json; one is made and
shown once when it's left out).`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			secrets := map[string]string{}
			var err error
			if fromStdin {
				secrets, err = parseSecrets(os.Stdin)
			} else if secrets["url"], err = askSecret("URL to post to (it won't show): "); err == nil && format == "ntfy" {
				secrets["token"], err = askSecret("Access token (Enter for none): ")
			}
			if err != nil {
				return err
			}
			var c alertChannelView
			if err := apiJSON("POST", "/alerts/channels", map[string]any{"name": args[0], "type": "webhook",
				"settings": map[string]string{"format": format}, "secrets": secrets,
				"kinds": append([]string{}, only...), "min_severity": severity, "enabled": !off}, &c); err != nil {
				return err
			}
			fmt.Printf("Added the channel %s, to %s.\n", c.Name, c.Settings["host"])
			printNewSecrets(c)
			// Its receiver can't know the new key yet
			if noTest || c.NewSecrets["signing_key"] != "" {
				fmt.Printf("Send it a test message with `docktrine alerts channels test %s`.\n", c.Name)
				return nil
			}
			return sendTest(&c)
		},
	}
	add.Flags().StringVar(&format, "format", "json", "What it posts: json (signed), discord, slack or ntfy")
	add.Flags().StringSliceVar(&only, "kind", nil, "Only this kind of alert (repeatable; `docktrine alerts channels kinds`)")
	add.Flags().StringVar(&severity, "min-severity", "info", "The least severe alerts it wants: info, warning or critical")
	add.Flags().BoolVar(&off, "off", false, "Add it turned off")
	add.Flags().BoolVar(&noTest, "no-test", false, "Don't send a test message")
	add.Flags().BoolVar(&fromStdin, "secrets-stdin", false, "Read url=... (and token=..., signing_key=...) from standard input")

	set := &cobra.Command{
		Use:   "set <name>",
		Short: "Change a channel",
		Long: `Change a channel; what isn't named stays as it is.

  docktrine alerts channels set ops --min-severity critical
  docktrine alerts channels set ops --kind replica-down --kind cert-expiry
  docktrine alerts channels set ops --off       # drops what it hasn't been sent
  docktrine alerts channels set ops --url       # asks for the new one`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := findChannel(args[0])
			if err != nil {
				return err
			}
			body, secrets := map[string]any{}, map[string]string{}
			if fromStdin {
				if secrets, err = parseSecrets(os.Stdin); err != nil {
					return err
				}
			}
			if newURL {
				if secrets["url"], err = askSecret("New URL (it won't show): "); err != nil {
					return err
				}
			}
			if newToken {
				if secrets["token"], err = askSecret("New access token (Enter for none): "); err != nil {
					return err
				}
			}
			if newKey {
				secrets["signing_key"] = ""
			}
			if len(secrets) > 0 {
				body["secrets"] = secrets
			}
			if rename != "" {
				body["name"] = rename
			}
			if cmd.Flags().Changed("min-severity") {
				body["min_severity"] = newSeverity
			}
			if len(only) > 0 {
				body["kinds"] = only
			} else if allKinds {
				body["kinds"] = []string{}
			}
			if on || off {
				body["enabled"] = on
			}
			if len(body) == 0 {
				return errors.New("nothing to change: see `docktrine alerts channels set --help`")
			}
			var saved alertChannelView
			if err := apiJSON("PATCH", c.path(), body, &saved); err != nil {
				return err
			}
			fmt.Printf("Changed the channel %s.\n", saved.Name)
			printNewSecrets(saved)
			return nil
		},
	}
	set.Flags().StringVar(&rename, "name", "", "A new name")
	set.Flags().StringSliceVar(&only, "kind", nil, "Only this kind of alert (repeatable)")
	set.Flags().BoolVar(&allKinds, "all-kinds", false, "Every kind of alert")
	set.Flags().StringVar(&newSeverity, "min-severity", "", "The least severe alerts it wants: info, warning or critical")
	set.Flags().BoolVar(&on, "on", false, "Turn it on")
	set.Flags().BoolVar(&off, "off", false, "Turn it off")
	set.Flags().BoolVar(&newURL, "url", false, "Ask for a new url")
	set.Flags().BoolVar(&newToken, "token", false, "Ask for a new access token (ntfy)")
	set.Flags().BoolVar(&newKey, "new-signing-key", false, "Make a new signing key, shown once (json)")
	set.Flags().BoolVar(&fromStdin, "secrets-stdin", false, "Read url=..., token=... or signing_key=... from standard input")
	set.MarkFlagsMutuallyExclusive("on", "off")
	set.MarkFlagsMutuallyExclusive("kind", "all-kinds")
	for _, f := range []string{"url", "token", "new-signing-key"} {
		set.MarkFlagsMutuallyExclusive("secrets-stdin", f)
	}

	var yes bool
	rm := &cobra.Command{
		Use: "rm <name>", Short: "Remove a channel and what it hasn't been sent", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := findChannel(args[0])
			if err != nil {
				return err
			}
			if !yes && !confirm("Remove the channel "+c.Name+"?") {
				return errors.New("cancelled")
			}
			if err := apiJSON("DELETE", c.path(), nil, nil); err != nil {
				return err
			}
			fmt.Printf("Removed the channel %s.\n", c.Name)
			return nil
		},
	}
	rm.Flags().BoolVarP(&yes, "yes", "y", false, "Don't ask")

	test := &cobra.Command{
		Use: "test <name>", Short: "Send a channel a test message, and say whether it got through", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := findChannel(args[0])
			if err != nil {
				return err
			}
			return sendTest(c)
		},
	}

	var limit int
	var deliveriesJSON bool
	deliveries := &cobra.Command{
		Use: "deliveries <name>", Short: "A channel's recent messages, and why any failed", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := findChannel(args[0])
			if err != nil {
				return err
			}
			if deliveriesJSON {
				// As the API has them, with their IDs
				var raw []map[string]any
				if err := apiJSON("GET", fmt.Sprintf("%s/deliveries?limit=%d", c.path(), limit), nil, &raw); err != nil {
					return err
				}
				return printJSON(raw)
			}
			var list []alertDeliveryView
			if err := apiJSON("GET", fmt.Sprintf("%s/deliveries?limit=%d", c.path(), limit), nil, &list); err != nil {
				return err
			}
			if len(list) == 0 {
				fmt.Println("Nothing sent yet.")
				return nil
			}
			w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintln(w, "WHEN\tSTATUS\tATTEMPTS\tMESSAGE\tLAST ERROR")
			for _, d := range list {
				problem := d.LastError
				if d.Status == "pending" && problem != "" {
					problem += "; next attempt " + d.NextAttempt.Local().Format("15:04")
				}
				fmt.Fprintf(w, "%s\t%s\t%d\t%s\t%s\n", d.CreatedAt.Local().Format("2006-01-02 15:04"), d.Status, d.Attempts, d.Title, problem)
			}
			return w.Flush()
		},
	}
	deliveries.Flags().IntVar(&limit, "limit", 20, "How many, 100 at most")
	deliveries.Flags().BoolVar(&deliveriesJSON, "json", false, "Print the raw JSON")

	channels.AddCommand(add, set, rm, test, deliveries, kinds)
	alertsCmd.AddCommand(channels)
}
