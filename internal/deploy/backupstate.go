package deploy

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/storage/destinations"
)

// How an environment's backups are doing, worked out here so that the API, the
// CLI, MCP and the UI say the same. It goes by what Docktrine last saw: it
// asks no node and no destination.

// States of an environment's backups, the worst first.
const (
	// The newest one failed, or didn't get to a place it should be in
	BackupsFailed = "failed"
	// The daily one wasn't taken
	BackupsLate = "late"
	// None that can be restored
	BackupsNone = "none"
	// None that can be restored if its node is lost
	BackupsOnNodeOnly = "only-on-node"
	BackupsRunning    = "running"
	BackupsOK         = "ok"
	// The environment is gone, and its backups are kept
	BackupsDestroyed = "destroyed"
)

// BackupState is how an environment's backups are doing.
type BackupState struct {
	App         string `json:"app"`
	Environment string `json:"environment"`
	// Where it runs, or ran
	Node string `json:"node"`
	// One of failed, late, none, only-on-node, running, ok and destroyed
	State string `json:"state"`
	// The daily backup wasn't taken
	Late bool `json:"late"`
	// What is wrong, in sentences, the worst first
	Warnings []string `json:"warnings"`
	// Where new ones go, and where there are any
	Places []BackupPlaceState `json:"places"`
	// It has places of its own, instead of everyone's
	OwnPlaces bool `json:"own_places"`
	// Every day at this time, 15:04 in UTC; empty for only before deploys
	DailyAt string `json:"daily_at,omitempty"`
	// Those that can be restored
	Count int `json:"count"`
	// The newest that can be restored, and the newest that still can if its
	// node is lost
	Newest        *BackupMoment `json:"newest,omitempty"`
	NewestOffNode *BackupMoment `json:"newest_off_node,omitempty"`
}

// BackupMoment is a backup that can be restored.
type BackupMoment struct {
	ID int64     `json:"id"`
	At time.Time `json:"at"`
	// Bytes of its archives
	Size int64 `json:"size"`
	// Where from, as in BackupPlaceState
	Places []string `json:"places"`
}

// BackupPlaceState is one place of an environment's backups.
type BackupPlaceState struct {
	// A destination's name, or own-node for the node a backup was taken on
	Place string `json:"place"`
	// The node it's on, for own-node and a node's disk
	Node string `json:"node,omitempty"`
	// It's still there when the environment's node is lost
	OffNode bool `json:"off_node"`
	// New ones go there, and how many are kept. Without a number it's as many
	// as the environment says
	Wanted   bool `json:"wanted"`
	Keep     int  `json:"keep,omitempty"`
	KeepDays int  `json:"keep_days,omitempty"`
	// Of the newest one there: running, succeeded or failed; empty if there
	// is none
	Status  string `json:"status,omitempty"`
	Message string `json:"message,omitempty"`
	// Why nothing there can be restored now
	Unreachable string `json:"unreachable,omitempty"`
	// The newest there that is good
	Newest *time.Time `json:"newest,omitempty"`
	// Why the newest one that ended isn't there
	failed string
}

// BackupStates says how the backups of every environment are doing that has
// any, or has data to back up.
func (d *Deployer) BackupStates(now time.Time) ([]BackupState, error) {
	return d.backupStates("", "", now)
}

// BackupState is that of one environment, which may have none.
func (d *Deployer) BackupState(app, env string, now time.Time) (*BackupState, error) {
	all, err := d.backupStates(app, env, now)
	if err != nil {
		return nil, err
	}
	for i := range all {
		if all[i].App == app && all[i].Environment == env {
			return &all[i], nil
		}
	}
	return nil, nil
}

type appEnv struct{ app, env string }

