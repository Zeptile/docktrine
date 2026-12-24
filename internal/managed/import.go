package managed

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/docker/docker/api/types"
)

// Importing (docs/roadmap/managed-databases.md#import): a database that runs
// in an app here, or at an address, is copied into a new one in a server. The
// source is only read, and whoever uses it goes on until someone switches
// them over, which the import explains and doesn't do.

const (
	// Looking at the source may take getting the image on its node
	importCheckTimeout = 5 * time.Minute
	listTimeout        = 20 * time.Second
	progressEvery      = time.Minute
)

// ImportRequest is what to copy, and what it's called here.
type ImportRequest struct {
	// PostgreSQL in an app's environment. The service can be left out when
	// only one has it
	App         string `json:"app,omitempty"`
	Environment string `json:"environment,omitempty"`
	Service     string `json:"service,omitempty"`
	// The database in there; the one the container was made with, if left out
	SourceDatabase string `json:"source_database,omitempty"`
	// Or a connection string that the server's node can reach
	URL string `json:"url,omitempty"`
	// Its name here; as linking the app would call it, or its own
	Database string `json:"database,omitempty"`
}

// ImportPlan is what an import would do.
type ImportPlan struct {
	Checks []deploy.Check `json:"checks"`
	// Where it's from and its name there and here
	From     string `json:"from"`
	Source   string `json:"source"`
	Database string `json:"database"`
	// What the source said; nil when it can't be read
	Facts *SourceFacts `json:"facts,omitempty"`

	params database.ImportParams
	secret []byte
}

// AppSource is a server found in an app.
type AppSource struct {
	App         string `json:"app"`
	Environment string `json:"environment"`
	Service     string `json:"service,omitempty"`
	Node        string `json:"node"`
	Version     string `json:"version,omitempty"`
	// Its own first, then by size
	Databases []SourceDatabase `json:"databases"`
	// Why it can't be asked
	Error string `json:"error,omitempty"`
}

func serviceOf(labels map[string]string) string { return labels["com.docker.compose.service"] }

// sourcesOf are the containers of an environment with a server in it that
// run, by service, with how to reach each.
func (m *Manager) sourcesOf(ctx context.Context, n *node, e *database.Environment) ([]types.Container, []ImportSource, []string, error) {
	list, err := deploy.EnvironmentContainers(ctx, n.cli, e)
	if err != nil {
		return nil, nil, nil, err
	}
	found, sources, files := []types.Container{}, []ImportSource{}, []string{}
	for _, c := range list {
		if c.State != "running" {
			continue
		}
		full, err := n.cli.ContainerInspect(ctx, c.ID)
		if err != nil || full.Config == nil {
			continue // gone meanwhile
		}
		s, file, ok := m.driver.SourceIn(full.Config.Env)
		if !ok {
			continue
		}
		s.Network = "container:" + c.ID
		found, sources, files = append(found, c), append(sources, s), append(files, file)
	}
	return found, sources, files, nil
}

