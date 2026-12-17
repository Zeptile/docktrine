package commands

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/spf13/cobra"
)

// docktrine routes balance: an app route's load balancing without a deploy
// (PATCH /routes/{id}/balancing).

type balancingPlan struct {
	App      string             `json:"app"`
	Env      string             `json:"env"`
	RouteID  int64              `json:"route_id"`
	Settings manifest.Balancing `json:"settings"`
	File     manifest.Balancing `json:"file"`
	Keys     []string           `json:"keys"`
	YAML     string             `json:"yaml"`
	By       string             `json:"by"`
	At       *time.Time         `json:"at"`
	Action   string             `json:"action"`
	Route    *lb.Route          `json:"route"`
	DryRun   bool               `json:"dry_run"`
	Loaded   bool               `json:"loaded"`
	Notes    []string           `json:"notes"`
}

var balanceReset []string

func init() {
	cmd := &cobra.Command{
		Use:   "balance <id|name>",
		Short: "Show or change an app route's load balancing, without a deploy",
		Long: `Shows or changes the load balancing of an app's HTTP route (its name is
app/env). Flags left out stay as they are; --reset puts a setting back to
what docktrine.yaml says (sticky, health.interval, ... or all). Replicas and
nodes change with docktrine scale.

The change applies now and stays through rollbacks, scaling and replaced
replicas, but the next deploy goes back to docktrine.yaml: the yaml printed
keeps it there. Needs the deploy permission on the environment.

  docktrine routes balance shop/prod
  docktrine routes balance shop/prod --sticky cookie --max-requests 100 --dry-run
  docktrine routes balance shop/prod --reset all`,
		Args: cobra.ExactArgs(1),
		RunE: balanceRoute,
	}
	f := cmd.Flags()
	f.String("balance", "", "round_robin, least_conn, random_two or first")
	f.String("sticky", "", "off, cookie or client_ip")
	f.Int("max-requests", 0, "Requests in flight to each replica; 0 is no limit")
	f.StringSlice("retry-methods", nil, "Methods tried again on another replica after they were sent")
	f.String("retry-duration", "", "How long to keep trying, e.g. 5s")
	f.String("health-interval", "", "Time between the gateway's checks, e.g. 2s")
	f.String("health-timeout", "", "How long a check may take, e.g. 2s")
	f.Int("health-fall", 0, "Failures in a row before a replica is out")
	f.Int("health-rise", 0, "Successes in a row before it's back")
	f.String("health-status", "", "What a healthy replica answers: 200, or a class like 2xx")
	f.String("drain", "", "How long a stopping replica drains, e.g. 10s")
	f.StringSliceVar(&balanceReset, "reset", nil, "Settings to put back to docktrine.yaml's, repeatable; all for every one")
	f.BoolVar(&routesDryRun, "dry-run", false, "Only say what would change")
	routesCmd.AddCommand(cmd)
}

// balancePatch is the PATCH body for the flags given, or nil for none.
func balancePatch(cmd *cobra.Command) (map[string]any, error) {
	f := cmd.Flags()
	patch := map[string]any{}
	sub := func(key string) map[string]any {
		if m, ok := patch[key].(map[string]any); ok {
			return m
		}
		m := map[string]any{}
		patch[key] = m
		return m
	}
	for _, r := range balanceReset {
		switch k, sk, nested := strings.Cut(r, "."); {
		case r == "all":
			for _, k := range []string{"balance", "sticky", "max_requests", "drain"} {
				patch[k] = nil
			}
			for _, k := range []string{"methods", "duration"} {
				sub("retries")[k] = nil
			}
			for _, k := range []string{"interval", "timeout", "fall", "rise", "status"} {
				sub("health")[k] = nil
			}
		case nested:
			sub(k)[sk] = nil
		default:
			patch[k] = nil
		}
	}
	str := func(flag, key, sk string) {
		if !f.Changed(flag) {
			return
		}
		v, _ := f.GetString(flag)
		if sk != "" {
			sub(key)[sk] = v
		} else {
			patch[key] = v
		}
	}
	num := func(flag, key, sk string) {
		if !f.Changed(flag) {
			return
		}
		v, _ := f.GetInt(flag)
		if sk != "" {
			sub(key)[sk] = v
		} else {
			patch[key] = v
		}
	}
	str("balance", "balance", "")
	str("sticky", "sticky", "")
	num("max-requests", "max_requests", "")
	if f.Changed("retry-methods") {
		v, _ := f.GetStringSlice("retry-methods")
		for i := range v {
			v[i] = strings.ToUpper(v[i])
		}
		sub("retries")["methods"] = v
	}
	str("retry-duration", "retries", "duration")
	str("health-interval", "health", "interval")
	str("health-timeout", "health", "timeout")
	num("health-fall", "health", "fall")
	num("health-rise", "health", "rise")
	str("health-status", "health", "status")
	str("drain", "drain", "")
	if len(patch) == 0 {
		if routesDryRun {
			return nil, fmt.Errorf("--dry-run goes with a change")
		}
		return nil, nil
	}
	return patch, nil
}

