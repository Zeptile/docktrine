package deploy

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/docker/docker/api/types"
	"github.com/docker/docker/client"
)

// Trying a security profile (docs/plans/container-security.md, "Moving an
// app to a stricter one"): what an environment runs is deployed with it,
// watched for a few minutes, and kept or put back. The row in the database
// says how far it is, so it goes on after a restart of Docktrine.
//
// The profile only becomes the environment's when it's kept. Until then the
// environment's is the old one, and a deploy that comes in between ends the
// trial with what that deploy says.

const (
	// DefaultTrialMinutes and MaxTrialMinutes are how long a trial watches
	DefaultTrialMinutes = 3
	MaxTrialMinutes     = 60
	// How long a node that can't be reached, or a backup, holds up its end
	trialPatience = 15 * time.Minute
)

// How often a trial looks; tests look more often.
var trialInterval = 5 * time.Second

// TrialRequest is a profile to try.
type TrialRequest struct {
	Security manifest.Security `json:"security"`
	// How long to watch it, DefaultTrialMinutes when 0
	Minutes int `json:"minutes,omitempty"`
	// Although files in its volumes would be out of its reach
	Anyway bool `json:"anyway,omitempty"`
	// Only say what it would do
	DryRun bool `json:"dry_run,omitempty"`
}

// TrialRefused is a trial that didn't start because of what the check found.
type TrialRefused struct{ Plan *TrialPlan }

func (e *TrialRefused) Error() string {
	if len(e.Plan.Blocked) > 0 {
		return strings.Join(e.Plan.Blocked, "; ")
	}
	lines := []string{}
	for _, v := range e.Plan.Volumes {
		lines = append(lines, v.String())
	}
	return "it would no longer be able to save everything it can now: " + strings.Join(lines, "; ") +
		". Its health may not show that. Give the files to that user first, or try it anyway"
}

// TrySecurity checks what trying a profile would do and, unless it's a dry
// run, starts it. The trial is nil after a dry run.
func (d *Deployer) TrySecurity(ctx context.Context, env *database.Environment, req TrialRequest, createdBy string, by Access) (*TrialPlan, *database.SecurityTrial, error) {
	name := env.App + "/" + env.Name
	if req.Minutes == 0 {
		req.Minutes = DefaultTrialMinutes
	}
	if req.Minutes < 1 || req.Minutes > MaxTrialMinutes {
		return nil, nil, fmt.Errorf("minutes must be between 1 and %d", MaxTrialMinutes)
	}
	d.trialMu.Lock()
	defer d.trialMu.Unlock()
	if err := refuseQuarantined(env); err != nil {
		return nil, nil, err
	}
	if env.CurrentDeploymentID == nil {
		return nil, nil, fmt.Errorf("%s has no successful deployment to try it with", name)
	}
	if last, err := d.db.LastSecurityTrial(env.ID); err != nil {
		return nil, nil, err
	} else if last != nil && last.Active() {
		return nil, nil, fmt.Errorf("the %s profile is being tried on %s already", last.Security.Resolved().Profile, name)
	}
	current, err := d.db.GetDeployment(*env.CurrentDeploymentID)
	if err != nil {
		return nil, nil, err
	}
	if current == nil || current.Spec == nil {
		return nil, nil, fmt.Errorf("%s: its current deployment has no spec", name)
	}
	spec := *current.Spec
	spec.Security = req.Security.Resolved()
	if err := spec.Validate(); err != nil {
		return nil, nil, err
	}
	from := *current.Spec.Security.Resolved()
	if from.Describe() == spec.Security.Describe() {
		return nil, nil, fmt.Errorf("%s runs with that already: %s", name, from.Describe())
	}
	if manifest.ProfileRank(spec.Security.Profile) < manifest.ProfileRank(from.Profile) {
		return nil, nil, fmt.Errorf("%s runs with the %s profile, and this tries a stricter one or other settings: a looser one is a deploy, with security: in docktrine.yaml", name, from.Profile)
	}
	if from.LeavesSandbox(*spec.Security) {
		return nil, nil, fmt.Errorf("%s runs in gVisor, and this would take it out, which isn't stricter: add sandbox: gvisor, or deploy it without", name)
	}
	if busy := d.occupied(env); busy != "" {
		return nil, nil, fmt.Errorf("%s can't try a profile now: %s", name, busy)
	}
	if env.ReplicaList, err = d.db.ListReplicas(env.ID); err != nil {
		return nil, nil, err
	}
	plan, err := d.planTrial(ctx, env, current, *spec.Security, req.Minutes)
	if err != nil {
		return nil, nil, fmt.Errorf("looking at what %s runs: %w", name, err)
	}
	if req.DryRun {
		return plan, nil, nil
	}
	if len(plan.Blocked) > 0 || len(plan.Volumes) > 0 && !req.Anyway {
		return plan, nil, &TrialRefused{Plan: plan}
	}
	dep, err := d.start(&spec, createdBy+" (trying the "+spec.Security.Profile+" profile)", startOptions{by: by, keepImages: true})
	if err != nil {
		return plan, nil, err
	}
	t := &database.SecurityTrial{EnvironmentID: env.ID, Security: *spec.Security, Previous: from, Minutes: req.Minutes,
		FromDeploymentID: current.ID, DeploymentID: dep.ID, Before: plan.before, CreatedBy: createdBy}
	if err := d.db.CreateSecurityTrial(t); err != nil {
		return plan, nil, fmt.Errorf("deployment #%d goes on, but isn't watched: %w", dep.ID, err)
	}
	go d.followTrial(env.App, env.Name, t)
	return plan, t, nil
}

