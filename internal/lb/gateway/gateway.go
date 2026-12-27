// Package gateway runs the docktrine-lb instance on the gateway: it deploys
// and upgrades the container, pushes rendered configs, repairs drift with a
// reconcile loop, keeps the config history, and handles revert, pause and
// safe mode. The local admin socket (local.go) exposes those to the CLI on
// the gateway, with no login and no load balancer in the way.
//
// Design: docs/roadmap/load-balancer.md, "Configuration: push, with a
// reconcile loop", "Config history and rollback", "Emergency access".
package gateway

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/Zeptile/docktrine/internal/version"
	"github.com/Zeptile/docktrine/internal/wgnet"
)

// Causes of a config version, besides deploy:<id> and route:<id>, which
// the callers of Push give.
const (
	CauseReconcile = "reconcile"
	CauseRevert    = "revert"
	CausePause     = "pause"
	CauseResume    = "resume"
	CauseSafeMode  = "safe-mode"
	// The settings changed (the router, NPM behind it)
	CauseSettings = "settings"
)

// Modes an instance is in.
const (
	ModeOff      = "off"
	ModeLive     = "live"
	ModePaused   = "paused"
	ModeReverted = "reverted"
	ModeSafe     = "safe-mode"
)

// ErrOff is returned by actions that need the load balancer while it's
// off: the router setting is npm and NPM isn't behind it.
var ErrOff = errors.New("the load balancer is off: the router setting is npm and NPM isn't behind it")

// Options say where the instance runs and how it's reached.
type Options struct {
	// Its row in lb_instances
	InstanceName string
	Image        string
	Container    string
	// Docker volumes for Caddy's data (certificates, autosave) and for the
	// admin socket, shared with the docktrine container
	DataVolume  string
	AdminVolume string
	// "host" on a gateway; a Docker network in tests
	Network string
	// The admin socket, as this process sees it
	AdminSocket string
	// The gateway's Docker daemon
	DockerHost string
	// How often the reconcile loop runs
	Interval time.Duration
	// Where the instance's HTTPS listens, as this process reaches it, and
	// how often each hostname's certificate is checked there
	TLSAddress        string
	CertCheckInterval time.Duration
	// Not stored settings: see lb.Settings
	ACMEDirectory string
	ACMERoots     string
}

// DefaultImage is the docktrine-lb image that goes with this build: the
// same version, or latest for a development build.
func DefaultImage() string {
	tag := "latest"
	if version.IsRelease() {
		tag = version.Version
	}
	return "ghcr.io/zeptile/docktrine-lb:" + tag
}

// OptionsFromEnv are the gateway's options, with DOCKTRINE_LB_IMAGE,
// DOCKTRINE_LB_DOCKER_HOST, DOCKTRINE_LB_TLS_ADDRESS, and for tests DOCKTRINE_LB_NETWORK,
// DOCKTRINE_LB_ACME_DIRECTORY and DOCKTRINE_LB_ACME_ROOTS.
func OptionsFromEnv() Options {
	o := Options{
		InstanceName: "gateway",
		Image:        DefaultImage(),
		Container:    "docktrine-lb",
		DataVolume:   "docktrine-lb-data",
		AdminVolume:  "docktrine-lb-admin",
		Network:      "host",
		AdminSocket:  lb.AdminSocket,
		DockerHost:   "unix://" + database.LocalDockerSocket,
		Interval:     time.Minute,
		// The installer's compose file maps it to the gateway itself
		TLSAddress:        "host.docker.internal:443",
		CertCheckInterval: 10 * time.Minute,
	}
	if v := os.Getenv("DOCKTRINE_LB_TLS_ADDRESS"); v != "" {
		o.TLSAddress = v
	}
	if v := os.Getenv("DOCKTRINE_LB_IMAGE"); v != "" {
		o.Image = v
	}
	if v := os.Getenv("DOCKTRINE_LB_DOCKER_HOST"); v != "" {
		o.DockerHost = v
	}
	if v := os.Getenv("DOCKTRINE_LB_NETWORK"); v != "" {
		o.Network = v
	}
	o.ACMEDirectory = os.Getenv("DOCKTRINE_LB_ACME_DIRECTORY")
	o.ACMERoots = os.Getenv("DOCKTRINE_LB_ACME_ROOTS")
	return o
}

