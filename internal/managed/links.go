package managed

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/go-connections/nat"
)

// A database's name on the private network, and the apps linked to it
// (docs/roadmap/managed-databases.md#names-and-links).

const (
	// After a rotation, how long connections with the old password have to
	// end by themselves
	retireGrace = 2 * time.Minute
	// A cleanup that failed is tried again after this
	cleanupRetry = 15 * time.Minute
	pollEvery    = time.Second
)

// Outside is what the manager needs of the rest of Docktrine.
type Outside struct {
	// The WireGuard hub (wgnet/hub.Manager)
	Firewall interface {
		deploy.NodeFirewall
		deploy.ServiceFirewall
	}
	LoadBalancer interface {
		Apply(ctx context.Context, cause string) (bool, error)
		Push(cause string)
	}
	// Deploy starts an environment again as it is, with its secrets as they
	// are now
	Deploy func(spec *manifest.Spec, by string) (*database.Deployment, error)
	// The secrets' box
	Encrypt func(string) ([]byte, error)
	Decrypt func([]byte) (string, error)
	// The registry the engine's images are in: a repository's tags, and the
	// digest of an image. Without them only the versions that Docktrine
	// comes with are known
	Tags   func(ctx context.Context, repository string) ([]string, error)
	Digest func(ctx context.Context, image string) (string, error)
	// How often it's asked by itself; 0 for only when someone does
	ReleasesEvery time.Duration
}

// Connect gives the manager what linking apps takes.
func (m *Manager) Connect(o Outside) { m.net = o }

// Hostname is a database's name on the private network.
func Hostname(name string) string { return name + ".internal" }

// address is where a node's containers are published for the gateway, or
// why there is no such place.
func (m *Manager) address(server string) (address, why string, err error) {
	if m.net.Firewall == nil || m.net.LoadBalancer == nil {
		return "", "the private network isn't running here", nil
	}
	n, err := m.db.GetNetwork()
	if err != nil {
		return "", "", err
	}
	if n == nil || !n.Enabled {
		return "", "the private network is off: turn it on with docktrine network enable", nil
	}
	settings, err := m.db.GetLBSettings()
	if err != nil {
		return "", "", err
	}
	if !settings.Active() {
		return "", "Docktrine's load balancer, which databases' names go through, isn't on", nil
	}
	s, err := m.db.GetServerByName(server)
	if err != nil {
		return "", "", err
	}
	if s == nil {
		return "", "", errNodeRemoved
	}
	if strings.HasPrefix(s.Host, "unix://") {
		// The gateway's own machine
		return "127.0.0.1", "", nil
	}
	member, err := m.db.GetNetworkMemberByServer(s.ID)
	if err != nil {
		return "", "", err
	}
	if member == nil {
		return "", fmt.Sprintf("the node %s isn't on the private network: move it over with docktrine network join %s", server, server), nil
	}
	return member.Address, "", nil
}

// publish gives the database its name: an address on the network, whose
// route leads to the primary's port on its node. The container phase makes
// it so. Without the network the database works, but not for apps.
func (j *job) publish(ctx context.Context) error {
	address, why, err := j.m.address(j.inst.Server)
	if err != nil {
		return err
	}
	if why != "" {
		if j.op.Kind == database.OperationLink {
			return errors.New(why)
		}
		j.logf("It has no name on the private network yet, so apps can't be linked: %s", why)
		return nil
	}
	kind := database.EndpointPrimary
	if j.inst.Role == database.RoleReplica {
		kind = database.EndpointReplicas
	}
	endpoint, err := j.m.db.EnsureManagedEndpoint(j.db.ID, kind, j.m.driver.Port())
	if err != nil {
		return err
	}
	lo, hi := deploy.NodePortRange()
	if err := j.m.db.EnsureManagedNodePort(j.inst, address, lo, hi); err != nil {
		return err
	}
	j.publishedAt(address)
	changed, err := j.m.setRoutes(j.db.ID)
	if err != nil {
		return err
	}
	// No name leads to a replica yet
	if !changed && kind == database.EndpointPrimary {
		return nil
	}
	j.logf("Its name is %s (%s)", database.ManagedHostname(j.db.Name, kind), endpoint.Address)
	// The node's firewall first: its port is the gateway's alone
	s, err := j.m.db.GetServerByName(j.inst.Server)
	if err != nil {
		return err
	}
	if s != nil {
		if err := j.m.net.Firewall.ApplyNodeAccess(ctx, s); err != nil {
			return fmt.Errorf("the firewall of %s: %w", s.Name, err)
		}
	}
	return j.load(ctx)
}

