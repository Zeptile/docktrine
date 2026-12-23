package middleware

import (
	"time"

	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/gofiber/fiber/v2"
)

// KeyRefused is why an API key wasn't accepted. The API, MCP and the
// registry answer it with 401, and record Action in the audit log.
type KeyRefused struct {
	// For the person using the key
	Message string
	// auth.key_invalid, auth.key_expired, auth.key_address or
	// auth.suspended_refused
	Action string
	// The key, or the suspended user; empty for an unknown key
	Target string
	// Whose key it is; nil for an unknown key
	Principal *Principal
}

func (e *KeyRefused) Error() string { return e.Message }

// CheckKey is the one check of a presented API key, for the API, MCP and
// the registry: that it exists, hasn't expired, is used from an address
// it's allowed from, and that its owner isn't suspended. It returns who it
// acts as; the error is a *KeyRefused, or a failure to check.
func CheckKey(db *database.DB, c *fiber.Ctx, secret string) (*Principal, error) {
	key, err := db.AuthenticateAPIKey(secret)
	if err != nil {
		return nil, err
	}
	return checkKey(db, c, key)
}

// CheckKeyID is CheckKey for what was issued to a key, such as a registry
// token, and must stop working with it.
func CheckKeyID(db *database.DB, c *fiber.Ctx, id int64) (*Principal, error) {
	key, err := db.GetAPIKey(id)
	if err != nil {
		return nil, err
	}
	return checkKey(db, c, key)
}

func checkKey(db *database.DB, c *fiber.Ctx, key *database.APIKey) (*Principal, error) {
	invalid := &KeyRefused{Message: "Invalid API key", Action: "auth.key_invalid"}
	if key == nil {
		return nil, invalid
	}
	p := &Principal{Key: key}
	if key.UserID != nil {
		var err error
		if p.User, err = db.GetUser(*key.UserID); err != nil {
			return nil, err
		}
		if p.User == nil {
			return nil, invalid
		}
	}
	address := ClientIP(c)
	switch {
	case p.User != nil && p.User.SuspendedAt != nil:
		return nil, &KeyRefused{Message: "This API key's owner is suspended", Action: "auth.suspended_refused",
			Target: "user:" + p.User.Username, Principal: p}
	case key.Expired(time.Now()):
		return nil, &KeyRefused{Message: "This API key expired on " + key.ExpiresAt.UTC().Format("2006-01-02") + ": renew it, or use another",
			Action: "auth.key_expired", Target: "key:" + key.Name, Principal: p}
	case !key.AllowedFrom(address):
		return nil, &KeyRefused{Message: "This API key can't be used from " + address,
			Action: "auth.key_address", Target: "key:" + key.Name, Principal: p}
	}
	// Its owner approves sensitive actions one by one, unless it's unattended
	p.Unconfirmed = p.User != nil && !key.Unattended
	p.Access = access.Everything()
	if p.User != nil {
		var err error
		if p.Access, err = db.UserAccess(p.User.ID); err != nil {
			return nil, err
		}
		if err := db.TouchUser(p.User.ID); err != nil {
			logger.Warn("Failed to record user activity: " + err.Error())
		}
	}
	if err := db.TouchAPIKey(key.ID); err != nil {
		logger.Warn("Failed to record API key use: " + err.Error())
	}
	return p, nil
}
