package managed

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
)

// What is inside a server: its databases with their extensions, and who may
// sign in. PostgreSQL itself is where that is kept, so it is right after a
// restore too, and whatever someone did in the console.
//
// These changes are a few statements each, so they are made at once and not
// as an operation: a new password can only be shown in the answer. They wait
// for no operation either, and are refused while one runs.

// Rights of a user in its database.
const (
	RightsRead  = "read"
	RightsWrite = "write"
)

// Kinds of user.
const (
	UserApp    = "app"
	UserPerson = "person"
	// Made in the console: only shown
	UserOther = "other"
)

// Contents are what a server has inside.
type Contents struct {
	Databases      []InnerDatabase `json:"databases"`
	Users          []User          `json:"users"`
	MaxConnections int             `json:"max_connections"`
}

// InnerDatabase is one PostgreSQL database in a server.
type InnerDatabase struct {
	Name       string   `json:"name"`
	Owner      string   `json:"owner"`
	SizeBytes  int64    `json:"size_bytes"`
	Extensions []string `json:"extensions"`
	// Docktrine made it; else someone did in the console, and it's only shown
	Ours bool `json:"ours"`
	// The linked environment, or the one that was and left its data
	App string `json:"app,omitempty"`
	// Whether that one is linked now
	Linked bool `json:"linked,omitempty"`
	// The operation that imported it, as the engine has it
	ImportedBy int64 `json:"-"`
	// Where it was copied from, and how to switch over
	Imported *Imported `json:"imported,omitempty"`
}

// User is someone who may sign in.
type User struct {
	// A linked app's is called as its database
	Name     string `json:"name"`
	Kind     string `json:"kind" enums:"app,person,other"`
	Database string `json:"database,omitempty"`
	// Of a person's
	Rights      string `json:"rights,omitempty" enums:"read,write"`
	Connections int    `json:"connections"`
	// Connections it can have at once; 0 for no limit of its own
	Limit int `json:"limit"`
	// When it got the password it has now; none yet when empty
	PasswordAt *time.Time `json:"password_at,omitempty"`
	// The linked environment of an app's
	App string `json:"app,omitempty"`
}

// Extension is one that can be turned on.
type Extension struct {
	Name  string `json:"name"`
	About string `json:"about"`
	// Often asked for, but not in the image
	Missing bool `json:"missing,omitempty"`
}

// RefusedError is a change that the database, or what is in it, doesn't
// allow.
type RefusedError struct{ error }

func refusedf(format string, args ...any) error { return &RefusedError{fmt.Errorf(format, args...)} }

// Refused makes err one that the engine refused something with.
func Refused(err error) error { return &RefusedError{err} }

// ErrNoUser and ErrNoInner are for names that aren't in the server.
var (
	ErrNoUser  = errors.New("there is no such user in it")
	ErrNoInner = errors.New("there is no such database in it")
)

// inside runs something in a database that runs and isn't being changed.
func (m *Manager) inside(ctx context.Context, d *database.ManagedDatabase, change bool, do func(*node, target) error) error {
	if d.State != database.ManagedRunning {
		return fmt.Errorf("%w: it is %s", database.ErrDatabaseState, d.State)
	}
	if change {
		ops, err := m.db.ListManagedOperations(d.ID, 1)
		if err != nil {
			return err
		}
		if len(ops) > 0 && ops[0].FinishedAt == nil {
			return database.ErrDatabaseBusy
		}
	}
	n, t, c, err := m.primary(ctx, d)
	if err != nil {
		return err
	}
	defer n.Close()
	if c.State == nil || !c.State.Running {
		return fmt.Errorf("%w: its container isn't running", database.ErrDatabaseState)
	}
	return do(n, t)
}

// Contents asks a server what is in it.
func (m *Manager) Contents(ctx context.Context, d *database.ManagedDatabase) (*Contents, error) {
	var c *Contents
	err := m.inside(ctx, d, false, func(n *node, t target) (err error) {
		c, err = m.contents(ctx, n, t)
		return err
	})
	return c, err
}

func (m *Manager) contents(ctx context.Context, n *node, t target) (*Contents, error) {
	c, err := m.driver.Contents(ctx, n, t.in)
	if err != nil {
		return nil, err
	}
	links, err := m.db.ListManagedLinks(t.db.ID)
	if err != nil {
		return nil, err
	}
	for i := range links {
		l := &links[i]
		if l.DBName == "" || l.State == database.LinkPending {
			continue
		}
		for k := range c.Databases {
			if c.Databases[k].Name == l.DBName {
				c.Databases[k].App, c.Databases[k].Linked = l.Consumer(), l.State != database.LinkUnlinked
			}
		}
		for k := range c.Users {
			if u := &c.Users[k]; u.Kind == UserApp && u.Name == l.DBName {
				u.App, u.PasswordAt = l.Consumer(), l.PasswordAt
			}
		}
	}
	return c, m.addImports(t.db.ID, t.db.Name, c, links)
}