// portTaken says whether a container didn't start because something else on
// the node has its port.
func portTaken(err error) bool {
	return strings.Contains(err.Error(), "port is already allocated") || strings.Contains(err.Error(), "address already in use")
}

// nextPort publishes the database on the next port, as something Docktrine
// doesn't know of has this one: the database mustn't stay down for that.
func (j *job) nextPort(ctx context.Context) error {
	j.logf("Something else on %s has port %d: trying the next one", j.inst.Server, j.inst.NodePort)
	address, _, err := j.m.address(j.inst.Server)
	if err != nil {
		return err
	}
	_, hi := deploy.NodePortRange()
	from := j.inst.NodePort + 1
	j.inst.NodePort = 0
	if err := j.m.db.EnsureManagedNodePort(j.inst, address, from, hi); err != nil {
		return err
	}
	if err := j.publish(ctx); err != nil {
		return err
	}
	if err := j.n.removeContainer(ctx, j.target); err != nil {
		return err
	}
	return j.container(ctx)
}

func (j *job) publishedAt(address string) {
	j.published = j.m.portAt(address, j.inst.NodePort)
}

// load gives the load balancer the routes. One that doesn't answer gets
// them later, by itself.
func (j *job) load(ctx context.Context) error {
	warning, err := j.m.loadRoutes(ctx, j.db.Name)
	if warning != nil {
		j.logf("WARNING: the load balancer: %v; it gets the route once it answers", warning)
	}
	return err
}

func (m *Manager) loadRoutes(ctx context.Context, name string) (warning, err error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	_, err = m.net.LoadBalancer.Apply(ctx, "database:"+name)
	var refused *lb.AdminError
	if errors.As(err, &refused) {
		return nil, fmt.Errorf("the load balancer refused its route: %s", refused.Message)
	}
	return err, nil
}

// findPublished is for an operation that goes on after its publish phase.
func (j *job) findPublished(context.Context) error {
	endpoint, err := j.m.db.GetManagedEndpoint(j.db.ID, database.EndpointPrimary)
	if err != nil || endpoint == nil || j.inst.NodePort == 0 {
		return err
	}
	address, why, err := j.m.address(j.inst.Server)
	if err == nil && why == "" {
		j.publishedAt(address)
	}
	return err
}

// isPublished says whether the container is published where it should be.
func (j *job) isPublished(c *container.InspectResponse) bool {
	have := nat.PortMap{}
	if c.HostConfig != nil {
		have = c.HostConfig.PortBindings
	}
	if len(have) != len(j.published) {
		return false
	}
	for port, want := range j.published {
		if len(have[port]) != 1 || have[port][0] != want[0] {
			return false
		}
	}
	return true
}

// open pushes who may connect now to the gateway and the nodes. One that is
// away gets it when it's back.
func (j *job) open(ctx context.Context) error {
	if j.m.net.Firewall == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	pushed, err := j.m.net.Firewall.SyncServices(ctx)
	if len(pushed) > 0 {
		j.logf("Updated the firewall of %s", strings.Join(pushed, ", "))
	}
	if err != nil {
		j.logf("WARNING: the firewall: %v; it's pushed again shortly", err)
	}
	return nil
}

// closed is open for a database that is gone.
func (m *Manager) closed() {
	if m.net.Firewall == nil || m.net.LoadBalancer == nil {
		return
	}
	m.net.LoadBalancer.Push("database")
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if _, err := m.net.Firewall.SyncServices(ctx); err != nil {
		logger.Warn("Databases: the firewall: " + err.Error())
	}
}

