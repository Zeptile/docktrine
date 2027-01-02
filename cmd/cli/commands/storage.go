package commands

import (
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/storage/destinations"
	"github.com/spf13/cobra"
)

type destinationView struct {
	Name      string     `json:"name"`
	Kind      string     `json:"kind"`
	State     string     `json:"state"`
	Message   string     `json:"message,omitempty"`
	CheckedAt *time.Time `json:"checked_at,omitempty"`
	Address   string     `json:"address,omitempty"`
	Bucket    string     `json:"bucket,omitempty"`
	Folder    string     `json:"folder,omitempty"`
	Region    string     `json:"region,omitempty"`
	PrivateCA bool       `json:"private_ca,omitempty"`
	Node      string     `json:"node,omitempty"`
	Path      string     `json:"path,omitempty"`
	database.DestinationUse
	CreatedBy string    `json:"created_by,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

type destinationList struct {
	Destinations []destinationView      `json:"destinations"`
	Places       []database.BackupPlace `json:"places"`
	Note         string                 `json:"note,omitempty"`
}

type backupStates struct {
	Apps   []deploy.BackupState   `json:"apps"`
	Places []database.BackupPlace `json:"places"`
}

type backupList struct {
	Backups      []database.Backup   `json:"backups"`
	State        *deploy.BackupState `json:"state"`
	Destinations []string            `json:"destinations"`
}

func init() { rootCmd.AddCommand(storageCommand(), backupsCommand()) }

func destinationPath(name string) string { return "/storage/destinations/" + url.PathEscape(name) }

// where a destination is, in one line.
func (d *destinationView) where() string {
	if d.Kind == database.DestinationNode {
		if d.Node == "" {
			return d.Path + " on a node that is gone"
		}
		return d.Path + " on " + d.Node
	}
	return d.Address + "/" + d.Bucket + "/" + d.Folder
}

func (d *destinationView) usedFor() string {
	parts := []string{}
	if d.Default {
		parts = append(parts, "all apps")
	}
	if len(d.Apps) > 0 {
		parts = append(parts, strings.Join(d.Apps, ", "))
	}
	if len(parts) == 0 {
		return "nothing yet"
	}
	return strings.Join(parts, "; ")
}

func (d *destinationView) print(w io.Writer) {
	state := "works"
	if d.State != database.DestinationOK {
		state = d.State
		if d.Message != "" {
			state += ": " + d.Message
		}
	}
	fmt.Fprintf(w, "%s: %s\n  %s\n", d.Name, d.where(), state)
}

// placeText is a place with how much it keeps.
func placeText(p database.BackupPlace) string {
	name := p.Destination
	if name == destinations.OwnNode {
		name = "each app's own node"
	}
	return name + keepText(p.Keep, p.KeepDays)
}

func keepText(keep, days int) string {
	switch {
	case keep > 0 && days > 0:
		return fmt.Sprintf(" (the last %d, and all from %d days)", keep, days)
	case keep > 0:
		return fmt.Sprintf(" (the last %d)", keep)
	case days > 0:
		return fmt.Sprintf(" (all from %d days)", days)
	}
	return ""
}

func placesText(places []database.BackupPlace) string {
	texts := make([]string, len(places))
	for i, p := range places {
		texts[i] = placeText(p)
	}
	return strings.Join(texts, ", ")
}

// parsePlaces reads --to: a place, or place=keep, place=30d, place=5,30d.
func parsePlaces(values []string) ([]database.BackupPlace, error) {
	places := []database.BackupPlace{}
	for _, v := range values {
		name, limits, has := strings.Cut(v, "=")
		p := database.BackupPlace{Destination: strings.TrimSpace(name)}
		if p.Destination == "" {
			return nil, fmt.Errorf("--to takes a destination, or %s for the app's own node", destinations.OwnNode)
		}
		if has {
			for _, part := range strings.Split(limits, ",") {
				text, days := strings.CutSuffix(strings.TrimSpace(part), "d")
				n, err := strconv.Atoi(text)
				if err != nil || n < 1 {
					return nil, fmt.Errorf("--to %s: say how many it keeps, like %s=10, for how many days, like %s=30d, or both, like %s=10,30d", v, name, name, name)
				}
				if days {
					p.KeepDays = n
				} else {
					p.Keep = n
				}
			}
		}
		places = append(places, p)
	}
	return places, nil
}

// sendFlags are the flags that parsePlaces reads as places.
func sendFlags(places []database.BackupPlace) string {
	text := ""
	for _, p := range places {
		limits := []string{}
		if p.Keep > 0 {
			limits = append(limits, strconv.Itoa(p.Keep))
		}
		if p.KeepDays > 0 {
			limits = append(limits, strconv.Itoa(p.KeepDays)+"d")
		}
		text += " --to " + p.Destination
		if len(limits) > 0 {
			text += "=" + strings.Join(limits, ",")
		}
	}
	return text
}

func storageCommand() *cobra.Command {
	group := &cobra.Command{
		Use:   "storage",
		Short: "Where backups are kept, and how every app's are doing",
		Args:  cobra.NoArgs,
	}
	list := &cobra.Command{
		Use:     "destinations",
		Aliases: []string{"destination"},
		Short:   "The places backups go to besides the apps' own nodes",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			var all destinationList
			if err := apiJSON("GET", "/storage/destinations", nil, &all); err != nil {
				return err
			}
			if asJSON, _ := cmd.Flags().GetBool("json"); asJSON {
				return printJSON(all)
			}
			return printDestinations(os.Stdout, &all)
		},
	}
	list.Flags().Bool("json", false, "Print JSON")

	add := &cobra.Command{
		Use:   "add <name>",
		Short: "Add outside S3, or the disk of a node",
		Long: `Adds a place to keep backups, once writing, reading and deleting a small
object there worked. It asks for the secret key. Nothing goes there yet: see
"docktrine storage send" and "docktrine backups places".

  docktrine storage destinations add offsite --address https://s3.example.com --bucket backups --access-key AKIA...
  docktrine storage destinations add on-n2 --node n2`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			body, err := destinationFlags(cmd)
			if err != nil {
				return err
			}
			body["name"] = args[0]
			node, _ := cmd.Flags().GetString("node")
			path, _ := cmd.Flags().GetString("path")
			if node != "" {
				if len(body) > 1 {
					return errors.New("give --node, or the address, bucket and key of S3, not both")
				}
				body["kind"], body["node"], body["path"] = database.DestinationNode, node, path
			} else {
				if path != "" {
					return errors.New("--path goes with --node. In a bucket it's --folder")
				}
				if body["address"] == nil || body["bucket"] == nil || body["access_key"] == nil {
					return errors.New("give --address, --bucket and --access-key, or --node for a node's disk")
				}
			}
			var d destinationView
			if err := apiJSON("POST", "/storage/destinations", body, &d); err != nil {
				return err
			}
			d.print(os.Stdout)
			// With those that there are, as send sets all of them
			var all destinationList
			if err := apiJSON("GET", "/storage/destinations", nil, &all); err != nil {
				return err
			}
			fmt.Println("Nothing goes there yet. For every app: docktrine storage send" + sendFlags(append(all.Places, database.BackupPlace{Destination: d.Name})))
			return nil
		},
	}
	addDestinationFlags(add)
	add.Flags().String("node", "", "Use the disk of this node instead of S3, for the apps on other nodes")
	add.Flags().String("path", "", "A directory on it that exists (default "+deploy.NodeDiskDir+", which is made)")

	set := &cobra.Command{
		Use:   "set <name>",
		Short: "Change the keys of outside S3, or where its bucket is now",
		Long: `Changes outside S3 once that works. What you leave out stays. With
--access-key it asks for the secret key, and another --address needs both.
When it has backups, they have to be in the new place already.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			body, err := destinationFlags(cmd)
			if err != nil {
				return err
			}
			if len(body) == 0 {
				return errors.New("say what to change: see --help")
			}
			var d destinationView
			if err := apiJSON("PATCH", destinationPath(args[0]), body, &d); err != nil {
				return err
			}
			d.print(os.Stdout)
			return nil
		},
	}
	addDestinationFlags(set)

	test := &cobra.Command{
		Use:   "test <name>",
		Short: "Write, read and delete a small object there now",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var d destinationView
			if err := apiJSON("POST", destinationPath(args[0])+"/check", nil, &d); err != nil {
				return err
			}
			if d.State != database.DestinationOK {
				return fmt.Errorf("%s doesn't work: %s", d.Name, d.Message)
			}
			fmt.Printf("%s works: wrote, read and deleted a small object\n", d.Name)
			return nil
		},
	}
	remove := &cobra.Command{
		Use:   "remove <name>",
		Short: "Forget a destination. What is stored there stays",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if yes, _ := cmd.Flags().GetBool("yes"); !yes {
				var all destinationList
				if err := apiJSON("GET", "/storage/destinations", nil, &all); err != nil {
					return err
				}
				for _, d := range all.Destinations {
					if d.Name != args[0] {
						continue
					}
					fmt.Fprintf(os.Stderr, "%s has %d backups (%s). They stay there, but Docktrine can't restore them from there any more.\n", d.Name, d.Backups, humanBytes(d.Bytes))
					if d.OnlyHere > 0 {
						fmt.Fprintf(os.Stderr, "%d of them are in no other place.\n", d.OnlyHere)
					}
				}
				if !confirm("Remove " + args[0] + "?") {
					return errors.New("cancelled")
				}
			}
			var done struct{ Message string }
			if err := apiJSON("DELETE", destinationPath(args[0]), nil, &done); err != nil {
				return err
			}
			fmt.Println(done.Message)
			return nil
		},
	}
	remove.Flags().BoolP("yes", "y", false, "Don't ask")
	list.AddCommand(add, set, test, remove)

	send := &cobra.Command{
		Use:   "send",
		Short: "Set where every app's new backups go",
		Long: `Sets where each new backup goes, unless its app says otherwise
("docktrine backups places"): to every --to. ` + destinations.OwnNode + ` is each app's own node.
A place can say how many it keeps, for how many days, or both.

  docktrine storage send --to ` + destinations.OwnNode + ` --to offsite=10,30d`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			to, _ := cmd.Flags().GetStringArray("to")
			if len(to) == 0 {
				return errors.New("say where, with --to")
			}
			places, err := parsePlaces(to)
			if err != nil {
				return err
			}
			var now destinationList
			if err := apiJSON("PUT", "/storage/backups/places", map[string]any{"places": places}, &now); err != nil {
				return err
			}
			fmt.Printf("New backups go to %s\n", placesText(now.Places))
			if len(places) == 1 && places[0].Destination == destinations.OwnNode {
				fmt.Println("WARNING: a backup is lost together with the node that it's a backup of")
			}
			return nil
		},
	}
	send.Flags().StringArray("to", nil, "A destination, or "+destinations.OwnNode+" (repeatable)")

	overview := &cobra.Command{
		Use:   "backups",
		Short: "How every app's backups are doing",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			var all backupStates
			if err := apiJSON("GET", "/storage/backups", nil, &all); err != nil {
				return err
			}
			if asJSON, _ := cmd.Flags().GetBool("json"); asJSON {
				return printJSON(all)
			}
			return printBackupStates(os.Stdout, &all)
		},
	}
	overview.Flags().Bool("json", false, "Print JSON")
	group.AddCommand(list, send, overview)
	return group
}

