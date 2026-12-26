package deploy

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/Zeptile/docktrine/internal/manifest"
)

// A node's minimum security profile. A deploy that gives a container more
// than the minimum does needs host access (hostaccess.go). What counts is
// what the container ends up with: a looser profile, what `cap_add` and
// `pids` give back, and what a compose file sets. Design:
// docs/plans/container-security.md, "A node's minimum".

// minimumOf is a node's minimum profile; docker is none.
func minimumOf(s *database.Server) string {
	if s == nil || s.MinimumProfile == "" {
		return manifest.ProfileDocker
	}
	return s.MinimumProfile
}

// beyondProfile is what one container's security gives it that profile
// doesn't, as in "with the docker profile". The compose file's own settings
// are looked at in beyondService.
func beyondProfile(s manifest.Security, profile string) []string {
	s = *s.Resolved()
	if manifest.ProfileRank(s.Profile) < manifest.ProfileRank(profile) {
		return []string{"with the " + s.Profile + " profile"}
	}
	if profile == manifest.ProfileDocker {
		return nil
	}
	more := []string{}
	for _, c := range s.CapAdd {
		if c = manifest.CapabilityName(c); profile == manifest.ProfileStrict || c == "NET_RAW" {
			more = append(more, "with "+c)
		}
	}
	limit := int64(defaultPids)
	if profile == manifest.ProfileStrict {
		limit = strictPids
	}
	if s.Pids > limit {
		more = append(more, fmt.Sprintf("with up to %d processes", s.Pids))
	}
	return more
}

// beyondSpec is what a spec gives beyond profile, as far as it says so
// itself: of a stack, only what holds whatever its compose file has.
func beyondSpec(spec *manifest.Spec, profile string) []string {
	s := manifest.Security{Profile: manifest.ProfileDefault}
	if spec.Security != nil {
		s = *spec.Security.Resolved()
	}
	if spec.Compose == "" && spec.Source == nil {
		return phrases("", beyondProfile(s, profile))
	}
	if len(s.Services) == 0 {
		return phrases("", beyondProfile(s, profile))
	}
	// The other services may not exist
	out := []string{}
	for name := range s.Services {
		out = append(out, phrases(name, beyondProfile(s.ForService(name), profile))...)
	}
	sort.Strings(out)
	return out
}

func phrases(service string, more []string) []string {
	if len(more) == 0 {
		return nil
	}
	if service != "" {
		service = " " + service
	}
	return []string{"runs" + service + " " + strings.Join(more, ", ")}
}

// beyondStack is what a resolved stack gives beyond profile, once the
// deploy's own profile is applied to it. doc stays as it is.
func beyondStack(doc map[string]any, s manifest.Security, profile string) ([]string, error) {
	if profile == manifest.ProfileDocker {
		return nil, nil
	}
	data, err := json.Marshal(doc["services"])
	if err != nil {
		return nil, err
	}
	var services map[string]map[string]any
	if err := json.Unmarshal(data, &services); err != nil {
		return nil, fmt.Errorf("reading the services: %w", err)
	}
	out := []string{}
	for name, svc := range services {
		if svc == nil {
			continue
		}
		_, named := s.Services[name]
		out = append(out, phrases(name, beyondService(svc, s.ForService(name), named, profile))...)
	}
	sort.Strings(out)
	return out, nil
}

// beyondService changes svc.
func beyondService(svc map[string]any, s manifest.Security, named bool, profile string) []string {
	more := beyondProfile(s, profile)
	if manifest.ProfileRank(s.Profile) < manifest.ProfileRank(profile) {
		return more
	}
	_, unused := secureService(svc, s, named)
	more = slices.DeleteFunc(more, func(m string) bool {
		// The file drops it, or has a limit of its own, seen below
		return strings.HasSuffix(m, " processes") || slices.Contains(unused, strings.TrimPrefix(m, "with "))
	})
	looser, _ := secureService(svc, manifest.Security{Profile: profile}, false)
	for _, l := range looser {
		if c, ok := strings.CutPrefix(l, "adds "); ok {
			l = c
		} else if n, ok := strings.CutPrefix(l, "may have "); ok {
			l = "up to " + n
		} else {
			l = map[string]string{"has no limit on processes": "no limit on processes", "allows new privileges": "new privileges allowed",
				"is privileged": "privileged: true"}[l]
		}
		if l = "with " + l; !slices.Contains(more, l) {
			more = append(more, l)
		}
	}
	return more
}