func newPassword() (string, error) {
	b := make([]byte, 24)
	_, err := rand.Read(b)
	return hex.EncodeToString(b), err
}

func (j *job) theLink() (*database.ManagedLink, error) {
	l, err := j.m.db.GetManagedLink(j.db.ID, j.op.Params.App, j.op.Params.Environment)
	if err == nil && l == nil {
		err = fmt.Errorf("%s/%s was destroyed or unlinked meanwhile", j.op.Params.App, j.op.Params.Environment)
	}
	return l, err
}

// connection makes a password for one of a link's roles, and returns the
// connection strings with it, encrypted.
func (j *job) connection(ctx context.Context, l *database.ManagedLink, slot string) (c database.LinkConnection, err error) {
	password, err := newPassword()
	if err != nil {
		return c, err
	}
	d := j.m.driver
	role := d.LoginRole(l.DBName, slot)
	if err := d.EnableRole(ctx, j.n, j.in, role, password); err != nil {
		return c, fmt.Errorf("setting the password of %s: %w", role, err)
	}
	if c.Primary, err = j.m.net.Encrypt(d.URL(Hostname(j.db.Name), d.Port(), l.DBName, role, password)); err != nil || l.ReplicasKey == "" {
		return c, err
	}
	c.Replicas, err = j.m.replicasConnection(j.db.Name, l, role, password)
	return c, err
}

func (m *Manager) replicasConnection(name string, l *database.ManagedLink, role, password string) ([]byte, error) {
	return m.net.Encrypt(m.driver.ReplicaURL(database.ManagedHostname(name, database.EndpointReplicas), m.driver.Port(), l.DBName, role, password))
}

// link makes the app's database and its way to sign in, and sets its
// secret. Killed anywhere, it starts over with another password.
func (j *job) link(ctx context.Context) error {
	l, err := j.theLink()
	if err != nil {
		return err
	}
	if l.State == database.LinkLinked {
		return nil // killed right after it was
	}
	j.logf("Making the database %s for %s", l.DBName, l.Consumer())
	if err := j.m.driver.EnsureDatabase(ctx, j.n, j.in, l.DBName); err != nil {
		if errors.Is(err, ErrNameTaken) {
			// Nothing of it is the app's: the next try takes another name
			err = errors.Join(err, j.m.db.ForgetManagedLinkName(l.ID))
		}
		return err
	}
	if _, err := j.m.driver.DisableRoles(ctx, j.n, j.in, j.m.driver.LoginRole(l.DBName, "b")); err != nil {
		return err
	}
	value, err := j.connection(ctx, l, "a")
	if err != nil {
		return err
	}
	if l.ReplicasKey != "" {
		if err := j.m.nameReplicas(ctx, j.db.ID); err != nil {
			return err
		}
	}
	if err := j.m.db.FinishManagedLink(l, "a", value); err != nil {
		return err
	}
	j.logf("Set the secret %s of %s, for its next deploy", l.SecretKey, l.Consumer())
	return nil
}

// failLink leaves a link that failed as it was before, but for what it made
// in the server, which can't be signed in to.
func (j *job) failLink() error {
	l, err := j.m.db.GetManagedLink(j.db.ID, j.op.Params.App, j.op.Params.Environment)
	if err != nil || l == nil {
		return err
	}
	return j.m.db.FailManagedLink(l.ID)
}

