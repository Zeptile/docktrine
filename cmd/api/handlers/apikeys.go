package handlers

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/gofiber/fiber/v2"
)

type apiKeyResponse struct {
	database.APIKey
	// Current marks the key that made this request
	Current bool `json:"current"`
	// Refused since expires_at
	Expired bool `json:"expired"`
	// Expires within 7 days, or has: time to renew it
	ExpiresSoon bool `json:"expires_soon"`
}

func keyResponse(c *fiber.Ctx, k database.APIKey) apiKeyResponse {
	now := time.Now()
	p := middleware.GetPrincipal(c)
	return apiKeyResponse{APIKey: k, Current: p != nil && p.Key != nil && p.Key.ID == k.ID, Expired: k.Expired(now),
		ExpiresSoon: k.ExpiresAt != nil && k.ExpiresAt.Sub(now) <= database.KeyWarnBefore}
}

type apiKeyRequest struct {
	Name string `json:"name"`
	// How many days it lasts from now; 0: it doesn't expire. Left out: the
	// default for a new key (GET /keys/settings)
	ExpiresInDays *int `json:"expires_in_days"`
	// The IP addresses and networks (203.0.113.0/24) it works from; empty
	// or left out: any
	AllowedAddresses *[]string `json:"allowed_addresses"`
	// Sensitive actions don't wait for the owner's approval: for CI
	Unattended *bool `json:"unattended"`
}

type apiKeyChange struct {
	Name *string `json:"name"`
	// The username of the key's owner, for a key without one: from then on
	// it can do what they can, instead of everything. Needs keys.manage
	Owner *string `json:"owner"`
	// Renews the key: how many days it lasts from now; 0: it doesn't expire
	ExpiresInDays *int `json:"expires_in_days"`
	// Replaces the list; empty: any address
	AllowedAddresses *[]string `json:"allowed_addresses"`
	// Whether sensitive actions skip the owner's approval
	Unattended *bool `json:"unattended"`
}

type apiKeySettings struct {
	// How many days new keys last unless they say; 0: they don't expire
	ExpiryDays *int `json:"expiry_days"`
}

// expiryText and addressesText are a key's limits, for the audit log.
func expiryText(t *time.Time) string {
	if t == nil {
		return "never"
	}
	return t.UTC().Format(time.RFC3339)
}

func addressesText(list []string) string {
	if len(list) == 0 {
		return "any"
	}
	return strings.Join(list, ", ")
}

// ownKeysOnly is the user whose keys a non-admin may see and change, or
// nil for admins, who manage every key.
func ownKeysOnly(c *fiber.Ctx) *int64 {
	p := middleware.GetPrincipal(c)
	if p.CanGlobally(access.KeysManage) {
		return nil
	}
	if own := p.UserID(); own != nil {
		return own
	}
	// An admin viewing as a role or a team, which is nobody in particular
	// and has no keys: not nil, which is all of them
	return new(int64)
}

