package commands

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
)

type apiKeyInfo struct {
	ID         int64      `json:"id"`
	Name       string     `json:"name"`
	Prefix     string     `json:"prefix"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
	Owner      string     `json:"owner"`
	Current    bool       `json:"current"`
	// nil: it doesn't expire
	ExpiresAt        *time.Time `json:"expires_at"`
	Expired          bool       `json:"expired"`
	ExpiresSoon      bool       `json:"expires_soon"`
	AllowedAddresses []string   `json:"allowed_addresses"`
	// Nil from a server without approvals
	Unattended *bool `json:"unattended"`
}

// keyDays reads how long a key lasts: "30", "30d" or "never" (0).
func keyDays(s string) (int, error) {
	if s == "never" {
		return 0, nil
	}
	days, err := strconv.Atoi(strings.TrimSuffix(s, "d"))
	if err != nil || days < 1 {
		return 0, fmt.Errorf("%q: give a number of days, or never", s)
	}
	return days, nil
}

func (k *apiKeyInfo) expiry() string {
	switch {
	case k.ExpiresAt == nil:
		return "never"
	case k.Expired:
		return "expired " + k.ExpiresAt.Local().Format("2006-01-02")
	case k.ExpiresSoon:
		return k.ExpiresAt.Local().Format("2006-01-02") + " (soon)"
	}
	return k.ExpiresAt.Local().Format("2006-01-02")
}

func (k *apiKeyInfo) addresses() string {
	if len(k.AllowedAddresses) == 0 {
		return "any"
	}
	return strings.Join(k.AllowedAddresses, ", ")
}

// approval says what a key's sensitive actions take.
func (k *apiKeyInfo) approval() string {
	switch {
	case k.Unattended == nil:
		return "-"
	case *k.Unattended:
		return "unattended"
	}
	return "asks"
}

// limitsText says until when and from where a key works.
func (k *apiKeyInfo) limitsText() string {
	text := "it doesn't expire"
	if k.ExpiresAt != nil {
		text = "it works until " + k.ExpiresAt.Local().Format("2006-01-02")
	}
	if len(k.AllowedAddresses) == 0 {
		return text + ", from any address"
	}
	return text + ", from " + k.addresses() + " only"
}

func listKeys() ([]apiKeyInfo, error) {
	var keys []apiKeyInfo
	err := apiJSON("GET", "/keys", nil, &keys)
	return keys, err
}

// findKey resolves a key by name, or by ID if no name matches.
func findKey(ref string) (*apiKeyInfo, error) {
	keys, err := listKeys()
	if err != nil {
		return nil, err
	}
	for i := range keys {
		if keys[i].Name == ref {
			return &keys[i], nil
		}
	}
	if id, err := strconv.ParseInt(ref, 10, 64); err == nil {
		for i := range keys {
			if keys[i].ID == id {
				return &keys[i], nil
			}
		}
	}
	return nil, fmt.Errorf("no API key named %q (see `docktrine keys list`)", ref)
}

// defaultKeyDays is how long the server's new keys last; 0: they don't
// expire.
func defaultKeyDays() (int, error) {
	var s struct {
		ExpiryDays int `json:"expiry_days"`
	}
	err := apiJSON("GET", "/keys/settings", nil, &s)
	return s.ExpiryDays, err
}

// warnOwnerless says so when keys have no owner though there's someone to
// give them to. On stderr: the list may go to a script.
func warnOwnerless(n int) {
	if n == 0 {
		return
	}
	var status struct {
		HasUsers bool `json:"has_users"`
	}
	if err := apiJSON("GET", "/auth/status", nil, &status); err != nil || !status.HasUsers {
		return
	}
	has := "1 key has"
	if n > 1 {
		has = fmt.Sprintf("%d keys have", n)
	}
	fmt.Fprintf(os.Stderr, "\nWarning: %s no owner and can do everything. Give each to someone: docktrine keys assign <name> <username>\n", has)
}

func init() {
	keysCmd := &cobra.Command{
		Use:   "keys",
		Short: "Manage API keys",
		Long: `Each person or system (laptop, CI) should have its own key: deploy
history shows the key's name, and a key can be revoked on its own.
A key acts with the access of the user who created it (their roles,
everywhere or on some servers, apps or environments). Users with the
keys.manage permission see and manage everyone's keys.

Keys made before there were users have no owner: they can do everything.
They keep working, but give each to someone (docktrine keys assign).

A new key lasts 90 days unless you say otherwise or that default was
changed (docktrine keys expiry), and can be limited to some addresses. An
expired key, or one used from elsewhere, is refused by the API, MCP and the
registry.

Sensitive actions, such as deploys with host access and new keys, wait until
the key's owner approves them in the browser. An unattended key, for CI,
doesn't wait: docktrine keys create ci --unattended.`,
	}

	listKeysCmd := &cobra.Command{
		Use:   "list",
		Short: "List API keys",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			keys, err := listKeys()
			if err != nil {
				return err
			}
			w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintln(w, "ID\tNAME\tOWNER\tKEY\tCREATED\tLAST USED\tEXPIRES\tAPPROVAL\tFROM")
			ownerless := 0
			for _, k := range keys {
				name := k.Name
				if k.Current {
					name += " (this key)"
				}
				lastUsed := "never"
				if k.LastUsedAt != nil {
					lastUsed = ago(*k.LastUsedAt)
				}
				owner := k.Owner
				if owner == "" {
					owner = "(none: can do everything)"
					ownerless++
				}
				fmt.Fprintf(w, "%d\t%s\t%s\t%s…\t%s\t%s\t%s\t%s\t%s\n", k.ID, name, owner, k.Prefix, ago(k.CreatedAt), lastUsed,
					k.expiry(), k.approval(), k.addresses())
			}
			if err := w.Flush(); err != nil {
				return err
			}
			warnOwnerless(ownerless)
			return nil
		},
	}

	var createExpires string
	var createAllow []string
	var createUnattended bool
	createKeyCmd := &cobra.Command{
		Use:   "create <name>",
		Short: "Create an API key for a person or system, e.g. alex-laptop or ci",
		Example: `  docktrine keys create alex-laptop
  docktrine keys create ci --expires 30 --allow 203.0.113.0/24 --unattended`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			body := map[string]any{"name": args[0]}
			if createExpires != "" {
				days, err := keyDays(createExpires)
				if err != nil {
					return err
				}
				body["expires_in_days"] = days
			}
			if len(createAllow) > 0 {
				body["allowed_addresses"] = createAllow
			}
			if createUnattended {
				body["unattended"] = true
			}
			var key struct {
				apiKeyInfo
				Key string `json:"key"`
			}
			if err := apiJSON("POST", "/keys", body, &key); err != nil {
				return err
			}
			// The key alone on stdout, so it can be captured by a script
			fmt.Fprintf(os.Stderr, "Created API key %q; %s. Store it now, it won't be shown again:\n", key.Name, key.limitsText())
			fmt.Println(key.Key)
			return nil
		},
	}

	createKeyCmd.Flags().StringVar(&createExpires, "expires", "", "Days it lasts, or never (default: what docktrine keys expiry says)")
	createKeyCmd.Flags().StringSliceVar(&createAllow, "allow", nil, "Only work from this IP address or network, e.g. 203.0.113.0/24 (repeatable)")

	createKeyCmd.Flags().BoolVar(&createUnattended, "unattended", false, "Sensitive actions don't wait for your approval: for CI")

	// change patches a key and says what holds now
	change := func(ref string, body map[string]any) error {
		k, err := findKey(ref)
		if err != nil {
			return err
		}
		var updated apiKeyInfo
		if err := apiJSON("PATCH", fmt.Sprintf("/keys/%d", k.ID), body, &updated); err != nil {
			return err
		}
		fmt.Printf("%s: %s.\n", updated.Name, updated.limitsText())
		return nil
	}

	assignKeyCmd := &cobra.Command{
		Use:   "assign <name|id> <username>",
		Short: "Give an API key without an owner to a user (keys.manage)",
		Long: `Gives a key that has no owner, made before there were users, to someone.
From then on it can do what they can, instead of everything, and it stops
working when they're suspended or removed. What uses the key needs no
change. This can't be undone, and a key that has an owner can't be given to
someone else: make them a new one.`,
		Example: "  docktrine keys assign ci alex",
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			k, err := findKey(args[0])
			if err != nil {
				return err
			}
			if k.Owner != "" {
				return fmt.Errorf("%q already has an owner, %s: make a new key for someone else", k.Name, k.Owner)
			}
			yes, _ := cmd.Flags().GetBool("yes")
			if !yes && !confirm(fmt.Sprintf("Give API key %q (%s…) to %s? It will only do what they can, and this can't be undone.", k.Name, k.Prefix, args[1])) {
				return fmt.Errorf("cancelled")
			}
			var updated apiKeyInfo
			if err := apiJSON("PATCH", fmt.Sprintf("/keys/%d", k.ID), map[string]string{"owner": args[1]}, &updated); err != nil {
				return err
			}
			fmt.Printf("%s belongs to %s now, and can do what they can.\n", updated.Name, updated.Owner)
			return nil
		},
	}
	assignKeyCmd.Flags().BoolP("yes", "y", false, "Don't ask for confirmation")

	var renewExpires string
	renewKeyCmd := &cobra.Command{
		Use:   "renew <name|id>",
		Short: "Make an API key last longer, from now; an expired one works again",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var days int
			var err error
			if renewExpires != "" {
				days, err = keyDays(renewExpires)
			} else {
				days, err = defaultKeyDays()
			}
			if err != nil {
				return err
			}
			return change(args[0], map[string]any{"expires_in_days": days})
		},
	}
	renewKeyCmd.Flags().StringVar(&renewExpires, "expires", "", "Days it lasts from now, or never (default: the server's)")

	allowKeyCmd := &cobra.Command{
		Use:   "allow <name|id> <address>...|any",
		Short: "Choose the IP addresses and networks an API key works from",
		Long: `Replaces the addresses an API key works from; "any" lifts the limit. The
address is the one the audit log shows for the key's requests.`,
		Example: `  docktrine keys allow ci 203.0.113.0/24 2001:db8::7
  docktrine keys allow ci any`,
		Args: cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			addresses := args[1:]
			if len(addresses) == 1 && addresses[0] == "any" {
				addresses = []string{}
			}
			return change(args[0], map[string]any{"allowed_addresses": addresses})
		},
	}

	var attended bool
	unattendedKeyCmd := &cobra.Command{
		Use:   "unattended <name|id>",
		Short: "Let an API key do sensitive actions without its owner's approval, for CI",
		Long: `Sensitive actions made with a key, such as a deploy with host access, wait
until its owner approves them in the browser. Nobody is there to approve what
CI does: an unattended key doesn't wait. --off makes it wait again.`,
		Example: `  docktrine keys unattended ci
  docktrine keys unattended laptop --off`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			k, err := findKey(args[0])
			if err != nil {
				return err
			}
			var updated apiKeyInfo
			if err := apiJSON("PATCH", fmt.Sprintf("/keys/%d", k.ID), map[string]bool{"unattended": !attended}, &updated); err != nil {
				return err
			}
			if attended {
				fmt.Printf("%s: its sensitive actions wait for its owner's approval.\n", updated.Name)
			} else {
				fmt.Printf("%s: its sensitive actions don't wait for approval.\n", updated.Name)
			}
			return nil
		},
	}
	unattendedKeyCmd.Flags().BoolVar(&attended, "off", false, "Wait for approval again")

	expiryKeyCmd := &cobra.Command{
		Use:   "expiry [days|never]",
		Short: "Show or set how long new API keys last by default (keys.manage to set)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			days, err := 0, error(nil)
			if len(args) == 0 {
				days, err = defaultKeyDays()
			} else if days, err = keyDays(args[0]); err == nil {
				err = apiJSON("PATCH", "/keys/settings", map[string]int{"expiry_days": days}, nil)
			}
			if err != nil {
				return err
			}
			if days == 0 {
				fmt.Println("New API keys don't expire, unless made with --expires.")
			} else {
				fmt.Printf("New API keys last %d days, unless made with --expires.\n", days)
			}
			return nil
		},
	}

	renameKeyCmd := &cobra.Command{
		Use:   "rename <name|id> <new-name>",
		Short: "Rename an API key",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			k, err := findKey(args[0])
			if err != nil {
				return err
			}
			if err := apiJSON("PATCH", fmt.Sprintf("/keys/%d", k.ID), map[string]string{"name": args[1]}, nil); err != nil {
				return err
			}
			fmt.Printf("Renamed %q to %q\n", k.Name, args[1])
			return nil
		},
	}

	revokeKeyCmd := &cobra.Command{
		Use:   "revoke <name|id>",
		Short: "Revoke an API key; requests using it fail from now on",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			k, err := findKey(args[0])
			if err != nil {
				return err
			}
			yes, _ := cmd.Flags().GetBool("yes")
			prompt := fmt.Sprintf("Revoke API key %q (%s…)?", k.Name, k.Prefix)
			if k.Current {
				prompt = fmt.Sprintf("%q is the key this CLI is using; you'll need another key afterwards. Revoke it?", k.Name)
			}
			if !yes && !confirm(prompt) {
				return fmt.Errorf("cancelled")
			}
			if err := apiJSON("DELETE", fmt.Sprintf("/keys/%d", k.ID), nil, nil); err != nil {
				return err
			}
			fmt.Printf("Revoked %q\n", k.Name)
			return nil
		},
	}
	revokeKeyCmd.Flags().BoolP("yes", "y", false, "Don't ask for confirmation")

	keysCmd.AddCommand(listKeysCmd, createKeyCmd, assignKeyCmd, renewKeyCmd, allowKeyCmd, unattendedKeyCmd, expiryKeyCmd, renameKeyCmd, revokeKeyCmd)
	rootCmd.AddCommand(keysCmd)
}
