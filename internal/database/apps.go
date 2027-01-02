package database

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/manifest"
)

const (
	DeploymentPending   = "pending"
	DeploymentRunning   = "running"
	DeploymentSucceeded = "succeeded"
	DeploymentFailed    = "failed"
)

type Environment struct {
	ID                  int64      `json:"id"`
	App                 string     `json:"app"`
	Name                string     `json:"name"`
	Server              string     `json:"server"`
	IsPreview           bool       `json:"is_preview"`
	Branch              string     `json:"branch,omitempty"`
	ExpiresAt           *time.Time `json:"expires_at,omitempty"`
	CurrentDeploymentID *int64     `json:"current_deployment_id,omitempty"`
	// Containers that ran before Docktrine managed the environment, such as
	// a stack imported from Portainer; nil for environments Docktrine made
	Adoption *Adoption `json:"adoption,omitempty"`
	// How many replicas the environment wants
	Replicas int `json:"replicas"`
	// Which nodes the scheduler may use (docktrine.yaml's placement:)
	Placement *manifest.Placement `json:"placement,omitempty"`
	// The nodes whoever deployed last could deploy to: where Docktrine may
	// replace a lost replica by itself
	Candidates []string `json:"-"`
	// Load balancing settings changed since its docktrine.yaml was last
	// deployed, on top of what that says; nil when there are none
	Balancing *BalancingChange `json:"balancing,omitempty"`
	// The security profile of deploys that don't name one; what runs has its
	// deployment's
	Security *manifest.Security `json:"security,omitempty"`
	// In quarantine (QuarantineOn), or on its way out of it; "" when it isn't
	Quarantine string `json:"quarantine,omitempty"`
	// Where they run, filled by WithReplicas
	ReplicaList []Replica `json:"replica_list,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// BalancingChange is load balancing settings someone changed without a
// deploy. The next deploy from docktrine.yaml drops it.
type BalancingChange struct {
	// Only what differs from the deployment
	Settings manifest.Balancing `json:"settings"`
	By       string             `json:"by,omitempty"`
	At       time.Time          `json:"at"`
}

// Adoption records what an environment took over in place instead of
// creating it: a compose project or a container that already ran, with its
// volumes. Deploys keep using the project name and the volumes by their
// exact names, so the data stays where it is.
type Adoption struct {
	// Where it came from: "portainer"
	From string `json:"from"`
	// What it was there, for people, e.g. "stack shop (#3) on local"
	Source string `json:"source"`
	// Identifies the item at its source, so importing again finds it
	Key string `json:"key"`
	// The compose project the stack runs as, or the name of the container
	// it was. Deploys use it instead of <app>-<env>.
	Project string `json:"project"`
	// "compose" or "image"
	Kind string `json:"kind"`
	// IDs of the containers taken over as they ran; they belong to the
	// environment until a deploy replaces them
	Containers []string `json:"containers,omitempty"`
	// Volumes the environment uses by their existing names
	Volumes []string  `json:"volumes,omitempty"`
	At      time.Time `json:"at"`
}

type Deployment struct {
	ID            int64          `json:"id"`
	EnvironmentID int64          `json:"environment_id"`
	App           string         `json:"app"`
	Environment   string         `json:"environment"`
	Image         string         `json:"image"`
	Spec          *manifest.Spec `json:"spec"`
	Status        string         `json:"status"`
	Message       string         `json:"message,omitempty"`
	Log           string         `json:"log,omitempty"`
	CreatedBy     string         `json:"created_by,omitempty"`
	CreatedAt     time.Time      `json:"created_at"`
	FinishedAt    *time.Time     `json:"finished_at,omitempty"`
}

const environmentColumns = `e.id, a.name, e.name, e.server, e.is_preview, COALESCE(e.branch, ''),
	e.expires_at, e.current_deployment_id, COALESCE(e.adoption, ''), e.replicas,
	COALESCE(e.placement, ''), COALESCE(e.candidates, ''), COALESCE(e.balancing, ''), e.security,
	COALESCE((SELECT q.state FROM quarantines q WHERE q.environment_id = e.id), ''), e.created_at, e.updated_at`

func scanEnvironment(row interface{ Scan(...any) error }) (*Environment, error) {
	var e Environment
	var expires sql.NullTime
	var current sql.NullInt64
	var adoption, placement, candidates, balancing, security string
	err := row.Scan(&e.ID, &e.App, &e.Name, &e.Server, &e.IsPreview, &e.Branch,
		&expires, &current, &adoption, &e.Replicas, &placement, &candidates, &balancing, &security, &e.Quarantine, &e.CreatedAt, &e.UpdatedAt)
	if err != nil {
		return nil, err
	}
	if adoption != "" {
		if err := json.Unmarshal([]byte(adoption), &e.Adoption); err != nil {
			return nil, fmt.Errorf("environment %s/%s: reading its adoption: %w", e.App, e.Name, err)
		}
	}
	if placement != "" {
		if err := json.Unmarshal([]byte(placement), &e.Placement); err != nil {
			return nil, fmt.Errorf("environment %s/%s: reading its placement: %w", e.App, e.Name, err)
		}
	}
	if candidates != "" {
		if err := json.Unmarshal([]byte(candidates), &e.Candidates); err != nil {
			return nil, fmt.Errorf("environment %s/%s: reading its candidates: %w", e.App, e.Name, err)
		}
	}
	if balancing != "" {
		if err := json.Unmarshal([]byte(balancing), &e.Balancing); err != nil {
			return nil, fmt.Errorf("environment %s/%s: reading its load balancing: %w", e.App, e.Name, err)
		}
	}
	if err := json.Unmarshal([]byte(security), &e.Security); err != nil {
		return nil, fmt.Errorf("environment %s/%s: reading its security profile: %w", e.App, e.Name, err)
	}
	if expires.Valid {
		e.ExpiresAt = &expires.Time
	}
	if current.Valid {
		e.CurrentDeploymentID = &current.Int64
	}
	return &e, nil
}

// Replicated says whether the environment may run on several nodes: it
// wants more than one replica, or extra ones on intermittent nodes.
func (e *Environment) Replicated() bool {
	return e.Replicas > 1 || e.Placement != nil && e.Placement.Intermittent == "extra"
}

// Quarantined says whether what the environment ran is kept as it was:
// only lifting the quarantine may change it.
func (e *Environment) Quarantined() bool {
	return e.Quarantine == QuarantineOn || e.Quarantine == QuarantineDeploying
}

// UpsertEnvironment creates the app and environment rows if needed and
// refreshes the server and preview settings from the spec.
func (db *DB) UpsertEnvironment(spec *manifest.Spec) (*Environment, error) {
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	if _, err := tx.Exec(`INSERT OR IGNORE INTO apps (name) VALUES (?)`, spec.App); err != nil {
		return nil, err
	}

	var expires any
	if spec.Preview && spec.TTL != "" {
		ttl, _ := time.ParseDuration(spec.TTL)
		expires = time.Now().UTC().Add(ttl)
	}

	// Kept once it exists: a deploy that succeeds changes it (SetDeployedFile)
	profile := manifest.Security{Profile: manifest.ProfileDocker}
	if spec.Security != nil {
		profile = *spec.Security.Resolved()
	}
	security, err := json.Marshal(profile)
	if err != nil {
		return nil, err
	}

	_, err = tx.Exec(`
		INSERT INTO environments (app_id, name, server, is_preview, branch, expires_at, security)
		VALUES ((SELECT id FROM apps WHERE name = ?), ?, ?, ?, ?, ?, ?)
		ON CONFLICT(app_id, name) DO UPDATE SET
			server = excluded.server,
			is_preview = excluded.is_preview,
			branch = excluded.branch,
			expires_at = excluded.expires_at,
			updated_at = CURRENT_TIMESTAMP`,
		spec.App, spec.Environment, spec.Node, spec.Preview, spec.Branch, expires, string(security))
	if err != nil {
		return nil, err
	}
	var envID int64
	if err := tx.QueryRow(`SELECT e.id FROM environments e JOIN apps a ON a.id = e.app_id
		WHERE a.name = ? AND e.name = ?`, spec.App, spec.Environment).Scan(&envID); err != nil {
		return nil, err
	}
	if err := syncFirstReplica(tx, envID); err != nil {
		return nil, err
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return db.GetEnvironment(spec.App, spec.Environment)
}

// SetAdoption records what an environment took over in place. It is set
// once, when the environment is created by an import.
func (db *DB) SetAdoption(envID int64, a *Adoption) error {
	data, err := json.Marshal(a)
	if err != nil {
		return err
	}
	_, err = db.Exec(`UPDATE environments SET adoption = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, string(data), envID)
	return err
}

