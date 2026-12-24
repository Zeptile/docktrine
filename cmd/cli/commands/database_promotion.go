package commands

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/managed"
	"github.com/spf13/cobra"
)

func promoteCommand() *cobra.Command {
	c := &cobra.Command{
		Use:   "promote <name> <node>",
		Short: "Make the replica on a node the primary",
		Long: `Moves a database to the node of a replica. The primary is stopped first, and
the replica takes its place once it has everything, so nothing is lost. Apps
can't connect for a few seconds, and keep their connection strings. The old
primary becomes a replica.

When the primary's node is lost, nobody can say what the replica hasn't got.
Then it takes --force, and what was written last may be lost. The old primary
is stopped as soon as its node is back, and a new replica is built there. Its
data is kept for 7 days: docktrine db replica remove deletes it sooner.

  docktrine db replica promote shop-db n2 --dry-run
  docktrine db replica promote shop-db n2`,
		Args: cobra.ExactArgs(2),
		RunE: promoteReplica,
	}
	c.Flags().Bool("dry-run", false, "Only check it, and say what would be lost")
	c.Flags().Bool("force", false, "The primary is lost: go on without it")
	c.Flags().BoolP("yes", "y", false, "Don't ask for confirmation")
	return c
}

func promoteReplica(cmd *cobra.Command, args []string) error {
	name, node := args[0], args[1]
	force, _ := cmd.Flags().GetBool("force")
	path, err := replicaPath(args)
	if err != nil {
		return err
	}
	var plan managed.PromotionPlan
	if err := apiJSON("POST", path+"/promote/preflight", nil, &plan); err != nil {
		return err
	}
	if printPromotion(os.Stdout, name, &plan) {
		return errors.New("nothing was promoted")
	}
	if dryRun, _ := cmd.Flags().GetBool("dry-run"); dryRun {
		fmt.Println("Dry run: nothing changed.")
		return nil
	}
	yes, _ := cmd.Flags().GetBool("yes")
	switch {
	case plan.Force && !force:
		return fmt.Errorf("the primary can't be asked to stop, so this may lose data. If it won't come back soon, add --force")
	case !plan.Force && force:
		return errors.New("the primary answers, so nothing has to be forced: leave out --force, and nothing is lost")
	case force && !yes && !confirmName(fmt.Sprintf("This gives up the primary on %s.", plan.From), name),
		!force && !yes && !confirm(fmt.Sprintf("Make the replica on %s the primary of %s?", node, name)):
		return errors.New("aborted")
	}
	done := fmt.Sprintf("%s is on %s now. The one on %s is a replica.", name, node, plan.From)
	if force {
		done = fmt.Sprintf("%s is on %s now. The old primary is stopped once %s answers.", name, node, plan.From)
	}
	return changeDatabase(cmd, "POST", path+"/promote", map[string]bool{"force": force}, done)
}

// printPromotion says whether a check failed.
func printPromotion(w io.Writer, name string, p *managed.PromotionPlan) bool {
	how := "nothing is lost"
	if p.Force {
		how = "by force, since the primary doesn't answer"
	}
	fmt.Fprintf(w, "Moves %s from %s to %s: %s.\n\n", name, p.From, p.Node, how)
	return printChecks(w, p.Checks)
}

// confirmName is for what can't be undone: the name has to be typed.
func confirmName(what, name string) bool {
	fmt.Fprintf(os.Stderr, "%s Type %s to go on: ", what, name)
	var answer string
	fmt.Scanln(&answer)
	return answer == name
}

// printFenced says what became of old primaries that were replaced by force.
func printFenced(w io.Writer, d *database.ManagedDatabase) {
	for _, in := range d.Fenced() {
		if in.Fence == database.FencePending {
			fmt.Fprintf(w, "WARNING: the old primary on %s isn't known to be stopped. It's stopped once that node answers.\n", in.Server)
			continue
		}
		line := "The old primary on " + in.Server + " is stopped."
		if in.RetiredAt != nil {
			line += " Its data is kept there until " + in.RetiredAt.Add(database.KeepFenced).Local().Format(time.DateOnly) + "."
		}
		if in.Message != "" {
			line += " No replica was built there: " + strings.TrimSuffix(in.Message, ".") + "."
		}
		fmt.Fprintln(w, line)
	}
}
