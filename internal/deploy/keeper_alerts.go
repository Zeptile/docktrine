package deploy

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/wgnet"
)

// Alert kinds replicated environments raise. Design: "Surfaces for
// replicas". An intermittent node that's asleep raises none of them.
const (
	// A replica that fails its checks for a minute, or whose node is lost;
	// the subject is "<app>/<env> replica <n>"
	AlertReplicaDown = "replica-down"
	// Fewer healthy replicas than wanted: a warning, or critical with none
	// left; the subject is "<app>/<env>"
	AlertReplicasShort = "replicas-short"
	// Docktrine couldn't replace a replica, and tries again
	AlertReplaceFailed = "replica-replace-failed"
)

// AlertKinds are the kinds above.
var AlertKinds = []string{AlertReplicaDown, AlertReplicasShort, AlertReplaceFailed}

// AlertEnvironment is the app and environment one of these alerts is
// about; false for other kinds.
func AlertEnvironment(kind, subject string) (app, env string, ok bool) {
	if !slices.Contains(AlertKinds, kind) {
		return "", "", false
	}
	name, _, _ := strings.Cut(subject, " ")
	app, env, ok = strings.Cut(name, "/")
	return app, env, ok
}

// down is why a replica that should serve doesn't, or "".
func (k *keeper) down(r database.Replica) string {
	switch {
	case r.LostAt != nil:
		return fmt.Sprintf("its node %s is lost (no handshake, and its Docker doesn't answer) since %s", r.Server, r.LostAt.UTC().Format("15:04 MST"))
	case r.State != database.ReplicaRunning || r.Health != database.HealthUnhealthy:
		return ""
	case r.HealthAt != nil && k.now().Sub(*r.HealthAt) < k.opts.AlertAfter:
		return ""
	}
	w := k.node(r.Server)
	if r.Extra && (w.err != nil || !k.settled(r.Server)) {
		// Falling asleep (its handshake takes 3 minutes to show it), or
		// just awake, with the gateway's next checks still to come
		return ""
	}
	if w.err != nil {
		return fmt.Sprintf("it fails its checks, and the Docker on %s doesn't answer", r.Server)
	}
	return fmt.Sprintf("it fails its checks on %s", r.Server)
}

// alerts opens and resolves the replicas' alerts for envs, every
// environment the keeper watches.
func (k *keeper) alerts(envs []*database.Environment) error {
	db := k.d.db
	open := map[string][]string{}
	if len(envs) > 0 {
		list, err := db.ListAlerts(false, 0)
		if err != nil {
			return err
		}
		for _, a := range list {
			open[a.Kind] = append(open[a.Kind], a.Subject)
		}
	}
	keep := map[string][]string{}
	raise := func(kind, subject, severity, message string) error {
		keep[kind] = append(keep[kind], subject)
		return db.OpenAlert(kind, subject, severity, message)
	}
	for _, e := range envs {
		name := e.App + "/" + e.Name
		if k.busy(e) {
			// Replicas stop and start in a deploy: as they are, until it's done
			for kind, subjects := range open {
				for _, s := range subjects {
					if app, env, ok := AlertEnvironment(kind, s); ok && app == e.App && env == e.Name {
						keep[kind] = append(keep[kind], s)
					}
				}
			}
			continue
		}
		// In quarantine it's down on purpose
		if e.CurrentDeploymentID == nil || !e.Replicated() || e.Quarantined() {
			continue
		}
		healthy, extra := 0, 0
		var why []string
		for _, r := range e.ReplicaList {
			if r.State == database.ReplicaLost || r.State == database.ReplicaStopped || r.Extra && r.NodeStatus == wgnet.StatusAsleep {
				continue
			}
			reason := k.down(r)
			if reason != "" {
				if err := raise(AlertReplicaDown, fmt.Sprintf("%s replica %d", name, r.Ordinal), database.AlertWarning,
					fmt.Sprintf("Replica %d of %s is down: %s", r.Ordinal, name, reason)); err != nil {
					return err
				}
				why = append(why, fmt.Sprintf("replica %d: %s", r.Ordinal, reason))
				continue
			}
			switch {
			case r.State != database.ReplicaRunning:
				if !r.Extra {
					why = append(why, fmt.Sprintf("replica %d on %s is %s", r.Ordinal, r.Server, r.State))
				}
			case r.Extra:
				extra++
			default:
				healthy++
			}
		}
		if healthy < e.Replicas {
			severity := database.AlertWarning
			if healthy+extra == 0 {
				severity = database.AlertCritical
			}
			msg := fmt.Sprintf("%s has %d of %d replicas", name, healthy, e.Replicas)
			if len(why) > 0 {
				msg += ": " + strings.Join(why, "; ")
			}
			k.mu.Lock()
			short, isShort := k.short[e.ID]
			k.mu.Unlock()
			if isShort {
				msg += ". No other node can take one"
				if short != "" {
					msg += " " + short
				}
			}
			if err := raise(AlertReplicasShort, name, severity, msg); err != nil {
				return err
			}
		}
		k.mu.Lock()
		failed := k.retries[envKey(e)]
		var msg string
		if failed != nil {
			msg = fmt.Sprintf("Replacing a replica of %s failed %d time(s): %s. Next try at %s", name, failed.failures, failed.err, failed.next.UTC().Format(time.DateTime+" MST"))
		}
		k.mu.Unlock()
		if msg != "" {
			if err := raise(AlertReplaceFailed, name, database.AlertCritical, msg); err != nil {
				return err
			}
		}
	}
	for _, kind := range AlertKinds {
		if err := db.ResolveAlerts(kind, keep[kind]); err != nil {
			return err
		}
	}
	return nil
}
