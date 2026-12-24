package commands

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/managed"
	"github.com/spf13/cobra"
)

type databaseSnapshots struct {
	managed.SnapshotSummary
	Snapshots []database.ManagedSnapshot `json:"snapshots"`
}

func databaseSnapshotCommands() []*cobra.Command {
	take := &cobra.Command{
		Use:   "snapshot <name>",
		Short: "Take a snapshot now, while the database runs",
		Long: `Takes a snapshot and waits until it's done. The database keeps running and
taking writes. One is also taken every day: see "docktrine db snapshots".

  docktrine db snapshot shop-db --note "before the migration"`,
		Args: cobra.ExactArgs(1),
		RunE: takeDatabaseSnapshot,
	}
	take.Flags().String("note", "", "Why, for the list")
	take.Flags().Bool("detach", false, "Don't wait until it's done")

	list := &cobra.Command{
		Use:   "snapshots <name>",
		Short: "Show a database's snapshots, or change when they're taken and kept",
		Long: `Shows which moments the database can be restored to, and each snapshot. With
--at or --keep-days it changes when the daily one is taken, and for how long
they're kept, on the node or with --target s3 in S3 ("docktrine db s3").
"docktrine db restore" goes back to one of them.

  docktrine db snapshots shop-db
  docktrine db snapshots shop-db --at 02:30 --keep-days 14`,
		Args: cobra.ExactArgs(1),
		RunE: showDatabaseSnapshots,
	}
	list.Flags().String("at", "", "Take one every day at this time, like 03:00, in this computer's time zone")
	list.Flags().Int("keep-days", 0, "Keep them for this many days (1 to 365)")
	list.Flags().String("target", "", "Which ones --at and --keep-days are for: node (default) or s3")
	list.Flags().Bool("json", false, "Print the raw JSON")
	return []*cobra.Command{take, list}
}

func takeDatabaseSnapshot(cmd *cobra.Command, args []string) error {
	name := args[0]
	note, _ := cmd.Flags().GetString("note")
	var s database.ManagedSnapshot
	if err := apiJSON("POST", databasePath(name)+"/snapshots", map[string]string{"note": note}, &s); err != nil {
		return err
	}
	if detach, _ := cmd.Flags().GetBool("detach"); detach {
		fmt.Printf("Taking a snapshot of %s. See how it goes with: docktrine db snapshots %s\n", name, name)
		return nil
	}
	fmt.Printf("Taking a snapshot of %s\n", name)
	// The one in S3 comes after, by itself
	return followSnapshot(os.Stdout, name, s.ID)
}

func followSnapshot(w io.Writer, name string, id int64) error {
	for {
		var all databaseSnapshots
		if err := apiJSON("GET", databasePath(name)+"/snapshots", nil, &all); err != nil {
			return fmt.Errorf("%w\nIt goes on without this command: see \"docktrine db snapshots %s\"", err, name)
		}
		var now *database.ManagedSnapshot
		for i := range all.Snapshots {
			if all.Snapshots[i].ID == id {
				now = &all.Snapshots[i]
			}
		}
		switch {
		case now == nil:
			return errors.New("the snapshot is gone from the list")
		case now.Status == database.SnapshotOK:
			fmt.Fprintf(w, "Done: %s of %s, %s stored\n", now.Type, humanBytes(now.DataBytes), humanBytes(now.SizeBytes))
			if now.Message != "" {
				fmt.Fprintf(w, "WARNING: %s\n", now.Message)
			}
			return nil
		case now.Status != database.SnapshotRunning:
			return fmt.Errorf("the snapshot of %s %s: %s", name, now.Status, now.Message)
		}
		time.Sleep(databasePoll)
	}
}

func showDatabaseSnapshots(cmd *cobra.Command, args []string) error {
	path := databasePath(args[0]) + "/snapshots"
	req := managed.SnapshotSchedule{}
	req.KeepDays, _ = cmd.Flags().GetInt("keep-days")
	if cmd.Flags().Changed("keep-days") && req.KeepDays < 1 {
		return errors.New("--keep-days: keep them for a day at least")
	}
	if at, _ := cmd.Flags().GetString("at"); at != "" {
		var err error
		if req.DailyAt, err = utcTimeOfDay(at, time.Now()); err != nil {
			return err
		}
	}
	var raw json.RawMessage
	var err error
	if req != (managed.SnapshotSchedule{}) {
		req.Target, _ = cmd.Flags().GetString("target")
		err = apiJSON("PUT", path, req, &raw)
	} else {
		err = apiJSON("GET", path, nil, &raw)
	}
	if err != nil {
		return err
	}
	if asJSON, _ := cmd.Flags().GetBool("json"); asJSON {
		return printJSON(raw)
	}
	var all databaseSnapshots
	if err := json.Unmarshal(raw, &all); err != nil {
		return err
	}
	return printDatabaseSnapshots(os.Stdout, args[0], &all)
}