// Admin is the part of lb.AdminClient the manager uses.
type Admin interface {
	Load(ctx context.Context, config []byte) error
	Config(ctx context.Context) ([]byte, error)
}

// Runtime deploys the instance's container.
type Runtime interface {
	// Ensure creates, upgrades or starts the container as needed, and
	// reports whether it did anything (the admin API may need a moment).
	Ensure(ctx context.Context) (changed bool, err error)
	// Inspect reports the container's image and state, "" when it's
	// missing.
	Inspect(ctx context.Context) (image, state string, err error)
	// Stop stops the container if it runs, and reports whether it did.
	Stop(ctx context.Context) (stopped bool, err error)
	// Kept says why an older container still runs: its replacement didn't
	// serve. "" when there's no such thing.
	Kept() string
}

// Manager owns one instance. Every action holds its lock, so a push, the
// reconcile loop and a revert never interleave.
type Manager struct {
	db      *database.DB
	opts    Options
	admin   Admin
	runtime Runtime

	// Decrypts certificate keys and the DNS token; nil when there's no
	// secret key (tests), so configs that need them fail
	decrypt func([]byte) (string, error)
	// Signs sticky cookies (lb.Settings.StickyKey)
	stickyKey string
	// Dynamic upstreams (upstreams.go): what changes the routes before
	// rendering, which backends drain, and what the module last reported
	prepareRoutes func([]lb.Route) ([]lb.Route, error)
	draining      func() map[string]bool
	onUpstreams   func(map[string]lb.UpstreamStatus)
	upstreams     UpstreamsStatus
	// Private hostnames (private.go): the devices that may connect, by
	// environment ID; nil: none may
	privateAccess func() (map[int64][]string, error)

	// Whether the running image counts traffic, as prepare last saw
	countsTraffic bool
	// Whether it can use backup backends, as prepare last saw
	tiers bool
	// Whether it has the firewall, as prepare last saw
	waf bool
	// Whether it takes a virtual patch set in the config, as prepare
	// last saw
	patchSets bool
	// Whether it takes local patches and tests patches
	localPatches bool
	// Whether it keeps official patches in detect (staged rollouts)
	stagedPatches bool
	// Whether the image has rate limits (lb.RateLimitHandler)
	rateLimits bool
	// Whether the image has bans (lb.BanHandler)
	canBan bool
	// Whether its firewall takes exclusions of a range of rules
	ruleRanges bool
	// What Docktrine knows of the gateway's bans (bans.go)
	bans banSync
	// Virtual patch updates (patchsets.go)
	patchUpdates patchUpdates
	// The gateway's CPUs and memory, for the firewall's suggestion
	resources resources
	// What the gateway counted (traffic.go)
	traffic tracker
	// What the firewall's suggestions were (waf_suggest.go)
	suggested suggested

	// The last certificate check
	servedMu sync.Mutex
	served   []lb.ServedCertificate

	mu sync.Mutex
	// The last thing that went wrong, cleared when a reconcile succeeds
	lastErr string
	wake    chan string
	// When the routes were last read for a config that the instance then
	// ran: routes updated before it are live, later ones are pending. Zero
	// until the first reconcile after a start.
	syncedAt time.Time

	// The gateway's agent, which opens tcp and udp routes' ports (ports.go)
	firewall Firewall
	// The ports last opened (portsKnown once asked), what the agent said,
	// and why opening them failed
	portsKnown bool
	portsOpen  []string
	// Private services' ports, whose rules the agent keeps
	servicesKept []string
	portsReport  *wgnet.PortsReport
	portsErr     string
	// Ports something else holds, and what (addresses); inUse are those
	// Caddy itself couldn't bind
	taken map[string]string
	inUse map[string]time.Time
}

// RetryInterval is how soon the loop tries again after a push failed, so
// pending routes load soon after the instance is back.
const RetryInterval = 10 * time.Second