// ImportSources are the servers in apps' own stacks that may says yes to.
// What doesn't answer is left out or says why.
func (m *Manager) ImportSources(ctx context.Context, may func(*database.Environment) bool) ([]AppSource, error) {
	all, err := m.db.ListEnvironments()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, listTimeout)
	defer cancel()
	byNode := map[string][]*database.Environment{}
	for i := range all {
		if may(&all[i]) {
			byNode[all[i].Server] = append(byNode[all[i].Server], &all[i])
		}
	}
	list := []AppSource{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for server, envs := range byNode {
		wg.Add(1)
		go func() {
			defer wg.Done()
			n, err := m.node(server)
			if err != nil {
				return
			}
			defer n.Close()
			for _, e := range envs {
				containers, own, _, err := m.sourcesOf(ctx, n, e)
				if err != nil {
					return // the node doesn't answer
				}
				for i, c := range containers {
					s := AppSource{App: e.App, Environment: e.Name, Service: serviceOf(c.Labels), Node: server, Databases: []SourceDatabase{}}
					version, in, err := m.driver.ListSource(ctx, n, c.ID)
					if errors.Is(err, ErrNoServer) {
						continue
					}
					if err != nil {
						s.Error = err.Error()
					}
					s.Version = version
					slices.SortStableFunc(in, func(a, b SourceDatabase) int {
						return cmp.Compare(btoi(b.Name == own[i].Database), btoi(a.Name == own[i].Database))
					})
					s.Databases = append(s.Databases, in...)
					mu.Lock()
					list = append(list, s)
					mu.Unlock()
				}
			}
		}()
	}
	wg.Wait()
	slices.SortFunc(list, func(a, b AppSource) int {
		return cmp.Or(cmp.Compare(a.App, b.App), cmp.Compare(a.Environment, b.Environment), cmp.Compare(a.Service, b.Service))
	})
	return list, nil
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// openSource finds the source of an import, and how to sign in to it. The
// node is where it's reached from, for the caller to close; far when that
// isn't the server's own.
func (m *Manager) openSource(ctx context.Context, p *database.ImportParams, connection, own string) (n *node, far bool, s *ImportSource, err error) {
	if p.App == "" {
		if s, err = m.driver.ParseSource(connection); err != nil {
			return nil, false, nil, &InvalidError{err}
		}
		n, err = m.node(own)
		return n, false, s, err
	}
	e, err := m.db.GetEnvironment(p.App, p.Environment)
	if err != nil {
		return nil, false, nil, err
	}
	if e == nil {
		return nil, false, nil, invalid("there is no environment %s/%s", p.App, p.Environment)
	}
	if n, err = m.node(e.Server); err != nil {
		return nil, false, nil, err
	}
	defer func() {
		if err != nil {
			n.Close()
			n = nil
		}
	}()
	containers, sources, files, err := m.sourcesOf(ctx, n, e)
	if err != nil {
		return n, false, nil, fmt.Errorf("can't reach %s: %w", e.Server, err)
	}
	at, services := -1, []string{}
	for i, c := range containers {
		service := serviceOf(c.Labels)
		if p.Service != "" && service != p.Service {
			continue
		}
		// A replica of the same one will do
		if !slices.Contains(services, service) {
			at, services = i, append(services, service)
		}
	}
	switch {
	case len(services) == 0 && p.Service != "":
		return n, false, nil, invalid("no PostgreSQL runs in the service %s of %s", p.Service, p.From())
	case len(services) == 0:
		return n, false, nil, invalid("no PostgreSQL runs in %s", p.From())
	case len(services) > 1:
		return n, false, nil, invalid("%s has more than one: name a service, %s", p.From(), strings.Join(services, " or "))
	}
	s, p.Service = &sources[at], services[0]
	if files[at] != "" {
		password, err := n.Exec(ctx, containers[at].ID, "", "cat", files[at])
		if err != nil {
			return n, false, nil, errors.New("the file with its password can't be read in its container")
		}
		s.Password = password
	}
	if p.Source != "" {
		s.Database = p.Source
	}
	return n, e.Server != own, s, nil
}

var minorPattern = regexp.MustCompile(`:(\d+\.\d+)`)

// minorOf is the version in an image's tag.
func minorOf(d *database.ManagedDatabase) string {
	if m := minorPattern.FindStringSubmatch(d.Image); m != nil {
		return m[1]
	}
	return d.Version
}

// SourceAddress is where a connection string leads, without how to sign in;
// empty for one that can't be read.
func (m *Manager) SourceAddress(connection string) string {
	s, err := m.driver.ParseSource(connection)
	if err != nil {
		return ""
	}
	return net.JoinHostPort(s.Host, strconv.Itoa(s.Port)) + "/" + s.Database
}

// PlanImport looks at a source and says whether it can be copied. An error
// means that the request itself is wrong.
func (m *Manager) PlanImport(ctx context.Context, d *database.ManagedDatabase, req ImportRequest) (*ImportPlan, error) {
	req.App, req.Environment, req.URL = strings.TrimSpace(req.App), strings.TrimSpace(req.Environment), strings.TrimSpace(req.URL)
	if (req.App == "") == (req.URL == "") || (req.App == "") != (req.Environment == "") {
		return nil, invalid("give either an app and its environment, or a connection string")
	}
	if req.URL != "" && (req.Service != "" || req.SourceDatabase != "") {
		return nil, invalid("the connection string has the name of the database in it already")
	}
	if d.State != database.ManagedRunning || d.Primary() == nil {
		return nil, fmt.Errorf("%w: it is %s", database.ErrDatabaseState, d.State)
	}
	p := &ImportPlan{Checks: []deploy.Check{}, params: database.ImportParams{App: req.App, Environment: req.Environment, Service: req.Service, Source: req.SourceDatabase, Database: req.Database}}
	fallback := ""
	if req.URL != "" {
		s, err := m.driver.ParseSource(req.URL)
		if err != nil {
			return nil, &InvalidError{err}
		}
		if m.net.Encrypt == nil {
			return nil, errors.New("there is nothing to encrypt the connection string with while it's copied")
		}
		if p.secret, err = m.net.Encrypt(req.URL); err != nil {
			return nil, err
		}
		p.params.Address, p.params.Source, fallback = net.JoinHostPort(s.Host, strconv.Itoa(s.Port)), s.Database, strings.ToLower(s.Database)
	} else {
		e, err := m.db.GetEnvironment(req.App, req.Environment)
		if err != nil {
			return nil, err
		}
		if e == nil {
			return nil, invalid("there is no environment %s/%s", req.App, req.Environment)
		}
		fallback = databaseFor(e.App, e.Name, e.IsPreview)
	}
	if p.params.Database == "" {
		p.params.Database = fallback
	}
	if err := m.driver.CheckDatabase(p.params.Database); err != nil {
		if req.Database == "" {
			return nil, invalid("give the copy a name: %w", err)
		}
		return nil, &InvalidError{err}
	}

	ctx, cancel := context.WithTimeout(ctx, importCheckTimeout)
	defer cancel()
	err := m.inside(ctx, d, true, func(n *node, t target) error {
		c, err := m.contents(ctx, n, t)
		if err != nil {
			return err
		}
		p.Checks, p.Facts, err = m.importChecks(ctx, n, t, c, &p.params, req.URL)
		return err
	})
	p.From, p.Source, p.Database = p.params.From(), p.params.Source, p.params.Database
	return p, err
}

// look asks a source what it has, from its node.
func (m *Manager) look(ctx context.Context, t target, p *database.ImportParams, connection string) (n *node, far bool, s *ImportSource, f *SourceFacts, err error) {
	if n, far, s, err = m.openSource(ctx, p, connection, t.inst.Server); err != nil {
		return nil, false, nil, nil, err
	}
	p.Source = s.Database
	if far {
		if err = n.ensureTools(ctx); err == nil {
			err = deploy.EnsureImage(ctx, n.cli, t.db.Image)
		}
	}
	if err == nil {
		f, err = m.driver.LookAtSource(ctx, n, t.spec, t.in, *s)
	}
	if err != nil {
		n.Close()
		return nil, false, nil, nil, err
	}
	return n, far, s, f, nil
}

func (m *Manager) importChecks(ctx context.Context, n *node, t target, c *Contents, p *database.ImportParams, connection string) ([]deploy.Check, *SourceFacts, error) {
	server, err := m.db.GetServerByName(t.inst.Server)
	if err != nil {
		return nil, nil, err
	}
	if server == nil {
		return nil, nil, errNodeRemoved
	}
	// Each takes some seconds
	type measure struct {
		usage *deploy.Usage
		err   error
	}
	measured := make(chan measure, 1)
	go func() {
		// To its end, also when the source can't be read: cut short it could
		// leave its container
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		usage, err := deploy.MeasureServer(ctx, server)
		measured <- measure{usage, err}
	}()
	source, _, _, f, err := m.look(ctx, t, p, connection)
	var wrong *InvalidError
	if errors.As(err, &wrong) {
		return nil, nil, err
	}
	if err != nil {
		return []deploy.Check{{ID: "source", Status: deploy.CheckFailed, Title: "Can't read " + p.From(), Detail: sentence(err.Error())}}, nil, nil
	}
	source.Close()
	checks := sourceChecks(f, t.db.Version, minorOf(t.db), m.driver.Extensions())
	disk := <-measured
	if disk.err != nil {
		return nil, nil, disk.err
	}
	usage := disk.usage
	checks = append(checks, importRoom(f.SizeBytes, usage.DiskTotal-usage.DiskUsed, m.reserve(usage.DiskTotal), server.Name))
	name := deploy.Check{ID: "name", Status: deploy.CheckOK, Title: "It becomes the database " + p.Database + " in " + t.db.Name}
	if c.database(p.Database) != nil {
		name.Status, name.Title, name.Detail = deploy.CheckFailed, "There is a database "+p.Database+" in "+t.db.Name+" already", "Give the copy another name, or delete that one first."
	} else if c.user(p.Database) != nil {
		name.Status, name.Title, name.Detail = deploy.CheckFailed, "There is a user "+p.Database+" in "+t.db.Name+" already", "The owner of the copy is called as the copy: give it another name."
	}
	writes := deploy.Check{ID: "writes", Status: deploy.CheckOK, Title: "Nothing else is connected to it", Detail: "What is written while it's copied doesn't come along."}
	if f.Clients > 0 {
		writes.Status, writes.Title = deploy.CheckWarning, "Changes made while it's copied don't come along"
		writes.Detail = "Stop what writes to it first, but not PostgreSQL itself: there " + map[bool]string{true: "is 1 connection", false: fmt.Sprintf("are %d connections", f.Clients)}[f.Clients == 1] + " to it now."
	}
	return append(checks, name, writes), f, nil
}

func sentence(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + strings.TrimRight(s[1:], ". ") + "."
}

// some lists the first few.
func some(list []string) string {
	if len(list) > 4 {
		return strings.Join(list[:4], ", ") + fmt.Sprintf(" and %d more", len(list)-4)
	}
	return strings.Join(list, ", ")
}

// sourceChecks are whether what a source has can be in a server of a
// version.
func sourceChecks(f *SourceFacts, version, minor string, offered []Extension) []deploy.Check {
	to, _ := strconv.Atoi(version)
	v := deploy.Check{ID: "version", Status: deploy.CheckOK, Title: "From PostgreSQL " + f.Version + " to " + minor, Detail: "Newer is fine, older isn't."}
	switch {
	case f.Major > to:
		v.Status, v.Title = deploy.CheckFailed, fmt.Sprintf("It has PostgreSQL %s, and this one is %s", f.Version, minor)
		v.Detail = fmt.Sprintf("A copy can't go to an older version. Create a database with PostgreSQL %d or newer.", f.Major)
	case f.Major < 10:
		v.Status, v.Title = deploy.CheckFailed, "PostgreSQL "+f.Version+" is too old to copy from"
		v.Detail = "From 10 on it works. Upgrade the source first."
		// It wasn't asked for more
		return []deploy.Check{v}
	}
	checks := []deploy.Check{v}
	fail := func(id, title, detail string) {
		checks = append(checks, deploy.Check{ID: id, Status: deploy.CheckFailed, Title: title, Detail: detail})
	}
	warn := func(id, title, detail string) {
		checks = append(checks, deploy.Check{ID: id, Status: deploy.CheckWarning, Title: title, Detail: detail})
	}

	have, missing := []string{}, []string{}
	for _, x := range f.Extensions {
		if slices.ContainsFunc(offered, func(o Extension) bool { return o.Name == x.Name && !o.Missing }) {
			have = append(have, x.Name)
		} else {
			missing = append(missing, x.Name)
		}
	}
	switch {
	case len(missing) > 0:
		fail("extensions", "It uses extensions that aren't offered here: "+some(missing), "If nothing in it needs them, drop them there and try again.")
	case len(have) > 0:
		checks = append(checks, deploy.Check{ID: "extensions", Status: deploy.CheckOK, Title: "Its extensions are here too: " + strings.Join(have, ", ")})
	default:
		checks = append(checks, deploy.Check{ID: "extensions", Status: deploy.CheckOK, Title: "It uses no extensions"})
	}
	if len(f.Unreadable) > 0 {
		fail("rights", "Its user can't read all of it: "+some(f.Unreadable), "Sign in as the owner of the tables, or as a superuser.")
	}
	if len(f.Special) > 0 {
		fail("special", "It has what only a superuser can make: "+some(f.Special), "The copy belongs to a user who isn't one. Without them there it can be copied.")
	}
	if len(f.PolicyRoles) > 0 {
		fail("policies", "Its row policies name users that don't come along: "+some(f.PolicyRoles), "Policies for everyone (TO PUBLIC) can be copied.")
	}
	if f.Encoding != "UTF8" {
		warn("encoding", "Its text is "+f.Encoding+", and becomes UTF-8", "If some of it can't, the copy fails and nothing stays of it.")
	}
	if sorts(f.Collation) != sorts("en_US.utf8") {
		warn("collation", "Text is sorted by en_US here, and by "+f.Collation+" there", "Lists sorted by text may come in another order.")
	}
	if len(f.Settings) > 0 {
		warn("settings", "Settings of its own don't come along: "+some(f.Settings), "They were made with ALTER DATABASE or ALTER ROLE. Make them again in the console after the copy.")
	}
	return checks
}

// sorts is a collation as every system would write it.
func sorts(collation string) string {
	return strings.ReplaceAll(strings.ToLower(collation), "-", "")
}

func importRoom(size, free, reserve int64, node string) deploy.Check {
	c := deploy.Check{ID: "disk", Status: deploy.CheckOK, Title: fmt.Sprintf("Enough room on %s: %s to copy, %s free", node, formatBytes(size), formatBytes(free))}
	switch {
	case free-size < reserve:
		c.Status, c.Title = deploy.CheckFailed, fmt.Sprintf("Not enough room on %s: %s to copy, and %s are free", node, formatBytes(size), formatBytes(free))
		c.Detail = formatBytes(reserve) + " have to stay free."
	case free-2*size < reserve:
		c.Status, c.Title = deploy.CheckWarning, fmt.Sprintf("Little room on %s: %s to copy, %s free", node, formatBytes(size), formatBytes(free))
		c.Detail = "Its snapshots take about as much again. When the disk gets too full, the import is given up."
	}
	return c
}

// Import copies a database into a server, in the background.
func (m *Manager) Import(ctx context.Context, d *database.ManagedDatabase, req ImportRequest, by string) (*database.ManagedDatabase, *database.ManagedOperation, error) {
	p, err := m.PlanImport(ctx, d, req)
	if err != nil {
		return nil, nil, err
	}
	if failed(p.Checks) {
		return nil, nil, &PreflightError{p.Checks}
	}
	op, err := m.db.BeginManagedImport(d.ID, p.params, p.secret, by)
	if err != nil {
		return nil, nil, err
	}
	return m.begun(op)
}

// importing says that what has the copy's name is the import's own: the
// phase before made sure that there was nothing.
func importing(phase string) bool { return phase == "copy" || phase == "compare" }

// connection is what an import from an address signs in with.
func (j *job) sourceConnection() (string, error) {
	if j.op.Params.Import.Address == "" {
		return "", nil
	}
	secret, err := j.m.db.ManagedOperationSecret(j.op.ID)
	if err != nil {
		return "", err
	}
	if secret == nil || j.m.net.Decrypt == nil {
		return "", errors.New("the connection string wasn't kept: import it again")
	}
	connection, err := j.m.net.Decrypt(secret)
	if err != nil {
		return "", errors.New("the connection string can't be decrypted: import it again")
	}
	return connection, nil
}

// lookAgain is the check once more, as nothing may have the name by now.
func (j *job) lookAgain(ctx context.Context) error {
	connection, err := j.sourceConnection()
	if err != nil {
		return err
	}
	c, err := j.m.contents(ctx, j.n, j.target)
	if err != nil {
		return err
	}
	checks, _, err := j.m.importChecks(ctx, j.n, j.target, c, j.op.Params.Import, connection)
	if err != nil {
		return err
	}
	if failed(checks) {
		return &PreflightError{checks}
	}
	return nil
}

func (j *job) copySource(ctx context.Context) error {
	p := j.op.Params.Import
	connection, err := j.sourceConnection()
	if err != nil {
		return err
	}
	source, far, s, f, err := j.m.look(ctx, j.target, p, connection)
	if err != nil {
		return fmt.Errorf("the source: %w", err)
	}
	defer source.Close()
	// From a run that was cut short
	if err := source.removeHelpers(ctx, j.db.Stanza); err != nil {
		return err
	}
	if err := j.dropCopy(ctx); err != nil {
		return err
	}
	if err := j.m.driver.EnsureDatabase(ctx, j.n, j.in, p.Database); err != nil {
		return err
	}
	server, err := j.m.db.GetServerByName(j.inst.Server)
	if err != nil {
		return err
	}
	if server == nil {
		return errNodeRemoved
	}
	usage, err := deploy.MeasureServer(ctx, server)
	if err != nil {
		return err
	}
	// Another way to the same place is no other node
	var away Node
	where := ""
	if far {
		away, where = source, ", by way of Docktrine"
	}
	j.logf("Copying %s of %s, PostgreSQL %s, into %s%s", formatBytes(f.SizeBytes), p.From(), f.Version, p.Database, where)
	stop := j.sayProgress(ctx, p.Database, f.SizeBytes)
	now := time.Now().UTC().Truncate(time.Second)
	counts, written, err := j.m.driver.CopyDatabase(ctx, j.n, away, j.spec, j.in, *s, p.Database, f.Extensions, j.m.reserve(usage.DiskTotal))
	stop()
	if err != nil {
		return err
	}
	p.Version, p.Moment, p.Written = f.Version, &now, written
	j.counts = counts
	return nil
}

// sayProgress logs now and then how much of it is there.
func (j *job) sayProgress(ctx context.Context, name string, size int64) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTicker(progressEvery)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			if c, err := j.m.driver.Contents(ctx, j.n, j.in); err == nil && c.database(name) != nil {
				j.logf("%s so far, of about %s", formatBytes(c.database(name).SizeBytes), formatBytes(size))
			}
		}
	}()
	return func() { cancel(); <-done }
}

