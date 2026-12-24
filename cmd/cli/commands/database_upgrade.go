package commands

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/Zeptile/docktrine/internal/managed"
	"github.com/spf13/cobra"
)

func databaseUpgradeCommand() *cobra.Command {
	c := &cobra.Command{
		Use:   "upgrade <name>",
		Short: "Upgrade a database to the newest minor version",
		Long: `Goes to the newest minor version of the database's PostgreSQL, such as from
18.6 to 18.7, on the same data. Those fix bugs and security holes.

The new version is tried on an empty server and a snapshot is taken while the
database runs. Then it restarts: apps can't connect for about 10 seconds. If
the new version doesn't answer within 2 minutes, the one from before comes
back by itself.

It shows what it will do first, and asks. --dry-run only shows it. Another
major version, such as from 18 to 19, isn't possible: PostgreSQL changes how
its files are laid out between those. Create a new database and copy the data
there.`,
		Args: cobra.ExactArgs(1),
		RunE: upgradeDatabase,
	}
	c.Flags().String("version", "", "Only go to this version, like 18.7 (default: the newest)")
	c.Flags().Bool("dry-run", false, "Only show what it would do")
	c.Flags().BoolP("yes", "y", false, "Don't ask for confirmation")
	c.Flags().Bool("detach", false, "Don't wait until it's done")
	return c
}

func upgradeDatabase(cmd *cobra.Command, args []string) error {
	name := args[0]
	version, _ := cmd.Flags().GetString("version")
	var plan managed.UpgradePlan
	if err := apiJSON("POST", databasePath(name)+"/upgrade/preflight", managed.UpgradeRequest{Version: version}, &plan); err != nil {
		return err
	}
	if printUpgradePlan(os.Stdout, name, &plan) {
		return errors.New("nothing was upgraded")
	}
	if plan.To == "" {
		return nil
	}
	if dryRun, _ := cmd.Flags().GetBool("dry-run"); dryRun {
		fmt.Println("Dry run: nothing changed.")
		return nil
	}
	if yes, _ := cmd.Flags().GetBool("yes"); !yes && !confirm(fmt.Sprintf("Upgrade %s to %s?", name, plan.To)) {
		return errors.New("aborted")
	}
	// The one that was shown, if another is out by now
	return changeDatabase(cmd, "POST", databasePath(name)+"/upgrade", managed.UpgradeRequest{Version: plan.To}, fmt.Sprintf("%s runs %s.", name, plan.To))
}

// printUpgradePlan says whether a check failed.
func printUpgradePlan(w io.Writer, name string, p *managed.UpgradePlan) bool {
	if p.To != "" {
		fmt.Fprintf(w, "Upgrades %s on %s from %s to %s. What changed: %s\n", name, p.Node, p.From, p.To, p.Notes)
		if len(p.Apps) > 0 {
			fmt.Fprintf(w, "Linked apps that can't connect for a moment: %s\n", strings.Join(p.Apps, ", "))
		}
		fmt.Fprintln(w)
	}
	return printChecks(w, p.Checks)
}
