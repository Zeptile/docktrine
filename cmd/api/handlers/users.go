package handlers

import (
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/gofiber/fiber/v2"
)

// Passwords tried in loginWindow before further tries are refused until the
// window passes: from one address, and against one account from anywhere.
// The account's is higher, since anyone can use it up and lock its owner
// out of signing in. Codes come after the right password, so an account
// gets fewer of those: with three valid at a time, 10 tries every 15
// minutes find one in a day less than once in 300.
const (
	loginAttempts   = 10
	accountAttempts = 100
	codeAttempts    = 10
	loginWindow     = 15 * time.Minute
)

type loginLimiter struct {
	mu       sync.Mutex
	attempts map[string][]time.Time
}

var logins = &loginLimiter{attempts: map[string][]time.Time{}}

func (l *loginLimiter) recent(key string) []time.Time {
	cutoff := time.Now().Add(-loginWindow)
	kept := l.attempts[key][:0]
	for _, t := range l.attempts[key] {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	if len(kept) == 0 {
		delete(l.attempts, key)
	} else {
		l.attempts[key] = kept
	}
	return kept
}

// take counts an attempt, before the password is checked so that attempts
// made at the same time count too, or refuses it. The returned func takes
// it back, for a password that was right.
func (l *loginLimiter) take(ip, account string) (undo func(), ok bool) {
	return l.count(ip, "account:"+account, accountAttempts)
}

// takeCode is take for a code from an authenticator app.
func (l *loginLimiter) takeCode(ip, account string) (undo func(), ok bool) {
	return l.count(ip, "code:"+account, codeAttempts)
}

func (l *loginLimiter) count(ip, accountKey string, most int) (undo func(), ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	// Forget addresses that stopped trying
	if len(l.attempts) > 10000 {
		for key := range l.attempts {
			l.recent(key)
		}
	}
	ipKey := "ip:" + limitedAddress(ip)
	if len(l.recent(ipKey)) >= loginAttempts || len(l.recent(accountKey)) >= most {
		return nil, false
	}
	now := time.Now()
	for _, key := range []string{ipKey, accountKey} {
		l.attempts[key] = append(l.attempts[key], now)
	}
	return func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		for _, key := range []string{ipKey, accountKey} {
			if i := slices.Index(l.attempts[key], now); i >= 0 {
				l.attempts[key] = slices.Delete(l.attempts[key], i, i+1)
			}
			l.recent(key)
		}
	}, true
}

// limitedAddress is an address as the limiter counts it: an IPv6 network
// hands each customer at least a /64, so that counts as one.
func limitedAddress(ip string) string {
	a, err := netip.ParseAddr(ip)
	if err != nil || a.Unmap().Is4() {
		return ip
	}
	p, _ := a.WithZone("").Prefix(64)
	return p.String()
}

func setSessionCookie(c *fiber.Ctx, token string) {
	c.Cookie(&fiber.Cookie{
		Name:     middleware.SessionCookie,
		Value:    token,
		Path:     "/",
		Expires:  time.Now().Add(database.SessionLifetime),
		HTTPOnly: true,
		Secure:   c.Protocol() == "https",
		SameSite: fiber.CookieSameSiteStrictMode,
	})
}

// signIn starts a session for someone whose password is right, or asks for
// their second factor first; if they have none and need one, they set it up.
func (h *Handler) signIn(c *fiber.Ctx, u *database.User) error {
	required, err := h.db.SecondFactorRequired()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if u.SecondFactor || required {
		return h.askSecondStep(c, u)
	}
	token, err := h.db.CreateSession(u.ID, c.Get(fiber.HeaderUserAgent))
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	setSessionCookie(c, token)
	return c.JSON(u)
}

type loginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// AuthStatus godoc
// @Summary Sign-in options
// @Description Whether anyone can sign in with a password yet. No authentication needed.
// @Tags auth
// @Produce json
// @Success 200 {object} interface{}
// @Router /auth/status [get]
func (h *Handler) AuthStatus(c *fiber.Ctx) error {
	n, err := h.db.CountUsers()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(fiber.Map{"has_users": n > 0})
}

