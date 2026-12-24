package middleware

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/gofiber/fiber/v2"
)

const SessionCookie = "docktrine_session"

// Browsers send this header on every request; a cross-site form can't, so
// requiring it on cookie-authenticated writes blocks CSRF.
const ClientHeader = "X-Docktrine-Client"

// Principal is who made a request: a signed-in user, or an API key (owned
// by a user and acting with their access, or ownerless and allowed
// everything).
type Principal struct {
	User      *database.User
	SessionID int64
	Key       *database.APIKey
	Access    *access.Set
	// A browser session whose person didn't prove lately that it's them
	// (database.ConfirmationLifetime), or an API key whose owner didn't
	// approve this request: sensitive actions ask first. Never set for an
	// unattended key.
	Unconfirmed bool
	// Set when an admin looks at what someone else sees: the rest is that
	// someone's (viewAs), and nothing can be changed
	ViewAs *ViewAs
}

func (p *Principal) UserID() *int64 {
	if p.User != nil {
		return &p.User.ID
	}
	return nil
}

// Name is recorded as the author of deployments.
func (p *Principal) Name() string {
	switch {
	case p.Key != nil && p.User != nil:
		return p.User.Username + " (" + p.Key.Name + ")"
	case p.Key != nil:
		return p.Key.Name
	case p.User != nil:
		return p.User.Username
	}
	return "api"
}

func (p *Principal) Can(perm access.Permission, r access.Resource) bool {
	return p != nil && p.Access.Can(perm, r)
}

func (p *Principal) CanGlobally(perm access.Permission) bool {
	return p != nil && p.Access.CanGlobally(perm)
}

func (p *Principal) CanAnywhere(perm access.Permission) bool {
	return p != nil && p.Access.CanAnywhere(perm)
}

func GetPrincipal(c *fiber.Ctx) *Principal {
	p, _ := c.Locals("principal").(*Principal)
	return p
}

// Auth accepts an X-API-Key header or a session cookie.
func Auth(db *database.DB) fiber.Handler {
	views := &viewLog{seen: map[string]time.Time{}}
	return func(c *fiber.Ctx) error {
		if apiKey := c.Get("X-API-Key"); apiKey != "" {
			return keyAuth(db, c, apiKey)
		}
		if apiKey := websocketKey(c.Get(fiber.HeaderSecWebSocketProtocol)); apiKey != "" {
			return keyAuth(db, c, apiKey)
		}
		if token := c.Cookies(SessionCookie); token != "" {
			return sessionAuth(db, views, c, token)
		}
		return c.Status(401).JSON(fiber.Map{"error": "Sign in or send an API key"})
	}
}

func keyAuth(db *database.DB, c *fiber.Ctx, apiKey string) error {
	p, err := CheckKey(db, c, apiKey)
	var refused *KeyRefused
	if errors.As(err, &refused) {
		if refused.Principal != nil {
			c.Locals("principal", refused.Principal)
		}
		Audit(c, refused.Action, refused.Target)
		return c.Status(401).JSON(fiber.Map{"error": refused.Message})
	}
	if err != nil {
		logger.Error(err, "Failed to check API key")
		return c.Status(500).JSON(fiber.Map{"error": "Failed to check API key"})
	}
	c.Locals("principal", p)
	if viewAsAsked(c) != "" {
		return c.Status(403).JSON(fiber.Map{"error": "Sign in with your password to view as someone else: an API key can't"})
	}
	if err := useApproval(db, c, p); err != nil {
		logger.Error(err, "Failed to check approvals")
		return c.Status(500).JSON(fiber.Map{"error": "Failed to check approvals"})
	}
	return c.Next()
}

