package commands

import (
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/managed"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/spf13/cobra"
)

func databaseLinkCommands() []*cobra.Command {
	link := &cobra.Command{
		Use:   "link <name> <app/environment>",
		Short: "Give an app a database and user of its own, with the connection string as a secret",
		Long: `Makes a database and a user for the environment, opens the private network to
it, and sets the connection string as its secret DATABASE_URL, which applies
on its next deploy.

  docktrine db link shop-db shop/prod
  docktrine db link shop-db blog/prod --database posts --secret PG_URL

It also approves a link that a deploy asked for (docktrine.yaml's databases:),
and with --secret gives the secret of a linked app another name. Linking
shop/preview lets every preview of shop have a database of its own, deleted
with the preview.

--replicas-secret sets a second secret, that is only to read: it leads to the
database's replicas, or to the database itself while there are none. Empty
takes it away again.`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			app, env, err := manifest.ParseAppRef(args[1])
			if err != nil {
				return err
			}
			req := managed.LinkRequest{App: app, Environment: env}
			req.DBName, _ = cmd.Flags().GetString("database")
			req.Secret, _ = cmd.Flags().GetString("secret")
			if cmd.Flags().Changed("replicas-secret") {
				key, _ := cmd.Flags().GetString("replicas-secret")
				req.ReplicasSecret = &key
			}
			done := fmt.Sprintf("%s is linked to %s. Deploy it to use the secret.", args[1], args[0])
			if env == manifest.PreviewEnvironment {
				done = fmt.Sprintf("Previews of %s are linked to %s as they are deployed.", app, args[0])
			}
			return changeDatabase(cmd, "POST", databasePath(args[0])+"/links", req, done)
		},
	}
	link.Flags().String("database", "", "The app's database in the server (default: the app's name)")
	link.Flags().String("secret", "", "The secret for the connection string (default "+manifest.DefaultDatabaseSecret+")")

	link.Flags().String("replicas-secret", "", "Also set this secret, to read from the replicas, like DATABASE_RO_URL")

	rotate := &cobra.Command{
		Use:   "rotate <name> <app/environment>",
		Short: "Give a linked app a new password, and deploy it with that",
		Long: `Sets a new password in the app's secret, deploys the app again as it is, and
ends the old password once nothing uses it. Both work meanwhile. If the
deploy fails, the old one keeps working: fix the app and rotate again to
finish.`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			path, err := databaseLinkPath(args)
			if err != nil {
				return err
			}
			return changeDatabase(cmd, "POST", path+"/rotate", nil, args[1]+" has a new password, and the old one works no more.")
		},
	}

	unlink := &cobra.Command{
		Use:   "unlink <name> <app/environment>",
		Short: "Take a database away from an app, keeping its data unless told otherwise",
		Long: `Shows what it does, then asks. It closes the network to the database, cuts
the app's connections, disables its user and removes the secret. Deploys
don't link it again; "docktrine db link" does, with the same data, unless
--delete-data, which deletes that for good. That also works on an app that
was unlinked before. Unlinking also refuses a link that waits for approval.`,
		Args: cobra.ExactArgs(2),
		RunE: unlinkDatabase,
	}
	unlink.Flags().Bool("delete-data", false, "Also delete the app's data in it, for good")
	unlink.Flags().Bool("dry-run", false, "Only show what it would do")
	unlink.Flags().BoolP("yes", "y", false, "Don't ask for confirmation")

	list := []*cobra.Command{link, rotate, unlink}
	for _, c := range list {
		c.Flags().Bool("detach", false, "Don't wait until it's done")
	}
	return list
}

func databaseLinkPath(args []string) (string, error) {
	app, env, err := manifest.ParseAppRef(args[1])
	return databasePath(args[0]) + "/links/" + url.PathEscape(app) + "/" + url.PathEscape(env), err
}

func unlinkDatabase(cmd *cobra.Command, args []string) error {
	path, err := databaseLinkPath(args)
	if err != nil {
		return err
	}
	deleteData, _ := cmd.Flags().GetBool("delete-data")
	path += fmt.Sprintf("?delete_data=%t", deleteData)
	var plan managed.UnlinkPlan
	if err := apiJSON("DELETE", path+"&dry_run=true", nil, &plan); err != nil {
		return err
	}
	printUnlinkPlan(os.Stdout, args[0], &plan)
	if dryRun, _ := cmd.Flags().GetBool("dry-run"); dryRun {
		fmt.Println("Dry run: nothing changed.")
		return nil
	}
	question := fmt.Sprintf("Unlink %s from %s?", args[1], args[0])
	if len(plan.Deletes) > 0 {
		question = fmt.Sprintf("Unlink %s from %s AND DELETE ITS DATA, for good?", args[1], args[0])
	}
	if yes, _ := cmd.Flags().GetBool("yes"); !yes && !confirm(question) {
		return errors.New("aborted")
	}
	return changeDatabase(cmd, "DELETE", path, nil, fmt.Sprintf("%s isn't linked to %s any more.", args[1], args[0]))
}

func printUnlinkPlan(w io.Writer, name string, p *managed.UnlinkPlan) {
	for _, part := range []struct {
		title string
		list  []string
	}{{"Loses " + name + ", and its secret", p.Apps}, {"Deletes, with all its data", p.Deletes}, {"Keeps", p.Keeps}} {
		if len(part.list) > 0 {
			fmt.Fprintf(w, "%s: %s\n", part.title, strings.Join(part.list, ", "))
		}
	}
}

func printDatabaseLinks(w io.Writer, links []database.ManagedLink) error {
	t := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(t, "APP\tDATABASE\tSECRET\tLINK\tBY\tWHEN")
	for _, l := range links {
		state := l.State
		switch {
		case l.State == database.LinkPending:
			state = "pending: approve it with docktrine db link"
		case l.State == database.LinkUnlinked && l.DBName != "":
			state = "unlinked (data kept)"
		case l.State == database.LinkApproved:
			state = "approved: one for each preview"
		case l.Retiring:
			state = "linked; the old password still works, rotate again to finish"
		}
		dbname := l.DBName
		if dbname == "" {
			dbname = "-"
		}
		fmt.Fprintf(t, "%s\t%s\t%s\t%s\t%s\t%s\n", l.Consumer(), dbname, strings.Join(slices.DeleteFunc([]string{l.SecretKey, l.ReplicasKey}, func(s string) bool { return s == "" }), ", "), state, l.By, ago(l.At))
	}
	return t.Flush()
}