// Login godoc
// @Summary Sign in
// @Description Starts a browser session (cookie), or answers 202 when the person has a second factor (/auth/code or /auth/passkey finishes) or has to set one up (/auth/enrol). Scripts should use API keys instead.
// @Tags auth
// @Accept json
// @Produce json
// @Param body body loginRequest true "Credentials"
// @Success 200 {object} database.User
// @Success 202 {object} secondStep
// @Failure 401 {object} interface{}
// @Failure 429 {object} interface{}
// @Router /auth/login [post]
func (h *Handler) Login(c *fiber.Ctx) error {
	var body loginRequest
	if err := c.BodyParser(&body); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid request body"})
	}
	attempted := strings.ToLower(strings.TrimSpace(body.Username))
	if len(attempted) > 64 {
		attempted = attempted[:64]
	}
	middleware.AuditActor(c, attempted)
	middleware.Audit(c, "auth.login", "user:"+attempted)
	undo, ok := logins.take(middleware.ClientIP(c), attempted)
	if !ok {
		middleware.AuditAction(c, "auth.login_blocked")
		return c.Status(429).JSON(fiber.Map{"error": "Too many failed sign-ins; try again in 15 minutes"})
	}
	u, err := h.db.CheckPassword(body.Username, body.Password)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if u == nil {
		middleware.AuditAction(c, "auth.login_failed")
		return c.Status(401).JSON(fiber.Map{"error": "Wrong username or password"})
	}
	undo()
	if u.SuspendedAt != nil {
		middleware.AuditAction(c, "auth.suspended_refused")
		return c.Status(403).JSON(fiber.Map{"error": "Your account is suspended. Ask an admin to reinstate it."})
	}
	c.Locals("principal", &middleware.Principal{User: u})
	err = h.signIn(c, u)
	switch c.Response().StatusCode() {
	case 200:
		logger.Info(fmt.Sprintf("%s signed in from %s", u.Username, middleware.ClientIP(c)))
	case 202:
		if u.SecondFactor {
			middleware.AuditAction(c, "auth.code_asked")
		} else {
			middleware.AuditAction(c, "auth.enrol_asked")
		}
	}
	return err
}

// Logout godoc
// @Summary Sign out
// @Description Ends the browser session
// @Tags auth
// @Success 204
// @Router /auth/logout [post]
func (h *Handler) Logout(c *fiber.Ctx) error {
	if token := c.Cookies(middleware.SessionCookie); token != "" {
		if _, u, err := h.db.AuthenticateSession(token); err == nil && u != nil {
			c.Locals("principal", &middleware.Principal{User: u})
			middleware.Audit(c, "auth.logout", "user:"+u.Username)
		}
		if err := h.db.DeleteSession(token); err != nil {
			return c.Status(500).JSON(fiber.Map{"error": err.Error()})
		}
	}
	c.ClearCookie(middleware.SessionCookie)
	return c.SendStatus(204)
}

// GetInvite godoc
// @Summary Look up an invite
// @Description Who an invite link is for. No authentication needed.
// @Tags auth
// @Produce json
// @Param token path string true "Invite token"
// @Success 200 {object} database.User
// @Failure 404 {object} interface{}
// @Router /auth/invite/{token} [get]
func (h *Handler) GetInvite(c *fiber.Ctx) error {
	u, err := h.db.GetUserByInvite(c.Params("token"))
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if u == nil {
		return c.Status(404).JSON(fiber.Map{"error": "This invite link has expired or was already used. Ask an admin for a new one."})
	}
	return c.JSON(u)
}