func addDestinationFlags(cmd *cobra.Command) {
	f := cmd.Flags()
	f.String("address", "", "Address of the storage, https://s3.example.com")
	f.String("bucket", "", "Bucket, which exists already")
	f.String("folder", "", "Folder in it (default docktrine)")
	f.String("region", "", "Region (default us-east-1)")
	f.String("ca-cert", "", "File with the certificate authority of storage with a private certificate; none for the public ones")
	f.String("access-key", "", "Access key")
	f.String("secret-key-file", "", "File with the secret key, or - for standard input, instead of asking")
}

// destinationFlags are the fields of the flags that were given.
func destinationFlags(cmd *cobra.Command) (map[string]any, error) {
	body := map[string]any{}
	for flag, field := range map[string]string{"address": "address", "bucket": "bucket", "folder": "folder", "region": "region", "access-key": "access_key"} {
		if cmd.Flags().Changed(flag) {
			body[field], _ = cmd.Flags().GetString(flag)
		}
	}
	if ca, _ := cmd.Flags().GetString("ca-cert"); ca == "none" {
		body["ca_cert"] = ""
	} else if ca != "" {
		text, err := fileFlag(cmd, "ca-cert")
		if err != nil {
			return nil, err
		}
		body["ca_cert"] = text
	}
	secret, err := fileFlag(cmd, "secret-key-file")
	if err != nil {
		return nil, err
	}
	if secret == "" && body["access_key"] != nil {
		if !stdinIsTerminal() {
			return nil, errors.New("there's no terminal to ask for the secret key on: give --secret-key-file, or - to pipe it in")
		}
		if secret, err = readSecret("Secret key: "); err != nil {
			return nil, err
		}
	}
	if secret = strings.TrimSpace(secret); secret != "" {
		body["secret_key"] = secret
	}
	return body, nil
}