// ResumeTrials goes on with the trials a restart of Docktrine interrupted.
func (d *Deployer) ResumeTrials() {
	trials, err := d.db.ActiveSecurityTrials()
	if err != nil {
		logger.Error(err, "Security trials: failed to list them")
		return
	}
	for i := range trials {
		dep, err := d.db.GetDeployment(trials[i].DeploymentID)
		if err != nil || dep == nil {
			continue
		}
		go d.followTrial(dep.App, dep.Environment, &trials[i])
	}
}

// followTrial works on a trial until it has ended.
func (d *Deployer) followTrial(app, name string, t *database.SecurityTrial) {
	defer func() {
		if r := recover(); r != nil {
			logger.Warn(fmt.Sprintf("Security trial of %s/%s: internal error: %v", app, name, r))
		}
	}()
	// What was wrong the last time, as it has to be there twice
	seen := ""
	for t.Active() {
		env, err := d.db.GetEnvironment(app, name)
		if err == nil && (env == nil || env.ID != t.EnvironmentID) {
			// Destroyed, and the trial's row with it
			return
		}
		if err == nil {
			env.ReplicaList, err = d.db.ListReplicas(env.ID)
		}
		if err == nil {
			seen, err = d.trialStep(env, t, seen)
		}
		if err != nil {
			logger.Warn(fmt.Sprintf("Security trial of %s/%s: %v", app, name, err))
		}
		if t.Active() {
			time.Sleep(trialInterval)
		}
	}
}

// trialStep takes a trial as far as it goes now.
func (d *Deployer) trialStep(env *database.Environment, t *database.SecurityTrial, seen string) (string, error) {
	if env.Quarantined() {
		return "", d.endTrial(env, t, database.TrialUnsure, "It was put in quarantine meanwhile.")
	}
	switch t.State {
	case database.TrialDeploying:
		dep, err := d.db.GetDeployment(t.DeploymentID)
		if err != nil || dep == nil {
			return "", errors.Join(err, errors.New("its deployment isn't there"))
		}
		switch dep.Status {
		case database.DeploymentSucceeded:
			until := time.Now().UTC().Add(time.Duration(t.Minutes) * time.Minute)
			t.State, t.Until = database.TrialWatching, &until
			return "", d.db.SaveSecurityTrial(t)
		case database.DeploymentFailed:
			return "", d.trialDeployFailed(env, t, dep)
		}
		return "", nil
	case database.TrialWatching:
		return d.watchTrial(env, t, seen)
	case database.TrialGoingBack:
		return "", d.goBack(env, t)
	}
	return "", nil
}

// overtaken says whether something else was deployed than the trial's id.
func (d *Deployer) overtaken(env *database.Environment, id int64) (bool, error) {
	if env.CurrentDeploymentID == nil || *env.CurrentDeploymentID != id {
		return true, nil
	}
	return d.db.HasActiveDeployment(env.ID)
}

const overtakenMessage = "Another deploy took its place before the watch was over, so whether the profile works isn't known."