// New returns a manager for the instance opts describes. A nil admin or
// runtime gets the real one.
func New(db *database.DB, opts Options, admin Admin, runtime Runtime) *Manager {
	if admin == nil {
		admin = lb.NewAdminClient(opts.AdminSocket)
	}
	m := &Manager{db: db, opts: opts, admin: admin, runtime: runtime, wake: make(chan string, 1)}
	if runtime == nil {
		m.runtime = &dockerRuntime{opts: opts, admin: admin, answering: m.answering}
	}
	return m
}

// CanRun reports why the instance can't be deployed from here, nil when it
// can: Docktrine needs the gateway's Docker socket and the admin socket's
// volume, which the installer mounts into its container (installs from
// before the load balancer have neither).
func (m *Manager) CanRun() error {
	missing := ""
	if sock, ok := strings.CutPrefix(m.opts.DockerHost, "unix://"); ok {
		if _, err := os.Stat(sock); err != nil {
			missing = sock
		}
	}
	if _, err := os.Stat(filepath.Dir(m.opts.AdminSocket)); err != nil {
		missing = strings.TrimPrefix(missing+" and "+filepath.Dir(m.opts.AdminSocket), " and ")
	}
	if missing != "" {
		return fmt.Errorf("Docktrine's container has no %s, so it can't run the load balancer: "+
			"mount /var/run/docker.sock and the docktrine-lb-admin volume (at %s) into it, "+
			"as deploy/README.md shows, then try again", missing, filepath.Dir(m.opts.AdminSocket))
	}
	return nil
}

// Run reconciles at once, then every Interval and after each Push, until
// ctx is done.
func (m *Manager) Run(ctx context.Context) {
	cause := CauseReconcile
	// The first check a minute after the start, once Caddy has loaded
	// its certificates from storage
	certsChecked := time.Now().Add(min(time.Minute, m.opts.CertCheckInterval) - m.opts.CertCheckInterval)
	for {
		wait := m.opts.Interval
		if err := m.Reconcile(ctx, cause); err != nil && ctx.Err() == nil {
			logger.Warn("Load balancer: " + err.Error())
			// Something is pending: try again soon
			wait = min(wait, RetryInterval)
		}
		m.updateAlerts()
		if m.opts.CertCheckInterval > 0 && time.Since(certsChecked) >= m.opts.CertCheckInterval {
			certsChecked = time.Now()
			if _, err := m.CheckCertificates(ctx); err != nil && ctx.Err() == nil {
				logger.Warn("Load balancer: certificates: " + err.Error())
			}
		}
		cause = CauseReconcile
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		case cause = <-m.wake:
			t.Stop()
		}
	}
}

// Push asks the loop to load the config again now, after a change; cause
// is recorded with the version (deploy:<id>, route:<id>, import). It
// doesn't wait.
func (m *Manager) Push(cause string) {
	select {
	case m.wake <- cause:
	default:
		// One is already waiting; it renders the latest state anyway
	}
}

// SetDecrypt gives the manager what decrypts certificate keys and the DNS
// token (the secrets box).
func (m *Manager) SetDecrypt(decrypt func([]byte) (string, error)) { m.decrypt = decrypt }

// SetStickyKey gives the manager the secret routes with sticky cookies
// sign them with. It must stay the same across restarts, or every
// visitor moves to another backend once.
func (m *Manager) SetStickyKey(key string) { m.stickyKey = key }

func (m *Manager) settings() (lb.Settings, error) {
	s, err := m.db.GetLBSettings()
	if err != nil {
		return s, err
	}
	s.ACMEDirectory, s.ACMERoots = m.opts.ACMEDirectory, m.opts.ACMERoots
	s.TakenPorts = m.takenKeys()
	s.StickyKey = m.stickyKey
	s.Traffic, s.Tiers, s.WAF, s.RateLimits, s.CanBan = m.countsTraffic, m.tiers, m.waf, m.rateLimits, m.canBan
	s.RuleRanges = m.ruleRanges
	set, err := m.currentPatchSet()
	if err != nil {
		// The image's set rather than one that isn't what was fetched
		logger.Warn("Virtual patches: " + err.Error())
		set = nil
	} else if m.patchSets {
		s.PatchSet = set
	}
	if s.StagedPatches, err = m.renderedStagedPatches(set); err != nil {
		return s, err
	}
	if s.LocalPatches, err = m.renderedLocalPatches(); err != nil {
		return s, err
	}
	if n, err := m.db.GetNetwork(); err != nil {
		return s, err
	} else if n != nil && n.Enabled {
		s.Network = n.CIDR
	}
	if s.DNSTokenSet && m.decrypt != nil {
		token, err := m.db.LBDNSToken()
		if err != nil {
			return s, err
		}
		if s.DNSToken, err = m.decrypt(token); err != nil {
			return s, fmt.Errorf("dns token: %w", err)
		}
	}
	return s, nil
}

