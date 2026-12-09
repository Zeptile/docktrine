package middleware

import (
	"fmt"
	"strings"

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
	return func(c *fiber.Ctx) error {
		if apiKey := c.Get("X-API-Key"); apiKey != "" {
			return keyAuth(db, c, apiKey)
		}
		if apiKey := websocketKey(c.Get(fiber.HeaderSecWebSocketProtocol)); apiKey != "" {
			return keyAuth(db, c, apiKey)
		}
		if token := c.Cookies(SessionCookie); token != "" {
			return sessionAuth(db, c, token)
		}
		return c.Status(401).JSON(fiber.Map{"error": "Sign in or send an API key"})
	}
}

func keyAuth(db *database.DB, c *fiber.Ctx, apiKey string) error {
	key, err := db.AuthenticateAPIKey(apiKey)
	if err != nil {
		logger.Error(err, "Failed to check API key")
		return c.Status(500).JSON(fiber.Map{"error": "Failed to check API key"})
	}
	if key == nil {
		Audit(c, "auth.key_invalid", "")
		return c.Status(401).JSON(fiber.Map{"error": "Invalid API key"})
	}
	if err := db.TouchAPIKey(key.ID); err != nil {
		logger.Warn("Failed to record API key use: " + err.Error())
	}

	p := &Principal{Key: key, Access: access.Everything()}
	if key.UserID != nil {
		if p.User, err = db.GetUser(*key.UserID); err != nil || p.User == nil {
			return c.Status(401).JSON(fiber.Map{"error": "Invalid API key"})
		}
		if p.User.SuspendedAt != nil {
			c.Locals("principal", p)
			Audit(c, "auth.suspended_refused", "user:"+p.User.Username)
			return c.Status(401).JSON(fiber.Map{"error": "This API key's owner is suspended"})
		}
		if p.Access, err = db.UserAccess(p.User.ID); err != nil {
			return c.Status(500).JSON(fiber.Map{"error": "Failed to load access"})
		}
		db.TouchUser(p.User.ID)
	}
	c.Locals("principal", p)
	return c.Next()
}

func sessionAuth(db *database.DB, c *fiber.Ctx, token string) error {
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
	c.Locals("principal", &Principal{User: user, SessionID: session.ID, Access: set})
	return c.Next()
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
	if r.Server != "" {
		parts = append(parts, "server "+r.Server)
	}
	return strings.Join(parts, " on ")
}