func (d *Deployer) watchTrial(env *database.Environment, t *database.SecurityTrial, seen string) (string, error) {
	if other, err := d.overtaken(env, t.DeploymentID); err != nil {
		return "", err
	} else if other {
		return "", d.endTrial(env, t, database.TrialUnsure, overtakenMessage)
	}
	over := time.Now().After(*t.Until)
	late := time.Now().After(t.Until.Add(trialPatience))
	if busy := d.Busy(env.App, env.Name); busy != "" {
		// A backup stops its containers, say
		if late {
			return "", d.endTrial(env, t, database.TrialUnsure, "The profile stays, but its watch couldn't be finished: "+busy+".")
		}
		return "", nil
	}
	look := d.lookAt(env, t)
	if d.Busy(env.App, env.Name) != "" {
		return "", nil
	}
	now := ""
	for _, w := range look.wrong {
		now += w.node + w.id + ";"
	}
	switch {
	case now != "" && now == seen:
		return "", d.trialWentWrong(env, t, look.wrong)
	case now != "":
		return now, nil
	case len(look.stopped) > 0:
		if seen != "stopped" {
			return "stopped", nil
		}
		return "", d.endTrial(env, t, database.TrialUnsure, "The profile stays, but "+andList(look.stopped)+" "+plural(len(look.stopped), "was", "were")+" stopped or removed by hand, so whether it works isn't known.")
	case len(look.unreachable) > 0:
		if late {
			return "", d.endTrial(env, t, database.TrialUnsure, "The profile stays, but "+andList(look.unreachable)+" couldn't be reached to see whether it works there.")
		}
		return "", nil
	case over:
		message := fmt.Sprintf("Nothing restarted or became unhealthy in %d %s.", t.Minutes, plural(t.Minutes, "minute", "minutes"))
		if d.quietTrouble(t, look.fine) {
			message += " But its log says that something doesn't work."
		}
		return "", d.endTrial(env, t, database.TrialKept, message)
	}
	return "", nil
}

// wrongContainer is one with trouble since the trial began. In fine, one
// without.
type wrongContainer struct {
	node, id, service, what string
	// Its last log lines, and what Docker says
	lines  []string
	mounts map[string]string
}

func (w wrongContainer) String() string {
	name := w.service
	if name == "" {
		name = "it"
	}
	return name + " " + w.what
}

type trialLook struct {
	wrong       []wrongContainer
	fine        []wrongContainer // new ones without trouble, their lines unread
	stopped     []string
	unreachable []string
	// Containers that weren't there before, and those that are gone
	fresh, gone int
}

// lookAt looks at the containers a trial started, on every node.
func (d *Deployer) lookAt(env *database.Environment, t *database.SecurityTrial) trialLook {
	var look trialLook
	// What had trouble before doesn't count
	known := map[string]bool{}
	for _, b := range t.Before {
		if b.Trouble {
			known[b.Node+"/"+b.Name] = true
		}
	}
	for _, node := range nodesOf(env) {
		var found trialLook
		err := d.onNode(node, func(ctx context.Context, cli *client.Client, _ *database.Server) error {
			list, err := environmentContainers(ctx, cli, workloadOf(env))
			if err != nil {
				return err
			}
			there := map[string]bool{}
			for _, c := range list {
				there[c.ID] = true
				if _, old := t.Before[c.ID]; old {
					continue
				}
				found.fresh++
				in, err := cli.ContainerInspect(ctx, c.ID)
				if err != nil {
					return err
				}
				service := c.Labels["com.docker.compose.service"]
				if known[node+"/"+service] {
					continue
				}
				trouble := troubleOf(in)
				if trouble.stopped {
					found.stopped = append(found.stopped, containerName(c))
				}
				if trouble.what != "" {
					found.wrong = append(found.wrong, wrongContainer{node: node, id: c.ID, service: service, what: trouble.what,
						lines: append(tailLogs(cli, c.ID, 60), in.State.Error), mounts: mountsOf(in)})
				} else if !trouble.stopped {
					found.fine = append(found.fine, wrongContainer{node: node, id: c.ID, service: service, mounts: mountsOf(in)})
				}
			}
			for id, b := range t.Before {
				if b.Node == node && !there[id] {
					found.gone++
				}
			}
			if len(list) == 0 {
				found.stopped = append(found.stopped, "everything on "+node)
			}
			return nil
		})
		if err != nil {
			look.unreachable = append(look.unreachable, node)
			continue
		}
		look.wrong = append(look.wrong, found.wrong...)
		look.fine = append(look.fine, found.fine...)
		look.stopped = append(look.stopped, found.stopped...)
		look.fresh += found.fresh
		look.gone += found.gone
	}
	sort.Slice(look.wrong, func(i, j int) bool { return look.wrong[i].node+look.wrong[i].id < look.wrong[j].node+look.wrong[j].id })
	return look
}

// quietTrouble reads the logs of containers that stayed up, for what the
// profile got in the way of all the same: an app may fail to write and go on.
// The reasons are the trial's, which is kept.
func (d *Deployer) quietTrouble(t *database.SecurityTrial, fine []wrongContainer) bool {
	for _, c := range fine {
		// Only says less when it can't be read
		_ = d.onNode(c.node, func(_ context.Context, cli *client.Client, _ *database.Server) error {
			c.lines = tailLogs(cli, c.id, 200)
			return nil
		})
		c.addReasons(t)
	}
	return len(t.Reasons) > 0
}

