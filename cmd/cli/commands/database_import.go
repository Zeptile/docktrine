package commands

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/Zeptile/docktrine/internal/managed"
	"github.com/spf13/cobra"
)

func databaseImportCommand() *cobra.Command {
	c := &cobra.Command{
		Use:   "import <name> [app/env]",
		Short: "Copy a PostgreSQL database from an app, or from an address",
		Long: `Copies a PostgreSQL database into a new one in a managed database: from one
that runs in an app's own stack, or with --from-url from any that the
database's node can reach. --list shows those in your apps.

The source is only read, and the rows of each table are counted on both
sides. What is written to it meanwhile doesn't come along: stop the app first,
but not its PostgreSQL. The app isn't switched over. It says how to do that
once the copy is there, and how to go back; --guide says it again.

It shows its checks first, and asks. --dry-run only shows them.

  docktrine db import shop-db --list
  docktrine db import shop-db notes/production
  docktrine db import shop-db --from-url
  docktrine db import shop-db --from-url-file url.txt --database notes`,
		Args: cobra.RangeArgs(1, 2),
		RunE: importDatabase,
	}
	f := c.Flags()
	f.Bool("list", false, "List the PostgreSQL databases that run in your apps")
	f.Bool("json", false, "With --list, print the raw JSON")
	f.String("guide", "", "Say again how to switch over to a database that was imported, by its name here")
	f.Bool("from-url", false, "From an address: asks for the connection string, which doesn't show")
	f.String("from-url-file", "", "File with the connection string, or - for standard input, instead of asking")
	f.String("service", "", "The service in the app's stack, if several have PostgreSQL")
	f.String("source-database", "", "The database in there (default: the one it was made with)")
	f.String("database", "", "What the copy is called (default: the app's name, or the source's)")
	f.Bool("dry-run", false, "Only show the checks")
	f.BoolP("yes", "y", false, "Don't ask for confirmation")
	f.Bool("detach", false, "Don't wait until it's done")
	c.MarkFlagsMutuallyExclusive("list", "guide", "from-url", "from-url-file")
	return c
}

func importDatabase(cmd *cobra.Command, args []string) error {
	name, f := args[0], cmd.Flags()
	if list, _ := f.GetBool("list"); list {
		var sources []managed.AppSource
		if err := apiJSON("GET", databasePath(name)+"/import/sources", nil, &sources); err != nil {
			return err
		}
		if asJSON, _ := f.GetBool("json"); asJSON {
			return printJSON(sources)
		}
		return printSources(os.Stdout, sources)
	}
	if inner, _ := f.GetString("guide"); inner != "" {
		return printGuide(os.Stdout, name, inner)
	}

	var req managed.ImportRequest
	fromURL, _ := f.GetBool("from-url")
	fromURL = fromURL || f.Changed("from-url-file")
	if fromURL == (len(args) == 2) {
		return errors.New("give either an app and environment, like notes/production, or --from-url. --list shows what is in your apps")
	}
	req.Service, _ = f.GetString("service")
	req.SourceDatabase, _ = f.GetString("source-database")
	req.Database, _ = f.GetString("database")
	if fromURL {
		var err error
		if req.URL, err = fileFlag(cmd, "from-url-file"); err != nil {
			return err
		}
		if req.URL == "" {
			if req.URL, err = readSecret("Connection string, like postgres://user:password@host/name (it won't show): "); err != nil {
				return err
			}
		}
	} else {
		app, env, ok := strings.Cut(args[1], "/")
		if !ok || app == "" || env == "" {
			return fmt.Errorf("%q isn't an app and environment, like notes/production", args[1])
		}
		req.App, req.Environment = app, env
	}

	var plan managed.ImportPlan
	if err := apiJSON("POST", databasePath(name)+"/import/preflight", req, &plan); err != nil {
		return err
	}
	fmt.Printf("Copies %s of %s into %s, as the database %s.\n\n", plan.Source, plan.From, name, plan.Database)
	if printChecks(os.Stdout, plan.Checks) {
		return errors.New("nothing was imported")
	}
	if dryRun, _ := f.GetBool("dry-run"); dryRun {
		fmt.Println("Dry run: nothing changed.")
		return nil
	}
	if yes, _ := f.GetBool("yes"); !yes && !confirm("Import it?") {
		return errors.New("aborted")
	}
	if err := changeDatabase(cmd, "POST", databasePath(name)+"/import", req, plan.From+" is copied, and wasn't changed."); err != nil {
		return err
	}
	if detach, _ := f.GetBool("detach"); detach {
		fmt.Printf("Then see how to switch over: docktrine db import %s --guide %s\n", name, plan.Database)
		return nil
	}
	fmt.Println()
	return printGuide(os.Stdout, name, plan.Database)
}

func printSources(w io.Writer, sources []managed.AppSource) error {
	if len(sources) == 0 {
		fmt.Fprintln(w, "No PostgreSQL runs in an app where you may open a shell. For one elsewhere use --from-url.")
		return nil
	}
	t := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(t, "APP\tSERVICE\tNODE\tVERSION\tDATABASE\tSIZE")
	for _, s := range sources {
		service := s.Service
		if service == "" {
			service = "-"
		}
		if s.Error != "" {
			fmt.Fprintf(t, "%s/%s\t%s\t%s\t-\t%s\t\n", s.App, s.Environment, service, s.Node, "can't be asked: "+s.Error)
		}
		for _, d := range s.Databases {
			fmt.Fprintf(t, "%s/%s\t%s\t%s\t%s\t%s\t%s\n", s.App, s.Environment, service, s.Node, s.Version, d.Name, humanBytes(d.SizeBytes))
		}
	}
	return t.Flush()
}

// printGuide says how to switch over to what was imported.
func printGuide(w io.Writer, name, inner string) error {
	var in managed.Contents
	if err := apiJSON("GET", databasePath(name)+"/contents", nil, &in); err != nil {
		return err
	}
	for _, d := range in.Databases {
		if d.Name != inner {
			continue
		}
		if d.Imported == nil {
			return fmt.Errorf("%s in %s wasn't imported", inner, name)
		}
		printSteps(w, "To switch over:", d.Imported.Switch)
		printSteps(w, "\nTo go back:", d.Imported.Back)
		return nil
	}
	return fmt.Errorf("there is no database %s in %s", inner, name)
}

func printSteps(w io.Writer, title string, steps []managed.GuideStep) {
	fmt.Fprintln(w, title)
	for i, s := range steps {
		fmt.Fprintf(w, "%3d. %s\n", i+1, s.Text)
		if s.Note != "" {
			fmt.Fprintf(w, "     %s\n", s.Note)
		}
		if s.Command != "" {
			fmt.Fprintf(w, "       %s\n", s.Command)
		}
	}
}
