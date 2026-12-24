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

func databaseRestoreCommand() *cobra.Command {
	c := &cobra.Command{
		Use:   "restore <name>",
		Short: "Bring a database back to how it was at a moment",
		Long: `Brings back how the database was at a time (--to), just before something went
wrong for example, or when a snapshot ended (--snapshot). "docktrine db
snapshots" shows which moments can be restored.

With --into it becomes a new database, and the first one goes on as it is.
With --in-place the database itself goes back: it's restored beside the one
that runs and checked, and then takes its place. Apps can't connect for a few
seconds. What it had is kept on the node until you say that all is well, with
--keep, or go back with --undo.

It shows what it will do first, and asks. --dry-run only shows it.

  docktrine db restore shop-db --to "2026-12-24 09:29" --into shop-db-restored
  docktrine db restore shop-db --to "2026-12-24 09:29:30" --in-place
  docktrine db restore shop-db --keep
  docktrine db restore shop-db --undo`,
		Args: cobra.ExactArgs(1),
		RunE: restoreDatabase,
	}
	f := c.Flags()
	f.String("to", "", `The time, like "2026-12-24 09:29:30", in this computer's time zone`)
	f.Int64("snapshot", 0, "Or a snapshot, by its ID")
	f.String("from", "", "Which snapshots to take: node or s3 (default: the node's, if they have it)")
	f.String("into", "", "The name of the new database")
	f.Bool("in-place", false, "Put the database itself back")
	f.String("node", "", "The new one's node (default: the same one; another needs snapshots in S3)")
	f.String("memory", "", "The new one's memory limit, like 2GB (default: as the first one)")
	f.Float64("cpus", 0, "The new one's CPU limit (default: as the first one)")
	f.Bool("keep", false, "After a restore in place: keep it, and delete the data from before")
	f.Bool("undo", false, "After a restore in place: go back to the data from before")
	f.Bool("dry-run", false, "Only show what it would do")
	f.BoolP("yes", "y", false, "Don't ask for confirmation")
	f.Bool("detach", false, "Don't wait until it's done")
	c.MarkFlagsMutuallyExclusive("to", "snapshot", "keep", "undo")
	c.MarkFlagsOneRequired("to", "snapshot", "keep", "undo")
	c.MarkFlagsMutuallyExclusive("into", "in-place", "keep", "undo")
	c.MarkFlagsOneRequired("into", "in-place", "keep", "undo")
	return c
}

// parseMoment reads a time as people write it, here, or with its time zone.
func parseMoment(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	for _, layout := range []string{time.DateTime, minuteFormat, "2006-01-02T15:04:05", "2006-01-02T15:04"} {
		if t, err := time.ParseInLocation(layout, s, time.Local); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("--to: %q isn't a time like \"2026-12-24 09:29:30\"", s)
}

const momentFormat = "2006-01-02 15:04:05 MST"

func restoreDatabase(cmd *cobra.Command, args []string) error {
	name, f := args[0], cmd.Flags()
	dryRun, _ := f.GetBool("dry-run")
	yes, _ := f.GetBool("yes")
	keep, _ := f.GetBool("keep")
	undo, _ := f.GetBool("undo")
	if keep || undo {
		return endRestore(cmd, name, undo, dryRun, yes)
	}

	var req managed.RestoreRequest
	if to, _ := f.GetString("to"); f.Changed("to") {
		at, err := parseMoment(to)
		if err != nil {
			return err
		}
		req.Time = &at
	}
	req.Snapshot, _ = f.GetInt64("snapshot")
	req.From, _ = f.GetString("from")
	req.Name, _ = f.GetString("into")
	req.InPlace, _ = f.GetBool("in-place")
	req.Node, _ = f.GetString("node")
	req.CPUs, _ = f.GetFloat64("cpus")
	if memory, _ := f.GetString("memory"); memory != "" {
		var err error
		if req.MemoryMB, err = parseMemory(memory); err != nil {
			return err
		}
	}
	var plan managed.RestorePlan
	if err := apiJSON("POST", databasePath(name)+"/restore/preflight", req, &plan); err != nil {
		return err
	}
	if printRestorePlan(os.Stdout, name, &req, &plan) {
		return errors.New("nothing was restored")
	}
	if dryRun {
		fmt.Println("Dry run: nothing changed.")
		return nil
	}
	question := "Restore into " + req.Name + "?"
	done := fmt.Sprintf("%s is running. Look at it with: docktrine db console %s", req.Name, req.Name)
	if req.InPlace {
		question = "Put " + name + " back to that moment?"
		done = fmt.Sprintf(`%s is restored. The data from before is still on %s:
  docktrine db restore %s --keep   everything is there: delete it
  docktrine db restore %s --undo   go back to it`, name, plan.Node, name, name)
	}
	if !yes && !confirm(question) {
		return errors.New("aborted")
	}
	return changeDatabase(cmd, "POST", databasePath(name)+"/restore", req, done)
}

// printRestorePlan says whether a check failed.
func printRestorePlan(w io.Writer, name string, req *managed.RestoreRequest, p *managed.RestorePlan) bool {
	what := fmt.Sprintf("Restores %s as it was at %s", name, p.Moment.Local().Format(momentFormat))
	if !req.InPlace {
		fmt.Fprintf(w, "%s into the new database %s on %s.\n\n", what, req.Name, p.Node)
		return printChecks(w, p.Checks)
	}
	fmt.Fprintf(w, "%s, in place on %s. All that was written after that is gone from it.\n", what, p.Node)
	if len(p.Apps) > 0 {
		fmt.Fprintf(w, "Linked apps that can't connect for a few seconds: %s\n", strings.Join(p.Apps, ", "))
	}
	fmt.Fprintln(w)
	return printChecks(w, p.Checks)
}

func endRestore(cmd *cobra.Command, name string, undo, dryRun, yes bool) error {
	d, err := getDatabase(name)
	if err != nil {
		return err
	}
	if d == nil {
		return fmt.Errorf("there is no database %s", name)
	}
	old := d.Retired()
	if old == nil {
		return fmt.Errorf("%s has no restore to keep or to go back from", name)
	}
	kept := keptData(&d.ManagedDatabase)
	path, question, done := "/restore/confirm", fmt.Sprintf("Delete %s, for good?", kept), "Deleted. "+name+" stays as it is."
	if undo {
		path, question, done = "/restore/undo", "Go back to "+kept+"?", name+" is running with "+kept+"."
		fmt.Printf("Puts %s back to %s. Apps can't connect for a few seconds.\nWhat was written since isn't in it: a snapshot is taken first.\n", name, kept)
	} else {
		fmt.Printf("Deletes %s: the volume %s on %s.\n", kept, old.Volume, old.Server)
	}
	if dryRun {
		fmt.Println("Dry run: nothing changed.")
		return nil
	}
	if !yes && !confirm(question) {
		return errors.New("aborted")
	}
	return changeDatabase(cmd, "POST", databasePath(name)+path, nil, done)
}

// keptData says what the retired instance has.
func keptData(d *database.ManagedDatabase) string {
	if d.WentBack() {
		return "the data that was restored"
	}
	return "the data from before the restore"
}