// Extensions are the ones on offer.
func (m *Manager) Extensions() []Extension { return m.driver.Extensions() }

func (c *Contents) database(name string) *InnerDatabase {
	for i := range c.Databases {
		if c.Databases[i].Name == name {
			return &c.Databases[i]
		}
	}
	return nil
}

func (c *Contents) user(name string) *User {
	for i := range c.Users {
		if c.Users[i].Name == name {
			return &c.Users[i]
		}
	}
	return nil
}

// ours is a database in the server that may be changed.
func (c *Contents) ours(name string) (*InnerDatabase, error) {
	in := c.database(name)
	if in == nil {
		return nil, ErrNoInner
	}
	if !in.Ours {
		return nil, refusedf("Docktrine didn't make the database %s: change it in the console", name)
	}
	return in, nil
}

// AddInner makes an empty database, with an owner of its name.
func (m *Manager) AddInner(ctx context.Context, d *database.ManagedDatabase, name string) error {
	if err := m.driver.CheckDatabase(name); err != nil {
		return &InvalidError{err}
	}
	return m.inside(ctx, d, true, func(n *node, t target) error {
		c, err := m.contents(ctx, n, t)
		if err != nil {
			return err
		}
		if c.database(name) != nil {
			return refusedf("there is a database %s in it already", name)
		}
		err = m.driver.EnsureDatabase(ctx, n, t.in, name)
		if errors.Is(err, ErrNameTaken) {
			return &RefusedError{err}
		}
		return err
	})
}

// ChangeExtensions turns extensions of a database on and off.
func (m *Manager) ChangeExtensions(ctx context.Context, d *database.ManagedDatabase, name string, add, remove []string) error {
	offered := m.driver.Extensions()
	for _, x := range slices.Concat(add, remove) {
		i := slices.IndexFunc(offered, func(e Extension) bool { return e.Name == x })
		if i < 0 {
			return &InvalidError{fmt.Errorf("the extension %q isn't one that can be turned on or off here", x)}
		}
		if offered[i].Missing && slices.Contains(add, x) {
			return &InvalidError{fmt.Errorf("the extension %s isn't in PostgreSQL's image", x)}
		}
		if slices.Contains(add, x) && slices.Contains(remove, x) {
			return &InvalidError{fmt.Errorf("the extension %s can't be turned on and off at once", x)}
		}
	}
	return m.inside(ctx, d, true, func(n *node, t target) error {
		c, err := m.contents(ctx, n, t)
		if err != nil {
			return err
		}
		if _, err := c.ours(name); err != nil {
			return err
		}
		return m.driver.ChangeExtensions(ctx, n, t.in, name, add, remove)
	})
}

// DropPlan is what dropping a database in a server would do.
type DropPlan struct {
	SizeBytes int64 `json:"size_bytes"`
	// The users that were for it alone, which go too
	Users []string `json:"users"`
	// The environment that left its data there
	App string `json:"app,omitempty"`
}

// PlanDropInner says what DropInner would do, or why it can't.
func (m *Manager) PlanDropInner(ctx context.Context, d *database.ManagedDatabase, name string) (*DropPlan, error) {
	var p *DropPlan
	err := m.inside(ctx, d, true, func(n *node, t target) (err error) {
		p, err = m.planDrop(ctx, n, t, name)
		return err
	})
	return p, err
}

func (m *Manager) planDrop(ctx context.Context, n *node, t target, name string) (*DropPlan, error) {
	c, err := m.contents(ctx, n, t)
	if err != nil {
		return nil, err
	}
	in, err := c.ours(name)
	if err != nil {
		return nil, err
	}
	if in.Linked {
		return nil, refusedf("%s still uses the database %s: unlink it first", in.App, name)
	}
	p := &DropPlan{SizeBytes: in.SizeBytes, Users: []string{}, App: in.App}
	for _, u := range c.Users {
		if u.Kind == UserPerson && u.Database == name {
			p.Users = append(p.Users, u.Name)
		}
	}
	return p, nil
}

// DropInner DELETES a database in a server, that no app is linked to. For
// one that an app left behind it's an operation, as its link goes too.
func (m *Manager) DropInner(ctx context.Context, d *database.ManagedDatabase, name, by string) (*database.ManagedDatabase, *database.ManagedOperation, error) {
	app := ""
	err := m.inside(ctx, d, true, func(n *node, t target) error {
		p, err := m.planDrop(ctx, n, t, name)
		if err != nil {
			return err
		}
		if app = p.App; app != "" {
			return nil
		}
		return m.driver.DropDatabase(ctx, n, t.in, name)
	})
	if err != nil || app == "" {
		return d, nil, err
	}
	app, env, _ := strings.Cut(app, "/")
	return m.Unlink(d, app, env, true, by)
}