// certificates are the uploaded certificates, with their keys when there's
// a way to decrypt them.
func (m *Manager) certificates() ([]lb.Certificate, error) {
	return m.db.ListLBCertificates(m.decrypt)
}

// render is the config the database says the instance should run, its
// secrets filled in.
func (m *Manager) render(s lb.Settings, safe bool) ([]byte, error) {
	if safe {
		s.SelfSignedFallback = true
		// Whoever repairs things must get in
		s.CanBan = false
	}
	routes, err := m.routes(safe)
	if err != nil {
		return nil, err
	}
	certs, err := m.certificates()
	if err != nil {
		return nil, err
	}
	config, err := lb.Render(routes, certs, s)
	if err != nil {
		return nil, err
	}
	return lb.Fill(config, certs, s)
}

// fill puts today's secrets into a stored version's config.
func (m *Manager) fill(config []byte) ([]byte, error) {
	if !lb.HasSecrets(config) {
		return config, nil
	}
	s, err := m.settings()
	if err != nil {
		return nil, err
	}
	certs, err := m.certificates()
	if err != nil {
		return nil, err
	}
	return lb.Fill(config, certs, s)
}

// redact takes the secrets out of a config before it's stored.
func (m *Manager) redact(config []byte) ([]byte, error) {
	s, err := m.settings()
	if err != nil {
		return nil, err
	}
	certs, err := m.certificates()
	if err != nil {
		return nil, err
	}
	return lb.Redact(config, certs, s)
}

func (m *Manager) fail(inst *database.LBInstance, status string, err error) error {
	m.lastErr = err.Error()
	if inst != nil {
		if e := m.db.SetLBInstanceSeen(inst.ID, status, ""); e != nil {
			logger.Warn("Load balancer: " + e.Error())
		}
	}
	return err
}

// prepare makes sure the container runs and answers, and returns the
// instance's row and the hash of what it runs.
func (m *Manager) prepare(ctx context.Context) (*database.LBInstance, string, error) {
	inst, err := m.db.EnsureLBInstance(m.opts.InstanceName, "unix/"+m.opts.AdminSocket)
	if err != nil {
		return nil, "", err
	}
	changed, err := m.runtime.Ensure(ctx)
	if err != nil {
		return inst, "", m.fail(inst, lb.InstanceFailed, err)
	}
	running, err := m.runningHash(ctx, changed)
	if err != nil {
		return inst, "", m.fail(inst, lb.InstanceUnreachable, err)
	}
	m.detectImage(ctx)
	return inst, running, nil
}

// runningHash reads the instance's config, waiting for the admin API to
// come up when the container just started.
func (m *Manager) runningHash(ctx context.Context, wait bool) (string, error) {
	deadline := time.Now().Add(20 * time.Second)
	for {
		config, err := m.admin.Config(ctx)
		if err == nil {
			return lb.Hash(config)
		}
		if !wait || time.Now().After(deadline) || ctx.Err() != nil {
			return "", err
		}
		time.Sleep(250 * time.Millisecond)
	}
}

