package commands

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"text/tabwriter"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/managed"
	"github.com/spf13/cobra"
)

func databaseMonitoringCommands() []*cobra.Command {
	monitor := &cobra.Command{
		Use:   "monitor <name>",
		Short: "Show a database's size, connections, disk and slowest queries",
		Long: `What a database was like over the last days: how large it is and how fast it
grows, when its disk is full at that rate, its connections, how far behind its
replicas were, and the queries that took the most time together. Values are
left out of those.

  docktrine db monitor shop-db --days 30`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			days, _ := cmd.Flags().GetInt("days")
			var raw json.RawMessage
			if err := apiJSON("GET", fmt.Sprintf("%s/monitoring?days=%d", databasePath(args[0]), days), nil, &raw); err != nil {
				return err
			}
			if asJSON, _ := cmd.Flags().GetBool("json"); asJSON {
				fmt.Println(string(raw))
				return nil
			}
			var r managed.Monitoring
			if err := json.Unmarshal(raw, &r); err != nil {
				return err
			}
			return printMonitoring(os.Stdout, args[0], days, &r)
		},
	}
	monitor.Flags().Int("days", 7, "Over the last 1, 7 or 30 days")
	monitor.Flags().Bool("json", false, "Print JSON")

	alerts := &cobra.Command{
		Use:   "alerts <name>",
		Short: "Show or change when a database alerts",
		Long: `Without flags it shows when the database alerts about its disk, its replicas
and its connections. Alerts go to the channels of: docktrine alerts channels
That it doesn't answer, or that a snapshot failed, always alerts.

  docktrine db alerts shop-db --disk-days 30 --connections 90`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			req := managed.AlertLimitsRequest{}
			for name, to := range map[string]*int{"disk-days": &req.DiskDays, "lag-minutes": &req.LagMinutes, "connections": &req.ConnectionsPercent} {
				*to, _ = cmd.Flags().GetInt(name)
				if cmd.Flags().Changed(name) && *to < 1 {
					return fmt.Errorf("--%s: at least 1", name)
				}
			}
			var limits database.AlertLimits
			if req == (managed.AlertLimitsRequest{}) {
				d, err := getDatabase(args[0])
				if err != nil {
					return err
				}
				if d == nil {
					return fmt.Errorf("there is no database called %s", args[0])
				}
				if d.Monitoring == nil {
					return errors.New("the server is older than this command")
				}
				limits = d.Monitoring.Alerts
			} else {
				var sum managed.MonitorSummary
				if err := apiJSON("PATCH", databasePath(args[0])+"/alerts", req, &sum); err != nil {
					return err
				}
				limits = sum.Alerts
			}
			printAlertLimits(os.Stdout, args[0], limits)
			return nil
		},
	}
	alerts.Flags().Int("disk-days", 0, "When its disk is full within so many days (1 to 90)")
	alerts.Flags().Int("lag-minutes", 0, "When a replica is so many minutes behind (1 to 1440)")
	alerts.Flags().Int("connections", 0, "When so many percent of its connections are taken (10 to 100)")
	return []*cobra.Command{monitor, alerts}
}

func printAlertLimits(w io.Writer, name string, l database.AlertLimits) {
	fmt.Fprintf(w, "%s alerts when its disk is full within %s, a replica is over %s behind, or %d%% of its connections are taken.\n",
		name, plural(l.DiskDays, "day"), plural(l.LagMinutes, "minute"), l.ConnectionsPercent)
}

func plural(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return strconv.Itoa(n) + " " + what + "s"
}

func printMonitoring(w io.Writer, name string, days int, r *managed.Monitoring) error {
	if r.MeasuredAt == nil && len(r.Size) == 0 {
		fmt.Fprintf(w, "Nothing of %s was measured yet. That happens every minute while it runs.\n", name)
		return nil
	}
	over := "the last " + plural(days, "day")
	if n := len(r.Size); n > 0 {
		grows := ""
		if r.Grows != nil && *r.Grows >= 1<<20 {
			grows = fmt.Sprintf(", grows %s a day", humanBytes(*r.Grows))
		}
		fmt.Fprintf(w, "Size         %s%s\n", humanBytes(int64(r.Size[n-1].Value)), grows)
	}
	if r.MeasuredAt != nil {
		full := "when it's full is known after a day"
		switch {
		case r.DiskFullAt != nil:
			full = fmt.Sprintf("full in about %s: %s more are used each day", plural(int(math.Ceil(r.DiskFullAt.Sub(*r.MeasuredAt).Hours()/24)), "day"), humanBytes(*r.DiskGrows))
		case r.DiskGrows != nil:
			full = "not full within a year"
		}
		fmt.Fprintf(w, "Disk         %s free of %s, %s\n", humanBytes(r.DiskFree), humanBytes(r.DiskTotal), full)
	}
	if n := len(r.Connections); n > 0 {
		fmt.Fprintf(w, "Connections  %.0f, at most %.0f in %s\n", r.Connections[n-1].Value, highest(r.Connections), over)
	}
	for _, l := range r.Lag {
		if n := len(l.Points); n > 0 {
			seconds := func(v float64) string {
				return time.Duration(v * float64(time.Second)).Round(100 * time.Millisecond).String()
			}
			fmt.Fprintf(w, "Replica      on %s: %s behind, at most %s in %s\n", l.Node, seconds(l.Points[n-1].Value), seconds(highest(l.Points)), over)
		}
	}
	if len(r.Queries) == 0 {
		fmt.Fprintf(w, "\nNo query took long in %s.\n", over)
		return nil
	}
	fmt.Fprintf(w, "\nThe slowest queries of %s, by the time they took together:\n", over)
	t := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(t, "SHARE\tCALLS\tAVERAGE\tDATABASE\tQUERY")
	for _, q := range r.Queries {
		text := []rune(q.Text)
		if len(text) > 100 {
			text = append(text[:99], '…')
		}
		fmt.Fprintf(t, "%.0f%%\t%d\t%s ms\t%s\t%s\n", q.Share, q.Calls, strconv.FormatFloat(q.MS/float64(max(q.Calls, 1)), 'f', 1, 64), q.Database, string(text))
	}
	return t.Flush()
}

func highest(points []database.Point) float64 {
	v := 0.0
	for _, p := range points {
		v = max(v, p.Value)
	}
	return v
}