// unlink takes the roles of every closed link away.
func (j *job) unlink(ctx context.Context) error {
	links, err := j.m.db.ListManagedLinks(j.db.ID)
	if err != nil {
		return err
	}
	d := j.m.driver
	for i := range links {
		l := &links[i]
		if l.State != database.LinkUnlinking {
			continue
		}
		cut, err := d.DisableRoles(ctx, j.n, j.in, d.LoginRole(l.DBName, "a"), d.LoginRole(l.DBName, "b"))
		if err != nil {
			return fmt.Errorf("disabling the roles of %s: %w", l.Consumer(), err)
		}
		if l.DropData {
			j.logf("Deleting the database %s of %s", l.DBName, l.Consumer())
			if err := d.DropDatabase(ctx, j.n, j.in, l.DBName); err != nil {
				return fmt.Errorf("deleting the database %s: %w", l.DBName, err)
			}
		} else {
			j.logf("Unlinked %s, and cut %s. Its data is kept in the database %s", l.Consumer(), connections(cut), l.DBName)
		}
		if err := j.m.db.UnlinkedManagedLink(l); err != nil {
			return err
		}
	}
	return nil
}

func otherSlot(slot string) string {
	if slot == "a" {
		return "b"
	}
	return "a"
}

// newPassword gives the role that isn't used a password, and puts it in the
// secret. After a rotation that wasn't finished the app may still use the
// other role: then there is a new password already, and the deploy is what's
// left.
func (j *job) newPassword(ctx context.Context) error {
	l, err := j.theLink()
	if err != nil {
		return err
	}
	if l.Retiring {
		j.logf("The last rotation isn't finished: going on with its password")
		return nil
	}
	slot := otherSlot(l.Active)
	value, err := j.connection(ctx, l, slot)
	if err != nil {
		return err
	}
	if err := j.m.db.SwitchManagedLink(l, slot, value); err != nil {
		return err
	}
	j.logf("Changed the secret %s of %s. The old password works until the app has the new one", l.SecretKey, l.Consumer())
	return nil
}

func (j *job) deployConsumer(ctx context.Context) error {
	app, env := j.op.Params.App, j.op.Params.Environment
	for {
		e, err := j.m.db.GetEnvironment(app, env)
		if err != nil {
			return err
		}
		if e == nil || e.CurrentDeploymentID == nil {
			j.logf("%s/%s isn't deployed: it gets the new password when it is", app, env)
			return nil
		}
		if e.Quarantined() {
			// Whoever has the old password is why it's rotated
			j.logf("%s/%s is in quarantine: it gets the new password when it's deployed again", app, env)
			return nil
		}
		current, err := j.m.db.GetDeployment(*e.CurrentDeploymentID)
		if err != nil {
			return err
		}
		busy, err := j.m.db.HasActiveDeployment(e.ID)
		if err != nil {
			return err
		}
		if !busy {
			dep, err := j.m.net.Deploy(current.Spec, j.op.CreatedBy+" (password rotation)")
			if err != nil {
				return fmt.Errorf("%s/%s couldn't be deployed, so its old password still works; rotate again to finish: %w", app, env, err)
			}
			j.logf("Deploying %s/%s with the new password: deployment #%d", app, env, dep.ID)
			return j.awaitDeployment(ctx, dep.ID)
		}
		if err := pause(ctx); err != nil {
			return fmt.Errorf("%s/%s kept deploying, so its old password still works; rotate again to finish", app, env)
		}
	}
}

func (j *job) awaitDeployment(ctx context.Context, id int64) error {
	for {
		dep, err := j.m.db.GetDeployment(id)
		if err != nil {
			return err
		}
		if dep == nil {
			return errors.New("the environment was destroyed meanwhile")
		}
		switch dep.Status {
		case database.DeploymentSucceeded:
			return nil
		case database.DeploymentFailed:
			return fmt.Errorf("deployment #%d failed, so the old password still works; fix it and rotate again to finish: %s", id, dep.Message)
		}
		if err := pause(ctx); err != nil {
			return fmt.Errorf("deployment #%d takes too long; the old password still works. Rotate again to finish", id)
		}
	}
}

func pause(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(pollEvery):
		return nil
	}
}