// load records config as a new version, its secrets taken out, loads it,
// and records whether the instance accepted it. It returns the version and
// the error to report.
func (m *Manager) load(ctx context.Context, inst *database.LBInstance, config []byte, hash, cause string) (*database.LBConfigVersion, error) {
	stored, err := m.redact(config)
	if err != nil {
		return nil, err
	}
	v := &database.LBConfigVersion{InstanceID: inst.ID, ConfigJSON: string(stored), Hash: hash, Cause: cause}
	if err := m.db.AddLBConfigVersion(v); err != nil {
		return nil, err
	}
	// Its new ports open before it listens on them; the ones it drops
	// close once it runs
	m.openFor(ctx, config)
	err = m.admin.Load(ctx, config)
	defer m.settlePorts(ctx)
	var refused *lb.AdminError
	switch {
	case err == nil:
		accepted := true
		v.Accepted = &accepted
		if e := m.db.SetLBConfigVersionResult(v.ID, v.Accepted, ""); e != nil {
			return v, e
		}
	case errors.As(err, &refused):
		accepted := false
		v.Accepted, v.Error = &accepted, refused.Message
		if e := m.db.SetLBConfigVersionResult(v.ID, v.Accepted, refused.Message); e != nil {
			return v, e
		}
		return v, m.fail(inst, lb.InstanceRefused, fmt.Errorf("version %d (%s): %w", v.ID, cause, err))
	default:
		// Not an answer: whether it took is unknown, so accepted stays NULL
		v.Error = err.Error()
		if e := m.db.SetLBConfigVersionResult(v.ID, nil, v.Error); e != nil {
			return v, e
		}
		return v, m.fail(inst, lb.InstanceUnreachable, err)
	}
	running, err := m.runningHash(ctx, false)
	if err != nil {
		return v, m.fail(inst, lb.InstanceUnreachable, err)
	}
	m.lastErr = ""
	return v, m.db.SetLBInstanceSeen(inst.ID, lb.InstanceOK, running)
}

// Reconcile makes the instance run what it should: the rendered config, or
// the version it's pinned to. It loads only when the hashes differ, and
// doesn't retry a config the instance already refused.
func (m *Manager) Reconcile(ctx context.Context, cause string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	s, err := m.settings()
	if err != nil {
		return err
	}
	if !s.Active() {
		// Not started until someone turns it on, and stopped when it's
		// turned off: it holds 80 and 443
		return m.stop(ctx)
	}
	inst, running, err := m.prepare(ctx)
	if err != nil {
		return err
	}
	if inst.PinnedVersion == nil {
		if err := m.detectTaken(ctx, s); err != nil {
			return m.fail(inst, lb.InstanceOK, fmt.Errorf("rendering: %w", err))
		}
	}
	// A port Caddy says it can't bind is left out and the rest loads: up to
	// twice, for a port the bound-ports report missed
	var loadErr error
	for range 3 {
		retry, err := m.reconcileOnce(ctx, inst, running, cause)
		if !retry {
			loadErr = err
			break
		}
	}
	// Lists follow the routes whatever config runs, and even when the
	// last one was refused
	if err := m.syncUpstreams(ctx); err != nil && loadErr == nil {
		return err
	}
	if err := m.syncPrivate(ctx); err != nil && loadErr == nil {
		return err
	}
	// A gateway that just started has none
	if err := m.SyncBans(ctx); err != nil && ctx.Err() == nil {
		// No reason to call the routes not live
		logger.Warn("Load balancer: bans: " + err.Error())
	}
	return loadErr
}

