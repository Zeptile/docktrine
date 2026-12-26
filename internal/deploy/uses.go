package deploy

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/links"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/Zeptile/docktrine/internal/manifest"
)

// What docktrine.yaml's uses: does on deploy (design:
// docs/roadmap/private-network.md). Every container of the consumer gets
// the names of what it uses as host entries, whether the link is allowed
// yet or not: the address never changes, so allowing it later needs no
// redeploy. Who may connect is the agent's firewall, pushed before the
// containers start (deployingUses) and again once the deploy is current.

// usesHosts are the host entries of what spec uses, name:address, for the
// providers that have an address.
func (d *Deployer) usesHosts(spec *manifest.Spec) ([]string, error) {
	hosts := []string{}
	for _, use := range spec.Uses {
		app, env, err := manifest.ParseAppRef(use)
		if err != nil {
			return nil, err
		}
		e, err := d.db.GetEnvironment(app, env)
		if err != nil {
			return nil, err
		}
		if e == nil {
			continue
		}
		s, err := d.db.GetPrivateService(e.ID)
		if err != nil {
			return nil, err
		}
		if s != nil {
			hosts = append(hosts, links.Name(links.Ref{App: app, Environment: env})+":"+s.Address)
		}
	}
	// And of the databases it's linked to
	databases, err := d.db.EnvironmentManagedAccess(spec.App, spec.Environment)
	if err != nil {
		return nil, err
	}
	for _, a := range databases {
		hosts = append(hosts, database.ManagedHostname(a.Database, a.Kind)+":"+a.Address)
	}
	return hosts, nil
}

// usesWarnings are spec's links that aren't open, as they will be once it
// runs: what other environments run with spec in place of this one's
// current deployment.
func (d *Deployer) usesWarnings(spec *manifest.Spec) ([]string, error) {
	if len(spec.Uses) == 0 {
		return nil, nil
	}
	envs, err := d.db.ListLinkEnvironments()
	if err != nil {
		return nil, err
	}
	self := links.Environment{Ref: links.Ref{App: spec.App, Environment: spec.Environment},
		Preview: spec.Preview, Private: spec.Private, Uses: spec.Uses}
	found := false
	for i := range envs {
		if envs[i].Ref == self.Ref {
			envs[i], found = self, true
		}
	}
	if !found {
		envs = append(envs, self)
	}
	decisions, err := d.db.ListLinkDecisions()
	if err != nil {
		return nil, err
	}
	hosts, err := d.usesHosts(spec)
	if err != nil {
		return nil, err
	}
	named := map[string]bool{}
	for _, h := range hosts {
		named[h[:strings.LastIndex(h, ":")]] = true
	}

	var out []string
	for _, l := range links.Resolve(envs, decisions) {
		if l.Consumer != self.Ref {
			continue
		}
		name := links.Name(l.Provider)
		switch l.State {
		case links.StateRevoked:
			by := ""
			if l.Decision.By != "" {
				by = " by " + l.Decision.By
			}
			out = append(out, fmt.Sprintf("uses %s: revoked%s, so %s is closed to it", l.Provider, by, name))
		case links.StatePending:
			why := map[string]string{
				links.ReasonNoProvider: "it isn't deployed",
				links.ReasonNoService:  "it has no private: service",
				links.ReasonNotAllowed: "its allow: doesn't list " + self.Ref.String() + " and nobody has granted it",
			}[l.Reason]
			out = append(out, fmt.Sprintf("uses %s: pending, %s; %s stays closed until it's allowed", l.Provider, why, name))
		default:
			var closed []string
			for _, p := range l.Ports {
				if !p.Allowed {
					closed = append(closed, fmt.Sprintf("%d/%s", p.Port, p.Protocol))
				}
			}
			if len(closed) > 0 {
				out = append(out, fmt.Sprintf("uses %s: only allowed on some ports, not %s", l.Provider, strings.Join(closed, ", ")))
			}
		}
		if !named[name] {
			out = append(out, fmt.Sprintf("uses %s: it has no address yet, so %s isn't a name in the containers: deploy again once it has private:", l.Provider, name))
		}
	}
	return out, nil
}

// logUses writes spec's links that aren't open to the deploy log.
func (d *Deployer) logUses(spec *manifest.Spec, log *deployLog) {
	warnings, err := d.usesWarnings(spec)
	if err != nil {
		log.Printf("WARNING: checking uses: %v", err)
	}
	for _, w := range warnings {
		log.Printf("WARNING: %s", w)
	}
}

// recordBridge remembers the bridge of the environment's own network on
// t's node, which the agent's rules match its containers by.
func (d *Deployer) recordBridge(t target, bridge string) error {
	e, err := d.db.GetEnvironment(t.spec.App, t.spec.Environment)
	if err != nil || e == nil {
		return err
	}
	if err := d.db.SetEnvironmentBridge(e.ID, t.server.Name, bridge); err != nil {
		return err
	}
	// On a node it's new to, its databases and the node's own ports open
	// only now that the bridge is known, and it may need them to start
	databases, err := d.db.EnvironmentManagedAccess(e.App, e.Name)
	if err != nil || len(databases)+len(t.spec.HostPorts) == 0 {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	d.syncServices(ctx, nil)
	return nil
}

// ServiceFirewall pushes who may open private services
// (wgnet/hub.Manager): to the gateway, and to the nodes whose rules
// changed.
type ServiceFirewall interface {
	SyncServices(ctx context.Context) (pushed []string, err error)
}

// DeployingFirewall is told what an environment is coming to use while
// it deploys (wgnet/hub.Manager.SetDeploying).
type DeployingFirewall interface {
	SetDeploying(ref links.Ref, env *links.Environment)
}

// deployingUses opens what spec uses before its containers start, beside
// what the environment runs now: replicas already calling a new name, and
// new ones on a node, find it open. The returned func, once the deploy is
// over, leaves what it runs: what it no longer uses closes then.
func (d *Deployer) deployingUses(spec *manifest.Spec, log *deployLog) func() {
	f, ok := d.nodeFirewall.(DeployingFirewall)
	if !ok || len(spec.Uses)+len(spec.HostPorts) == 0 {
		return func() {}
	}
	ref := links.Ref{App: spec.App, Environment: spec.Environment}
	f.SetDeploying(ref, &links.Environment{Ref: ref, Preview: spec.Preview, Uses: spec.Uses, HostPorts: spec.HostPorts})
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	d.syncServices(ctx, log)
	cancel()
	return func() {
		f.SetDeploying(ref, nil)
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		d.syncServices(ctx, nil)
	}
}

// syncServices pushes the services' rules now, as links may have changed;
// a node that can't be reached gets them from the network's loop once it's
// back.
func (d *Deployer) syncServices(ctx context.Context, log *deployLog) {
	f, ok := d.nodeFirewall.(ServiceFirewall)
	if !ok {
		return
	}
	pushed, err := f.SyncServices(ctx)
	if len(pushed) > 0 && log != nil {
		log.Printf("Updated the private services' rules on %s", strings.Join(pushed, ", "))
	}
	if err != nil {
		if log != nil {
			log.Printf("WARNING: private services' rules: %v; they're pushed again shortly", err)
		} else {
			logger.Warn("WireGuard: private services' rules: " + err.Error())
		}
	}
}