// keyParam loads the key in the path, if the principal may manage it.
func (h *Handler) keyParam(c *fiber.Ctx) (*database.APIKey, error) {
	id, err := keyIDParam(c)
	if id == 0 {
		return nil, err
	}
	key, err := h.db.GetAPIKey(id)
	if err != nil {
		return nil, c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if own := ownKeysOnly(c); key == nil || (own != nil && (key.UserID == nil || *key.UserID != *own)) {
		return nil, c.Status(404).JSON(fiber.Map{"error": "API key not found"})
	}
	middleware.AuditTarget(c, "key:"+key.Name)
	if key.Owner != "" {
		middleware.AuditDetail(c, "owner", key.Owner)
	}
	return key, nil
}

func keyIDParam(c *fiber.Ctx) (int64, error) {
	id, err := strconv.ParseInt(c.Params("id"), 10, 64)
	if err != nil || id < 1 {
		return 0, c.Status(400).JSON(fiber.Map{"error": "invalid API key id"})
	}
	return id, nil
}

// ListAPIKeys godoc
// @Summary List API keys
// @Description Names and prefixes only; keys are never returned after creation. Admins see every key, others their own.
// @Tags keys
// @Produce json
// @Success 200 {array} apiKeyResponse
// @Router /keys [get]
func (h *Handler) ListAPIKeys(c *fiber.Ctx) error {
	keys, err := h.db.ListAPIKeys(ownKeysOnly(c))
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	result := make([]apiKeyResponse, len(keys))
	for i, k := range keys {
		result[i] = keyResponse(c, k)
	}
	return c.JSON(result)
}

// CreateAPIKey godoc
// @Summary Create an API key
// @Description The key is in the response only; store it right away. It acts with its creator's role.
// @Description It expires after expires_in_days, or after the default (90 days unless changed) when that's left out; 0: never.
// @Description With allowed_addresses it's refused from anywhere else. Both hold for the API, MCP and the registry.
// @Description Its owner approves each sensitive action in the browser, unless it's unattended.
// @Tags keys
// @Accept json
// @Produce json
// @Param body body apiKeyRequest true "Who or what uses the key, e.g. alex-laptop or ci, and its limits"
// @Success 201 {object} database.NewAPIKey
// @Failure 409 {object} interface{}
// @Router /keys [post]
func (h *Handler) CreateAPIKey(c *fiber.Ctx) error {
	var body apiKeyRequest
	if err := c.BodyParser(&body); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid request body"})
	}
	middleware.AuditTarget(c, "key:"+body.Name)

	key, err := h.db.CreateLimitedAPIKey(body.Name, middleware.GetPrincipal(c).UserID(),
		database.KeyLimits{ExpiresInDays: body.ExpiresInDays, AllowedAddresses: body.AllowedAddresses, Unattended: body.Unattended})
	if errors.Is(err, database.ErrAPIKeyNameTaken) {
		return c.Status(409).JSON(fiber.Map{"error": err.Error()})
	}
	if err != nil {
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	}
	middleware.AuditDetail(c, "expires", expiryText(key.ExpiresAt))
	middleware.AuditDetail(c, "allowed_addresses", addressesText(key.AllowedAddresses))
	middleware.AuditDetail(c, "unattended", key.Unattended)
	logger.Info(fmt.Sprintf("API key %q (%s) created by %s", key.Name, key.Prefix, createdBy(c)))
	return c.Status(201).JSON(key)
}

// UpdateAPIKey godoc
// @Summary Rename or renew an API key, give it an owner, or change where it works from
// @Description Send only what changes. expires_in_days counts from now and brings an expired key back; 0: it doesn't expire.
// @Description allowed_addresses replaces the list. The key making the request can't be cut off from its own address.
// @Description owner gives a key without an owner to a user, for good; it then acts with their access. The key making the
// @Description request can only be given to an admin.
// @Description unattended: whether its sensitive actions skip the owner's approval; a key without an owner always does.
// @Description Deployments already made keep the old name in their history.
// @Tags keys
// @Accept json
// @Produce json
// @Param id path int true "API key id"
// @Param body body apiKeyChange true "What to change"
// @Success 200 {object} apiKeyResponse
// @Failure 400 {object} interface{}
// @Failure 404 {object} interface{}
// @Failure 409 {object} interface{}
// @Router /keys/{id} [patch]
func (h *Handler) UpdateAPIKey(c *fiber.Ctx) error {
	key, err := h.keyParam(c)
	if key == nil {
		return err
	}
	var body apiKeyChange
	if err := c.BodyParser(&body); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid request body"})
	}
	if body.Name == nil && body.Owner == nil && body.ExpiresInDays == nil && body.AllowedAddresses == nil && body.Unattended == nil {
		return c.Status(400).JSON(fiber.Map{"error": "give what to change: name, owner, expires_in_days, allowed_addresses or unattended"})
	}
	// Any of these can make a key that leaked work, or work for longer
	if (body.Owner != nil || body.ExpiresInDays != nil || body.AllowedAddresses != nil) && middleware.GetPrincipal(c).Unconfirmed {
		return middleware.AskConfirm(c, "this can make an API key work again, for longer or from elsewhere")
	}
	if body.Unattended != nil && *body.Unattended && !key.Unattended && middleware.GetPrincipal(c).Unconfirmed {
		return middleware.AskConfirm(c, "the key won't wait for approval of sensitive actions any more")
	}
	if body.AllowedAddresses != nil {
		allowed, err := database.ParseAllowedAddresses(*body.AllowedAddresses)
		if err != nil {
			return c.Status(400).JSON(fiber.Map{"error": err.Error()})
		}
		address := middleware.ClientIP(c)
		after := database.APIKey{AllowedAddresses: allowed}
		if keyResponse(c, *key).Current && !after.AllowedFrom(address) {
			return c.Status(409).JSON(fiber.Map{"error": "this is the key you're using, from " + address + ", which the list leaves out"})
		}
	}
	// Otherwise a new install's only key could lock everyone out
	if body.Owner != nil && key.UserID == nil && keyResponse(c, *key).Current {
		if err := h.checkCurrentKeyOwner(*body.Owner); err != nil {
			return c.Status(409).JSON(fiber.Map{"error": err.Error()})
		}
	}

	updated, err := h.db.UpdateAPIKey(key.ID, database.KeyChange{Name: body.Name, Owner: body.Owner,
		KeyLimits: database.KeyLimits{ExpiresInDays: body.ExpiresInDays, AllowedAddresses: body.AllowedAddresses, Unattended: body.Unattended}}, createdBy(c))
	if errors.Is(err, database.ErrAPIKeyNameTaken) || errors.Is(err, database.ErrAPIKeyHasOwner) {
		return c.Status(409).JSON(fiber.Map{"error": err.Error()})
	}
	if err != nil {
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	}
	if updated == nil {
		return c.Status(404).JSON(fiber.Map{"error": "API key not found"})
	}
	if updated.Owner != key.Owner {
		middleware.AuditDetail(c, "owner", "none → "+updated.Owner)
	}
	if updated.Name != key.Name {
		middleware.AuditDetail(c, "renamed_to", updated.Name)
	}
	if body.ExpiresInDays != nil {
		middleware.AuditDetail(c, "expires", expiryText(key.ExpiresAt)+" → "+expiryText(updated.ExpiresAt))
	}
	if body.AllowedAddresses != nil {
		middleware.AuditDetail(c, "allowed_addresses", addressesText(key.AllowedAddresses)+" → "+addressesText(updated.AllowedAddresses))
	}
	if updated.Unattended != key.Unattended {
		middleware.AuditDetail(c, "unattended", updated.Unattended)
	}
	return c.JSON(keyResponse(c, *updated))
}