// reconcileOnce renders and loads once; retry says Caddy couldn't bind a
// port that's now marked taken, so it's worth rendering again.
func (m *Manager) reconcileOnce(ctx context.Context, inst *database.LBInstance, running, cause string) (retry bool, err error) {
	s, err := m.settings()
	if err != nil {
		return false, err
	}
	var config []byte
	renderedAt := time.Now()
	if inst.PinnedVersion != nil {
		v, err := m.db.GetLBConfigVersion(inst.ID, *inst.PinnedVersion)
		if err != nil {
			return false, err
		}
		if v == nil {
			return false, m.fail(inst, lb.InstanceOK, fmt.Errorf("pinned to version %d, which no longer exists", *inst.PinnedVersion))
		}
		if config, err = m.fill([]byte(v.ConfigJSON)); err != nil {
			return false, m.fail(inst, lb.InstanceOK, fmt.Errorf("pinned version %d: %w", v.ID, err))
		}
	} else if config, err = m.render(s, false); err != nil {
		return false, m.fail(inst, lb.InstanceOK, fmt.Errorf("rendering: %w", err))
	}
	want, err := lb.Hash(config)
	if err != nil {
		return false, err
	}
	if want == running {
		m.lastErr = ""
		if inst.PinnedVersion == nil {
			m.syncedAt = renderedAt
		}
		// A rule that went missing, or ports still open from before a
		// restart of Docktrine
		m.settlePorts(ctx)
		return false, m.db.SetLBInstanceSeen(inst.ID, lb.InstanceOK, running)
	}
	if inst.PinnedVersion == nil {
		last, err := m.db.LatestLBConfigVersion(inst.ID)
		if err != nil {
			return false, err
		}
		if last != nil && last.Hash == want && last.Accepted != nil && !*last.Accepted {
			if m.markInUse(last.Error) {
				return true, nil
			}
			// Refused already: the instance keeps its last good config
			// until the routes change
			m.lastErr = fmt.Sprintf("version %d was refused: %s", last.ID, last.Error)
			return false, m.db.SetLBInstanceSeen(inst.ID, lb.InstanceRefused, running)
		}
	}
	if inst.PinnedVersion != nil {
		// Repairing a pinned instance (restarted, or changed by hand)
		cause = CauseReconcile
	}
	v, err := m.load(ctx, inst, config, want, cause)
	if err == nil && inst.PinnedVersion == nil {
		m.syncedAt = renderedAt
	}
	if err != nil && v != nil && inst.PinnedVersion == nil && m.markInUse(v.Error) {
		// Caddy still runs what it ran: render again without the port
		return true, nil
	}
	return false, err
}

// Apply loads what the routes render now and waits for the answer, for a
// deploy that just wrote its routes. It reports whether the routes are
// live: false with no error when the instance is paused, reverted or in
// safe mode, or still refuses an earlier config. A refusal is an error
// wrapping *lb.AdminError; anything else means the instance couldn't be
// reached and the loop retries.
func (m *Manager) Apply(ctx context.Context, cause string) (bool, error) {
	start := time.Now()
	if err := m.Reconcile(ctx, cause); err != nil {
		// Retry from the loop, which waits RetryInterval after a failure
		m.Push(CauseReconcile)
		return false, err
	}
	return !m.SyncedAt().Before(start), nil
}

// SyncedAt is when the routes were last read for a config the instance
// runs: routes updated after it aren't live yet.
func (m *Manager) SyncedAt() time.Time {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.syncedAt
}

// stop stops an instance that ran before, so whatever gets 80 and 443 back
// (NPM on its old ports) can bind them. An install that never turned the
// load balancer on isn't asked anything: it may not have the Docker socket.
func (m *Manager) stop(ctx context.Context) error {
	inst, err := m.db.GetLBInstance(m.opts.InstanceName)
	if err != nil || inst == nil {
		return err
	}
	stopped, err := m.runtime.Stop(ctx)
	if err != nil {
		return m.fail(nil, "", err)
	}
	if stopped {
		logger.Info("Load balancer: turned off, " + m.opts.Container + " stopped")
	}
	// Nothing listens on the routes' ports any more
	m.setPorts(ctx, nil, nil, nil)
	m.taken, m.inUse = nil, nil
	m.lastErr = ""
	m.syncedAt = time.Time{}
	return nil
}

func (m *Manager) instance() (*database.LBInstance, error) {
	s, err := m.settings()
	if err != nil {
		return nil, err
	}
	if !s.Active() {
		return nil, ErrOff
	}
	return m.db.EnsureLBInstance(m.opts.InstanceName, "unix/"+m.opts.AdminSocket)
}

// RevertCheck may refuse a revert. It gets the addresses the older config
// sends visitors to through routes that no longer exist as they were then.
type RevertCheck func(broughtBack []string) error

