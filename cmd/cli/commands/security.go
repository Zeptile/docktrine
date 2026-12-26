package commands

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"
)

// docktrine security: what an app's containers may do, and trying a stricter
// profile (/apps/:app/:env/security).

func init() {
	security := &cobra.Command{
		Use:   "security",
		Short: "See an app's security profile, or try a stricter one",
	}

	show := &cobra.Command{
		Use:   "show <app> <env>",
		Short: "The profile it runs with, its nodes' minimum, and the latest try",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if asJSON, _ := cmd.Flags().GetBool("json"); asJSON {
				var raw json.RawMessage
				if err := apiJSON("GET", envPath(args[0], args[1])+"/security", nil, &raw); err != nil {
					return err
				}
				fmt.Println(string(raw))
				return nil
			}
			var v deploy.SecurityView
			if err := apiJSON("GET", envPath(args[0], args[1])+"/security", nil, &v); err != nil {
				return err
			}
			printSecurity(os.Stdout, &v)
			return nil
		},
	}
	show.Flags().Bool("json", false, "Print JSON")

	try := &cobra.Command{
		Use:   "try <app> <env> <default|strict>",
		Short: "Run what's deployed with a stricter profile, and go back if that doesn't work",
		Long: `Deploys the version that runs with the profile, watches its health and
restarts for a few minutes, then keeps the profile or puts the old one back,
saying what got in the way as far as the app's log tells.

It first compares the app's volumes with the user it will have: an app that
can't save anything may still look healthy. The server does the watching, so
it goes on when this command is stopped.

  docktrine security try shop production strict --user 101 --writable /run
  docktrine security try shop production strict --service "db=user: 70, writable: [/run/postgresql]"
  docktrine security try shop production default --sandbox gvisor
  docktrine security try shop production strict --check   # change nothing`,
		Args: cobra.ExactArgs(3),
		RunE: runTry,
	}
	try.Flags().String("user", "", "The user it runs as, a name or number")
	try.Flags().StringSlice("writable", nil, "Directories that stay writable under strict")
	try.Flags().Int64("pids", 0, "Processes and threads it may have")
	try.Flags().StringSlice("cap-add", nil, "Capabilities it gets back")
	try.Flags().String("sandbox", "", "gvisor: run it in gVisor, which its nodes need to have")
	try.Flags().StringArray("service", nil, "One service of a compose app: name=profile, or name=its settings as in docktrine.yaml")
	try.Flags().Int("minutes", deploy.DefaultTrialMinutes, "How long to watch it")
	try.Flags().Bool("check", false, "Only say what it would do")
	try.Flags().Bool("anyway", false, "Also when it couldn't write to files in its volumes")
	try.Flags().BoolP("yes", "y", false, "Don't ask for confirmation")

	security.AddCommand(show, try)
	rootCmd.AddCommand(security)
}

// trySecurity is the profile the flags of `security try` ask for.
func trySecurity(cmd *cobra.Command, profile string) (*manifest.Security, error) {
	s := &manifest.Security{Profile: profile}
	s.User, _ = cmd.Flags().GetString("user")
	s.Writable, _ = cmd.Flags().GetStringSlice("writable")
	s.Pids, _ = cmd.Flags().GetInt64("pids")
	s.CapAdd, _ = cmd.Flags().GetStringSlice("cap-add")
	s.Sandbox, _ = cmd.Flags().GetString("sandbox")
	services, _ := cmd.Flags().GetStringArray("service")
	for _, v := range services {
		name, setting, ok := strings.Cut(v, "=")
		if !ok || name == "" || setting == "" {
			return nil, fmt.Errorf("--service %q must be name=profile or name=settings", v)
		}
		if strings.Contains(setting, ":") && !strings.HasPrefix(strings.TrimSpace(setting), "{") {
			setting = "{" + setting + "}"
		}
		var own manifest.Security
		if err := yaml.Unmarshal([]byte(setting), &own); err != nil {
			return nil, fmt.Errorf("--service %s: %w", name, err)
		}
		if s.Services == nil {
			s.Services = map[string]manifest.Security{}
		}
		s.Services[name] = own
	}
	return s, s.Validate()
}

type tryResult struct {
	Plan  deploy.TrialPlan        `json:"plan"`
	Trial *database.SecurityTrial `json:"trial"`
}