func printDestinations(out io.Writer, all *destinationList) error {
	if len(all.Destinations) == 0 {
		fmt.Fprintln(out, "There are none: if a node is lost, its apps are lost with their backups. See docktrine storage destinations add --help")
		return nil
	}
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tWHERE\tSTATE\tTRIED\tUSED FOR\tBACKUPS\tSIZE")
	for _, d := range all.Destinations {
		tried := "-"
		if d.CheckedAt != nil {
			tried = ago(*d.CheckedAt)
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%d\t%s\n", d.Name, d.where(), d.State, tried, d.usedFor(), d.Backups, humanBytes(d.Bytes))
	}
	if err := w.Flush(); err != nil {
		return err
	}
	for _, d := range all.Destinations {
		if d.State == database.DestinationFailing {
			fmt.Fprintf(out, "\n%s doesn't work: %s. What is there can't be restored until it does\n", d.Name, strings.TrimSuffix(d.Message, "."))
		}
	}
	fmt.Fprintf(out, "\nNew backups go to %s, unless an app says otherwise\n", placesText(all.Places))
	if all.Note != "" {
		fmt.Fprintln(out, all.Note)
	}
	return nil
}

func moment(m *deploy.BackupMoment) string {
	if m == nil {
		return "none"
	}
	return ago(m.At)
}

func printBackupStates(out io.Writer, all *backupStates) error {
	if len(all.Apps) == 0 {
		fmt.Fprintln(out, "No app has a volume or a backup")
		return nil
	}
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "APP\tNODE\tSTATE\tNEWEST\tOFF ITS NODE\tKEPT IN")
	for i := range all.Apps {
		s := &all.Apps[i]
		in := []string{}
		for _, p := range s.Places {
			if p.Newest != nil {
				in = append(in, called(p))
			}
		}
		if len(in) == 0 {
			in = append(in, "-")
		}
		fmt.Fprintf(w, "%s/%s\t%s\t%s\t%s\t%s\t%s\n", s.App, s.Environment, s.Node, s.State, moment(s.Newest), moment(s.NewestOffNode), strings.Join(in, ", "))
	}
	if err := w.Flush(); err != nil {
		return err
	}
	for i := range all.Apps {
		for j, warning := range all.Apps[i].Warnings {
			if j == 0 {
				fmt.Fprintf(out, "\n%s/%s\n", all.Apps[i].App, all.Apps[i].Environment)
			}
			fmt.Fprintln(out, "  "+warning)
		}
	}
	fmt.Fprintf(out, "\nNew backups go to %s, unless an app says otherwise\n", placesText(all.Places))
	return nil
}

