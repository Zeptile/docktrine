package managed

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/logger"
)

// PostgreSQL is the only engine for now.
const PostgreSQL = "postgresql"

const (
	MinMemoryMB = 512
	maxMemoryMB = 1 << 20

	// An operation gives up after this, and a create cleans up
	operationTimeout = 30 * time.Minute
	// PostgreSQL has this long to answer after a start. After a crash it
	// replays its log first, which can take minutes
	readyTimeout = 15 * time.Minute
	reachTimeout = 2 * time.Minute
	undoTimeout  = 5 * time.Minute
	// How often unfinished operations nobody works on are taken up again
	resumeEvery = time.Minute
)

// SnapshotsDir is where nodes keep databases' snapshots, one directory per
// database.
func SnapshotsDir() string {
	if dir := os.Getenv("DOCKTRINE_DATABASES_DIR"); dir != "" {
		return strings.TrimRight(dir, "/")
	}
	return "/var/lib/docktrine/databases"
}

// Manager runs the operations on databases.
type Manager struct {
	db     *database.DB
	driver Driver
	// What opens the way to databases, and starts apps with a new password
	// (Connect); without it no app can be linked
	net Outside
	// Which versions are out
	releases releases

	mu sync.Mutex
	// Operations this process works on
	active map[int64]bool
	wg     sync.WaitGroup

	// Tests stop an operation dead at a phase with it (errKilled, as if
	// Docktrine was killed) or make the phase fail
	before func(op *database.ManagedOperation, phase string) error

	snaps   *snapshotJobs
	monitor *monitorWatch
	// Read replicas
	replicas *replicaWatch
	// Old primaries that have to be stopped
	fences *fences
	// The room of a disk that is left to the database, and how often a
	// running snapshot's is looked at
	reserve    func(total int64) int64
	guardEvery time.Duration
	// How long the log may wait before that is a problem
	behindFor time.Duration
	// The most of its log a primary keeps for a replica, 0 for what its disk
	// allows
	keepMost int64
	// Tests, as before
	beforeSnapshot func(s *database.ManagedSnapshot) error
}

var errKilled = errors.New("killed")

func New(db *database.DB, driver Driver) *Manager {
	return &Manager{db: db, driver: driver, active: map[int64]bool{}, snaps: newSnapshotJobs(), monitor: newMonitorWatch(), replicas: newReplicaWatch(), fences: newFences(),
		reserve: diskReserve, guardEvery: 10 * time.Second, behindFor: behindFor}
}

// Run takes up the operations a restart cut short, and then the ones that
// couldn't clean up, until ctx is done.
func (m *Manager) Run(ctx context.Context) {
	go m.runSnapshots(ctx)
	go m.runReplicas(ctx)
	go m.runMonitor(ctx)
	go m.runFences(ctx)
	go m.runReleases(ctx)
	t := time.NewTicker(resumeEvery)
	defer t.Stop()
	for {
		m.Resume()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Resume starts every unfinished operation that isn't being worked on.
func (m *Manager) Resume() {
	ops, err := m.db.UnfinishedManagedOperations()
	if err != nil {
		logger.Error(err, "Failed to read the databases' unfinished operations")
		return
	}
	for i := range ops {
		m.start(&ops[i])
	}
	m.cleanLinks()
}

func (m *Manager) start(op *database.ManagedOperation) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.active[op.ID] {
		return
	}
	m.active[op.ID] = true
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		m.run(op)
		m.mu.Lock()
		delete(m.active, op.ID)
		m.mu.Unlock()
	}()
}

// CreateRequest is what someone asks for.
type CreateRequest struct {
	Name string `json:"name"`
	// The default node when empty
	Node string `json:"node"`
	// Major; the default one when empty
	Version  string `json:"version"`
	MemoryMB int    `json:"memory_mb"`
	// 0 for no limit
	CPUs float64 `json:"cpus"`
}

var namePattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)

// Paths next to /databases/<name>: the API's, and the UI's page that
// creates one
var reservedNames = map[string]bool{"options": true, "preflight": true, "new": true}

// CheckName says why a database can't be called name, or nil.
func CheckName(name string) error {
	switch {
	case name == "":
		return errors.New("give the database a name")
	case len(name) > 40:
		return errors.New("the name can have 40 characters at most")
	case !namePattern.MatchString(name):
		return errors.New("the name can have lowercase letters, digits and dashes, and starts and ends with a letter or digit")
	case strings.HasSuffix(name, "-ro"):
		return errors.New("a name can't end in -ro: that is where a database's replicas answer")
	case reservedNames[name]:
		return fmt.Errorf("%q can't be used as a name", name)
	}
	return nil
}