func mountsOf(in types.ContainerJSON) map[string]string {
	out := map[string]string{}
	for _, m := range in.Mounts {
		if m.Type != "tmpfs" {
			out[m.Destination] = m.Name
		}
	}
	return out
}

// addReasons reads the reasons in a container's lines.
func (w wrongContainer) addReasons(t *database.SecurityTrial) {
	for _, r := range reasonsIn(w.lines, t.Security.ForService(w.service), w.service, w.mounts) {
		if !slices.Contains(t.Reasons, r) {
			t.Reasons = append(t.Reasons, r)
		}
	}
}

// addReasons does that, and puts the lines in the deployment's log for a
// person.
func (t *trialNotes) addReasons(w wrongContainer) {
	w.addReasons(t.trial)
	name := w.service
	if name == "" {
		name = "the app"
	}
	t.log.Printf("Trying the %s profile: %s on %s %s. Last log lines from %s:", t.trial.Security.Profile, name, w.node, w.what, name)
	lines := slices.DeleteFunc(w.lines, func(l string) bool { return l == "" })
	for _, l := range lines[max(0, len(lines)-20):] {
		t.log.Printf("  | %s", l)
	}
}

type trialNotes struct {
	trial *database.SecurityTrial
	log   *deployLog
}

// trialWentWrong ends the watch: what ran before goes back.
func (d *Deployer) trialWentWrong(env *database.Environment, t *database.SecurityTrial, wrong []wrongContainer) error {
	notes := &trialNotes{trial: t, log: &deployLog{db: d.db, id: t.DeploymentID}}
	what := []string{}
	for _, w := range wrong {
		notes.addReasons(w)
		if s := w.String(); !slices.Contains(what, s) {
			what = append(what, s)
		}
	}
	t.State, t.Message = database.TrialGoingBack, "It didn't work with the "+t.Security.Profile+" profile: "+andList(what)+"."
	if err := d.db.SaveSecurityTrial(t); err != nil {
		return err
	}
	return d.goBack(env, t)
}

const interruptedDeploy = "interrupted by server restart"

// trialDeployFailed is a trial whose deploy didn't succeed. When that
// changed nothing, or was undone already, there's nothing to put back.
func (d *Deployer) trialDeployFailed(env *database.Environment, t *database.SecurityTrial, dep *database.Deployment) error {
	look := d.lookAt(env, t)
	notes := &trialNotes{trial: t, log: &deployLog{db: d.db, id: t.DeploymentID}}
	for service, lines := range appLines(dep.Log) {
		mounts := map[string]string{}
		for _, v := range dep.Spec.Volumes {
			mounts[manifest.VolumeTarget(v)] = v
		}
		for _, r := range reasonsIn(lines, t.Security.ForService(service), service, mounts) {
			if !slices.Contains(t.Reasons, r) {
				t.Reasons = append(t.Reasons, r)
			}
		}
	}
	for _, w := range look.wrong {
		notes.addReasons(w)
	}
	t.Message = "The deploy with the " + t.Security.Profile + " profile failed: " + dep.Message + "."
	interrupted := dep.Message == interruptedDeploy
	if interrupted {
		t.Message = "Docktrine restarted during the deploy with the " + t.Security.Profile + " profile."
	}
	untouched := len(look.unreachable) == 0 && look.fresh == 0 && look.gone == 0
	undone := !interrupted && dep.Spec.ReplicaKeys().Replicated() && len(look.unreachable)+len(look.wrong) == 0
	if untouched || undone {
		return d.endTrial(env, t, database.TrialPutBack, t.Message+" What ran before still runs.")
	}
	t.State = database.TrialGoingBack
	if err := d.db.SaveSecurityTrial(t); err != nil {
		return err
	}
	return d.goBack(env, t)
}