func runTry(cmd *cobra.Command, args []string) error {
	app, env := args[0], args[1]
	s, err := trySecurity(cmd, args[2])
	if err != nil {
		return err
	}
	minutes, _ := cmd.Flags().GetInt("minutes")
	check, _ := cmd.Flags().GetBool("check")
	anyway, _ := cmd.Flags().GetBool("anyway")
	yes, _ := cmd.Flags().GetBool("yes")

	path := envPath(app, env) + "/security/try"
	req := deploy.TrialRequest{Security: *s, Minutes: minutes, DryRun: true}
	fmt.Fprintf(os.Stderr, "Looking at what %s/%s runs...\n", app, env)
	var res tryResult
	if err := apiJSON("POST", path, req, &res); err != nil {
		return err
	}
	printTrialPlan(os.Stdout, &res.Plan)
	if len(res.Plan.Blocked) > 0 {
		return fmt.Errorf("it can't be tried like this")
	}
	if check {
		return nil
	}
	if len(res.Plan.Volumes) > 0 && !anyway {
		if yes || !confirm("Its health may not show that it can't save something. Try it anyway?") {
			return fmt.Errorf("not tried: give the files to that user first, or pass --anyway")
		}
		anyway = true
	} else if !yes && !confirm(fmt.Sprintf("Try it on %s/%s now?", app, env)) {
		return fmt.Errorf("aborted")
	}
	req.DryRun, req.Anyway = false, anyway
	if err := apiJSON("POST", path, req, &res); err != nil {
		return err
	}
	fmt.Printf("Deploying it (deployment #%d)\n", res.Trial.DeploymentID)
	if err := followDeployment(res.Trial.DeploymentID); err != nil {
		fmt.Println(err)
	}
	trial, err := followTrial(app, env, res.Trial.ID)
	if err != nil {
		return err
	}
	printTrial(os.Stdout, trial)
	if trial.State != database.TrialKept {
		return fmt.Errorf("the %s profile wasn't kept as the environment's", trial.Security.Profile)
	}
	lines, err := yaml.Marshal(map[string]manifest.Security{"security": trial.Security})
	if err != nil {
		return err
	}
	fmt.Printf("\nPut it in docktrine.yaml too, under %s, as a security: there that differs undoes it:\n\n  %s", env,
		strings.TrimSuffix(strings.ReplaceAll(string(lines), "\n", "\n  "), "  "))
	return nil
}

// followTrial says how a trial goes, and returns it once it has ended.
func followTrial(app, env string, id int64) (*database.SecurityTrial, error) {
	state := database.TrialDeploying
	for {
		var v deploy.SecurityView
		if err := apiJSON("GET", envPath(app, env)+"/security", nil, &v); err != nil {
			return nil, err
		}
		if v.Trial == nil || v.Trial.ID != id {
			return nil, fmt.Errorf("another try has started meanwhile: docktrine security show %s %s", app, env)
		}
		if !v.Trial.Active() {
			return v.Trial, nil
		}
		if v.Trial.State != state {
			state = v.Trial.State
			switch state {
			case database.TrialWatching:
				fmt.Printf("Watching it until %s\n", v.Trial.Until.Local().Format(time.TimeOnly))
			case database.TrialGoingBack:
				fmt.Printf("%s Putting back what ran before...\n", v.Trial.Message)
			}
		}
		time.Sleep(2 * time.Second)
	}
}

func printTrialPlan(w io.Writer, p *deploy.TrialPlan) {
	fmt.Fprintf(w, "%s/%s: %s -> %s, watched for %d min\n", p.App, p.Environment, p.From.Describe(), p.To.Describe(), p.Minutes)
	if p.Gap != "" {
		fmt.Fprintf(w, "  It's down for a moment, and again if it goes back: %s.\n", p.Gap)
	}
	for _, v := range p.Volumes {
		fmt.Fprintf(w, "  Volume: %s\n", v)
	}
	for _, n := range p.Notes {
		fmt.Fprintf(w, "  Note: %s\n", n)
	}
	for _, b := range p.Blocked {
		fmt.Fprintf(w, "  First: %s\n", b)
	}
}

