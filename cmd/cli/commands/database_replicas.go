package commands

import (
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

func databaseReplicaCommand() *cobra.Command {
	replica := &cobra.Command{
		Use:   "replica",
		Short: "Keep copies of a database on other nodes, to read from",
		Long: `Read replicas follow the database over the private network, usually less than
a second behind. Apps read from them at its second name, shop-db-ro.internal,
which leads to the database itself while none is ready. Give a linked app
that name with: docktrine db link shop-db shop/prod --replicas-secret NAME

  docktrine db replica add shop-db --node n2
  docktrine db replica promote shop-db n2
  docktrine db replica list shop-db`,
	}
	list := &cobra.Command{
		Use:     "list <name>",
		Aliases: []string{"ls"},
		Short:   "Show a database's replicas, and how far behind they are",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			d, err := getDatabase(args[0])
			if err != nil {
				return err
			}
			if d == nil {
				return fmt.Errorf("there is no database called %s", args[0])
			}
			printFenced(os.Stdout, &d.ManagedDatabase)
			if len(d.Replicas()) == 0 {
				fmt.Printf("%s has no replicas. Add one with: docktrine db replica add %s --node <node>\n", d.Name, d.Name)
				return nil
			}
			return printReplicas(os.Stdout, d)
		},
	}
	add := &cobra.Command{
		Use:   "add <name>",
		Short: "Copy a database to another node, and keep the copy up to date",
		Long: `Checks the node, copies the database to it while that runs, and waits until
the copy follows it. One that fails leaves nothing behind. --dry-run only
shows the checks.`,
		Args: cobra.ExactArgs(1),
		RunE: addReplica,
	}
	add.Flags().String("node", "", "Node to copy it to")
	add.Flags().Bool("dry-run", false, "Only check whether the node can take it")
	add.MarkFlagRequired("node")

	rebuild := &cobra.Command{
		Use:   "rebuild <name> <node>",
		Short: "Copy the database to a replica again, for one that can't catch up",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			path, err := replicaPath(args)
			if err != nil {
				return err
			}
			return changeDatabase(cmd, "POST", path+"/rebuild", nil, "The replica on "+args[1]+" follows "+args[0]+" again.")
		},
	}
	remove := &cobra.Command{
		Use:   "remove <name> <node>",
		Short: "Remove a replica, with its copy of the data",
		Long: `Without a replica on that node it's about what an old primary has left there,
after another one was promoted by force. That may have changes that nobody
else has.`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			path, err := replicaPath(args)
			if err != nil {
				if old, oerr := oldPrimaryOn(args[0], args[1]); oerr != nil || old != nil {
					return errors.Join(oerr, removeOldPrimary(cmd, args[0], old))
				}
				return err
			}
			if yes, _ := cmd.Flags().GetBool("yes"); !yes && !confirm(fmt.Sprintf("Remove the replica of %s on %s, with its copy of the data?", args[0], args[1])) {
				return errors.New("aborted")
			}
			return changeDatabase(cmd, "DELETE", path, nil, args[0]+" has no replica on "+args[1]+" any more.")
		},
	}
	remove.Flags().BoolP("yes", "y", false, "Don't ask for confirmation")
	promote := promoteCommand()
	for _, c := range []*cobra.Command{add, rebuild, promote, remove} {
		c.Flags().Bool("detach", false, "Don't wait until it's done")
	}
	replica.AddCommand(list, add, rebuild, promote, remove)
	return replica
}

func addReplica(cmd *cobra.Command, args []string) error {
	node, _ := cmd.Flags().GetString("node")
	req := managed.ReplicaRequest{Node: node}
	var plan managed.ReplicaPlan
	if err := apiJSON("POST", databasePath(args[0])+"/replicas/preflight", req, &plan); err != nil {
		return err
	}
	if printChecks(os.Stdout, plan.Checks) {
		return errors.New("no replica was added")
	}
	if dryRun, _ := cmd.Flags().GetBool("dry-run"); dryRun {
		fmt.Println("Dry run: nothing changed.")
		return nil
	}
	return changeDatabase(cmd, "POST", databasePath(args[0])+"/replicas", req, fmt.Sprintf("%s has a replica on %s. Read from it at %s:5432.",
		args[0], node, database.ManagedHostname(args[0], database.EndpointReplicas)))
}

// replicaOn finds a replica by its node: a database has one there at most.
func replicaOn(name, node string) (*database.ManagedInstance, error) {
	d, err := getDatabase(name)
	if err != nil {
		return nil, err
	}
	if d == nil {
		return nil, fmt.Errorf("there is no database called %s", name)
	}
	for _, r := range d.Replicas() {
		if r.Server == node {
			return r, nil
		}
	}
	return nil, fmt.Errorf("%s has no replica on %s", name, node)
}

func oldPrimaryOn(name, node string) (*database.ManagedInstance, error) {
	d, err := getDatabase(name)
	if err != nil || d == nil {
		return nil, err
	}
	for _, in := range d.Fenced() {
		if in.Server == node {
			return in, nil
		}
	}
	return nil, nil
}

func removeOldPrimary(cmd *cobra.Command, name string, old *database.ManagedInstance) error {
	if old == nil {
		return nil
	}
	if yes, _ := cmd.Flags().GetBool("yes"); !yes && !confirmName(fmt.Sprintf("This deletes the data of the old primary on %s, for good.", old.Server), name) {
		return errors.New("aborted")
	}
	return changeDatabase(cmd, "DELETE", fmt.Sprintf("%s/replicas/%d", databasePath(name), old.Number), nil, "Deleted what the old primary on "+old.Server+" had.")
}

func replicaPath(args []string) (string, error) {
	r, err := replicaOn(args[0], args[1])
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s/replicas/%d", databasePath(args[0]), r.Number), nil
}

func printReplicas(w io.Writer, d *databaseDetails) error {
	t := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(t, "REPLICA ON\tSTATE\tBEHIND\tREADS\tMESSAGE")
	for _, r := range d.Replicas() {
		reads := "no"
		if r.Reads {
			reads = "yes"
		}
		fmt.Fprintf(t, "%s\t%s\t%s\t%s\t%s\n", r.Server, strings.ReplaceAll(r.State, "-", " "), replicaLag(r), reads, inCell(r.Message))
	}
	return t.Flush()
}

func replicaLag(r *database.ManagedInstance) string {
	switch {
	case r.LagAt == nil || r.State == database.ManagedReplicaCopying || r.State == database.ManagedReplicaLost || r.State == database.ManagedReplicaOutdated:
		return "-"
	case r.LagSeconds < 1:
		return "under a second"
	}
	return fmt.Sprintf("%s (%s)", time.Duration(r.LagSeconds*float64(time.Second)).Round(time.Second), humanBytes(r.LagBytes))
}
