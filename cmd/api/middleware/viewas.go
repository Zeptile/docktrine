package middleware

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/gofiber/fiber/v2"
)

// ViewAsHeader makes a request answer as it would to someone else: "user:3",
// "team:2", "role:5" (granted everywhere) or "key:7". Only for the browser
// session of an admin, who may see everything anyway, and only to read: the
// web UI sends it while an admin looks at what others see.
const ViewAsHeader = "X-Docktrine-View-As"

// ViewAs is who an admin's request is answered as.
type ViewAs struct {
	// user, team, role or key
	Kind string `json:"kind"`
	ID   int64  `json:"id"`
	Name string `json:"name"`
	// Who's looking
	By string `json:"by"`

	admin *Principal
}

// viewAsAsked is who a request asks to be answered as; empty for almost all.
func viewAsAsked(c *fiber.Ctx) string {
	if as := c.Get(ViewAsHeader); as != "" {
		return as
	}
	return strings.Replace(offered(c.Get(fiber.HeaderSecWebSocketProtocol), ViewAsProtocolPrefix), ".", ":", 1)
}

// target names it in the audit log.
func (v *ViewAs) target() string { return v.Kind + ":" + v.Name }

// viewError is a reason to show the admin.
type viewError struct {
	status  int
	message string
}

func (e *viewError) Error() string { return e.message }

// viewLog remembers which views are in the audit log already: one entry an
// hour for each session and target, not one for each request.
type viewLog struct {
	sync.Mutex
	seen map[string]time.Time
}

const viewLogEvery = time.Hour

func (l *viewLog) due(key string, now time.Time) bool {
	l.Lock()
	defer l.Unlock()
	at, ok := l.seen[key]
	return !ok || now.Sub(at) >= viewLogEvery
}

func (l *viewLog) add(key string, now time.Time) {
	l.Lock()
	defer l.Unlock()
	for k, at := range l.seen {
		if now.Sub(at) >= viewLogEvery {
			delete(l.seen, k)
		}
	}
	l.seen[key] = now
}

// opensShell says whether a path is a container's shell or a database's
// console, also when it isn't asked for as a WebSocket. A database may be
// called console: /api/databases/console is its page.
func opensShell(path string) bool {
	path = strings.TrimRight(path, "/")
	return strings.HasSuffix(path, "/shell") || strings.HasSuffix(path, "/console") && path != "/api/databases/console"
}

// viewAs answers the admin's request as someone else. What it doesn't
// allow is refused, never answered as the admin: they'd take what they see
// for what the other sees.
func viewAs(db *database.DB, log *viewLog, c *fiber.Ctx, admin *Principal, as string) error {
	refuse := func(status int, message string) error {
		return c.Status(status).JSON(fiber.Map{"error": message})
	}
	// Until it's known who, refusals are the admin's own
	c.Locals("principal", admin)
	if !admin.Access.Admin() {
		Audit(c, "auth.view_as", "")
		return refuse(403, "Only an admin can view Docktrine as someone else")
	}
	p, err := viewed(db, as)
	var bad *viewError
	if errors.As(err, &bad) {
		return refuse(bad.status, bad.message)
	}
	if err != nil {
		logger.Error(err, "Failed to load who to view as")
		return refuse(500, "Failed to load who to view as")
	}
	p.ViewAs.By, p.ViewAs.admin = admin.User.Username, admin
	c.Locals("principal", p)
	AuditDetail(c, "viewing_as", p.ViewAs.target())

	// A shell and a database's console are GETs, and type into a container
	if m := c.Method(); m != fiber.MethodGet && m != fiber.MethodHead ||
		c.Get(fiber.HeaderUpgrade) != "" || opensShell(c.Path()) {
		return refuse(403, "You're viewing as "+p.ViewAs.Name+", which is read-only. Stop viewing to do this yourself")
	}

	key, now := fmt.Sprint(admin.SessionID, " ", p.ViewAs.Kind, p.ViewAs.ID), time.Now()
	if log.due(key, now) {
		e := NewAuditEvent(c, "auth.view_as", p.ViewAs.target())
		e.Status, e.Outcome = 200, database.AuditOK
		if err := db.RecordAudit(e); err != nil {
			logger.Error(err, "Failed to write the audit log")
			return refuse(500, "Couldn't write this to the audit log, so it isn't allowed")
		}
		log.add(key, now)
	}
	return c.Next()
}

// viewed is the principal that as names, like the one they'd have
// themselves.
func viewed(db *database.DB, as string) (*Principal, error) {
	kind, rest, _ := strings.Cut(as, ":")
	id, err := strconv.ParseInt(rest, 10, 64)
	if err != nil {
		return nil, &viewError{400, ViewAsHeader + " must be like user:3, team:2, role:5 or key:7"}
	}
	gone := &viewError{404, "There's no such " + kind + " to view as. It may have been deleted"}
	// They'd be asked to confirm sensitive actions; there are none here
	p := &Principal{Unconfirmed: true, ViewAs: &ViewAs{Kind: kind, ID: id}}
	owner := func(id int64) error {
		if p.User, err = db.GetUser(id); err != nil {
			return err
		}
		if p.User == nil {
			return gone
		}
		if p.User.SuspendedAt != nil {
			return &viewError{409, p.User.Username + " is suspended, and sees nothing until they're reinstated"}
		}
		p.Access, err = db.UserAccess(id)
		return err
	}
	switch kind {
	case "user":
		if err := owner(id); err != nil {
			return nil, err
		}
		p.ViewAs.Name = p.User.Username
	case "team":
		team, err := db.GetTeam(id)
		if err != nil {
			return nil, err
		}
		if team == nil {
			return nil, gone
		}
		if p.Access, err = db.TeamAccess(id); err != nil {
			return nil, err
		}
		p.ViewAs.Name = team.Name
	case "role":
		role, err := db.GetRole(id)
		if err != nil {
			return nil, err
		}
		if role == nil {
			return nil, gone
		}
		p.Access = &access.Set{Grants: []access.Grant{{Scope: access.Global, Role: role.Name, Permissions: role.Permissions}}}
		p.ViewAs.Name = role.Name
	case "key":
		key, err := db.GetAPIKey(id)
		if err != nil {
			return nil, err
		}
		if key == nil {
			return nil, gone
		}
		if key.Expired(time.Now()) {
			return nil, &viewError{409, "The API key " + key.Name + " expired, and sees nothing until it's renewed"}
		}
		p.Key, p.Access = key, access.Everything()
		if key.UserID != nil {
			if err := owner(*key.UserID); err != nil {
				return nil, err
			}
		}
		p.ViewAs.Name = key.Name
	default:
		return nil, &viewError{400, "Can't view as a " + strconv.Quote(kind) + ": only as a user, team, role or key"}
	}
	return p, nil
}