func called(p deploy.BackupPlaceState) string {
	if p.Place == destinations.OwnNode {
		return p.Node
	}
	return p.Place
}

func backupsCommand() *cobra.Command {
	target := func(cmd *cobra.Command, env string) (string, string, error) {
		app, env, err := targetEnvironment(cmd, env)
		return app + "/" + env, envPath(app, env) + "/backups", err
	}
	group := &cobra.Command{
		Use:   "backups <environment>",
		Short: "An app's backups: where they are, and whether they can be restored",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			_, path, err := target(cmd, args[0])
			if err != nil {
				return err
			}
			var all backupList
			if err := apiJSON("GET", path, nil, &all); err != nil {
				return err
			}
			if asJSON, _ := cmd.Flags().GetBool("json"); asJSON {
				return printJSON(all)
			}
			return printBackups(os.Stdout, &all, time.Now())
		},
	}
	group.Flags().Bool("json", false, "Print JSON")

	create := &cobra.Command{
		Use:   "create <environment>",
		Short: "Back an app up now. It stops meanwhile",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name, path, err := target(cmd, args[0])
			if err != nil {
				return err
			}
			var b database.Backup
			if err := apiJSON("POST", path, nil, &b); err != nil {
				return err
			}
			if detach, _ := cmd.Flags().GetBool("detach"); detach {
				fmt.Printf("Backing up %s as #%d\n", name, b.ID)
				return nil
			}
			return followBackup(name, path, b.ID)
		},
	}
	create.Flags().Bool("detach", false, "Don't wait for it to finish")

	places := &cobra.Command{
		Use:   "places <environment>",
		Short: "Set where and when an app is backed up",
		Long: `Sets where an app's new backups go: to every --to, instead of where every
app's go. ` + destinations.OwnNode + ` is its own node. A place can say how many it keeps, for how
many days, or both. --daily also takes one every day; the app stops meanwhile.
What you leave out stays.

  docktrine backups places production --to ` + destinations.OwnNode + ` --to offsite=10,30d --daily 03:00
  docktrine backups places production --follow --daily off`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name, path, err := target(cmd, args[0])
			if err != nil {
				return err
			}
			body := map[string]any{}
			to, _ := cmd.Flags().GetStringArray("to")
			follow, _ := cmd.Flags().GetBool("follow")
			if follow && len(to) > 0 {
				return errors.New("give --to or --follow, not both")
			}
			if follow || len(to) > 0 {
				if body["places"], err = parsePlaces(to); err != nil {
					return err
				}
			}
			if daily, _ := cmd.Flags().GetString("daily"); daily == "off" {
				body["daily_at"] = ""
			} else if daily != "" {
				at, err := time.Parse("15:04", daily)
				if err != nil {
					return fmt.Errorf("--daily: %q isn't a time of day like 03:00, or off", daily)
				}
				now := time.Now()
				body["daily_at"] = time.Date(now.Year(), now.Month(), now.Day(), at.Hour(), at.Minute(), 0, 0, now.Location()).UTC().Format("15:04")
			}
			if len(body) == 0 {
				return errors.New("say where with --to, or when with --daily")
			}
			var s deploy.BackupState
			if err := apiJSON("PUT", path+"/places", body, &s); err != nil {
				return err
			}
			fmt.Printf("%s: %s\n", name, planText(&s, time.Now()))
			for _, warning := range s.Warnings {
				fmt.Println("WARNING: " + warning)
			}
			return nil
		},
	}
	places.Flags().StringArray("to", nil, "A destination, or "+destinations.OwnNode+" (repeatable)")
	places.Flags().Bool("follow", false, "Send them where every app's go again")
	places.Flags().String("daily", "", "Also take one every day at this time, like 03:00, in this computer's time zone; off for only before deploys")

	restore := &cobra.Command{
		Use:   "restore <environment> <id>",
		Short: "Replace an app's data with a backup's",
		Long: `Stops the app, replaces its volumes with the backup's and deploys what ran
when it was taken. What was written since is lost. The backup is fetched and
checked first: if it's damaged, nothing changes.

With --node it's restored on another node, as when its own is gone, and the
app moves there. Change node: in docktrine.yaml after that.`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			name, path, err := target(cmd, args[0])
			if err != nil {
				return err
			}
			id, err := backupID(args[1])
			if err != nil {
				return err
			}
			node, _ := cmd.Flags().GetString("node")
			from, _ := cmd.Flags().GetString("from")
			dataOnly, _ := cmd.Flags().GetBool("data-only")
			on := ""
			if node != "" {
				on = " on " + node
			}
			if yes, _ := cmd.Flags().GetBool("yes"); !yes && !confirm(fmt.Sprintf("Replace the data of %s with backup #%d%s? What was written since is lost.", name, id, on)) {
				return errors.New("cancelled")
			}
			var done deploy.RestoreResult
			if err := apiJSON("POST", fmt.Sprintf("%s/%d/restore", path, id), map[string]any{"redeploy": !dataOnly, "node": node, "from": from}, &done); err != nil {
				return err
			}
			fmt.Println(done.Message)
			if done.Deployment != nil {
				return followDeployment(done.Deployment.ID)
			}
			return nil
		},
	}
	restore.Flags().String("node", "", "Restore it on this node (default where the app is)")
	restore.Flags().String("from", "", "Only from this place: a destination, or "+destinations.OwnNode+" for the node it was taken on")
	restore.Flags().Bool("data-only", false, "Keep the version that runs now, and don't move the app")
	restore.Flags().BoolP("yes", "y", false, "Don't ask")

	remove := &cobra.Command{
		Use:   "delete <environment> <id>",
		Short: "Delete a backup from every place",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			name, path, err := target(cmd, args[0])
			if err != nil {
				return err
			}
			id, err := backupID(args[1])
			if err != nil {
				return err
			}
			if yes, _ := cmd.Flags().GetBool("yes"); !yes && !confirm(fmt.Sprintf("Delete backup #%d of %s from every place?", id, name)) {
				return errors.New("cancelled")
			}
			if err := apiJSON("DELETE", fmt.Sprintf("%s/%d", path, id), nil, nil); err != nil {
				return err
			}
			fmt.Printf("Deleted backup #%d\n", id)
			return nil
		},
	}
	remove.Flags().BoolP("yes", "y", false, "Don't ask")
	for _, c := range []*cobra.Command{group, create, places, restore, remove} {
		addAppFlags(c)
	}
	group.AddCommand(create, places, restore, remove)
	return group
}