// checkCurrentKeyOwner refuses to give the key making the request to a user
// who isn't an admin. Nobody by that name is for UpdateAPIKey to say.
func (h *Handler) checkCurrentKeyOwner(username string) error {
	u, err := h.db.GetUserByUsername(username)
	if err != nil || u == nil {
		return err
	}
	a, err := h.db.UserAccess(u.ID)
	if err != nil {
		return err
	}
	if !a.Admin() {
		return fmt.Errorf("this is the key you're using, and %s isn't an admin: you'd lose access. Make them one first, or sign in as someone else", u.Username)
	}
	return nil
}

// GetKeySettings godoc
// @Summary How long new API keys last by default
// @Tags keys
// @Produce json
// @Success 200 {object} apiKeySettings
// @Router /keys/settings [get]
func (h *Handler) GetKeySettings(c *fiber.Ctx) error {
	days, err := h.db.KeyExpiryDays()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(apiKeySettings{ExpiryDays: &days})
}

// UpdateKeySettings godoc
// @Summary Change how long new API keys last by default
// @Description expiry_days: 90 unless changed; 0: new keys don't expire. Keys that exist don't change, and each new key can say otherwise.
// @Tags keys
// @Accept json
// @Produce json
// @Param body body apiKeySettings true "The default"
// @Success 200 {object} apiKeySettings
// @Failure 400 {object} interface{}
// @Failure 403 {object} interface{}
// @Router /keys/settings [patch]
func (h *Handler) UpdateKeySettings(c *fiber.Ctx) error {
	var body apiKeySettings
	if err := c.BodyParser(&body); err != nil || body.ExpiryDays == nil {
		return c.Status(400).JSON(fiber.Map{"error": "give what to change: {\"expiry_days\": 90}"})
	}
	before, err := h.db.KeyExpiryDays()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if err := h.db.SetKeyExpiryDays(*body.ExpiryDays); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	}
	middleware.AuditDetail(c, "expiry_days", fmt.Sprintf("%d → %d", before, *body.ExpiryDays))
	return c.JSON(body)
}

// RevokeAPIKey godoc
// @Summary Revoke an API key
// @Description Requests with the key fail from now on. While nobody can sign in with a password, the last key can't be revoked.
// @Tags keys
// @Produce json
// @Param id path int true "API key id"
// @Success 200 {object} interface{}
// @Failure 409 {object} interface{}
// @Router /keys/{id} [delete]
func (h *Handler) RevokeAPIKey(c *fiber.Ctx) error {
	key, err := h.keyParam(c)
	if key == nil {
		return err
	}
	id := key.ID

	found, err := h.db.RevokeAPIKey(id)
	if errors.Is(err, database.ErrLastAPIKey) {
		return c.Status(409).JSON(fiber.Map{"error": err.Error()})
	}
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if !found {
		return c.Status(404).JSON(fiber.Map{"error": "API key not found"})
	}
	logger.Info(fmt.Sprintf("API key %d revoked by %s", id, createdBy(c)))
	return c.JSON(fiber.Map{"message": "API key revoked"})
}
