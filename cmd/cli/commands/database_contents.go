package commands

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/Zeptile/docktrine/internal/managed"
	"github.com/spf13/cobra"
)

type databaseContents struct {
	managed.Contents
	Extensions []managed.Extension `json:"extensions"`
}

func databaseContentsCommands() []*cobra.Command {
	contents := &cobra.Command{
		Use:   "contents <name>",
		Short: "List the PostgreSQL databases in a server, and its users",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var raw json.RawMessage
			if err := apiJSON("GET", databasePath(args[0])+"/contents", nil, &raw); err != nil {
				return err
			}
			if asJSON, _ := cmd.Flags().GetBool("json"); asJSON {
				return printJSON(raw)
			}
			var c databaseContents
			if err := json.Unmarshal(raw, &c); err != nil {
				return err
			}
			return printContents(os.Stdout, &c)
		},
	}
	contents.Flags().Bool("json", false, "Print the raw JSON")
	return []*cobra.Command{contents, innerDatabaseCommand(), extensionCommand(), databaseUserCommand()}
}

func innerPath(name, inner string) string {
	return databasePath(name) + "/databases/" + url.PathEscape(inner)
}

func innerDatabaseCommand() *cobra.Command {
	group := &cobra.Command{Use: "database", Short: "Add or delete a PostgreSQL database in a server"}
	add := &cobra.Command{
		Use:   "add <name> <database>",
		Short: "Add an empty database",
		Long: `Linked apps get theirs from "docktrine db link". This is for anything else, or
for one to fill before linking an app to it with --database.`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := apiJSON("POST", databasePath(args[0])+"/databases", map[string]string{"name": args[1]}, nil); err != nil {
				return err
			}
			fmt.Printf("Added %s to %s. Give someone a user for it with: docktrine db user add %s <user> --database %s\n", args[1], args[0], args[0], args[1])
			return nil
		},
	}
	drop := &cobra.Command{
		Use:   "drop <name> <database>",
		Short: "Delete a database with all its data, for good",
		Long: `Shows what goes, then asks. The users that were for it alone go too. It's
refused while an app is linked to it: unlink that first.`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			var plan managed.DropPlan
			if err := apiJSON("DELETE", innerPath(args[0], args[1])+"?dry_run=true", nil, &plan); err != nil {
				return err
			}
			fmt.Printf("Deletes: the database %s, %s\n", args[1], humanBytes(plan.SizeBytes))
			if plan.App != "" {
				fmt.Printf("It is the data that %s left\n", plan.App)
			}
			if len(plan.Users) > 0 {
				fmt.Printf("Its users go too: %s\n", strings.Join(plan.Users, ", "))
			}
			if dryRun, _ := cmd.Flags().GetBool("dry-run"); dryRun {
				fmt.Println("Dry run: nothing changed.")
				return nil
			}
			if yes, _ := cmd.Flags().GetBool("yes"); !yes && !confirm(fmt.Sprintf("Delete %s in %s AND ALL ITS DATA, for good?", args[1], args[0])) {
				return errors.New("aborted")
			}
			return changeDatabase(cmd, "DELETE", innerPath(args[0], args[1]), nil, args[1]+" and its data are gone.")
		},
	}
	drop.Flags().Bool("dry-run", false, "Only show what would go")
	drop.Flags().BoolP("yes", "y", false, "Don't ask for confirmation")
	drop.Flags().Bool("detach", false, "Don't wait until it's done")
	group.AddCommand(add, drop)
	return group
}

func extensionCommand() *cobra.Command {
	group := &cobra.Command{
		Use:   "extension",
		Short: "Turn PostgreSQL extensions on or off",
		Long:  `"docktrine db contents <name>" lists those on offer. Any other can be turned on in the console.`,
	}
	change := func(use, short, field, done string) *cobra.Command {
		return &cobra.Command{
			Use: use + " <name> <database> <extension>...", Short: short, Args: cobra.MinimumNArgs(3),
			RunE: func(cmd *cobra.Command, args []string) error {
				if err := apiJSON("PATCH", innerPath(args[0], args[1]), map[string]any{field: args[2:]}, nil); err != nil {
					return err
				}
				fmt.Printf("%s %s in %s.\n", strings.Join(args[2:], ", "), done, args[1])
				return nil
			},
		}
	}
	group.AddCommand(change("add", "Turn extensions on in a database", "add", "on"),
		change("remove", "Turn extensions off; refused while something uses one", "remove", "off"))
	return group
}