// Revert loads an older version and pins the instance to it, unless check
// (when there's one) refuses, so the
// reconcile loop doesn't undo it a minute later. Routes are unchanged.
func (m *Manager) Revert(ctx context.Context, id int64, check RevertCheck) (*database.LBConfigVersion, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	inst, err := m.instance()
	if err != nil {
		return nil, err
	}
	old, err := m.db.GetLBConfigVersion(inst.ID, id)
	if err != nil {
		return nil, err
	}
	if old == nil {
		return nil, fmt.Errorf("version %d doesn't exist", id)
	}
	if old.Accepted == nil || !*old.Accepted {
		return nil, fmt.Errorf("version %d was never accepted, so it can't be reverted to", id)
	}
	if _, _, err := m.prepare(ctx); err != nil {
		return nil, err
	}
	config, err := m.fill([]byte(old.ConfigJSON))
	if err != nil {
		return nil, err
	}
	if check != nil {
		s, err := m.settings()
		if err != nil {
			return nil, err
		}
		now, err := m.render(s, false)
		if err != nil {
			return nil, err
		}
		back, err := lb.BroughtBack(config, now)
		if err != nil {
			return nil, err
		}
		// NPM's fall-through names the hostnames that don't go to it, so it
		// differs after any route change; where it goes is a setting
		back = slices.DeleteFunc(back, func(a string) bool { return a == s.NPMHTTP || a == s.NPMHTTPS })
		if err := check(back); err != nil {
			return nil, err
		}
	}
	return m.loadAndPin(ctx, inst, config, CauseRevert+":"+strconv.FormatInt(id, 10))
}

func (m *Manager) loadAndPin(ctx context.Context, inst *database.LBInstance, config []byte, cause string) (*database.LBConfigVersion, error) {
	hash, err := lb.Hash(config)
	if err != nil {
		return nil, err
	}
	v, err := m.load(ctx, inst, config, hash, cause)
	if err != nil {
		return v, err
	}
	return v, m.db.SetLBInstancePin(inst.ID, &v.ID)
}

// Pause pins the instance to what it runs now: routes still change in the
// database, but nothing is loaded until Resume.
func (m *Manager) Pause(ctx context.Context) (*database.LBConfigVersion, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	inst, err := m.instance()
	if err != nil {
		return nil, err
	}
	if inst.PinnedVersion != nil {
		return m.db.GetLBConfigVersion(inst.ID, *inst.PinnedVersion)
	}
	if _, _, err := m.prepare(ctx); err != nil {
		return nil, err
	}
	config, err := m.admin.Config(ctx)
	if err != nil {
		return nil, m.fail(inst, lb.InstanceUnreachable, err)
	}
	// Recorded as a version of its own, so the pin holds what really runs
	// even if it wasn't loaded by Docktrine
	return m.loadAndPin(ctx, inst, config, CausePause)
}

// SafeMode loads a config with only the system routes (Docktrine and the
// registry), with a self-signed certificate when no CA answers, and pins
// the instance to it. Apps go down; the UI comes back.
func (m *Manager) SafeMode(ctx context.Context) (*database.LBConfigVersion, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	inst, err := m.instance()
	if err != nil {
		return nil, err
	}
	s, err := m.settings()
	if err != nil {
		return nil, err
	}
	config, err := m.render(s, true)
	if err != nil {
		return nil, err
	}
	if _, _, err := m.prepare(ctx); err != nil {
		return nil, err
	}
	return m.loadAndPin(ctx, inst, config, CauseSafeMode)
}

// Resume unpins the instance and loads what the routes render.
func (m *Manager) Resume(ctx context.Context) error {
	m.mu.Lock()
	inst, err := m.instance()
	if err == nil {
		err = m.db.SetLBInstancePin(inst.ID, nil)
	}
	m.mu.Unlock()
	if err != nil {
		return err
	}
	return m.Reconcile(ctx, CauseResume)
}

// History returns the instance's versions, newest first, without configs.
func (m *Manager) History(limit int) ([]database.LBConfigVersion, error) {
	inst, err := m.db.GetLBInstance(m.opts.InstanceName)
	if err != nil || inst == nil {
		return []database.LBConfigVersion{}, err
	}
	if limit <= 0 || limit > database.KeepLBConfigVersions {
		limit = database.KeepLBConfigVersions
	}
	return m.db.ListLBConfigVersions(inst.ID, limit)
}