// retirePassword ends the old password once nothing uses it, or after a
// while: the app has the new one, so whoever is left isn't the app.
func (j *job) retirePassword(ctx context.Context) error {
	l, err := j.theLink()
	if err != nil {
		return err
	}
	old := j.m.driver.LoginRole(l.DBName, otherSlot(l.Active))
	for deadline := time.Now().Add(retireGrace); ; {
		n, err := j.m.driver.Connections(ctx, j.n, j.in, old)
		if err != nil {
			return err
		}
		if n == 0 || time.Now().After(deadline) {
			break
		}
		if err := pause(ctx); err != nil {
			return err
		}
	}
	cut, err := j.m.driver.DisableRoles(ctx, j.n, j.in, old)
	if err != nil {
		return err
	}
	if cut > 0 {
		j.logf("WARNING: cut %s that still used the old password %s after the deploy", connections(cut), retireGrace)
	}
	j.logf("The old password works no more")
	return j.m.db.RetiredManagedLink(l.ID)
}

// LinkRequest is what someone asks for.
type LinkRequest struct {
	App         string `json:"app"`
	Environment string `json:"environment"`
	// The app's database in the server; the app's name when empty, or the
	// one it had
	DBName string `json:"dbname"`
	// The secret for the connection string; DATABASE_URL when empty
	Secret string `json:"secret"`
	// One more, only to read, that leads to the replicas; none when empty.
	// Null leaves it as it is
	ReplicasSecret *string `json:"replicas_secret"`
}

func (r *LinkRequest) replicas() string {
	if r.ReplicasSecret == nil {
		return ""
	}
	return *r.ReplicasSecret
}

var secretPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func (m *Manager) normalizeLink(req *LinkRequest) error {
	if req.Secret == "" {
		req.Secret = manifest.DefaultDatabaseSecret
	}
	if !secretPattern.MatchString(req.Secret) {
		return fmt.Errorf("%q can't be the name of a secret", req.Secret)
	}
	if r := req.replicas(); r != "" && !secretPattern.MatchString(r) {
		return fmt.Errorf("%q can't be the name of a secret", r)
	} else if r == req.Secret {
		return fmt.Errorf("the replicas need a secret of their own: %s is the primary's", r)
	}
	if _, env, err := manifest.ParseAppRef(req.App + "/" + req.Environment); err != nil {
		return err
	} else if env == manifest.AnyEnvironment {
		return errors.New("name one environment, or preview for every preview")
	}
	if req.DBName == "" {
		return nil
	}
	if req.Environment == manifest.PreviewEnvironment {
		return errors.New("each preview has a database of its own: leave its name out")
	}
	return m.driver.CheckDatabase(req.DBName)
}

// databaseFor is the name of an app's database when nobody chose one.
func databaseFor(app, env string, preview bool) string {
	name := app
	if preview {
		name += "_" + env
	}
	if len(name) > 60 {
		sum := sha256.Sum256([]byte(name))
		name = name[:51] + "_" + hex.EncodeToString(sum[:4])
	}
	return name
}

// Link links an environment. For an app's preview environment it approves
// them: each preview is linked when it's deployed. The operation is nil when
// nothing has to run.
func (m *Manager) Link(d *database.ManagedDatabase, req LinkRequest, by string) (*database.ManagedDatabase, *database.ManagedOperation, error) {
	l, err := m.db.GetManagedLink(d.ID, req.App, req.Environment)
	if err != nil {
		return nil, nil, err
	}
	if l != nil && req.Secret == "" {
		// The one it has, or that was asked for
		req.Secret = l.SecretKey
	}
	if l != nil && req.ReplicasSecret == nil {
		req.ReplicasSecret = &l.ReplicasKey
	}
	if err := m.normalizeLink(&req); err != nil {
		return nil, nil, &InvalidError{err}
	}
	if req.Environment == manifest.PreviewEnvironment {
		return d, nil, m.db.ApproveManagedPreviews(d.ID, req.App, req.Secret, req.replicas(), by)
	}
	if l != nil && l.State == database.LinkLinked {
		return d, nil, m.changeLink(d, l, req)
	}
	e, err := m.db.GetEnvironment(req.App, req.Environment)
	if err != nil {
		return nil, nil, err
	}
	return m.beginLink(d, req, e != nil && e.IsPreview, by)
}