// FindAdoption returns the environment that adopted the item with this key,
// if any.
func (db *DB) FindAdoption(from, key string) (*Environment, error) {
	envs, err := db.ListEnvironments()
	if err != nil {
		return nil, err
	}
	for i := range envs {
		if a := envs[i].Adoption; a != nil && a.From == from && a.Key == key {
			return &envs[i], nil
		}
	}
	return nil, nil
}

func (db *DB) GetEnvironment(app, name string) (*Environment, error) {
	e, err := scanEnvironment(db.QueryRow(`
		SELECT `+environmentColumns+`
		FROM environments e JOIN apps a ON a.id = e.app_id
		WHERE a.name = ? AND e.name = ?`, app, name))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return e, err
}

func (db *DB) ListEnvironments() ([]Environment, error) {
	rows, err := db.Query(`
		SELECT ` + environmentColumns + `
		FROM environments e JOIN apps a ON a.id = e.app_id
		ORDER BY a.name, e.is_preview, e.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	envs := []Environment{}
	for rows.Next() {
		e, err := scanEnvironment(rows)
		if err != nil {
			return nil, err
		}
		envs = append(envs, *e)
	}
	return envs, rows.Err()
}

func (db *DB) ListExpiredPreviews(now time.Time) ([]Environment, error) {
	rows, err := db.Query(`
		SELECT `+environmentColumns+`
		FROM environments e JOIN apps a ON a.id = e.app_id
		WHERE e.is_preview = 1 AND e.expires_at IS NOT NULL AND e.expires_at < ?`, now.UTC())
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	envs := []Environment{}
	for rows.Next() {
		e, err := scanEnvironment(rows)
		if err != nil {
			return nil, err
		}
		envs = append(envs, *e)
	}
	return envs, rows.Err()
}

// DeleteEnvironment removes the environment, its deployments and proxy host
// records, its private address and the links it provides, and the app
// itself once it has no environments left.
func (db *DB) DeleteEnvironment(id int64) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var appID int64
	var app, name string
	if err := tx.QueryRow(`SELECT a.id, a.name, e.name FROM environments e JOIN apps a ON a.id = e.app_id
		WHERE e.id = ?`, id).Scan(&appID, &app, &name); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM environments WHERE id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`
		DELETE FROM apps WHERE id = ? AND NOT EXISTS (SELECT 1 FROM environments WHERE app_id = ?)`,
		appID, appID); err != nil {
		return err
	}
	if err := dropConsumerGrants(tx, app, name); err != nil {
		return err
	}
	if err := releaseManagedLinks(tx, app, name); err != nil {
		return err
	}
	return tx.Commit()
}

const deploymentColumns = `d.id, d.environment_id, a.name, e.name, COALESCE(d.image, ''), d.spec,
	d.status, COALESCE(d.message, ''), COALESCE(d.log, ''), COALESCE(d.created_by, ''),
	d.created_at, d.finished_at`

const deploymentJoins = `FROM deployments d
	JOIN environments e ON e.id = d.environment_id
	JOIN apps a ON a.id = e.app_id`

func scanDeployment(row interface{ Scan(...any) error }) (*Deployment, error) {
	var d Deployment
	var spec string
	var finished sql.NullTime
	err := row.Scan(&d.ID, &d.EnvironmentID, &d.App, &d.Environment, &d.Image, &spec,
		&d.Status, &d.Message, &d.Log, &d.CreatedBy, &d.CreatedAt, &finished)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(spec), &d.Spec); err != nil {
		return nil, err
	}
	d.Spec.FillSecurity()
	if finished.Valid {
		d.FinishedAt = &finished.Time
	}
	return &d, nil
}

func (db *DB) CreateDeployment(env *Environment, spec *manifest.Spec, createdBy string) (*Deployment, error) {
	data, err := json.Marshal(spec)
	if err != nil {
		return nil, err
	}

	image := spec.Image
	if spec.Source != nil {
		image = spec.Source.Label()
	} else if image == "" {
		image = "compose"
		if images := manifest.ComposeImages(spec.Compose, spec.Env); len(images) > 0 {
			image = strings.Join(images, ", ")
		}
	}

	result, err := db.Exec(`
		INSERT INTO deployments (environment_id, image, spec, status, created_by)
		VALUES (?, ?, ?, ?, ?)`,
		env.ID, image, string(data), DeploymentPending, createdBy)
	if err != nil {
		return nil, err
	}

	id, err := result.LastInsertId()
	if err != nil {
		return nil, err
	}
	return db.GetDeployment(id)
}

func (db *DB) GetDeployment(id int64) (*Deployment, error) {
	d, err := scanDeployment(db.QueryRow(`SELECT `+deploymentColumns+` `+deploymentJoins+` WHERE d.id = ?`, id))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return d, err
}

// ListDeployments returns the most recent deployments of an environment
// (or of every environment when envID is 0), newest first, without logs.
func (db *DB) ListDeployments(envID int64, limit int) ([]Deployment, error) {
	query := `SELECT ` + deploymentColumns + ` ` + deploymentJoins
	args := []any{}
	if envID != 0 {
		query += ` WHERE d.environment_id = ?`
		args = append(args, envID)
	}
	query += ` ORDER BY d.id DESC LIMIT ?`
	args = append(args, limit)

	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	deployments := []Deployment{}
	for rows.Next() {
		d, err := scanDeployment(rows)
		if err != nil {
			return nil, err
		}
		d.Log = ""
		deployments = append(deployments, *d)
	}
	return deployments, rows.Err()
}

// UpdateDeploymentSpec records what a deployment resolved while running,
// such as the commit of a stack from Git.
func (db *DB) UpdateDeploymentSpec(id int64, image string, spec *manifest.Spec) error {
	data, err := json.Marshal(spec)
	if err != nil {
		return err
	}
	_, err = db.Exec(`UPDATE deployments SET image = ?, spec = ? WHERE id = ?`, image, string(data), id)
	return err
}

func (db *DB) AppendDeploymentLog(id int64, line string) error {
	_, err := db.Exec(`UPDATE deployments SET log = log || ? WHERE id = ?`, line+"\n", id)
	return err
}

func (db *DB) SetDeploymentStatus(id int64, status, message string) error {
	var finished any
	if status == DeploymentSucceeded || status == DeploymentFailed {
		finished = time.Now().UTC()
	}
	_, err := db.Exec(`UPDATE deployments SET status = ?, message = ?, finished_at = ? WHERE id = ?`,
		status, message, finished, id)
	return err
}

// SetCurrentDeployment records what the environment runs, and that its
// replica on the environment's node runs it.
func (db *DB) SetCurrentDeployment(envID, deploymentID int64) error {
	return db.setCurrentDeployment(envID, deploymentID, false)
}

// SetDeployedFile is SetCurrentDeployment for a deploy from docktrine.yaml:
// load balancing changed since the last one goes back to what it says, and
// its security profile becomes the environment's, in the same transaction.
// Rollbacks and restores leave the environment's as it is.
func (db *DB) SetDeployedFile(envID, deploymentID int64) error {
	return db.setCurrentDeployment(envID, deploymentID, true)
}

// SetBalancing saves an environment's changed load balancing settings; nil
// drops them.
func (db *DB) SetBalancing(envID int64, c *BalancingChange) error {
	var v any
	if c != nil {
		data, err := json.Marshal(c)
		if err != nil {
			return err
		}
		v = string(data)
	}
	_, err := db.Exec(`UPDATE environments SET balancing = ? WHERE id = ?`, v, envID)
	return err
}

func (db *DB) setCurrentDeployment(envID, deploymentID int64, file bool) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`
		UPDATE environments SET current_deployment_id = ?, updated_at = CURRENT_TIMESTAMP
		WHERE id = ?`, deploymentID, envID); err != nil {
		return err
	}
	if _, err := tx.Exec(`
		UPDATE replicas SET deployment_id = ?, state = ?, lost_at = NULL, updated_at = CURRENT_TIMESTAMP
		WHERE environment_id = ? AND server = (SELECT server FROM environments WHERE id = ?)`,
		deploymentID, ReplicaRunning, envID, envID); err != nil {
		return err
	}
	if file {
		if _, err := tx.Exec(`UPDATE environments SET balancing = NULL,
			security = COALESCE((SELECT json_extract(spec, '$.security') FROM deployments WHERE id = ?), security)
			WHERE id = ?`, deploymentID, envID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// FailStaleDeployments marks deployments left running by a previous process
// as failed, so they don't block new deploys after a restart.
func (db *DB) FailStaleDeployments() error {
	// A replica it was draining goes back in the pool; the gateway's checks
	// keep it out if it doesn't answer
	if _, err := db.Exec(`UPDATE replicas SET state = ?, updated_at = CURRENT_TIMESTAMP WHERE state IN (?, ?)`,
		ReplicaRunning, ReplicaDraining, ReplicaStopping); err != nil {
		return err
	}
	_, err := db.Exec(`
		UPDATE deployments SET status = ?, message = 'interrupted by server restart', finished_at = ?
		WHERE status IN (?, ?)`,
		DeploymentFailed, time.Now().UTC(), DeploymentPending, DeploymentRunning)
	return err
}

func (db *DB) HasActiveDeployment(envID int64) (bool, error) {
	var count int
	err := db.QueryRow(`SELECT COUNT(*) FROM deployments WHERE environment_id = ? AND status IN (?, ?)`,
		envID, DeploymentPending, DeploymentRunning).Scan(&count)
	return count > 0, err
}

type ProxyHost struct {
	Domain string
	NpmID  int64
}

func (db *DB) ListProxyHosts(envID int64) ([]ProxyHost, error) {
	rows, err := db.Query(`SELECT domain, npm_id FROM proxy_hosts WHERE environment_id = ?`, envID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	hosts := []ProxyHost{}
	for rows.Next() {
		var h ProxyHost
		if err := rows.Scan(&h.Domain, &h.NpmID); err != nil {
			return nil, err
		}
		hosts = append(hosts, h)
	}
	return hosts, rows.Err()
}

func (db *DB) SaveProxyHost(envID int64, domain string, npmID int64) error {
	_, err := db.Exec(`
		INSERT INTO proxy_hosts (environment_id, domain, npm_id) VALUES (?, ?, ?)
		ON CONFLICT(domain) DO UPDATE SET environment_id = excluded.environment_id, npm_id = excluded.npm_id`,
		envID, domain, npmID)
	return err
}

// ProxyHostEnvironment returns the environment whose NPM proxy host serves
// domain, or 0.
func (db *DB) ProxyHostEnvironment(domain string) (int64, error) {
	var id int64
	err := db.QueryRow(`SELECT environment_id FROM proxy_hosts WHERE domain = ?`, domain).Scan(&id)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	return id, err
}

func (db *DB) DeleteProxyHost(domain string) error {
	_, err := db.Exec(`DELETE FROM proxy_hosts WHERE domain = ?`, domain)
	return err
}

// InProgress lists deployments, backups and changes of databases that are
// running, as "app/env deploy #12", "app/env backup #3" or "database shop-db
// create", for the updater: restarting
// Docktrine would cut them short. Ones older than the longest a deploy can
// take (with a backup first) were cut short already, by a crash say.
func (db *DB) InProgress() ([]string, error) {
	since := time.Now().UTC().Add(-3 * time.Hour)
	busy := []string{}
	rows, err := db.Query(`SELECT d.id, a.name, e.name FROM deployments d
		JOIN environments e ON e.id = d.environment_id JOIN apps a ON a.id = e.app_id
		WHERE d.status IN (?, ?) AND d.created_at > ? ORDER BY d.id`, DeploymentPending, DeploymentRunning, since)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id int64
		var app, env string
		if err := rows.Scan(&id, &app, &env); err != nil {
			rows.Close()
			return nil, err
		}
		busy = append(busy, fmt.Sprintf("%s/%s deploy #%d", app, env, id))
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows, err = db.Query(`SELECT id, app, environment FROM backups WHERE status = ? AND created_at > ? ORDER BY id`, BackupRunning, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var app, env string
		if err := rows.Scan(&id, &app, &env); err != nil {
			return nil, err
		}
		busy = append(busy, fmt.Sprintf("%s/%s backup #%d", app, env, id))
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// A backup that is on its node already, and on its way elsewhere
	copies, err := db.Query(`SELECT DISTINCT b.id, b.app, b.environment FROM backup_copies c JOIN backups b ON b.id = c.backup_id
		WHERE c.status = ? AND c.created_at > ? AND b.status <> ? ORDER BY b.id`, CopyRunning, since, BackupRunning)
	if err != nil {
		return nil, err
	}
	defer copies.Close()
	for copies.Next() {
		var id int64
		var app, env string
		if err := copies.Scan(&id, &app, &env); err != nil {
			return nil, err
		}
		busy = append(busy, fmt.Sprintf("%s/%s backup #%d", app, env, id))
	}
	if err := copies.Err(); err != nil {
		return nil, err
	}
	// These go on after a restart, but the database may be down meanwhile.
	// One that is only waiting for a lost node to clean up doesn't count
	databases, err := db.Query(`SELECT d.name, o.kind FROM managed_database_operations o
		JOIN managed_databases d ON d.id = o.database_id WHERE o.status = ? AND o.created_at > ? ORDER BY o.id`, OperationRunning, since)
	if err != nil {
		return nil, err
	}
	defer databases.Close()
	for databases.Next() {
		var name, kind string
		if err := databases.Scan(&name, &kind); err != nil {
			return nil, err
		}
		busy = append(busy, fmt.Sprintf("database %s %s", name, kind))
	}
	return busy, databases.Err()
}