// utcTimeOfDay is a time of day here, in UTC as the server has it.
func utcTimeOfDay(s string, now time.Time) (string, error) {
	t, err := time.Parse("15:04", s)
	if err != nil {
		return "", fmt.Errorf("--at: %q isn't a time of day like 03:00", s)
	}
	return time.Date(now.Year(), now.Month(), now.Day(), t.Hour(), t.Minute(), 0, 0, now.Location()).UTC().Format("15:04"), nil
}

const minuteFormat = "2006-01-02 15:04"

func printDatabaseSnapshots(w io.Writer, name string, all *databaseSnapshots) error {
	for i, t := range all.Targets {
		where := "On the node"
		if t.Kind == database.TargetS3 {
			where = "In S3"
			fmt.Fprintln(w)
			if t.S3 != nil {
				where += fmt.Sprintf(" (%s/%s/%s)", t.S3.Endpoint, t.S3.Bucket, t.S3.Path)
			}
		} else if i > 0 {
			fmt.Fprintln(w)
		}
		if t.Unconfirmed {
			fmt.Fprintf(w, "%s: nothing is sent before its encryption key is confirmed. Get a new one with: docktrine db s3 set %s\n", where, name)
			continue
		}
		if t.From == nil || t.To == nil {
			next := fmt.Sprintf("the first is taken %s, or now with: docktrine db snapshot %s", t.NextAt.Local().Format(minuteFormat), name)
			if t.Kind == database.TargetS3 {
				next = "the first is taken once it answers"
				if t.Sends() {
					next = "the first is taken now"
				}
			}
			fmt.Fprintf(w, "%s: nothing to restore yet, %s\n", where, next)
		} else {
			fmt.Fprintf(w, "%s: can be restored to any moment from %s to %s\n", where, t.From.Local().Format(minuteFormat), t.To.Local().Format(minuteFormat))
		}
		for _, g := range t.Gaps {
			until := "now"
			if g.To != nil {
				until = g.To.Local().Format(minuteFormat)
			}
			fmt.Fprintf(w, "  except from %s to %s: its log is missing\n", g.From.Local().Format(minuteFormat), until)
		}
		fmt.Fprintf(w, "Kept for %d days, %s; the next is due %s\n", t.KeepDays, humanBytes(t.UsedBytes), t.NextAt.Local().Format(minuteFormat))
		if t.Message != "" {
			fmt.Fprintf(w, "WARNING: %s: %s\n", targetState(t.State), t.Message)
		}
	}
	if all.Overdue {
		fmt.Fprintln(w, "WARNING: the last daily one wasn't taken")
	}
	if len(all.Snapshots) == 0 {
		return nil
	}
	fmt.Fprintln(w)
	t := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(t, "ID\tTAKEN\tKEPT\tTYPE\tWHY\tSTATUS\tSIZE\tMESSAGE")
	for _, s := range all.Snapshots {
		size := ""
		if s.SizeBytes > 0 {
			size = humanBytes(s.SizeBytes)
		}
		fmt.Fprintf(t, "%d\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", s.ID, s.StartedAt.Local().Format(minuteFormat), s.Target, s.Type, snapshotWhy(&s), s.Status, size, inCell(s.Message))
	}
	return t.Flush()
}

func snapshotWhy(s *database.ManagedSnapshot) string {
	switch {
	case s.Note != "":
		return s.Note
	case s.Reason == database.SnapshotScheduled:
		return "daily"
	case s.Reason == database.SnapshotRestore:
		return "before a restore"
	case s.Reason == database.SnapshotRestoreUndo:
		return "before going back"
	case s.Reason == database.SnapshotUpgrade:
		return "before an upgrade"
	}
	return strings.TrimSpace("by " + s.CreatedBy)
}

func targetState(state string) string {
	return map[string]string{
		database.TargetFailing: "they couldn't be set up",
		database.TargetBehind:  "archiving is behind",
		database.TargetFilling: "archiving is behind",
		database.TargetPaused:  "paused",
	}[state]
}