func (j *job) compareCopy(ctx context.Context) error {
	p := j.op.Params.Import
	if j.counts == nil {
		// Killed after the copy: what the source had then isn't known
		// any more
		if err := j.copySource(ctx); err != nil {
			return err
		}
	}
	got, err := j.m.driver.CountDatabase(ctx, j.n, j.in, p.Database)
	if err != nil {
		return fmt.Errorf("counting what was copied: %w", err)
	}
	wrong, differs := compareCounts(j.counts, got)
	if len(wrong) > 0 {
		return fmt.Errorf("the copy isn't the same as the source: %s", some(wrong))
	}
	p.Tables, p.Rows = 0, 0
	for _, c := range got {
		if c.Kind == "rows" {
			p.Tables, p.Rows = p.Tables+1, p.Rows+c.N
		}
	}
	j.logf("The same as the source: %d tables with %d rows", p.Tables, p.Rows)
	for _, d := range differs {
		j.logf("WARNING: %s", d)
	}
	if p.Written {
		j.logf("WARNING: the source was written to while it was copied. What came after %s isn't in the copy", p.Moment.Format("15:04:05"))
	}
	if err := j.m.driver.MarkImported(ctx, j.n, j.in, p.Database, j.op.ID); err != nil {
		return err
	}
	return j.m.db.SetManagedOperationParams(j.op)
}