// Normalize fills in the defaults and checks what needs no node to check.
func (m *Manager) Normalize(req *CreateRequest) error {
	if err := CheckName(req.Name); err != nil {
		return err
	}
	if req.Version == "" {
		for _, v := range m.driver.Versions() {
			if v.Default {
				req.Version = v.Major
			}
		}
	}
	if req.MemoryMB == 0 {
		req.MemoryMB = 1024
	}
	return checkSize(req.MemoryMB, req.CPUs)
}

// Versions are the ones on offer.
func (m *Manager) Versions() []Version { return m.driver.Versions() }

func (m *Manager) version(major string) *Version {
	for _, v := range m.driver.Versions() {
		if v.Major == major {
			return &v
		}
	}
	return nil
}

func failed(checks []deploy.Check) bool {
	return slices.ContainsFunc(checks, func(c deploy.Check) bool { return c.Status == deploy.CheckFailed })
}

// PreflightError is a create that was refused because of its checks.
type PreflightError struct{ Checks []deploy.Check }

func (e *PreflightError) Error() string {
	reasons := []string{}
	for _, c := range e.Checks {
		if c.Status == deploy.CheckFailed {
			reasons = append(reasons, c.Title)
		}
	}
	return strings.Join(reasons, "; ")
}

// Create checks the request against its node, and starts creating the
// database in the background.
func (m *Manager) Create(ctx context.Context, req CreateRequest, by string) (*database.ManagedDatabase, *database.ManagedOperation, error) {
	checks, err := m.Preflight(ctx, &req)
	if err != nil {
		return nil, nil, err
	}
	return m.create(checks, req, "", nil, database.OperationParams{}, by)
}

// create begins with a database whose checks were made. Its image is the one
// for its version if it's empty.
func (m *Manager) create(checks []deploy.Check, req CreateRequest, image string, settings map[string]string, params database.OperationParams, by string) (*database.ManagedDatabase, *database.ManagedOperation, error) {
	if failed(checks) {
		return nil, nil, &PreflightError{checks}
	}
	if image == "" {
		image = m.version(req.Version).Image
	}
	id := make([]byte, 8)
	if _, err := rand.Read(id); err != nil {
		return nil, nil, err
	}
	op, err := m.db.CreateManagedDatabase(&database.ManagedDatabase{
		Name: req.Name, Engine: PostgreSQL, Version: req.Version, Image: image,
		MemoryMB: req.MemoryMB, CPUs: req.CPUs, Settings: settings, Stanza: hex.EncodeToString(id),
	}, req.Node, containerName(req.Name, 1), params, by)
	if err != nil {
		return nil, nil, err
	}
	return m.begun(op)
}

// Start starts a stopped database, or brings back a destroyed one whose
// data was kept.
func (m *Manager) Start(d *database.ManagedDatabase, by string) (*database.ManagedDatabase, *database.ManagedOperation, error) {
	// A running one too: its container may be gone or stopped by hand
	return m.begin(d, database.OperationStart, database.ManagedStarting, database.OperationParams{}, by,
		database.ManagedStopped, database.ManagedDestroyed, database.ManagedRunning)
}

func (m *Manager) Stop(d *database.ManagedDatabase, by string) (*database.ManagedDatabase, *database.ManagedOperation, error) {
	return m.begin(d, database.OperationStop, database.ManagedStopping, database.OperationParams{}, by, database.ManagedRunning)
}

// Destroy removes a database's container and network, and with deleteData
// its data as well. Without, starting it brings it back.
func (m *Manager) Destroy(d *database.ManagedDatabase, deleteData bool, by string) (*database.ManagedDatabase, *database.ManagedOperation, error) {
	from := []string{database.ManagedRunning, database.ManagedStopped, database.ManagedFailed}
	if deleteData {
		from = append(from, database.ManagedDestroyed)
	}
	// Nothing is left of one that couldn't be created
	return m.begin(d, database.OperationDestroy, database.ManagedDestroying,
		database.OperationParams{DeleteData: deleteData || d.State == database.ManagedFailed}, by, from...)
}

func (m *Manager) begin(d *database.ManagedDatabase, kind, state string, params database.OperationParams, by string, from ...string) (*database.ManagedDatabase, *database.ManagedOperation, error) {
	op, err := m.db.BeginManagedOperation(d.ID, kind, state, from, params, by)
	if err != nil {
		return nil, nil, err
	}
	return m.begun(op)
}

