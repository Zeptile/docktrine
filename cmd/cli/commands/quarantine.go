package commands

import (
	"fmt"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/spf13/cobra"
)

// docktrine quarantine: cutting an app off without destroying what it can
// tell (/apps/:app/:env/quarantine).

func init() {
	quarantine := &cobra.Command{
		Use:   "quarantine <app> <env>",
		Short: "Cut an app off, and keep it as it is to look at",
		Long: `For an app that may have been taken over. Its routes stop, and its
containers are paused and leave every network, on every node. Their memory
and files stay as they were. Until it's lifted, deploys, restarts, scaling,
backups and restores are refused, and lost replicas aren't replaced.

A node that can't be reached is said, and finished when it's back.
"quarantine show" lists what was done, and what the app could read: what to
rotate, which works during the quarantine. "quarantine lift" ends it.

  docktrine quarantine shop production --reason "odd outgoing traffic"
  docktrine quarantine show shop production
  docktrine quarantine lift shop production --deploy`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			reason, _ := cmd.Flags().GetString("reason")
			if yes, _ := cmd.Flags().GetBool("yes"); !yes && !confirm(fmt.Sprintf("Put %s/%s in quarantine? It's down until that's lifted.", args[0], args[1])) {
				return fmt.Errorf("aborted")
			}
			var v deploy.QuarantineView
			if err := apiJSON("POST", envPath(args[0], args[1])+"/quarantine", map[string]string{"reason": reason}, &v); err != nil {
				return err
			}
			fmt.Print(describeQuarantine(&v))
			return nil
		},
	}
	quarantine.Flags().String("reason", "", "Why, for whoever looks at it next")
	quarantine.Flags().BoolP("yes", "y", false, "Don't ask for confirmation")

	show := &cobra.Command{
		Use:   "show <app> <env>",
		Short: "What a quarantine did, and what the app could read",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if asJSON, _ := cmd.Flags().GetBool("json"); asJSON {
				var raw any
				if err := apiJSON("GET", envPath(args[0], args[1])+"/quarantine", nil, &raw); err != nil {
					return err
				}
				return printJSON(raw)
			}
			var v deploy.QuarantineView
			if err := apiJSON("GET", envPath(args[0], args[1])+"/quarantine", nil, &v); err != nil {
				return err
			}
			fmt.Print(describeQuarantine(&v))
			return nil
		},
	}
	show.Flags().Bool("json", false, "Print JSON")

	lift := &cobra.Command{
		Use:   "lift <app> <env>",
		Short: "End a quarantine",
		Long: `With --deploy, what the app ran is deployed again from its image, with its
secrets as they are now. The containers in quarantine are removed without
running again: what they had in memory and in their own files is gone.
Volumes stay, as the app left them. The quarantine ends when the deploy
succeeds.

With --resume, the same containers go on from where they were paused, with
whatever got into them, and the secrets they had.

Without either it asks. The API key's owner may have to approve it.`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			clean, _ := cmd.Flags().GetBool("deploy")
			resume, _ := cmd.Flags().GetBool("resume")
			app, env := args[0], args[1]
			if !clean && !resume {
				clean = confirm(fmt.Sprintf("Deploy %s/%s again from its image? What was in quarantine is removed.", app, env))
				if !clean && !confirm("Let the same containers go on instead, with whatever got into them?") {
					return fmt.Errorf("aborted: pass --deploy or --resume")
				}
			}
			how := "resume"
			if clean {
				how = "deploy"
			}
			var res struct {
				deploy.QuarantineView
				Deployment *database.Deployment `json:"deployment"`
			}
			if err := apiJSON("POST", envPath(app, env)+"/quarantine/lift", map[string]string{"how": how}, &res); err != nil {
				return err
			}
			if res.Deployment == nil {
				fmt.Print(describeQuarantine(&res.QuarantineView))
				return nil
			}
			fmt.Printf("Deploying %s/%s again (deployment #%d)\n", app, env, res.Deployment.ID)
			if err := followDeployment(res.Deployment.ID); err != nil {
				return fmt.Errorf("%w; %s/%s stays in quarantine", err, app, env)
			}
			return nil
		},
	}
	lift.Flags().Bool("deploy", false, "Deploy it again from its image, and remove what was in quarantine")
	lift.Flags().Bool("resume", false, "Let the same containers go on")
	lift.MarkFlagsMutuallyExclusive("deploy", "resume")

	quarantine.AddCommand(show, lift)
	rootCmd.AddCommand(quarantine)
}

// describeQuarantine says what was done, what's left, and what to rotate.
func describeQuarantine(v *deploy.QuarantineView) string {
	var b strings.Builder
	name := v.App + "/" + v.Environment
	q := v.Quarantine
	switch {
	case q == nil:
		fmt.Fprintf(&b, "%s isn't in quarantine.\n", name)
	case q.State == database.QuarantineLifting:
		fmt.Fprintf(&b, "%s's quarantine was lifted by %s; what's left is done when it can be.\n", name, q.LiftedBy)
	case q.State == database.QuarantineDeploying:
		fmt.Fprintf(&b, "%s is in quarantine until its clean deploy succeeds.\n", name)
	default:
		fmt.Fprintf(&b, "%s is in quarantine since %s, by %s", name, q.At.Local().Format(time.DateTime), q.By)
		if q.Reason != "" {
			fmt.Fprintf(&b, ": %s", q.Reason)
		}
		b.WriteString("\n")
	}
	if q != nil {
		lifting := q.State == database.QuarantineLifting
		switch {
		case q.RoutesError != "":
			fmt.Fprintf(&b, "  routes: NOT DONE, and tried again: %s\n", q.RoutesError)
		case q.RoutesDone && !lifting:
			b.WriteString("  routes: stopped\n")
		}
		for _, n := range q.Nodes {
			if !n.Done {
				why := n.Error
				if why == "" {
					why = "it wasn't looked at yet"
				}
				fmt.Fprintf(&b, "  %s: NOT DONE, and finished when it can be: %s\n", n.Server, why)
			}
			for _, c := range n.Containers {
				if lifting {
					break
				}
				fmt.Fprintf(&b, "  %s: %s is %s", n.Server, c.Name, c.State)
				if c.State == "exited" && c.Running {
					b.WriteString(" (it ended or its node restarted: its memory is gone, its files aren't)")
				}
				b.WriteString("\n")
			}
			if n.Done && len(n.Containers) == 0 {
				fmt.Fprintf(&b, "  %s: it has no containers there\n", n.Server)
			}
		}
	}
	r := v.Reads
	b.WriteString("\nWhat it could read, to rotate if it was taken over:\n")
	if len(r.Secrets) > 0 {
		fmt.Fprintf(&b, "  secrets (docktrine secrets set %s --app %s KEY=...): %s\n", r.SecretsOf, v.App, strings.Join(r.Secrets, ", "))
	}
	for _, d := range r.Databases {
		fmt.Fprintf(&b, "  the database %s, by %s: docktrine db rotate %s %s\n", d.Database, d.Secret, d.Database, name)
	}
	for _, l := range r.Links {
		fmt.Fprintf(&b, "  the private service of %s\n", l)
	}
	for _, a := range r.Node {
		fmt.Fprintf(&b, "  its node: %s\n", a)
	}
	if len(r.Secrets)+len(r.Databases)+len(r.Links)+len(r.Node) == 0 {
		b.WriteString("  no secrets, databases or links\n")
	}
	if !r.NodeKnown {
		b.WriteString("  whether it reaches its node is only known once its containers were looked at, in quarantine\n")
	}
	b.WriteString("  and whatever its docktrine.yaml or compose file has in it\n")
	return b.String()
}