// compareCounts says which tables aren't the same, and what else isn't: that
// is no reason to throw the copy away, as pg_restore said that all it got is
// there.
func compareCounts(source, here []Count) (wrong, differs []string) {
	type key struct{ kind, schema, table string }
	have := map[key]int64{}
	for _, c := range here {
		have[key{c.Kind, c.Schema, c.Table}] = c.N
	}
	for _, c := range source {
		k := key{c.Kind, c.Schema, c.Table}
		n, ok := have[k]
		delete(have, k)
		switch {
		case c.Kind != "rows" && c.Kind != "large objects":
			if n != c.N {
				differs = append(differs, fmt.Sprintf("the source has %d %s, the copy %d", c.N, c.Kind, n))
			}
		case !ok:
			wrong = append(wrong, fmt.Sprintf("the table %s.%s is missing", c.Schema, c.Table))
		case n != c.N:
			what := c.Schema + "." + c.Table
			if c.Kind != "rows" {
				what = c.Kind
			}
			wrong = append(wrong, fmt.Sprintf("%s has %d, not %d", what, n, c.N))
		}
	}
	for k := range have {
		if k.kind == "rows" {
			wrong = append(wrong, fmt.Sprintf("the source has no table %s.%s", k.schema, k.table))
		}
	}
	slices.Sort(wrong)
	return wrong, differs
}

