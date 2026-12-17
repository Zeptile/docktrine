package deploy

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/manifest"
)

// Load balancing settings of an app's HTTP route, changed without a deploy.
// They're kept with the environment (environments.balancing) as what
// differs from its deployment, and put on top of it whenever its routes are
// written again (a rollback, a scale, a replaced replica), until the next
// deploy of docktrine.yaml drops them. Design: "Policies" in
// docs/roadmap/load-balancer.md.

// BalancingPlan is an app route's load balancing, and what a change did or
// would do with dry_run.
type BalancingPlan struct {
	App string `json:"app"`
	Env string `json:"env"`
	// The route it's on; 0 when its hostnames aren't on the load balancer
	RouteID int64 `json:"route_id"`
	// What applies now, every setting with its default filled in
	Settings manifest.Balancing `json:"settings"`
	// What the deployed docktrine.yaml says, defaults filled in
	File manifest.Balancing `json:"file"`
	// Only what differs from the file, and those keys ("health.interval")
	Changed manifest.Balancing `json:"changed"`
	Keys    []string           `json:"keys"`
	// The part of docktrine.yaml that keeps them; "" when nothing differs
	YAML string `json:"yaml,omitempty"`
	// Who changed them last, and when
	By string     `json:"by,omitempty"`
	At *time.Time `json:"at,omitempty"`
	// With a change: update or none
	Action string    `json:"action,omitempty"`
	Before *lb.Route `json:"before,omitempty"`
	Route  *lb.Route `json:"route,omitempty"`
	DryRun bool      `json:"dry_run"`
	Loaded bool      `json:"loaded"`
	// Things to know: one replica, drain, the next deploy
	Notes []string `json:"notes"`
}

// balancedSpec is spec with its environment's changed load balancing on
// top, or spec when there's none.
func (d *Deployer) balancedSpec(spec *manifest.Spec) *manifest.Spec {
	e, err := d.db.GetEnvironment(spec.App, spec.Environment)
	if err != nil || e == nil || e.Balancing == nil {
		return spec
	}
	return spec.WithBalancing(e.Balancing.Settings)
}

// deployedSpec is an environment's current deployment's spec.
func (d *Deployer) deployedSpec(env *database.Environment) (*manifest.Spec, error) {
	if env.CurrentDeploymentID == nil {
		return nil, fmt.Errorf("%s/%s has no successful deployment yet", env.App, env.Name)
	}
	dep, err := d.db.GetDeployment(*env.CurrentDeploymentID)
	if err != nil {
		return nil, err
	}
	if dep == nil || dep.Spec == nil {
		return nil, fmt.Errorf("%s/%s: its current deployment has no spec", env.App, env.Name)
	}
	return dep.Spec, nil
}

// EnvironmentRoute is the generated HTTP route of an environment, or nil.
func (d *Deployer) EnvironmentRoute(env *database.Environment) (*lb.Route, error) {
	routes, err := d.db.ListLBEnvironmentRoutes(env.ID)
	if err != nil {
		return nil, err
	}
	for i := range routes {
		if routes[i].Kind == lb.KindHTTP {
			return &routes[i], nil
		}
	}
	return nil, nil
}

// Balancing is an environment's load balancing as it is.
func (d *Deployer) Balancing(env *database.Environment) (*BalancingPlan, error) {
	spec, err := d.deployedSpec(env)
	if err != nil {
		return nil, err
	}
	file := spec.Balancing().Over(manifest.DefaultBalancing())
	current := file
	if env.Balancing != nil {
		current = env.Balancing.Settings.Over(file)
	}
	p := d.balancingPlan(env, spec, file, current)
	if env.Balancing != nil {
		p.By, p.At = env.Balancing.By, &env.Balancing.At
	}
	if r, err := d.EnvironmentRoute(env); err == nil && r != nil {
		p.RouteID = r.ID
	}
	return p, nil
}

func (d *Deployer) balancingPlan(env *database.Environment, spec *manifest.Spec, file, current manifest.Balancing) *BalancingPlan {
	changed, keys := current.Diff(file)
	p := &BalancingPlan{App: env.App, Env: env.Name, Settings: current, File: file, Changed: changed, Keys: keys,
		YAML: changed.YAML(env.Name), Notes: []string{}}
	if !spec.ReplicaKeys().Replicated() {
		p.Notes = append(p.Notes, "it runs one replica: the gateway balances nothing until it has more (docktrine scale), and these settings are kept for then")
	}
	if len(keys) > 0 {
		p.Notes = append(p.Notes, "the next deploy of docktrine.yaml goes back to what it says; put the yaml in it to keep them")
	}
	return p
}