func backupID(s string) (int64, error) {
	id, err := strconv.ParseInt(strings.TrimPrefix(s, "#"), 10, 64)
	if err != nil || id < 1 {
		return 0, fmt.Errorf("%q isn't the number of a backup (see `docktrine backups <environment>`)", s)
	}
	return id, nil
}

// planText says where and when backups are taken.
func planText(s *deploy.BackupState, now time.Time) string {
	to := []string{}
	for _, p := range s.Places {
		if p.Wanted {
			to = append(to, called(p)+keepText(p.Keep, p.KeepDays))
		}
	}
	text := "new backups go to " + strings.Join(to, ", ")
	if s.DailyAt == "" {
		return text
	}
	if at, err := time.Parse("15:04", s.DailyAt); err == nil {
		now = now.UTC()
		local := time.Date(now.Year(), now.Month(), now.Day(), at.Hour(), at.Minute(), 0, 0, time.UTC).Local()
		text += ", every day at " + local.Format("15:04 MST")
	}
	return text
}

func printBackups(out io.Writer, all *backupList, now time.Time) error {
	if s := all.State; s != nil {
		if s.State == deploy.BackupsDestroyed {
			fmt.Fprintf(out, "%s/%s is destroyed, and its backups are kept\n", s.App, s.Environment)
		} else {
			text := planText(s, now)
			fmt.Fprintln(out, strings.ToUpper(text[:1])+text[1:])
			fmt.Fprintf(out, "Newest that can be restored: %s. Newest off %s: %s\n", moment(s.Newest), s.Node, moment(s.NewestOffNode))
		}
		for _, warning := range s.Warnings {
			fmt.Fprintln(out, "WARNING: "+warning)
		}
		fmt.Fprintln(out)
	}
	if len(all.Backups) == 0 {
		fmt.Fprintln(out, "No backups yet")
		return nil
	}
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tTAKEN\tWHY\tIN\tSIZE")
	for _, b := range all.Backups {
		in := []string{}
		switch {
		case b.Status == database.BackupSucceeded:
			in = append(in, b.Server)
		case b.Status != database.BackupElsewhere:
			in = append(in, b.Status)
		case b.Message != "":
			in = append(in, b.Server+" (failed)")
		}
		for _, c := range b.Copies {
			if c.Status == database.CopySucceeded {
				in = append(in, c.Destination)
			} else {
				in = append(in, c.Destination+" ("+c.Status+")")
			}
		}
		fmt.Fprintf(w, "#%d\t%s\t%s\t%s\t%s\n", b.ID, ago(b.CreatedAt), b.Reason, strings.Join(in, ", "), humanBytes(b.Size))
	}
	return w.Flush()
}