// Status is what `docktrine lb status` shows.
type Status struct {
	Mode string `json:"mode"`
	// Where deploys put their hostnames
	Router string `json:"router"`
	// NPM's addresses while it's behind the load balancer, else ""
	NPM            string                    `json:"npm,omitempty"`
	Instance       *database.LBInstance      `json:"instance,omitempty"`
	Container      string                    `json:"container"`
	Image          string                    `json:"image"`
	WantImage      string                    `json:"want_image"`
	ContainerState string                    `json:"container_state"`
	RunningHash    string                    `json:"running_hash,omitempty"`
	WantHash       string                    `json:"want_hash,omitempty"`
	InSync         bool                      `json:"in_sync"`
	Pinned         *database.LBConfigVersion `json:"pinned,omitempty"`
	Last           *database.LBConfigVersion `json:"last,omitempty"`
	Error          string                    `json:"error,omitempty"`
	// The gateway's firewall (iptables, firewalld or unknown) and the ports
	// tcp and udp routes listen on; empty with none
	Firewall string       `json:"firewall,omitempty"`
	Ports    []PortStatus `json:"ports,omitempty"`
	// Replicated routes' backends and their health, as the gateway's
	// docktrine module last reported them; none without such routes
	Upstreams *UpstreamsStatus `json:"upstreams,omitempty"`
	// The WireGuard network's CIDR while it's on: a custom route to an
	// address in it needs network.route
	Network string `json:"network,omitempty"`
}

// Status looks at the instance as it is now, without changing anything.
func (m *Manager) Status(ctx context.Context) (*Status, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := &Status{Mode: ModeOff, Container: m.opts.Container, WantImage: m.opts.Image, Error: m.lastErr}
	s, err := m.settings()
	if err != nil {
		return nil, err
	}
	if st.Image, st.ContainerState, err = m.runtime.Inspect(ctx); err != nil {
		st.Error = err.Error()
	}
	if st.Error == "" {
		st.Error = m.runtime.Kept()
	}
	if st.ContainerState == "" {
		st.ContainerState = "missing"
	}
	if st.Instance, err = m.db.GetLBInstance(m.opts.InstanceName); err != nil {
		return nil, err
	}
	st.Router = s.Router
	if s.SideBySide() {
		st.NPM = s.NPMHTTP + " and " + s.NPMHTTPS
	}
	if !s.Active() {
		return st, nil
	}
	st.Mode = ModeLive
	if st.Instance == nil {
		return st, nil
	}
	if last, err := m.db.LatestLBConfigVersion(st.Instance.ID); err != nil {
		return nil, err
	} else if last != nil {
		last.ConfigJSON = ""
		st.Last = last
	}
	var want []byte
	if p := st.Instance.PinnedVersion; p != nil {
		if st.Pinned, err = m.db.GetLBConfigVersion(st.Instance.ID, *p); err != nil {
			return nil, err
		}
	}
	if st.Pinned != nil {
		if want, err = m.fill([]byte(st.Pinned.ConfigJSON)); err != nil {
			st.Error = err.Error()
		}
		st.Pinned.ConfigJSON = ""
		switch {
		case st.Pinned.Cause == CauseSafeMode:
			st.Mode = ModeSafe
		case strings.HasPrefix(st.Pinned.Cause, CauseRevert):
			st.Mode = ModeReverted
		default:
			st.Mode = ModePaused
		}
	} else if want, err = m.render(s, false); err != nil {
		st.Error = "rendering: " + err.Error()
	}
	if want != nil {
		st.WantHash, _ = lb.Hash(want)
	}
	config, err := m.admin.Config(ctx)
	if err != nil {
		if st.Error == "" {
			st.Error = err.Error()
		}
	} else {
		st.RunningHash, _ = lb.Hash(config)
	}
	st.InSync = st.WantHash != "" && st.WantHash == st.RunningHash
	routes, err := m.db.ListLBRoutes()
	if err != nil {
		return nil, err
	}
	st.Ports, st.Firewall = m.portStatuses(ctx, routes, config)
	if len(m.upstreams.Routes) > 0 || m.upstreams.Error != "" {
		u := m.upstreams
		st.Upstreams = &u
	}
	return st, nil
}

// Version returns one of the instance's versions, with its config.
func (m *Manager) Version(id int64) (*database.LBConfigVersion, error) {
	inst, err := m.db.GetLBInstance(m.opts.InstanceName)
	if err != nil || inst == nil {
		return nil, err
	}
	return m.db.GetLBConfigVersion(inst.ID, id)
}