// belowMinimum turns what a deploy gives beyond a node's minimum into
// reasons it needs host access there.
func belowMinimum(beyond []string, server *database.Server) []string {
	out := []string{}
	for _, b := range beyond {
		out = append(out, fmt.Sprintf("%s, below %s's minimum, the %s profile", b, server.Name, minimumOf(server)))
	}
	return out
}

// minimumReasons is why spec needs host access on the nodes it goes to, as
// far as the spec says so itself.
func (d *Deployer) minimumReasons(spec *manifest.Spec, servers []string) ([]string, error) {
	out := []string{}
	for _, name := range servers {
		server, err := d.db.ResolveServer(name)
		if err != nil {
			return nil, err
		}
		out = append(out, belowMinimum(beyondSpec(spec, minimumOf(server)), server)...)
	}
	return out, nil
}

// allReasons is specHostAccess with the minimums of the nodes it goes to.
func (d *Deployer) allReasons(spec *manifest.Spec, servers []string) ([]string, error) {
	below, err := d.minimumReasons(spec, servers)
	return append(specHostAccess(spec), below...), err
}

// checkMinimum refuses a deploy below its node's minimum without host
// access, and otherwise writes down that it is. doc is the stack as written,
// nil for an image.
func (d *Deployer) checkMinimum(t target, doc map[string]any, log *deployLog) error {
	if t.spec.Security == nil {
		return nil
	}
	below, err := beyondTarget(t, doc, minimumOf(t.server))
	if err != nil {
		return err
	}
	if doc != nil {
		all := map[string][]string{}
		for _, p := range []string{manifest.ProfileDefault, manifest.ProfileStrict} {
			if all[p], err = beyondStack(doc, *t.spec.Security, p); err != nil {
				return err
			}
		}
		if err := d.db.SetDeploymentBeyond(t.deploymentID, all); err != nil {
			return err
		}
	}
	if len(below) == 0 {
		return nil
	}
	reasons := belowMinimum(below, t.server)
	if !t.hostAccess {
		return t.hostAccessError(reasons)
	}
	for _, r := range reasons {
		log.Printf("Note: it %s", r)
	}
	// Not for a replica that's started again
	if t.holdEnv != 0 {
		d.auditSystem("env.below_minimum", "env:"+t.spec.App+"/"+t.spec.Environment, map[string]any{
			"node": t.server.Name, "minimum": minimumOf(t.server), "what": strings.Join(below, "; "), "deployment": t.deploymentID})
	}
	return nil
}

func beyondTarget(t target, doc map[string]any, profile string) ([]string, error) {
	if doc == nil {
		return beyondSpec(t.spec, profile), nil
	}
	return beyondStack(doc, *t.spec.Security, profile)
}

// auditSystem records what Docktrine did by itself, or found while working.
func (d *Deployer) auditSystem(action, subject string, detail map[string]any) {
	if err := d.db.RecordAudit(&database.AuditEvent{Actor: "docktrine", Via: "system", Action: action,
		Target: subject, Outcome: database.AuditOK, Detail: detail}); err != nil {
		logger.Warn("Audit: " + err.Error())
	}
}

// BelowProfile is an environment that gives its containers more than a
// profile does.
type BelowProfile struct {
	App         string `json:"app"`
	Environment string `json:"environment"`
	// Its own, as in docktrine.yaml's security:
	Security *manifest.Security `json:"security"`
	// What is beyond the profile, as in "runs worker with the docker profile"
	What []string `json:"what"`
	// Its compose file may set more: it isn't known until its next deploy
	Unknown bool `json:"unknown,omitempty"`
}

// BelowMinimum lists what runs on a node below profile. Nothing is changed.
func (d *Deployer) BelowMinimum(server, profile string) ([]BelowProfile, error) {
	envs, err := d.db.ListEnvironments()
	if err != nil {
		return nil, err
	}
	if err := d.db.WithReplicas(envs); err != nil {
		return nil, err
	}
	out := []BelowProfile{}
	for i := range envs {
		e := &envs[i]
		if e.CurrentDeploymentID == nil || !slices.Contains(nodesOf(e), server) {
			continue
		}
		dep, err := d.db.GetDeployment(*e.CurrentDeploymentID)
		if err != nil {
			return nil, err
		}
		if dep == nil || dep.Spec == nil {
			continue
		}
		b, err := d.below(dep, profile)
		if err != nil {
			return nil, err
		}
		if len(b.What) > 0 || b.Unknown {
			out = append(out, *b)
		}
	}
	return out, nil
}