func (m *Manager) begun(op *database.ManagedOperation) (*database.ManagedDatabase, *database.ManagedOperation, error) {
	// Before it runs: a quick one could be gone again
	d, err := m.db.GetManagedDatabaseByID(op.DatabaseID)
	answer := *op
	answer.Phases = Phases(op)
	m.start(op)
	return d, &answer, err
}

// DestroyPlan is what destroying a database would do.
type DestroyPlan struct {
	Node    string   `json:"node"`
	Removes []string `json:"removes"`
	Keeps   []string `json:"keeps"`
	// Linked environments, which lose it
	Apps []string `json:"apps"`
}

// PlanDestroy says what Destroy would remove and keep. It asks nothing of
// the node.
func (m *Manager) PlanDestroy(d *database.ManagedDatabase, deleteData bool) (DestroyPlan, error) {
	p := DestroyPlan{Removes: []string{}, Keeps: []string{}, Apps: []string{}}
	links, err := m.db.ListManagedLinks(d.ID)
	if err != nil {
		return p, err
	}
	for i := range links {
		if links[i].State == database.LinkLinked {
			p.Apps = append(p.Apps, links[i].Consumer())
		}
	}
	for i := range d.Instances {
		t := targetOf(d, &d.Instances[i])
		volumes := []string{"volume " + t.in.Data, "volume " + t.in.Config, "volume " + t.in.Runtime}
		if t.inst.Role == database.RoleReplica {
			// A copy of what the primary has. Its place on the node goes too
			p.Removes = append(p.Removes, fmt.Sprintf("replica on %s, with its copy of the data", t.inst.Server))
			continue
		}
		if t.inst.Role != database.RolePrimary {
			// From before a restore or a promotion
			if deleteData {
				p.Removes = append(p.Removes, volumes...)
			} else {
				p.Keeps = append(p.Keeps, volumes...)
			}
			continue
		}
		p.Node = t.inst.Server
		if d.State == database.ManagedFailed {
			continue
		}
		if d.State != database.ManagedDestroyed {
			p.Removes = append(p.Removes, "container "+t.in.Container, "network "+networkName(d.Name))
		}
		place, s3, err := m.targets(d)
		if err != nil {
			return p, err
		}
		if place.UsedBytes > 0 {
			volumes = append(volumes, "snapshots "+t.in.Snapshots)
		}
		if s3 != nil && s3.UsedBytes > 0 {
			// Not ours to delete, and what is left if this was a mistake
			p.Keeps = append(p.Keeps, "snapshots in S3 "+s3.S3.Endpoint+"/"+s3.S3.Bucket+"/"+s3.S3.Path+", which only their encryption key opens")
		}
		if deleteData {
			p.Removes = append(p.Removes, volumes...)
		} else {
			p.Keeps = append(p.Keeps, volumes...)
		}
	}
	return p, nil
}

// Status is how an instance is right now.
type Status struct {
	Number int    `json:"number"`
	Node   string `json:"node"`
	// Docker's: running, exited, restarting and so on; missing without a
	// container, unknown when the node doesn't answer
	Container string `json:"container"`
	// It answers queries
	Healthy bool    `json:"healthy"`
	Error   string  `json:"error,omitempty"`
	Health  *Health `json:"health,omitempty"`
}

// Status asks each instance how it is, but for one that is only being
// restored or kept.
func (m *Manager) Status(ctx context.Context, d *database.ManagedDatabase) []Status {
	list := []Status{}
	for i := range d.Instances {
		if d.Instances[i].Role != database.RolePrimary {
			continue
		}
		list = append(list, m.status(ctx, targetOf(d, &d.Instances[i])))
	}
	return list
}

func (m *Manager) status(ctx context.Context, t target) Status {
	s := Status{Number: t.inst.Number, Node: t.inst.Server, Container: "unknown"}
	n, err := m.node(t.inst.Server)
	if err != nil {
		s.Error = err.Error()
		return s
	}
	defer n.Close()
	c, err := n.container(ctx, t)
	if err != nil {
		s.Error = err.Error()
		return s
	}
	if c == nil {
		s.Container = "missing"
		return s
	}
	s.Container = c.State.Status
	if !c.State.Running {
		return s
	}
	if s.Health, err = m.driver.Health(ctx, n, t.in); err != nil {
		s.Error = err.Error()
		return s
	}
	s.Healthy = true
	return s
}

func (m *Manager) node(server string) (*node, error) {
	s, err := m.db.GetServerByName(server)
	if err != nil {
		return nil, err
	}
	if s == nil {
		return nil, errNodeRemoved
	}
	return connect(s)
}

var errNodeRemoved = errors.New("its node was removed from Docktrine")