func printTrial(w io.Writer, t *database.SecurityTrial) {
	what := map[string]string{
		database.TrialDeploying: "being deployed", database.TrialWatching: "being watched", database.TrialGoingBack: "going back",
		database.TrialKept: "kept", database.TrialPutBack: "put back", database.TrialFailed: "NOT PUT BACK", database.TrialUnsure: "not known to work",
	}[t.State]
	fmt.Fprintf(w, "%s: %s", t.Security.Describe(), what)
	if t.Message != "" {
		fmt.Fprintf(w, ". %s", t.Message)
	}
	fmt.Fprintln(w)
	for _, r := range t.Reasons {
		if r.Service != "" {
			r.Text = r.Service + ": " + r.Text
		}
		fmt.Fprintf(w, "  - %s\n", r.Text)
		if r.Add != "" {
			fmt.Fprintf(w, "      %s\n", r.Add)
		}
	}
	if len(t.Reasons) == 0 && (t.State == database.TrialPutBack || t.State == database.TrialFailed) {
		fmt.Fprintf(w, "  Its log doesn't say why in a way that's understood here: see deployment #%d's\n", t.DeploymentID)
	}
}

func printSecurity(w io.Writer, v *deploy.SecurityView) {
	name := v.App + "/" + v.Environment
	if v.Running == nil {
		fmt.Fprintf(w, "%s: nothing deployed\n", name)
	} else {
		fmt.Fprintf(w, "%s: %s\n", name, v.Running.Describe())
	}
	if v.Security != nil && v.Running != nil && v.Security.Describe() != v.Running.Describe() {
		fmt.Fprintf(w, "  Its next deploy without security: gets %s\n", v.Security.Describe())
	}
	for _, n := range v.Nodes {
		if n.Minimum == manifest.ProfileDocker {
			fmt.Fprintf(w, "  %s has no minimum\n", n.Node)
			continue
		}
		state := "it's within that"
		if len(n.Below) > 0 {
			state = "it " + strings.Join(n.Below, "; it ") + ", so its next deploy there needs host access"
		} else if n.Unknown {
			state = "whether its compose file goes below is known from its next deploy on"
		}
		fmt.Fprintf(w, "  %s has %s as its minimum: %s\n", n.Node, n.Minimum, state)
	}
	if v.Trial != nil {
		fmt.Fprintf(w, "Tried %s by %s: ", v.Trial.CreatedAt.Local().Format(time.DateTime), v.Trial.CreatedBy)
		printTrial(w, v.Trial)
	}
}

// minimumCommand is `docktrine nodes minimum`.
func minimumCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "minimum <name> [docker|default|strict]",
		Short: "The security profile that deploys on a node need host access to go below",
		Long: `Without a profile, shows the node's minimum and the environments that run
there below it. --for asks about another profile, before raising it.

Raising it restarts nothing: what runs below it keeps running, and is held to
it at its next deploy. docker is no minimum, and lowering it asks to confirm.

  docktrine nodes minimum n1
  docktrine nodes minimum n1 --for strict
  docktrine nodes minimum n1 strict`,
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			path := "/nodes/" + url.PathEscape(args[0]) + "/minimum"
			var m struct {
				Node    string                `json:"node"`
				Minimum string                `json:"minimum"`
				Profile string                `json:"profile"`
				Below   []deploy.BelowProfile `json:"below"`
			}
			if len(args) == 2 {
				if err := apiJSON("PUT", path, map[string]string{"minimum": args[1]}, &m); err != nil {
					return err
				}
			} else {
				profile, _ := cmd.Flags().GetString("for")
				if profile != "" {
					path += "?profile=" + url.QueryEscape(profile)
				}
				if err := apiJSON("GET", path, nil, &m); err != nil {
					return err
				}
			}
			if m.Minimum == manifest.ProfileDocker {
				fmt.Printf("%s: no minimum (docker)\n", m.Node)
			} else {
				fmt.Printf("%s: the minimum is %s\n", m.Node, m.Minimum)
			}
			printBelow(os.Stdout, m.Profile, m.Below)
			return nil
		},
	}
	cmd.Flags().String("for", "", "List what runs below this profile instead")
	return cmd
}

func printBelow(w io.Writer, profile string, below []deploy.BelowProfile) {
	if profile == manifest.ProfileDocker {
		return
	}
	if len(below) == 0 {
		fmt.Fprintf(w, "  Nothing deployed there is below %s.\n", profile)
		return
	}
	fmt.Fprintf(w, "  Below %s, and running on as it is until its next deploy, which needs host access then:\n", profile)
	for _, b := range below {
		what := strings.Join(b.What, "; ")
		if b.Unknown {
			what = strings.TrimPrefix(what+"; ", "; ") + "what its compose file asks for is known from its next deploy on"
		}
		fmt.Fprintf(w, "    %s/%s: %s\n", b.App, b.Environment, cmp.Or(what, "?"))
	}
}