// nodesOf are the nodes an environment runs on. ReplicaList is filled.
func nodesOf(e *database.Environment) []string {
	out := []string{}
	for _, r := range e.ReplicaList {
		if r.State != database.ReplicaStopped && !slices.Contains(out, r.Server) {
			out = append(out, r.Server)
		}
	}
	if len(out) == 0 {
		out = append(out, e.Server)
	}
	return out
}

// below is what a deployment gives beyond profile.
func (d *Deployer) below(dep *database.Deployment, profile string) (*BelowProfile, error) {
	b := &BelowProfile{App: dep.App, Environment: dep.Environment, Security: dep.Spec.Security, What: beyondSpec(dep.Spec, profile)}
	if b.What == nil {
		b.What = []string{}
	}
	if profile == manifest.ProfileDocker || dep.Spec.Compose == "" && dep.Spec.Source == nil {
		return b, nil
	}
	known, err := d.db.GetDeploymentBeyond(dep.ID)
	if err != nil {
		return nil, err
	}
	if known == nil {
		b.Unknown = true
	} else if len(known[profile]) > 0 {
		b.What = known[profile]
	}
	return b, nil
}

// keptOff says why the keeper doesn't start a new replica of dep on a node:
// only a person's deploy goes below a minimum. It goes back to a node it had
// one on, or that the spec names.
func (k *keeper) keptOff(e *database.Environment, dep *database.Deployment, server string) string {
	if slices.Contains(pins(dep.Spec), server) || slices.ContainsFunc(e.ReplicaList, func(r database.Replica) bool { return r.Server == server }) {
		return ""
	}
	s, err := k.d.db.GetServerByName(server)
	if err != nil || s == nil {
		return "its minimum isn't known"
	}
	b, err := k.d.below(dep, minimumOf(s))
	if err != nil || b.Unknown || len(b.What) > 0 {
		return fmt.Sprintf("its minimum is the %s profile, which this is below: a deploy can put it there", minimumOf(s))
	}
	return ""
}

// inspectBeyond is what a compose file as it was written gives beyond the
// stricter profiles by itself, for a preflight.
func inspectBeyond(services map[string]map[string]any) map[string][]string {
	doc := map[string]any{}
	all := map[string]any{}
	for name, svc := range services {
		all[name] = svc
	}
	doc["services"] = all
	out := map[string][]string{}
	for _, p := range []string{manifest.ProfileDefault, manifest.ProfileStrict} {
		if more, err := beyondStack(doc, manifest.Security{Profile: p}, p); err == nil && len(more) > 0 {
			out[p] = more
		}
	}
	return out
}

// securityCheck says in a preflight what a deploy below the node's minimum
// will ask for.
func (d *Deployer) securityCheck(req PreflightRequest, server *database.Server) (*Check, error) {
	profile := minimumOf(server)
	if profile == manifest.ProfileDocker {
		return nil, nil
	}
	spec := &manifest.Spec{App: req.App, Environment: req.Environment, Security: req.Security}
	if req.Stack || req.Beyond != nil {
		spec.Compose = "stack"
	}
	security, err := d.keptSecurity(spec)
	if err != nil {
		return nil, err
	}
	spec.Security = security
	below := beyondSpec(spec, profile)
	if len(below) == 0 {
		below = req.Beyond[profile]
	}
	if len(below) == 0 {
		return &Check{ID: "security", Status: CheckOK, Title: fmt.Sprintf("Runs within %s's security minimum", server.Name),
			Detail: fmt.Sprintf("Its profile: %s. The minimum: %s.", security.Describe(), profile)}, nil
	}
	c := &Check{ID: "security", Status: CheckWarning, Title: fmt.Sprintf("Below %s's security minimum", server.Name),
		Detail: fmt.Sprintf("It %s; the minimum is the %s profile. ", strings.Join(below, "; it "), profile)}
	if req.By.Host != nil && !req.By.Host(server.Name) {
		c.Status = CheckFailed
		c.Detail += "The deploy will be refused: that needs the \"Deploy with host access\" permission. Use the " + profile + " profile, or ask an admin."
	} else {
		c.Detail += "The deploy will ask you to confirm that it's you, and is written to the audit log."
	}
	return c, nil
}