// followBackup waits until a backup is in all its places, or failed.
func followBackup(name, path string, id int64) error {
	fmt.Printf("Backing up %s as #%d\n", name, id)
	for {
		var all backupList
		if err := apiJSON("GET", path, nil, &all); err != nil {
			return err
		}
		var b *database.Backup
		for i := range all.Backups {
			if all.Backups[i].ID == id {
				b = &all.Backups[i]
			}
		}
		if b == nil {
			return fmt.Errorf("backup #%d is gone", id)
		}
		running := b.Status == database.BackupRunning
		failed := []string{}
		in := []string{}
		if b.Status == database.BackupSucceeded {
			in = append(in, b.Server)
		} else if b.Status == database.BackupElsewhere && b.Message != "" {
			failed = append(failed, b.Message)
		}
		for _, c := range b.Copies {
			switch c.Status {
			case database.CopyRunning:
				running = true
			case database.CopyFailed:
				failed = append(failed, "it isn't in "+c.Destination+": "+c.Message)
			case database.CopySucceeded:
				in = append(in, c.Destination)
			}
		}
		switch {
		case running:
			time.Sleep(time.Second)
			continue
		case b.Status == database.BackupFailed:
			return fmt.Errorf("backup #%d failed: %s", id, b.Message)
		}
		fmt.Printf("Backup #%d is in %s\n", id, strings.Join(in, ", "))
		if len(failed) > 0 {
			return errors.New(strings.Join(failed, "; "))
		}
		return nil
	}
}