func (m *Manager) beginLink(d *database.ManagedDatabase, req LinkRequest, preview bool, by string) (*database.ManagedDatabase, *database.ManagedOperation, error) {
	if m.net.Encrypt == nil {
		return nil, nil, errors.New("apps can't be linked here")
	}
	fallback := databaseFor(req.App, req.Environment, preview)
	if req.DBName == "" {
		if err := m.driver.CheckDatabase(fallback); err != nil {
			return nil, nil, &InvalidError{err}
		}
	}
	op, err := m.db.BeginManagedLink(&database.ManagedLink{DatabaseID: d.ID, Database: d.Name, App: req.App, Environment: req.Environment,
		Preview: preview, DBName: req.DBName, SecretKey: req.Secret, ReplicasKey: req.replicas()}, fallback, by)
	if err != nil {
		return nil, nil, err
	}
	return m.begun(op)
}

// changeLink changes what can be changed of a link: its secrets' names, and
// whether it has the one for replicas.
func (m *Manager) changeLink(d *database.ManagedDatabase, l *database.ManagedLink, req LinkRequest) error {
	if req.DBName != "" && req.DBName != l.DBName {
		return fmt.Errorf("%w: %s is linked to the database %s in %s already; unlink it first", ErrLink, l.Consumer(), l.DBName, l.Database)
	}
	if key := req.replicas(); req.ReplicasSecret != nil && key != l.ReplicasKey {
		var value []byte
		if key != "" {
			password, err := m.linkPassword(l)
			if err != nil {
				return fmt.Errorf("the password of %s: %w", l.Consumer(), err)
			}
			if value, err = m.replicasConnection(d.Name, l, m.driver.LoginRole(l.DBName, l.Active), password); err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			if err := m.nameReplicas(ctx, d.ID); err != nil {
				return err
			}
		}
		if err := m.db.SetManagedLinkReplicas(l, key, value); err != nil {
			return err
		}
	}
	if req.Secret == l.SecretKey {
		return nil
	}
	return m.db.RenameManagedLinkSecret(l, req.Secret)
}

// linkPassword is what a linked app signs in with, from its secret.
func (m *Manager) linkPassword(l *database.ManagedLink) (string, error) {
	secrets, err := m.db.ManagedLinkSecrets(l.App, l.Environment)
	if err != nil {
		return "", err
	}
	if m.net.Decrypt == nil {
		return "", errors.New("there is nothing to decrypt its secret with")
	}
	value, err := m.net.Decrypt(secrets[l.SecretKey])
	if err != nil {
		return "", errors.New("its secret can't be decrypted")
	}
	u, err := url.Parse(value)
	if err != nil || u.User == nil {
		return "", errors.New("its secret isn't a connection string") // which isn't in the error
	}
	password, _ := u.User.Password()
	return password, nil
}

// InvalidError is a request that no database would take.
type InvalidError struct{ error }

// ErrLink is a link that can't be made or changed as asked.
var ErrLink = errors.New("can't change the link")

// ErrNameTaken is for a name in a server that isn't Docktrine's. It reads as
// the start of what is there.
var ErrNameTaken = errors.New("there is")

// ErrNotLinked is for an environment without a link.
var ErrNotLinked = errors.New("it isn't linked to this database")

// Unlink closes a link: at once for the network, and in the background in
// the server. dropData also deletes its data, also of one unlinked before.
// Refusing a request is unlinking it. The operation is nil when nothing has
// to run.
func (m *Manager) Unlink(d *database.ManagedDatabase, app, env string, dropData bool, by string) (*database.ManagedDatabase, *database.ManagedOperation, error) {
	l, err := m.db.GetManagedLink(d.ID, app, env)
	if err != nil {
		return nil, nil, err
	}
	if l == nil || l.State == database.LinkUnlinked && !(dropData && l.DBName != "") && env != manifest.PreviewEnvironment {
		return nil, nil, ErrNotLinked
	}
	if l.State == database.LinkPending {
		return d, nil, m.db.RefuseManagedLink(l.ID, by)
	}
	op, err := m.db.BeginManagedUnlink(l, dropData, by)
	if err != nil {
		return nil, nil, err
	}
	return m.begun(op)
}