// SetBalancing changes an environment's load balancing with a JSON patch
// (Balancing.Patch: null puts back what the file says), checks it as a
// deploy would, and loads the route. dry_run only says what would change.
func (d *Deployer) SetBalancing(ctx context.Context, env *database.Environment, patch []byte, by string, dryRun bool) (*BalancingPlan, error) {
	if env.IsPreview {
		return nil, fmt.Errorf("previews run one replica, with no load balancing settings")
	}
	if !dryRun {
		if err := d.claim(env.App, env.Name, "its load balancing is changing"); err != nil {
			return nil, err
		}
		defer d.release(env.App, env.Name)
		// Read again, now that nothing else changes it
		fresh, err := d.db.GetEnvironment(env.App, env.Name)
		if err != nil {
			return nil, err
		}
		if fresh == nil {
			return nil, fmt.Errorf("%s/%s doesn't exist", env.App, env.Name)
		}
		env = fresh
	}
	spec, err := d.deployedSpec(env)
	if err != nil {
		return nil, err
	}
	if len(spec.Hostnames) == 0 {
		return nil, fmt.Errorf("%s/%s has no hostnames, so no HTTP route to balance", env.App, env.Name)
	}
	file := spec.Balancing().Over(manifest.DefaultBalancing())
	current := file
	if env.Balancing != nil {
		current = env.Balancing.Settings.Over(file)
	}
	next, err := current.Patch(patch, file)
	if err != nil {
		return nil, err
	}
	changed, keys := next.Diff(file)
	// As a deploy would check it: docktrine.yaml's rules, then the load
	// balancer's
	balanced := spec.WithBalancing(changed)
	if err := balanced.Validate(); err != nil {
		return nil, err
	}
	before, err := d.EnvironmentRoute(env)
	if err != nil {
		return nil, err
	}
	if before == nil {
		return nil, fmt.Errorf("%s/%s's hostnames aren't on the load balancer (they go through NPM), so it has no route to balance", env.App, env.Name)
	}
	opts, err := httpOptions(balanced.HTTP)
	if err != nil {
		return nil, err
	}
	if balanced.ReplicaKeys().Replicated() {
		if err := replicaOptions(&opts, balanced); err != nil {
			return nil, err
		}
	}
	after := *before
	// Options a moved hostname brought along stay; the balancing ones
	// follow the settings
	after.Options = before.Options
	after.Options.Health, after.Options.Balance, after.Options.Sticky = opts.Health, opts.Balance, opts.Sticky
	after.Options.Retries, after.Options.MaxRequests = opts.Retries, opts.MaxRequests
	if err := lb.Validate(&after); err != nil {
		return nil, fmt.Errorf("the load balancer would refuse it: %w", err)
	}

	p := d.balancingPlan(env, spec, file, next)
	p.RouteID, p.DryRun, p.Before, p.Route = before.ID, dryRun, before, &after
	p.Action = "update"
	if sameBalancing(current, next) {
		p.Action = "none"
	}
	if slices.Contains(keys, "drain") {
		p.Notes = append(p.Notes, "drain applies the next time a replica stops")
	}
	if dryRun || p.Action == "none" {
		if env.Balancing != nil {
			p.By, p.At = env.Balancing.By, &env.Balancing.At
		}
		return p, nil
	}

	var change *database.BalancingChange
	if len(keys) > 0 {
		now := time.Now().UTC()
		change = &database.BalancingChange{Settings: changed, By: by, At: now}
		p.By, p.At = by, &now
	}
	existing, err := d.db.ListLBEnvironmentRoutes(env.ID)
	if err != nil {
		return nil, err
	}
	routes := []lb.Route{after}
	for _, r := range existing {
		if r.ID != before.ID {
			routes = append(routes, r)
		}
	}
	previous, err := d.db.SetBalancingRoutes(env.ID, routes, change)
	if err != nil {
		return nil, err
	}
	undo := func() error {
		_, err := d.db.SetBalancingRoutes(env.ID, previous, env.Balancing)
		return err
	}
	applied := &RoutePlan{}
	if err := d.applyRoute(ctx, applied, RouteCause(before.ID), undo); err != nil {
		return nil, err
	}
	p.Loaded = applied.Loaded
	return p, nil
}

func sameBalancing(a, b manifest.Balancing) bool {
	_, keys := a.Diff(b)
	return len(keys) == 0
}

// BalancingKeys names the settings of a change for the audit log.
func BalancingKeys(p *BalancingPlan) string { return strings.Join(p.Keys, ",") }