func (d *Deployer) backupStates(app, env string, now time.Time) ([]BackupState, error) {
	briefs, err := d.db.BackupBriefs(app, env)
	if err != nil {
		return nil, err
	}
	backups := map[appEnv][]database.BackupBrief{}
	for _, b := range briefs {
		k := appEnv{b.App, b.Environment}
		backups[k] = append(backups[k], b)
	}
	servers, err := d.db.GetServers()
	if err != nil {
		return nil, err
	}
	nodes := map[int64]string{}
	for _, s := range servers {
		nodes[s.ID] = s.Name
	}
	all, err := d.db.ListStorageDestinations()
	if err != nil {
		return nil, err
	}
	dests := map[string]*database.StorageDestination{}
	for _, dest := range all {
		dests[dest.Name] = dest
	}
	// Nodes that didn't answer twice in a row
	alerts, err := d.db.ListAlerts(false, 0)
	if err != nil {
		return nil, err
	}
	away := map[string]bool{}
	for _, a := range alerts {
		if a.Kind == database.AlertNodeUnreachable {
			away[a.Subject] = true
		}
	}
	plans, err := d.db.BackupPlans()
	if err != nil {
		return nil, err
	}
	states := []BackupState{}
	for _, p := range plans {
		k := appEnv{p.App, p.Environment}
		if app != "" && k != (appEnv{app, env}) {
			continue
		}
		e, err := d.db.GetEnvironment(p.App, p.Environment)
		if err != nil {
			return nil, err
		}
		if e == nil {
			continue
		}
		own := backups[k]
		delete(backups, k)
		// They come and go, and nobody restores them elsewhere
		if e.IsPreview && app == "" {
			continue
		}
		// One that was asked for by name is always answered
		if len(own) == 0 && p.DailyAt == "" && app == "" {
			if has, err := d.hasData(e); err != nil {
				return nil, err
			} else if !has {
				continue
			}
		}
		s := BackupState{App: p.App, Environment: p.Environment, OwnPlaces: p.OwnPlaces, DailyAt: p.DailyAt}
		if s.Node, err = d.nodeOf(e); err != nil {
			s.Node = e.Server
		}
		wanted, err := d.placesFrom(p.App, p.Environment, s.Node)
		if err != nil {
			return nil, err
		}
		s.look(own, wanted, dests, nodes, away)
		s.Late = e.CurrentDeploymentID != nil && !e.Quarantined() && isLate(p, own, now)
		s.judge(own, d.whyNotDaily(k))
		states = append(states, s)
	}
	for k, own := range backups {
		s := BackupState{App: k.app, Environment: k.env, Node: own[0].Server}
		s.look(own, nil, dests, nodes, away)
		s.State, s.Warnings = BackupsDestroyed, []string{}
		states = append(states, s)
	}
	slices.SortFunc(states, func(a, b BackupState) int {
		return strings.Compare(a.App+"/"+a.Environment, b.App+"/"+b.Environment)
	})
	return states, nil
}

// hasData says whether what runs has a volume, as far as that's known without
// asking its node.
func (d *Deployer) hasData(e *database.Environment) (bool, error) {
	if e.CurrentDeploymentID == nil || e.Replicated() {
		return false, nil
	}
	dep, err := d.db.GetDeployment(*e.CurrentDeploymentID)
	return err == nil && dep != nil && dep.Spec != nil && dep.Spec.NamedVolumes(), err
}

func goodBackup(status string) bool {
	return status == database.BackupSucceeded || status == database.BackupElsewhere
}

// look finds where the backups are, the newest first. away are the nodes that
// don't answer.
func (s *BackupState) look(backups []database.BackupBrief, wanted []database.BackupPlace, dests map[string]*database.StorageDestination, nodes map[int64]string, away map[string]bool) {
	known := map[string]bool{}
	for _, n := range nodes {
		known[n] = true
	}
	s.Places = []BackupPlaceState{}
	// A place, by its name and, for an app's own node, which node that was
	place := func(name, node string) *BackupPlaceState {
		for i := range s.Places {
			if p := &s.Places[i]; p.Place == name && (name != destinations.OwnNode || p.Node == node) {
				return p
			}
		}
		p := BackupPlaceState{Place: name, Node: node, OffNode: true}
		if name == destinations.OwnNode {
			p.OffNode = node != s.Node
			if !known[node] {
				p.Unreachable = node + " isn't in Docktrine any more"
			}
		} else if dest := dests[name]; dest != nil {
			if dest.Kind == database.DestinationNode {
				if dest.ServerID != nil {
					p.Node = nodes[*dest.ServerID]
				}
				p.OffNode = p.Node != s.Node
			}
			if dest.State == database.DestinationFailing {
				p.Unreachable = dest.Message
			}
		}
		if p.Unreachable == "" && away[p.Node] {
			p.Unreachable = p.Node + " doesn't answer"
		}
		s.Places = append(s.Places, p)
		return &s.Places[len(s.Places)-1]
	}
	byUID := map[string]string{}
	for name, dest := range dests {
		byUID[dest.UID] = name
	}
	for _, w := range wanted {
		name, node := destinations.OwnNode, s.Node
		if w.Destination != "" {
			if name, node = byUID[w.Destination], ""; name == "" {
				continue
			}
		}
		p := place(name, node)
		p.Wanted, p.Keep, p.KeepDays = true, w.Keep, w.KeepDays
	}
	ended := map[string]bool{}
	for _, b := range backups {
		at := BackupMoment{ID: b.ID, At: b.CreatedAt, Size: b.Size, Places: []string{}}
		off := at
		off.Places = []string{}
		has := func(p *BackupPlaceState, status, message string) {
			if p.Status == "" {
				p.Status, p.Message = status, message
			}
			if key := p.Place + " " + p.Node; status != database.CopyRunning && !ended[key] {
				ended[key] = true
				if status == database.CopyFailed {
					p.failed = fmt.Sprintf("Backup #%d of %s/%s isn't in %s: %s", b.ID, s.App, s.Environment, s.called(*p), strings.TrimSuffix(message, "."))
				}
			}
			if status != database.CopySucceeded {
				return
			}
			if p.Newest == nil {
				p.Newest = &at.At
			}
			if p.Unreachable != "" {
				return
			}
			at.Places = append(at.Places, p.Place)
			if p.OffNode {
				off.Places = append(off.Places, p.Place)
			}
		}
		// One that is only elsewhere says in its message why it isn't here,
		// if it should have been. One that failed everywhere failed here only
		// if it was to be here
		switch {
		case b.Status == database.BackupSucceeded, b.Status == database.BackupRunning && len(b.Copies) == 0:
			has(place(destinations.OwnNode, b.Server), b.Status, b.Message)
		case b.Status == database.BackupElsewhere && b.Message != "", b.Status == database.BackupFailed && len(b.Copies) == 0:
			has(place(destinations.OwnNode, b.Server), database.CopyFailed, b.Message)
		}
		for _, c := range b.Copies {
			has(place(c.Destination, ""), c.Status, c.Message)
		}
		if len(at.Places) > 0 {
			s.Count++
			if s.Newest == nil {
				s.Newest = &at
			}
		}
		if len(off.Places) > 0 && s.NewestOffNode == nil {
			s.NewestOffNode = &off
		}
	}
}