// UnlinkPlan is what unlinking would do.
type UnlinkPlan struct {
	// Environments that lose the database
	Apps    []string `json:"apps"`
	Deletes []string `json:"deletes"`
	Keeps   []string `json:"keeps"`
}

// PlanUnlink says what Unlink would do.
func (m *Manager) PlanUnlink(d *database.ManagedDatabase, app, env string, dropData bool) (*UnlinkPlan, error) {
	links, err := m.db.ListManagedLinks(d.ID)
	if err != nil {
		return nil, err
	}
	p := &UnlinkPlan{Apps: []string{}, Deletes: []string{}, Keeps: []string{}}
	found := false
	for i := range links {
		l := &links[i]
		if l.App != app || l.Environment != env && !(env == manifest.PreviewEnvironment && l.Preview) {
			continue
		}
		found = true
		if l.State == database.LinkLinked {
			p.Apps = append(p.Apps, l.Consumer())
		}
		if l.DBName == "" || l.State == database.LinkPending {
			continue
		}
		if dropData {
			p.Deletes = append(p.Deletes, "database "+l.DBName)
		} else {
			p.Keeps = append(p.Keeps, "database "+l.DBName)
		}
	}
	if !found {
		return nil, ErrNotLinked
	}
	return p, nil
}

// Rotate gives a linked environment a new password: it's deployed again
// with it, and then the old one stops working.
func (m *Manager) Rotate(d *database.ManagedDatabase, app, env, by string) (*database.ManagedDatabase, *database.ManagedOperation, error) {
	l, err := m.db.GetManagedLink(d.ID, app, env)
	if err != nil {
		return nil, nil, err
	}
	if l == nil {
		return nil, nil, ErrNotLinked
	}
	op, err := m.db.BeginManagedRotation(l, by)
	if err != nil {
		return nil, nil, err
	}
	return m.begun(op)
}

// cleanLinks starts what is left of the links whose environment was
// destroyed, on the databases that run and aren't busy.
func (m *Manager) cleanLinks() {
	links, err := m.db.ManagedLinksToClean()
	if err != nil {
		logger.Error(err, "Failed to read the databases' closed links")
		return
	}
	seen := map[int64]bool{}
	for _, l := range links {
		if seen[l.DatabaseID] {
			continue
		}
		seen[l.DatabaseID] = true
		ops, err := m.db.ListManagedOperations(l.DatabaseID, 1)
		if err != nil {
			logger.Error(err, "Failed to read a database's operations")
			continue
		}
		if len(ops) > 0 && ops[0].Kind == database.OperationUnlink && ops[0].Status == database.OperationFailed &&
			ops[0].FinishedAt != nil && time.Since(*ops[0].FinishedAt) < cleanupRetry {
			continue
		}
		op, err := m.db.BeginManagedCleanup(l.DatabaseID, "docktrine")
		if errors.Is(err, database.ErrDatabaseBusy) || errors.Is(err, database.ErrDatabaseState) {
			continue
		}
		if err != nil {
			logger.Error(err, "Failed to clean up a database's links")
			continue
		}
		m.start(op)
	}
}

// EnvironmentGone is for once an environment was destroyed: its links are
// closed, and their roles go now if the databases run.
func (m *Manager) EnvironmentGone() { m.cleanLinks() }

// LinkForDeploy links what a deploy declares, before its containers start,
// and waits for it. may says whether whoever deploys may decide for the
// database; without, the link waits for someone who does. The warnings are
// for links that aren't there. fromFile is a deploy of docktrine.yaml, whose
// names count over the link's.
func (m *Manager) LinkForDeploy(ctx context.Context, spec *manifest.Spec, may func(*database.ManagedDatabase) bool, by string, fromFile bool, logf func(string, ...any)) (warnings []string, err error) {
	for _, want := range spec.Databases {
		w, err := m.linkForDeploy(ctx, spec, want, may, by, fromFile, logf)
		if err != nil {
			return warnings, fmt.Errorf("databases: %s: %w", want.Name, err)
		}
		if w != "" {
			warnings = append(warnings, fmt.Sprintf("databases: %s: %s; %s isn't set", want.Name, w, want.SecretName()))
		}
	}
	return warnings, nil
}