// goBack deploys what ran before the trial again, and waits for that.
func (d *Deployer) goBack(env *database.Environment, t *database.SecurityTrial) error {
	failed := func(why string) error {
		return d.endTrial(env, t, database.TrialFailed, t.Message+" Going back to how it ran before failed too: "+why+".")
	}
	if t.BackDeploymentID == 0 {
		from, err := d.db.GetDeployment(t.FromDeploymentID)
		if err != nil {
			return err
		}
		if from == nil || from.Spec == nil {
			return failed(fmt.Sprintf("deployment #%d is gone", t.FromDeploymentID))
		}
		// Someone's own deploy knows better
		current := env.CurrentDeploymentID
		if active, err := d.db.HasActiveDeployment(env.ID); err != nil {
			return err
		} else if active || current == nil || *current != t.DeploymentID && *current != t.FromDeploymentID {
			return d.endTrial(env, t, database.TrialUnsure, t.Message+" Another deploy took its place before that went back.")
		}
		if busy := d.Busy(env.App, env.Name); busy != "" {
			return nil
		}
		// It ran like this until the trial: whoever deployed it was allowed to
		dep, err := d.start(from.Spec, fmt.Sprintf("%s (back from trying the %s profile)", t.CreatedBy, t.Security.Profile),
			startOptions{hostAccess: true, skipBackup: true, keepImages: true})
		if err != nil {
			return failed(err.Error())
		}
		t.BackDeploymentID = dep.ID
		return d.db.SaveSecurityTrial(t)
	}
	dep, err := d.db.GetDeployment(t.BackDeploymentID)
	if err != nil {
		return err
	}
	switch {
	case dep == nil:
		return failed("its deployment is gone")
	case dep.Status == database.DeploymentSucceeded:
		// So a rollback doesn't take it for a version that worked
		if err := d.db.SetDeploymentStatus(t.DeploymentID, database.DeploymentFailed, t.Message); err != nil {
			return err
		}
		return d.endTrial(env, t, database.TrialPutBack, t.Message+" It runs as before again.")
	case dep.Status == database.DeploymentFailed && dep.Message == interruptedDeploy:
		t.BackDeploymentID = 0
		return d.db.SaveSecurityTrial(t)
	case dep.Status == database.DeploymentFailed:
		return failed(dep.Message)
	}
	return nil
}

func (d *Deployer) endTrial(env *database.Environment, t *database.SecurityTrial, state, message string) error {
	now := time.Now().UTC()
	before := *t
	t.State, t.Message, t.EndedAt = state, message, &now
	if err := d.db.SaveSecurityTrial(t); err != nil {
		*t = before
		return err
	}
	name := env.App + "/" + env.Name
	(&deployLog{db: d.db, id: t.DeploymentID}).Printf("Trying the %s profile: %s", t.Security.Profile, message)
	d.auditSystem("env.security_"+state, "env:"+name, map[string]any{"before": t.Previous.Describe(), "after": t.Security.Describe(),
		"deployment": t.DeploymentID, "by": t.CreatedBy, "result": message})
	return nil
}

// SecurityView is an environment's security: what it runs with, where that
// is below a node's minimum, and its latest trial.
type SecurityView struct {
	App         string `json:"app"`
	Environment string `json:"environment"`
	// What a deploy that doesn't name one gets
	Security *manifest.Security `json:"security"`
	// What it runs with; nil when nothing does
	Running *manifest.Security      `json:"running,omitempty"`
	Nodes   []SecurityNode          `json:"nodes"`
	Trial   *database.SecurityTrial `json:"trial,omitempty"`
}

// SecurityNode is a node an environment runs on.
type SecurityNode struct {
	Node    string `json:"node"`
	Minimum string `json:"minimum"`
	// What it runs with that's below that
	Below []string `json:"below"`
	// Its compose file may ask for more: that's known from its next deploy on
	Unknown bool `json:"unknown,omitempty"`
}

// ViewSecurity is an environment's SecurityView.
func (d *Deployer) ViewSecurity(env *database.Environment) (*SecurityView, error) {
	v := &SecurityView{App: env.App, Environment: env.Name, Security: env.Security, Nodes: []SecurityNode{}}
	var err error
	if v.Trial, err = d.db.LastSecurityTrial(env.ID); err != nil {
		return nil, err
	}
	if env.CurrentDeploymentID == nil {
		return v, nil
	}
	dep, err := d.db.GetDeployment(*env.CurrentDeploymentID)
	if err != nil || dep == nil || dep.Spec == nil {
		return v, err
	}
	v.Running = dep.Spec.Security
	if env.ReplicaList, err = d.db.ListReplicas(env.ID); err != nil {
		return nil, err
	}
	for _, name := range nodesOf(env) {
		server, err := d.db.GetServerByName(name)
		if err != nil {
			return nil, err
		}
		if server == nil {
			continue
		}
		b, err := d.below(dep, minimumOf(server))
		if err != nil {
			return nil, err
		}
		v.Nodes = append(v.Nodes, SecurityNode{Node: name, Minimum: minimumOf(server), Below: b.What, Unknown: b.Unknown})
	}
	return v, nil
}