// judge says what is wrong. whyLate goes after that the daily one wasn't taken.
func (s *BackupState) judge(backups []database.BackupBrief, whyLate string) {
	s.State, s.Warnings = BackupsOK, []string{}
	warn := func(state, format string, args ...any) {
		if s.State == BackupsOK {
			s.State = state
		}
		s.Warnings = append(s.Warnings, fmt.Sprintf(format, args...))
	}
	name := s.App + "/" + s.Environment
	running := false
	// The newest that ended
	for i, b := range backups {
		if b.Status == database.BackupRunning {
			running = running || i == 0
			continue
		}
		if b.Status == database.BackupFailed {
			warn(BackupsFailed, "Backup #%d failed: %s.", b.ID, strings.TrimSuffix(b.Message, "."))
		}
		break
	}
	goesOff := false
	for _, p := range s.Places {
		running = running || p.Status == database.CopyRunning
		if !p.Wanted {
			continue
		}
		goesOff = goesOff || p.OffNode
		if p.Status == database.CopyFailed && s.State != BackupsFailed {
			warn(BackupsFailed, "The newest backup isn't in %s: %s.", s.called(p), strings.TrimSuffix(p.Message, "."))
		}
	}
	if s.Late {
		warn(BackupsLate, "The daily backup, at %s UTC, wasn't taken%s.", s.DailyAt, whyLate)
	}
	if s.Newest == nil {
		warn(BackupsNone, "There is no backup of %s that can be restored.", name)
	}
	for _, p := range s.Places {
		if p.Unreachable != "" && (p.Wanted || p.Newest != nil) {
			s.Warnings = append(s.Warnings, fmt.Sprintf("What is in %s can't be restored now: %s.", s.called(p), strings.TrimSuffix(p.Unreachable, ".")))
		}
	}
	switch {
	case s.NewestOffNode == nil && goesOff:
		warn(BackupsOnNodeOnly, "No copy is off %s yet: if that node is lost, %s is lost with its backups. The next backup goes elsewhere too.", s.Node, name)
	case s.NewestOffNode == nil:
		warn(BackupsOnNodeOnly, "No copy is off %s: if that node is lost, %s is lost with its backups.", s.Node, name)
	case !goesOff:
		warn(BackupsOnNodeOnly, "New backups stay on %s. The newest elsewhere is from %s.", s.Node, s.NewestOffNode.At.UTC().Format("2006-01-02"))
	}
	if s.State == BackupsOK && running {
		s.State = BackupsRunning
	}
}

// Missing says why the newest backup that ended isn't in a place that it should
// be in; empty when it's in all of them. While the next one runs that stays.
func (s *BackupState) Missing() string {
	why := []string{}
	for _, p := range s.Places {
		if p.Wanted && p.failed != "" {
			why = append(why, p.failed)
		}
	}
	return strings.Join(why, ". ")
}

func (s *BackupState) called(p BackupPlaceState) string {
	if p.Place == destinations.OwnNode {
		return p.Node
	}
	return p.Place
}

// PlacesNamed are places with the destinations' names instead of their uid,
// and destinations.OwnNode for an app's own node.
func (d *Deployer) PlacesNamed(places []database.BackupPlace) ([]database.BackupPlace, error) {
	named := []database.BackupPlace{}
	for _, p := range places {
		if p.Destination == "" {
			p.Destination = destinations.OwnNode
		} else {
			dest, err := d.db.StorageDestinationByUID(p.Destination)
			if err != nil {
				return nil, err
			}
			p.Destination = dest.Name
		}
		named = append(named, p)
	}
	return named, nil
}

// PlacesByName is the other way around.
func (d *Deployer) PlacesByName(named []database.BackupPlace) ([]database.BackupPlace, error) {
	places := []database.BackupPlace{}
	for _, p := range named {
		switch p.Destination {
		case "":
			return nil, fmt.Errorf("say where: a destination's name, or %s", destinations.OwnNode)
		case destinations.OwnNode:
			p.Destination = ""
		default:
			dest, err := d.db.GetStorageDestination(p.Destination)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", p.Destination, err)
			}
			p.Destination = dest.UID
		}
		places = append(places, p)
	}
	return places, nil
}