func databaseUserCommand() *cobra.Command {
	group := &cobra.Command{
		Use:   "user",
		Short: "Add, change or remove a database's users",
		Long: `Users are for people, or for something that isn't an app here: linked apps
have their own. People connect from their own devices on the private network,
or through "docktrine connect <name>".`,
	}
	path := func(args []string) string { return databasePath(args[0]) + "/users/" + url.PathEscape(args[1]) }

	add := &cobra.Command{
		Use:   "add <name> <user>",
		Short: "Add a user, and show its password this once",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			req := managed.UserRequest{Name: args[1], Rights: managed.RightsRead}
			req.Database, _ = cmd.Flags().GetString("database")
			req.Limit, _ = cmd.Flags().GetInt("limit")
			if write, _ := cmd.Flags().GetBool("write"); write {
				req.Rights = managed.RightsWrite
			}
			if req.Database == "" {
				var err error
				if req.Database, err = onlyDatabase(args[0]); err != nil {
					return err
				}
			}
			var made managed.NewPassword
			if err := apiJSON("POST", databasePath(args[0])+"/users", req, &made); err != nil {
				return err
			}
			printPassword(os.Stdout, args[0], &made)
			return nil
		},
	}
	add.Flags().String("database", "", "The PostgreSQL database it's for (default: the only one there is)")
	add.Flags().Bool("write", false, "Let it change rows too, not only read. Never tables")
	add.Flags().Int("limit", 5, "Connections it can have at once, 0 for no limit")

	password := &cobra.Command{
		Use:   "password <name> <user>",
		Short: "Give a user a new password, and show it this once",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			var made managed.NewPassword
			if err := apiJSON("POST", path(args)+"/password", nil, &made); err != nil {
				return err
			}
			printPassword(os.Stdout, args[0], &made)
			return nil
		},
	}

	limit := &cobra.Command{
		Use:   "limit <name> <user> <connections>",
		Short: "Limit a user's connections; 0 for no limit",
		Long:  `A linked app's user is called as its database.`,
		Args:  cobra.ExactArgs(3),
		RunE: func(cmd *cobra.Command, args []string) error {
			n, err := strconv.Atoi(args[2])
			if err != nil || n < 0 {
				return fmt.Errorf("%q isn't a number of connections", args[2])
			}
			if err := apiJSON("PATCH", path(args), map[string]int{"limit": n}, nil); err != nil {
				return err
			}
			if n == 0 {
				fmt.Printf("%s has no limit of its own.\n", args[1])
			} else {
				fmt.Printf("%s can have %d connections at once.\n", args[1], n)
			}
			return nil
		},
	}

	remove := &cobra.Command{
		Use:   "remove <name> <user>",
		Short: "Remove a user, and cut its connections",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if yes, _ := cmd.Flags().GetBool("yes"); !yes && !confirm(fmt.Sprintf("Remove the user %s from %s? The data stays.", args[1], args[0])) {
				return errors.New("aborted")
			}
			if err := apiJSON("DELETE", path(args), nil, nil); err != nil {
				return err
			}
			fmt.Printf("%s is removed.\n", args[1])
			return nil
		},
	}
	remove.Flags().BoolP("yes", "y", false, "Don't ask for confirmation")
	group.AddCommand(add, password, limit, remove)
	return group
}

// onlyDatabase is the one in a server that has a single one.
func onlyDatabase(name string) (string, error) {
	var c databaseContents
	if err := apiJSON("GET", databasePath(name)+"/contents", nil, &c); err != nil {
		return "", err
	}
	names := []string{}
	for _, d := range c.Databases {
		if d.Ours {
			names = append(names, d.Name)
		}
	}
	switch len(names) {
	case 0:
		return "", fmt.Errorf("%s has no database yet: link an app, or add one with docktrine db database add", name)
	case 1:
		return names[0], nil
	}
	return "", fmt.Errorf("say which with --database: %s", strings.Join(names, ", "))
}