func balanceRoute(cmd *cobra.Command, args []string) error {
	patch, err := balancePatch(cmd)
	if err != nil {
		return err
	}
	r, err := findRoute(args[0])
	if err != nil {
		return err
	}
	path := "/routes/" + strconv.FormatInt(r.ID, 10) + "/balancing"
	var p balancingPlan
	if patch == nil {
		err = apiJSON("GET", path, nil, &p)
	} else {
		if routesDryRun {
			path += "?dry_run=true"
		}
		err = apiJSON("PATCH", path, patch, &p)
	}
	if err != nil {
		return err
	}
	if routesJSON {
		return printJSON(p)
	}
	switch {
	case patch == nil:
	case p.Action == "none":
		fmt.Println("Nothing to change.")
	case p.DryRun:
		fmt.Printf("Would change the load balancing of %s/%s:\n", p.App, p.Env)
	default:
		fmt.Printf("Changed the load balancing of %s/%s:\n", p.App, p.Env)
	}
	printBalancing(p)
	if patch != nil && !p.DryRun && p.Action != "none" && !p.Loaded {
		fmt.Println("Pending: the load balancer hasn't loaded it yet (paused or unreachable); see docktrine lb status")
	}
	return nil
}

func printBalancing(p balancingPlan) {
	s, f := p.Settings, p.File
	row := func(key, now, file string) {
		mark := ""
		if slices.Contains(p.Keys, key) {
			mark = "   (docktrine.yaml: " + file + ")"
		}
		fmt.Printf("  %-17s %s%s\n", key, now, mark)
	}
	row("balance", s.Balance, f.Balance)
	row("sticky", s.Sticky, f.Sticky)
	row("max_requests", strconv.Itoa(*s.MaxRequests), strconv.Itoa(*f.MaxRequests))
	row("retries.methods", strings.Join(s.Retries.Methods, ","), strings.Join(f.Retries.Methods, ","))
	row("retries.duration", s.Retries.Duration, f.Retries.Duration)
	row("health.interval", s.Health.Interval, f.Health.Interval)
	row("health.timeout", s.Health.Timeout, f.Health.Timeout)
	row("health.fall", strconv.Itoa(s.Health.Fall), strconv.Itoa(f.Health.Fall))
	row("health.rise", strconv.Itoa(s.Health.Rise), strconv.Itoa(f.Health.Rise))
	row("health.status", s.Health.Status, f.Health.Status)
	row("drain", s.Drain, f.Drain)
	if p.At != nil && len(p.Keys) > 0 {
		fmt.Printf("Changed by %s at %s, without a deploy.\n", p.By, p.At.Local().Format(time.DateTime))
	}
	for _, n := range p.Notes {
		fmt.Printf("Note: %s\n", n)
	}
	if p.YAML != "" {
		fmt.Printf("\nTo keep it, in docktrine.yaml:\n\n%s", p.YAML)
	}
}