// UserRequest is a user someone asks for.
type UserRequest struct {
	Name     string `json:"name"`
	Database string `json:"database"`
	Rights   string `json:"rights" enums:"read,write"`
	// Connections at once; 0 for no limit
	Limit int `json:"limit"`
	// Leave it without a password, so that it can't sign in until someone
	// asks for one: for who mustn't see it
	WithoutPassword bool `json:"without_password"`
}

// NewPassword is a user's password, shown this once.
type NewPassword struct {
	User     string `json:"user"`
	Database string `json:"database"`
	Password string `json:"password,omitempty"`
	// The connection string; empty while the database has no address
	URL string `json:"url,omitempty"`
}

func checkLimit(limit, most int) error {
	if limit < 0 || most > 0 && limit > most {
		return &InvalidError{fmt.Errorf("the limit can be from 1 to %d connections, all that the server takes, or 0 for none of its own", most)}
	}
	return nil
}

// AddUser makes a user for one database, and returns its password.
func (m *Manager) AddUser(ctx context.Context, d *database.ManagedDatabase, req UserRequest) (*NewPassword, error) {
	if err := m.driver.CheckUser(req.Name); err != nil {
		return nil, &InvalidError{err}
	}
	if req.Rights == "" {
		req.Rights = RightsRead
	}
	if req.Rights != RightsRead && req.Rights != RightsWrite {
		return nil, &InvalidError{errors.New("a user's rights are read or write")}
	}
	var made *NewPassword
	err := m.inside(ctx, d, true, func(n *node, t target) error {
		c, err := m.contents(ctx, n, t)
		if err != nil {
			return err
		}
		if err := checkLimit(req.Limit, c.MaxConnections); err != nil {
			return err
		}
		if _, err := c.ours(req.Database); err != nil {
			return err
		}
		password := ""
		if !req.WithoutPassword {
			if password, err = newPassword(); err != nil {
				return err
			}
		}
		u := User{Name: req.Name, Kind: UserPerson, Database: req.Database, Rights: req.Rights, Limit: req.Limit}
		if err := m.driver.AddUser(ctx, n, t.in, u, password); err != nil {
			return err
		}
		made, err = m.shown(d, u, password)
		return err
	})
	return made, err
}

func (m *Manager) shown(d *database.ManagedDatabase, u User, password string) (*NewPassword, error) {
	p := &NewPassword{User: u.Name, Database: u.Database, Password: password}
	e, err := m.db.GetManagedEndpoint(d.ID, database.EndpointPrimary)
	if err == nil && e != nil && password != "" {
		p.URL = m.driver.URL(Hostname(d.Name), e.Port, u.Database, u.Name, password)
	}
	return p, err
}

// withUser does something to a user there is.
func (m *Manager) withUser(ctx context.Context, d *database.ManagedDatabase, name string, do func(*node, target, *Contents, User) error) error {
	return m.inside(ctx, d, true, func(n *node, t target) error {
		c, err := m.contents(ctx, n, t)
		if err != nil {
			return err
		}
		u := c.user(name)
		if u == nil {
			return ErrNoUser
		}
		if u.Kind == UserOther {
			return refusedf("Docktrine didn't make the user %s: change it in the console", name)
		}
		return do(n, t, c, *u)
	})
}

// SetUserPassword gives a person's user a new password. Connections it has
// stay, the old password doesn't.
func (m *Manager) SetUserPassword(ctx context.Context, d *database.ManagedDatabase, name string) (*NewPassword, error) {
	var made *NewPassword
	err := m.withUser(ctx, d, name, func(n *node, t target, _ *Contents, u User) error {
		if u.Kind != UserPerson {
			return refusedf("%s is the user of %s: rotate its password instead, which also puts it in the app's secret", name, u.App)
		}
		password, err := newPassword()
		if err != nil {
			return err
		}
		if err := m.driver.SetPassword(ctx, n, t.in, u, password); err != nil {
			return err
		}
		made, err = m.shown(d, u, password)
		return err
	})
	return made, err
}

// SetUserLimit limits a user's connections, a linked app's too.
func (m *Manager) SetUserLimit(ctx context.Context, d *database.ManagedDatabase, name string, limit int) error {
	return m.withUser(ctx, d, name, func(n *node, t target, c *Contents, u User) error {
		if err := checkLimit(limit, c.MaxConnections); err != nil {
			return err
		}
		return m.driver.SetLimit(ctx, n, t.in, u, limit)
	})
}

// RemoveUser cuts a person's connections and removes the user.
func (m *Manager) RemoveUser(ctx context.Context, d *database.ManagedDatabase, name string) error {
	return m.withUser(ctx, d, name, func(n *node, t target, _ *Contents, u User) error {
		if u.Kind != UserPerson {
			return refusedf("%s is the user of %s: unlink it instead", name, u.App)
		}
		return m.driver.RemoveUser(ctx, n, t.in, u)
	})
}
