package commands

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/managed"
	"github.com/spf13/cobra"
)

// databaseChange is what a change answers with.
type databaseChange struct {
	Database  *database.ManagedDatabase  `json:"database"`
	Operation *database.ManagedOperation `json:"operation"`
}

type databaseDetails struct {
	database.ManagedDatabase
	Status     []managed.Status            `json:"status"`
	Operations []database.ManagedOperation `json:"operations"`
	Hostname   string                      `json:"hostname"`
	Address    string                      `json:"address"`
	// The name that is only to read
	ReplicasHostname string                   `json:"replicas_hostname"`
	ReplicasAddress  string                   `json:"replicas_address"`
	Links            []database.ManagedLink   `json:"links"`
	Snapshots        *managed.SnapshotSummary `json:"snapshots"`
	Monitoring       *managed.MonitorSummary  `json:"monitoring"`
}

// How often to look how an operation is going
var databasePoll = time.Second

// How long a failed create may take to clean up before it's left to the
// server, which tries again every minute
var databaseCleanup = 20 * time.Second

func init() { rootCmd.AddCommand(databaseCommand()) }

func databasePath(name string) string { return "/databases/" + url.PathEscape(name) }

func databaseCommand() *cobra.Command {
	db := &cobra.Command{
		Use:   "db",
		Short: "Create and run managed PostgreSQL databases",
		Long: `PostgreSQL databases that Docktrine runs on your nodes, next to your apps.

  docktrine db create shop-db --memory 2GB
  docktrine db link shop-db shop/prod
  docktrine db status shop-db
  docktrine db console shop-db`,
	}

	create := &cobra.Command{
		Use:   "create <name>",
		Short: "Create a database",
		Long: `Checks that the node has the memory and disk for it, then creates it and
waits until it answers. One that fails leaves nothing on the node.
--dry-run only shows the checks.`,
		Args: cobra.ExactArgs(1),
		RunE: createDatabase,
	}
	create.Flags().String("node", "", "Node to run it on (default: the default node)")
	create.Flags().String("version", "", "PostgreSQL's major version (default: the one the server recommends)")
	create.Flags().String("memory", "", "Its memory limit, like 512MB or 2GB (default 1GB)")
	create.Flags().Float64("cpus", 0, "Its CPU limit, like 1.5 (default: none)")
	create.Flags().Bool("dry-run", false, "Only check whether the node can take it")

	list := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List the databases",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			var raw json.RawMessage
			if err := apiJSON("GET", "/databases", nil, &raw); err != nil {
				return err
			}
			if asJSON, _ := cmd.Flags().GetBool("json"); asJSON {
				return printJSON(raw)
			}
			var all []database.ManagedDatabase
			if err := json.Unmarshal(raw, &all); err != nil {
				return err
			}
			return printDatabases(os.Stdout, all)
		},
	}

	status := &cobra.Command{
		Use:   "status <name>",
		Short: "Show how a database is and what was last done to it",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var raw json.RawMessage
			if err := apiJSON("GET", databasePath(args[0]), nil, &raw); err != nil {
				return err
			}
			if asJSON, _ := cmd.Flags().GetBool("json"); asJSON {
				return printJSON(raw)
			}
			var d databaseDetails
			if err := json.Unmarshal(raw, &d); err != nil {
				return err
			}
			return printDatabase(os.Stdout, &d)
		},
	}
	for _, c := range []*cobra.Command{list, status} {
		c.Flags().Bool("json", false, "Print the raw JSON")
	}

	logs := &cobra.Command{
		Use:   "logs <name>",
		Short: "Show a database's PostgreSQL log",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			node, _ := cmd.Flags().GetString("replica")
			if node == "" {
				return printLogs(cmd, databasePath(args[0]))
			}
			r, err := replicaOn(args[0], node)
			if err != nil {
				return err
			}
			return printLogs(cmd, databasePath(args[0]), fmt.Sprintf("instance=%d", r.Number))
		},
	}
	addLogFlags(logs)
	logs.Flags().String("replica", "", "Those of the replica on this node, instead of the primary's")

	consoleCmd := &cobra.Command{
		Use:   "console <name>",
		Short: "Open psql in a database, as its superuser",
		Long: `Opens psql inside the database's container, through the server: nothing
needs to be installed or reachable here. You are the superuser, with every
app's data. \q or Ctrl-D ends it, and it closes after 30 minutes without
input. It asks for approval, unless the API key is unattended.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return openDatabaseConsole(args[0]) },
	}

	start := &cobra.Command{
		Use:   "start <name>",
		Short: "Start a database, or bring back a destroyed one whose data was kept",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return changeDatabase(cmd, "POST", databasePath(args[0])+"/start", nil, args[0]+" is running.")
		},
	}
	stop := &cobra.Command{
		Use:   "stop <name>",
		Short: "Stop a database; it stays stopped until it's started",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return changeDatabase(cmd, "POST", databasePath(args[0])+"/stop", nil, args[0]+" is stopped.")
		},
	}

	restart := &cobra.Command{
		Use:   "restart <name>",
		Short: "Restart a database: apps can't connect for a few seconds",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return changeDatabase(cmd, "POST", databasePath(args[0])+"/restart", nil, args[0]+" is running.")
		},
	}

	destroy := &cobra.Command{
		Use:   "destroy <name>",
		Short: "Remove a database, keeping its data unless told otherwise",
		Long: `Shows what it removes and what it keeps, then asks. The data stays on the
node and "docktrine db start" brings the database back, unless
--delete-data, which deletes it for good and frees the name. That also works
on a database destroyed before.`,
		Args: cobra.ExactArgs(1),
		RunE: destroyDatabase,
	}
	destroy.Flags().Bool("delete-data", false, "Also delete its data, for good")
	destroy.Flags().Bool("dry-run", false, "Only show what it would remove and keep")
	destroy.Flags().BoolP("yes", "y", false, "Don't ask for confirmation")

	for _, c := range []*cobra.Command{create, start, stop, restart, destroy} {
		c.Flags().Bool("detach", false, "Don't wait until it's done")
	}
	db.AddCommand(create, list, status, logs, consoleCmd, start, stop, restart, destroy, databaseSettingsCommand())
	db.AddCommand(databaseLinkCommands()...)
	db.AddCommand(databaseContentsCommands()...)
	db.AddCommand(databaseSnapshotCommands()...)
	db.AddCommand(databaseMonitoringCommands()...)
	db.AddCommand(databaseS3Command(), databaseRestoreCommand(), databaseUpgradeCommand(), databaseImportCommand(), databaseReplicaCommand())
	return db
}

func createDatabase(cmd *cobra.Command, args []string) error {
	req := managed.CreateRequest{Name: args[0]}
	req.Node, _ = cmd.Flags().GetString("node")
	req.Version, _ = cmd.Flags().GetString("version")
	req.CPUs, _ = cmd.Flags().GetFloat64("cpus")
	if memory, _ := cmd.Flags().GetString("memory"); memory != "" {
		var err error
		if req.MemoryMB, err = parseMemory(memory); err != nil {
			return err
		}
	}
	var res deploy.PreflightResult
	if err := apiJSON("POST", "/databases/preflight", req, &res); err != nil {
		return err
	}
	if printChecks(os.Stdout, res.Checks) {
		return errors.New("nothing was created")
	}
	if dryRun, _ := cmd.Flags().GetBool("dry-run"); dryRun {
		fmt.Println("Dry run: nothing was created.")
		return nil
	}
	fmt.Println()
	return changeDatabase(cmd, "POST", "/databases", req,
		fmt.Sprintf("%s is running. Open it with: docktrine db console %s", req.Name, req.Name))
}

// parseMemory reads a size in MB: 2GB, 512MB, or 512.
func parseMemory(s string) (int, error) {
	number, factor := strings.ToUpper(strings.TrimSpace(s)), 1.0
	for _, unit := range []struct {
		suffix string
		factor float64
	}{{"GIB", 1024}, {"GB", 1024}, {"G", 1024}, {"MIB", 1}, {"MB", 1}, {"M", 1}} {
		if n, ok := strings.CutSuffix(number, unit.suffix); ok {
			number, factor = strings.TrimSpace(n), unit.factor
			break
		}
	}
	// ParseFloat takes more than people write: NaN, Inf, hexadecimal
	n, err := strconv.ParseFloat(number, 64)
	if err != nil || strings.Trim(number, "0123456789.") != "" || n*factor < 1 || n*factor > 1<<30 {
		return 0, fmt.Errorf("--memory: %q isn't a size like 512MB or 2GB", s)
	}
	return int(n * factor), nil
}

// printChecks says whether one failed.
func printChecks(w io.Writer, checks []deploy.Check) bool {
	failed := false
	for _, c := range checks {
		mark := "ok"
		switch c.Status {
		case deploy.CheckFailed:
			mark, failed = "failed", true
		case deploy.CheckOK:
		default:
			mark = c.Status
		}
		fmt.Fprintf(w, "%-8s %s\n", mark, c.Title)
		if c.Detail != "" && c.Status != deploy.CheckOK {
			fmt.Fprintf(w, "%-8s %s\n", "", c.Detail)
		}
	}
	return failed
}

func destroyDatabase(cmd *cobra.Command, args []string) error {
	name := args[0]
	deleteData, _ := cmd.Flags().GetBool("delete-data")
	path := fmt.Sprintf("%s?delete_data=%t", databasePath(name), deleteData)
	var plan managed.DestroyPlan
	if err := apiJSON("DELETE", path+"&dry_run=true", nil, &plan); err != nil {
		return err
	}
	if len(plan.Removes) == 0 && len(plan.Keeps) > 0 {
		return fmt.Errorf("%s is destroyed already. Its data is still on %s: --delete-data deletes that too", name, plan.Node)
	}
	printDestroyPlan(os.Stdout, name, &plan)
	if dryRun, _ := cmd.Flags().GetBool("dry-run"); dryRun {
		fmt.Println("Dry run: nothing changed.")
		return nil
	}
	question := "Destroy " + name + "? Its data is kept."
	if deleteData {
		question = "Destroy " + name + " AND DELETE ITS DATA, for good?"
	}
	if yes, _ := cmd.Flags().GetBool("yes"); !yes && !confirm(question) {
		return errors.New("aborted")
	}
	done := fmt.Sprintf("%s is destroyed. Bring it back with: docktrine db start %s", name, name)
	if deleteData {
		done = name + " and its data are gone."
	}
	return changeDatabase(cmd, "DELETE", path, nil, done)
}

func printDestroyPlan(w io.Writer, name string, p *managed.DestroyPlan) {
	if len(p.Removes)+len(p.Keeps) == 0 {
		fmt.Fprintf(w, "Nothing of %s is on %s: only its entry in the list goes.\n", name, p.Node)
		return
	}
	var onNode, elsewhere []string
	for _, x := range p.Keeps {
		if strings.HasPrefix(x, "snapshots in S3 ") {
			elsewhere = append(elsewhere, x)
		} else {
			onNode = append(onNode, x)
		}
	}
	for _, part := range []struct {
		title string
		list  []string
	}{{"Removes from " + p.Node, p.Removes}, {"Keeps on " + p.Node, onNode}, {"Keeps", elsewhere}} {
		if len(part.list) == 0 {
			continue
		}
		fmt.Fprintf(w, "%s:\n", part.title)
		for _, x := range part.list {
			fmt.Fprintf(w, "  %s\n", x)
		}
	}
	if len(p.Apps) > 0 {
		fmt.Fprintf(w, "Linked apps that lose it: %s\n", strings.Join(p.Apps, ", "))
	}
}

// changeDatabase asks for a change and waits until it's done, unless told
// not to.
func changeDatabase(cmd *cobra.Command, method, path string, body any, done string) error {
	var res databaseChange
	if err := apiJSON(method, path, body, &res); err != nil {
		return err
	}
	if res.Database == nil {
		return errors.New("the server didn't say what it is doing")
	}
	if res.Operation == nil {
		// Nothing had to run
		fmt.Println(done)
		return nil
	}
	name := res.Database.Name
	if detach, _ := cmd.Flags().GetBool("detach"); detach {
		fmt.Printf("Started: %s of %s. See how it goes with: docktrine db status %s\n", res.Operation.Kind, name, name)
		return nil
	}
	if err := followOperation(os.Stdout, name, res.Operation); err != nil {
		return err
	}
	fmt.Println(done)
	return nil
}

// followOperation prints an operation's log until it's finished, and fails
// if it failed.
func followOperation(w io.Writer, name string, op *database.ManagedOperation) error {
	printed := 0
	var undoing time.Time
	for {
		d, err := getDatabase(name)
		if err != nil {
			return fmt.Errorf("%w\nIt goes on without this command: see \"docktrine db status %s\"", err, name)
		}
		var now *database.ManagedOperation
		if d != nil {
			for i := range d.Operations {
				if d.Operations[i].ID == op.ID {
					now = &d.Operations[i]
				}
			}
		}
		if now == nil {
			// Destroyed with its data: its operations went with it
			if op.Kind == database.OperationDestroy {
				return nil
			}
			return fmt.Errorf("%s was destroyed meanwhile", name)
		}
		if len(now.Log) > printed {
			fmt.Fprint(w, now.Log[printed:])
			printed = len(now.Log)
		}
		switch now.Status {
		case database.OperationSucceeded:
			return nil
		case database.OperationFailed:
			return fmt.Errorf("%s of %s failed: %s", now.Kind, name, now.Message)
		case database.OperationUndoing:
			if undoing.IsZero() {
				undoing = time.Now()
			}
			if time.Since(undoing) > databaseCleanup {
				return fmt.Errorf("%s of %s failed: %s\nWhat was made of it couldn't be removed yet; the server keeps trying", now.Kind, name, now.Message)
			}
		}
		time.Sleep(databasePoll)
	}
}

// getDatabase is nil when there is none of that name.
func getDatabase(name string) (*databaseDetails, error) {
	resp, err := makeRequest("GET", apiURL+databasePath(name), nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, nil
	}
	if err := handleError(resp); err != nil {
		return nil, err
	}
	d := &databaseDetails{}
	return d, json.NewDecoder(resp.Body).Decode(d)
}

func megabytes(mb int) string {
	if mb >= 1024 {
		return strconv.FormatFloat(float64(mb)/1024, 'f', -1, 64) + " GB"
	}
	return strconv.Itoa(mb) + " MB"
}

func printDatabases(w io.Writer, all []database.ManagedDatabase) error {
	if len(all) == 0 {
		fmt.Fprintln(w, "No databases. Create one with: docktrine db create <name>")
		return nil
	}
	t := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(t, "NAME\tVERSION\tNODE\tMEMORY\tSTATE\tCREATED")
	for _, d := range all {
		node := "-"
		if p := d.Primary(); p != nil {
			node = p.Server
		}
		version := d.Version
		if d.Upgrade != nil {
			version += " (" + d.Upgrade.Version + " is out)"
		}
		fmt.Fprintf(t, "%s\t%s\t%s\t%s\t%s\t%s\n", d.Name, version, node, megabytes(d.MemoryMB), databaseState(&d), ago(d.CreatedAt))
	}
	return t.Flush()
}

func databaseState(d *database.ManagedDatabase) string {
	if d.State == database.ManagedDestroyed {
		return "destroyed (data kept)"
	}
	return d.State
}

func printDatabase(w io.Writer, d *databaseDetails) error {
	limits := megabytes(d.MemoryMB) + " of memory"
	if d.CPUs > 0 {
		limits += fmt.Sprintf(", %g CPUs", d.CPUs)
	}
	image, _, _ := strings.Cut(d.Image, "@")
	fmt.Fprintf(w, "%s: %s\n", d.Name, databaseState(&d.ManagedDatabase))
	if d.Message != "" {
		fmt.Fprintf(w, "  %s\n", d.Message)
	}
	fmt.Fprintf(w, "PostgreSQL %s (%s), %s\n", d.Version, image, limits)
	if up := d.Upgrade; up != nil && up.Problem != "" {
		fmt.Fprintf(w, "%s\n", up.Problem)
	} else if up != nil {
		fmt.Fprintf(w, "%s is out: docktrine db upgrade %s\n", up.Version, d.Name)
	}
	if n := len(d.Settings); n > 0 {
		fmt.Fprintf(w, "%d of its settings changed: see docktrine db settings %s\n", n, d.Name)
	}
	for _, s := range d.Status {
		role := "instance"
		for _, in := range d.Instances {
			if in.Number == s.Number {
				role = in.Role
			}
		}
		how := "container " + s.Container
		if h := s.Health; h != nil {
			how = fmt.Sprintf("answers, version %s, %d of %d connections, %s, up since %s", h.Version, h.Connections, h.MaxConnections,
				humanBytes(h.SizeBytes), h.StartedAt.Local().Format("2006-01-02 15:04"))
		} else if s.Error != "" {
			how += ": " + s.Error
		}
		fmt.Fprintf(w, "Instance %d (%s) on %s: %s\n", s.Number, role, s.Node, how)
	}
	if d.Hostname != "" {
		fmt.Fprintf(w, "Linked apps reach it at %s:5432 (%s)\n", d.Hostname, d.Address)
	}
	if d.ReplicasHostname != "" {
		fmt.Fprintf(w, "Only to read, at %s:5432 (%s)\n", d.ReplicasHostname, d.ReplicasAddress)
	}
	printFenced(w, &d.ManagedDatabase)
	if len(d.Replicas()) > 0 {
		fmt.Fprintln(w)
		if err := printReplicas(w, d); err != nil {
			return err
		}
		fmt.Fprintln(w)
	}
	if s := d.Snapshots; s != nil {
		line := "none yet"
		if s.Last != nil {
			line = "last " + ago(s.Last.StartedAt)
		}
		if s.Failed != nil {
			line += "; the newest failed: " + s.Failed.Message
		} else if s.Overdue {
			line += "; the last daily one wasn't taken"
		}
		for _, t := range s.Targets {
			if t.Message != "" {
				line += "; " + targetState(t.State) + ": " + t.Message
			}
		}
		fmt.Fprintf(w, "Snapshots: %s\n", line)
	}
	if old := d.Retired(); old != nil && d.State != database.ManagedDestroyed {
		at := ""
		if p := d.Primary(); p != nil && p.RestoredTo != nil && !d.WentBack() {
			at = "Restored to " + p.RestoredTo.Local().Format(momentFormat) + ". "
		}
		fmt.Fprintf(w, "%sStill on %s: %s\n  docktrine db restore %s --keep   deletes it\n  docktrine db restore %s --undo   goes back to it\n",
			at, old.Server, keptData(&d.ManagedDatabase), d.Name, d.Name)
	}
	if len(d.Links) > 0 {
		fmt.Fprintln(w)
		if err := printDatabaseLinks(w, d.Links); err != nil {
			return err
		}
	}
	if len(d.Operations) == 0 {
		return nil
	}
	fmt.Fprintln(w)
	t := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(t, "OPERATION\tSTATUS\tBY\tWHEN\tMESSAGE")
	for _, op := range d.Operations {
		fmt.Fprintf(t, "%s\t%s\t%s\t%s\t%s\n", op.Kind, op.Status, op.CreatedBy, ago(op.CreatedAt), inCell(op.Message))
	}
	if err := t.Flush(); err != nil {
		return err
	}
	// How far it is, or where it went wrong
	if last := d.Operations[0]; last.Status != database.OperationSucceeded && last.Log != "" {
		fmt.Fprintf(w, "\nLog of the last one:\n%s", last.Log)
	}
	return nil
}

// inCell keeps a message on its table's line: Docker's errors can have more.
func inCell(message string) string { return strings.Join(strings.Fields(message), " ") }