func sessionAuth(db *database.DB, views *viewLog, c *fiber.Ctx, token string) error {
	session, user, err := db.AuthenticateSession(token)
	if err != nil {
		logger.Error(err, "Failed to check session")
		return c.Status(500).JSON(fiber.Map{"error": "Failed to check session"})
	}
	if session == nil {
		c.ClearCookie(SessionCookie)
		return c.Status(401).JSON(fiber.Map{"error": "Your session expired; sign in again"})
	}
	if c.Method() != fiber.MethodGet && c.Method() != fiber.MethodHead && c.Get(ClientHeader) == "" {
		return c.Status(403).JSON(fiber.Map{"error": "Missing " + ClientHeader + " header"})
	}
	if err := db.TouchUser(user.ID); err != nil {
		logger.Warn("Failed to record user activity: " + err.Error())
	}
	set, err := db.UserAccess(user.ID)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": "Failed to load access"})
	}
	p := &Principal{User: user, SessionID: session.ID, Access: set, Unconfirmed: !session.Confirmed(time.Now())}
	c.Locals("principal", p)
	if as := viewAsAsked(c); as != "" {
		return viewAs(db, views, c, p, as)
	}
	return c.Next()
}

// Confirmed is for sensitive actions: it asks for the person's password or
// second factor again (POST /me/confirm) when they didn't give it lately.
// It goes after the permission check, so it only asks who may do it.
func Confirmed(c *fiber.Ctx) error {
	if p := GetPrincipal(c); p == nil || p.Unconfirmed {
		return AskConfirm(c, "")
	}
	return c.Next()
}

// AskConfirm answers a request that waits for its person to confirm that
// it's them, because of reason if there's more to say. Clients tell it from
// other refusals by confirm, and send the request again after that. With an
// API key it's the key's owner who approves the request (askApproval).
func AskConfirm(c *fiber.Ctx, reason string) error {
	if p := GetPrincipal(c); p != nil && p.Key != nil {
		return askApproval(c, p, reason)
	}
	message := "Confirm that it's you first"
	if reason != "" {
		message += ": " + reason
	}
	if action, _ := c.Locals(localAction).(string); action != "" {
		AuditDetail(c, "for", action)
	}
	AuditAction(c, "auth.confirm_asked")
	c.Locals(localOutcome, database.AuditOK)
	return c.Status(403).JSON(fiber.Map{"error": message, "confirm": true, "reason": reason})
}

// Resolver says what resource a request touches. It may answer the request
// itself (a 404, say) by returning a non-nil error after writing it; ok is
// false then.
type Resolver func(c *fiber.Ctx) (r access.Resource, ok bool, err error)

func deny(c *fiber.Ctx, perm access.Permission, where string) error {
	c.Locals("audit_permission", string(perm))
	msg := fmt.Sprintf("You need the %q permission", perm)
	if where == "*" {
		msg += " everywhere"
	} else if where != "" {
		msg += " on " + where
	}
	return c.Status(403).JSON(fiber.Map{"error": msg, "permission": perm})
}

// Need rejects requests without the permission everywhere. For
// administration, and for anything not tied to one app or server.
func Need(perm access.Permission) fiber.Handler {
	return func(c *fiber.Ctx) error {
		if !GetPrincipal(c).CanGlobally(perm) {
			return deny(c, perm, "*")
		}
		return c.Next()
	}
}

// NeedAnywhere rejects requests from principals without the permission on
// any scope (launch-form helpers, which aren't tied to a target yet).
func NeedAnywhere(perm access.Permission) fiber.Handler {
	return func(c *fiber.Ctx) error {
		if !GetPrincipal(c).CanAnywhere(perm) {
			return deny(c, perm, "")
		}
		return c.Next()
	}
}

// NeedOn rejects requests without the permission on the resource the
// resolver finds.
func NeedOn(perm access.Permission, resolve Resolver) fiber.Handler {
	return func(c *fiber.Ctx) error {
		r, ok, err := resolve(c)
		if !ok {
			return err
		}
		if !GetPrincipal(c).Can(perm, r) {
			return deny(c, perm, Describe(r))
		}
		return c.Next()
	}
}

// Describe names a resource for people.
func Describe(r access.Resource) string {
	parts := []string{}
	if r.App != "" {
		parts = append(parts, r.App+"/"+r.Env)
	}
	if r.Database != "" {
		parts = append(parts, "database "+r.Database)
	}
	if r.Server != "" {
		parts = append(parts, "node "+r.Server)
	}
	return strings.Join(parts, " on ")
}