func (m *Manager) linkForDeploy(ctx context.Context, spec *manifest.Spec, want manifest.DatabaseLink, may func(*database.ManagedDatabase) bool, by string, fromFile bool, logf func(string, ...any)) (string, error) {
	req := LinkRequest{App: spec.App, Environment: spec.Environment, DBName: want.Database, Secret: want.SecretName()}
	if want.ReplicasSecret != "" {
		req.ReplicasSecret = &want.ReplicasSecret
	}
	if spec.Preview {
		req.DBName = ""
	}
	if err := m.normalizeLink(&req); err != nil {
		return "", err
	}
	command := fmt.Sprintf("docktrine db link %s %s/%s", want.Name, spec.App, spec.Environment)
	if spec.Preview {
		command = fmt.Sprintf("docktrine db link %s %s/%s", want.Name, spec.App, manifest.PreviewEnvironment)
	}
	for waited := false; ; {
		d, err := m.db.GetManagedDatabase(want.Name)
		if err != nil {
			return "", err
		}
		if d == nil {
			return "there is no such database", nil
		}
		l, err := m.db.GetManagedLink(d.ID, req.App, req.Environment)
		if err != nil {
			return "", err
		}
		if l != nil && l.State == database.LinkLinked {
			if !fromFile {
				return "", nil
			}
			return "", m.changeLink(d, l, req)
		}

		// Whether it may: previews are decided on together
		decided := l
		if spec.Preview {
			if decided, err = m.db.GetManagedLink(d.ID, req.App, manifest.PreviewEnvironment); err != nil {
				return "", err
			}
		}
		if decided != nil && decided.Revoked {
			return fmt.Sprintf("unlinked by %s; link it again with %s", decided.By, command), nil
		}
		approved := spec.Preview && decided != nil && decided.State == database.LinkApproved
		if !approved && (may == nil || !may(d)) {
			ask := &database.ManagedLink{DatabaseID: d.ID, App: req.App, Environment: req.Environment, DBName: req.DBName, SecretKey: req.Secret, ReplicasKey: req.replicas(), By: by}
			if spec.Preview {
				ask.Environment = manifest.PreviewEnvironment
			}
			if _, err := m.db.RequestManagedLink(ask); err != nil {
				return "", err
			}
			return "pending, until someone who may manage the database approves it with " + command, nil
		}

		_, op, err := m.beginLink(d, req, spec.Preview, by)
		if errors.Is(err, database.ErrDatabaseBusy) {
			if !waited {
				waited = true
				logf("Waiting for the database %s: something else is being done to it", d.Name)
			}
			// What it waits for may be its own old link's cleanup
			m.cleanLinks()
			if err := pause(ctx); err != nil {
				return "", database.ErrDatabaseBusy
			}
			continue
		}
		if err != nil {
			return "", err
		}
		logf("Linking the database %s", d.Name)
		return "", m.await(ctx, d.ID, op.ID)
	}
}

// await waits until an operation is finished, and returns why it failed.
func (m *Manager) await(ctx context.Context, databaseID, id int64) error {
	for {
		ops, err := m.db.ListManagedOperations(databaseID, 10)
		if err != nil {
			return err
		}
		found := false
		for _, op := range ops {
			if op.ID != id {
				continue
			}
			found = true
			switch op.Status {
			case database.OperationSucceeded:
				return nil
			case database.OperationFailed:
				return errors.New(op.Message)
			}
		}
		if !found {
			return errors.New("the database was destroyed meanwhile")
		}
		if err := pause(ctx); err != nil {
			return errors.New("linking it takes too long")
		}
	}
}

func connections(n int) string {
	if n == 1 {
		return "1 connection"
	}
	return fmt.Sprintf("%d connections", n)
}