func printPassword(w io.Writer, name string, p *managed.NewPassword) {
	fmt.Fprintf(w, "User:      %s\nDatabase:  %s\nPassword:  %s\n", p.User, p.Database, p.Password)
	if p.URL != "" {
		fmt.Fprintf(w, "Connect:   %s\n", p.URL)
	}
	fmt.Fprintln(w, "The password isn't shown again.")
	if p.URL == "" {
		fmt.Fprintf(w, "%s has no address yet: turn the private network on (docktrine network enable), then docktrine db restart %s.\n", name, name)
		return
	}
	fmt.Fprintf(w, "The address works on the private network: on a device that is on it, or through docktrine connect %s.\n", name)
}

func printContents(w io.Writer, c *databaseContents) error {
	t := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(t, "DATABASE\tAPP\tSIZE\tEXTENSIONS")
	for _, d := range c.Databases {
		app := d.App
		switch {
		case !d.Ours:
			app = "made by hand"
		case app != "" && !d.Linked:
			app += " (unlinked)"
		case app == "":
			app = "-"
		}
		on := strings.Join(d.Extensions, ", ")
		if on == "" {
			on = "-"
		}
		fmt.Fprintf(t, "%s\t%s\t%s\t%s\n", d.Name, app, humanBytes(d.SizeBytes), on)
	}
	fmt.Fprintln(t)
	fmt.Fprintln(t, "USER\tFOR\tMAY\tCONNECTED\tPASSWORD")
	for _, u := range c.Users {
		who, may := "a person", "read "+u.Database
		switch {
		case u.Kind == managed.UserApp:
			who, may = u.App, "own "+u.Database
			if who == "" {
				who = "an app"
			}
		case u.Kind == managed.UserOther:
			who, may = "made by hand", "?"
		case u.Rights == managed.RightsWrite:
			may = "read and write " + u.Database
		}
		connected := strconv.Itoa(u.Connections)
		if u.Limit > 0 {
			connected += fmt.Sprintf(" of %d", u.Limit)
		}
		password := "-"
		if u.PasswordAt != nil {
			password = ago(*u.PasswordAt)
		} else if u.Kind == managed.UserPerson {
			password = "none yet"
		}
		fmt.Fprintf(t, "%s\t%s\t%s\t%s\t%s\n", u.Name, who, may, connected, password)
	}
	if err := t.Flush(); err != nil {
		return err
	}
	names := []string{}
	for _, x := range c.Extensions {
		if !x.Missing {
			names = append(names, x.Name)
		}
	}
	fmt.Fprintf(w, "\nExtensions on offer: %s\n", strings.Join(names, ", "))
	return nil
}

func databaseSettingsCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "settings <name> [setting=value]...",
		Short: "Show or change a database's memory, CPUs and PostgreSQL settings",
		Long: `Without anything to change, shows the settings that differ from the preset for
its memory; --all lists every one that can be changed.

  docktrine db settings shop-db work_mem=16MB max_connections=200
  docktrine db settings shop-db --reset work_mem
  docktrine db settings shop-db --memory 4GB --cpus 2

PostgreSQL checks each value first, and it says which need a restart: then it
asks. Those are tried on an empty server, and if PostgreSQL doesn't start with
them after all, the old ones come back.`,
		Args: cobra.MinimumNArgs(1),
		RunE: databaseSettings,
	}
	cmd.Flags().StringSlice("reset", nil, "Put a setting back to the preset")
	cmd.Flags().String("memory", "", "Its memory limit, like 512MB or 2GB")
	cmd.Flags().Float64("cpus", 0, "Its CPU limit, like 1.5, or 0 for none")
	cmd.Flags().Bool("all", false, "List every setting that can be changed")
	cmd.Flags().Bool("json", false, "Print the raw JSON")
	cmd.Flags().Bool("dry-run", false, "Only check the new values")
	cmd.Flags().BoolP("yes", "y", false, "Don't ask before a restart")
	cmd.Flags().Bool("detach", false, "Don't wait until it's done")
	return cmd
}