func (j *job) dropCopy(ctx context.Context) error {
	name := j.op.Params.Import.Database
	if err := j.m.driver.EndImport(ctx, j.n, j.in, name); err != nil {
		return err
	}
	return j.m.driver.DropDatabase(ctx, j.n, j.in, name)
}

// undoImport drops what was copied. The server may have stopped meanwhile,
// which may be why it failed: then it's started, as it should run. When it
// doesn't, what was copied stays, so that something can be done about it.
func (j *job) undoImport() error {
	ctx, cancel := context.WithTimeout(context.Background(), undoTimeout)
	defer cancel()
	n, err := j.m.node(j.inst.Server)
	if err == nil {
		defer n.Close()
		j.n = n
		_, err = n.cli.Ping(ctx)
	}
	if err != nil && !errors.Is(err, errNodeRemoved) {
		return fmt.Errorf("cleaning up after an import into %s failed: %w", j.db.Name, err)
	}
	// Else it goes on reading, for nobody
	if p := j.op.Params.Import; p.App != "" {
		if e, err := j.m.db.GetEnvironment(p.App, p.Environment); err == nil && e != nil && e.Server != j.inst.Server {
			if away, err := j.m.node(e.Server); err == nil {
				if err := away.removeHelpers(ctx, j.db.Stanza); err != nil {
					j.logf("WARNING: on %s: %v", e.Server, err)
				}
				away.Close()
			}
		}
	}
	if err == nil {
		err = n.removeHelpers(ctx, j.db.Stanza)
	}
	if err == nil {
		if err = j.ready(ctx); err == nil {
			err = j.dropCopy(ctx)
		}
	}
	if err != nil {
		j.logf("WARNING: what was copied is still in it, as the database %s: %v", j.op.Params.Import.Database, err)
	} else {
		j.logf("Removed what was copied. The source is as it was")
	}
	return j.m.db.FinishManagedOperation(j.op, database.OperationFailed, j.op.Message, j.found())
}