// AcceptInvite godoc
// @Summary Accept an invite
// @Description Sets the password and signs in, or answers 202 as /auth/login does
// @Tags auth
// @Accept json
// @Produce json
// @Param token path string true "Invite token"
// @Success 200 {object} database.User
// @Success 202 {object} secondStep
// @Router /auth/invite/{token} [post]
func (h *Handler) AcceptInvite(c *fiber.Ctx) error {
	var body struct {
		Password string `json:"password"`
	}
	if err := c.BodyParser(&body); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid request body"})
	}
	middleware.Audit(c, "auth.invite_accept", "")
	pending, err := h.db.GetUserByInvite(c.Params("token"))
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if pending == nil {
		return c.Status(404).JSON(fiber.Map{"error": "This invite link has expired or was already used. Ask an admin for a new one."})
	}
	middleware.AuditActor(c, pending.Username)
	middleware.AuditTarget(c, "user:"+pending.Username)
	if pending.SuspendedAt != nil {
		return c.Status(403).JSON(fiber.Map{"error": "This account is suspended. Ask an admin to reinstate it."})
	}
	u, err := h.db.AcceptInvite(c.Params("token"), body.Password)
	if err != nil {
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	}
	if u == nil {
		return c.Status(404).JSON(fiber.Map{"error": "This invite link has expired or was already used. Ask an admin for a new one."})
	}
	c.Locals("principal", &middleware.Principal{User: u})
	logger.Info(fmt.Sprintf("%s accepted their invite", u.Username))
	return h.signIn(c, u)
}

// GetMe godoc
// @Summary Who am I
// @Description The user (if any) and role behind this request, and whether they have a second factor. While an admin views as someone else (X-Docktrine-View-As), that someone, with viewing_as.
// @Tags auth
// @Produce json
// @Success 200 {object} interface{}
// @Router /me [get]
func (h *Handler) GetMe(c *fiber.Ctx) error {
	p := middleware.GetPrincipal(c)
	result := fiber.Map{
		"user": p.User,
		// The broadest built-in role held everywhere, or "custom"
		"role":        p.Access.Summary(),
		"access":      p.Access,
		"permissions": p.Access.Permissions(),
		"via":         "session",
	}
	if p.ViewAs != nil {
		result["viewing_as"] = p.ViewAs
	} else if p.Key == nil && p.Access.Admin() {
		result["can_view_as"] = true
	}
	if p.Key != nil {
		result["via"] = "key"
		result["key_name"] = p.Key.Name
		result["unattended"] = p.Key.Unattended
	}
	if p.User != nil {
		factor, err := h.db.SecondFactor(p.User.ID)
		if err != nil {
			return c.Status(500).JSON(fiber.Map{"error": err.Error()})
		}
		result["second_factor"] = factor
	}
	return c.JSON(result)
}

// UpdateMe godoc
// @Summary Change your display name
// @Tags auth
// @Accept json
// @Produce json
// @Success 200 {object} database.User
// @Router /me [patch]
func (h *Handler) UpdateMe(c *fiber.Ctx) error {
	p := middleware.GetPrincipal(c)
	if p.User == nil {
		return c.Status(400).JSON(fiber.Map{"error": "This API key doesn't belong to a user"})
	}
	var body struct {
		DisplayName string `json:"display_name"`
	}
	if err := c.BodyParser(&body); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid request body"})
	}
	if _, err := h.db.UpdateUser(p.User.ID, body.DisplayName); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	}
	u, err := h.db.GetUser(p.User.ID)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(u)
}

// ChangePassword godoc
// @Summary Change your password
// @Description Signs out your other sessions
// @Tags auth
// @Accept json
// @Success 204
// @Router /me/password [put]
func (h *Handler) ChangePassword(c *fiber.Ctx) error {
	p := middleware.GetPrincipal(c)
	if p.User == nil {
		return c.Status(400).JSON(fiber.Map{"error": "This API key doesn't belong to a user"})
	}
	var body struct {
		Current string `json:"current"`
		New     string `json:"new"`
	}
	if err := c.BodyParser(&body); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid request body"})
	}
	middleware.Audit(c, "account.password_change", "user:"+p.User.Username)
	// The current password can be guessed here too, with a stolen session
	undo, ok := logins.take(middleware.ClientIP(c), strings.ToLower(p.User.Username))
	if !ok {
		return c.Status(429).JSON(fiber.Map{"error": "Too many attempts; try again in 15 minutes"})
	}
	if err := h.db.ChangePassword(p.User.ID, body.Current, body.New, p.SessionID); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	}
	undo()
	return c.SendStatus(204)
}