func databaseSettings(cmd *cobra.Command, args []string) error {
	name, path := args[0], databasePath(args[0])+"/settings"
	req := managed.ConfigureRequest{Settings: map[string]*string{}}
	for _, a := range args[1:] {
		setting, value, ok := strings.Cut(a, "=")
		if !ok || setting == "" {
			return fmt.Errorf("%q: give a setting as name=value", a)
		}
		req.Settings[setting] = &value
	}
	reset, _ := cmd.Flags().GetStringSlice("reset")
	for _, setting := range reset {
		if req.Settings[setting] != nil {
			return fmt.Errorf("%s can't be set and reset at once", setting)
		}
		req.Settings[setting] = nil
	}
	if memory, _ := cmd.Flags().GetString("memory"); memory != "" {
		var err error
		if req.MemoryMB, err = parseMemory(memory); err != nil {
			return err
		}
	}
	if cmd.Flags().Changed("cpus") {
		cpus, _ := cmd.Flags().GetFloat64("cpus")
		req.CPUs = &cpus
	}
	if len(req.Settings) == 0 && req.MemoryMB == 0 && req.CPUs == nil {
		return showSettings(cmd, path)
	}

	var plan managed.ConfigurePlan
	if err := apiJSON("POST", path+"/preflight", req, &plan); err != nil {
		return err
	}
	failed := printChecks(os.Stdout, plan.Checks)
	for _, c := range plan.Checks {
		if c.ID == "settings" && c.Detail != "" {
			fmt.Printf("%-8s %s\n", "", c.Detail)
		}
	}
	if failed {
		return errors.New("nothing was changed")
	}
	if dryRun, _ := cmd.Flags().GetBool("dry-run"); dryRun {
		fmt.Println("Dry run: nothing was changed.")
		return nil
	}
	if yes, _ := cmd.Flags().GetBool("yes"); plan.Restart && !yes && !confirm("Restart "+name+" for this?") {
		return errors.New("aborted")
	}
	return changeDatabase(cmd, "PATCH", path, req, name+" has the new settings.")
}

func showSettings(cmd *cobra.Command, path string) error {
	all, _ := cmd.Flags().GetBool("all")
	if all {
		path += "?all=true"
	}
	var raw json.RawMessage
	if err := apiJSON("GET", path, nil, &raw); err != nil {
		return err
	}
	if asJSON, _ := cmd.Flags().GetBool("json"); asJSON {
		return printJSON(raw)
	}
	var s managed.CurrentSettings
	if err := json.Unmarshal(raw, &s); err != nil {
		return err
	}
	return printSettings(os.Stdout, &s)
}

func printSettings(w io.Writer, s *managed.CurrentSettings) error {
	cpus := "no limit on CPUs"
	if s.CPUs > 0 {
		cpus = fmt.Sprintf("%g CPUs", s.CPUs)
	}
	fmt.Fprintf(w, "%s of memory, %s\n", megabytes(s.MemoryMB), cpus)
	if len(s.Changed) == 0 {
		fmt.Fprintln(w, "PostgreSQL's settings are the preset for its memory.")
	}
	t := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	if len(s.Changed) > 0 {
		fmt.Fprintln(t, "\nSETTING\tVALUE\tWITHOUT IT\tWHAT IT DOES")
		for _, x := range s.Changed {
			fmt.Fprintf(t, "%s\t%s\t%s\t%s\n", x.Name, x.Value, x.Preset, x.About)
		}
	}
	if len(s.Available) > 0 {
		fmt.Fprintln(t, "\nCAN BE CHANGED\tPRESET\tRESTARTS\tWHAT IT DOES")
		for _, x := range s.Available {
			restarts := ""
			if x.Restart {
				restarts = "yes"
			}
			fmt.Fprintf(t, "%s\t%s\t%s\t%s\n", x.Name, x.Preset, restarts, x.About)
		}
	}
	return t.Flush()
}