// Imported is where a database in a server came from, and what is left to
// do for whoever used it there.
type Imported struct {
	database.ImportParams
	Operation int64  `json:"operation"`
	By        string `json:"by"`
	From      string `json:"from"`
	// How the app uses the copy, and how it goes back
	Switch []GuideStep `json:"switch"`
	Back   []GuideStep `json:"back"`
}

// GuideStep is something for a person to do.
type GuideStep struct {
	Text    string `json:"text"`
	Note    string `json:"note,omitempty"`
	Command string `json:"command,omitempty"`
}

// guide says how to switch over. The source still has everything, so going
// back is only a matter of where the app looks.
func guide(server string, op *database.ManagedOperation, links []database.ManagedLink) *Imported {
	p := *op.Params.Import
	g := &Imported{ImportParams: p, Operation: op.ID, By: op.CreatedBy, From: p.From()}
	app, secret, linked := "<app>/<environment>", "DATABASE_URL", false
	if p.App != "" {
		app = p.App + "/" + p.Environment
	}
	for i := range links {
		if links[i].DBName == p.Database && links[i].State == database.LinkLinked {
			app, secret, linked = links[i].Consumer(), links[i].SecretKey, true
		}
	}
	since := "What was written there since the copy isn't here."
	if p.Moment != nil {
		since = "What was written there after " + utc(*p.Moment) + " isn't here."
	}
	if p.Written {
		since += " There were changes while it was copied."
	}
	old, keep := "the old database", "It isn't used any more, and it's your way back. Remove it once you're sure."
	if p.Service != "" {
		old = "the service " + p.Service
		keep = "Its data stays in its volume, and it's your way back. Remove both once you're sure."
	}
	link := GuideStep{Text: "Link " + app + " to the copy", Note: "It gets a user of its own, and the connection string as the secret " + secret + ".",
		Command: fmt.Sprintf("docktrine db link %s %s --database %s", server, app, p.Database)}
	if linked {
		link = GuideStep{Text: app + " is linked to the copy", Note: "Its connection string is the secret " + secret + "."}
	}
	g.Switch = []GuideStep{
		{Text: "Stop what writes to the old one", Note: since + " If that matters, stop the app, delete the copy and import it once more."},
		link,
		{Text: "Have the app connect with ${" + secret + "}", Note: "In its Compose file or docktrine.yaml, instead of the address, user and password of " + old + "."},
		{Text: "Deploy the app, and look whether all is there"},
		{Text: "Leave " + old + " where it is for now", Note: keep},
	}
	g.Back = []GuideStep{
		{Text: "Put back how the app connected before", Note: "To " + old + ", which the import didn't change."},
		{Text: "Deploy the app", Note: "It has the data from when it was switched. What was written since is only in the copy, which stays."},
		{Text: "Unlink the app from " + server, Command: fmt.Sprintf("docktrine db unlink %s %s", server, app)},
	}
	return g
}

// addImports says of the databases in a server where they came from.
func (m *Manager) addImports(databaseID int64, server string, c *Contents, links []database.ManagedLink) error {
	if !slices.ContainsFunc(c.Databases, func(d InnerDatabase) bool { return d.ImportedBy != 0 }) {
		return nil
	}
	all, err := m.db.ManagedImports(databaseID)
	if err != nil {
		return err
	}
	for i := range c.Databases {
		in := &c.Databases[i]
		if op, ok := all[in.ImportedBy]; ok && op.Params.Import != nil && op.Params.Import.Database == in.Name {
			in.Imported = guide(server, &op, links)
		}
	}
	return nil
}
