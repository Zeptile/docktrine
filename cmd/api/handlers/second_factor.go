package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/Zeptile/docktrine/internal/totp"
	"github.com/gofiber/fiber/v2"
)

// pendingCookie holds a sign-in that waits for its second step. It's only
// sent to the routes that finish or cancel one.
const (
	pendingCookie     = "docktrine_signin"
	pendingCookiePath = "/api/auth"
)

const setupExpired = "This setup has expired; start again"

func setPendingCookie(c *fiber.Ctx, token string, expires time.Time) {
	c.Cookie(&fiber.Cookie{
		Name:     pendingCookie,
		Value:    token,
		Path:     pendingCookiePath,
		Expires:  expires,
		HTTPOnly: true,
		Secure:   c.Protocol() == "https",
		SameSite: fiber.CookieSameSiteStrictMode,
	})
}

func clearPendingCookie(c *fiber.Ctx) { setPendingCookie(c, "", time.Unix(1, 0)) }

// secondStep is the answer to a right password that isn't enough.
type secondStep struct {
	// They have one: /auth/code or /auth/passkey finishes. If not they need
	// one here, and /auth/enrol sets it up
	SecondFactor bool `json:"second_factor"`
	// Which of theirs work here; recovery codes always do
	Codes    bool `json:"codes"`
	Passkeys bool `json:"passkeys"`
	// Where else they have passkeys, when none work at this hostname
	PasskeyHosts []string  `json:"passkey_hosts,omitempty"`
	ExpiresAt    time.Time `json:"expires_at"`
}

// askSecondStep starts a pending sign-in instead of a session.
func (h *Handler) askSecondStep(c *fiber.Ctx, u *database.User) error {
	factor, err := h.db.SecondFactor(u.ID)
	if err != nil {
		return refuse(c, err)
	}
	lifetime := database.PendingSignInLifetime
	if !u.SecondFactor {
		// They may have to install an app first
		lifetime = database.TOTPSetupLifetime
	}
	step := secondStep{SecondFactor: u.SecondFactor, Codes: factor.Codes, ExpiresAt: time.Now().UTC().Add(lifetime)}
	// Without a hostname no passkey works, and this is empty
	host, _ := passkeyHost(c)
	for _, p := range factor.Passkeys {
		if p.Hostname == host {
			step.Passkeys = true
		} else if !slices.Contains(step.PasskeyHosts, p.Hostname) {
			step.PasskeyHosts = append(step.PasskeyHosts, p.Hostname)
		}
	}
	if step.Passkeys {
		step.PasskeyHosts = nil
	}
	token, err := h.db.CreatePendingSignIn(u.ID, lifetime)
	if err != nil {
		return refuse(c, err)
	}
	setPendingCookie(c, token, step.ExpiresAt)
	return c.Status(202).JSON(step)
}

// signInExpired answers when there's no pending sign-in to finish.
func signInExpired(c *fiber.Ctx) error {
	clearPendingCookie(c)
	return c.Status(410).JSON(fiber.Map{"error": "That took too long; enter your password again"})
}

// pendingUser is who gave the right password in this browser, and the
// token to finish with. It answers the request itself when that's nobody.
func (h *Handler) pendingUser(c *fiber.Ctx) (*database.User, string, error) {
	token := c.Cookies(pendingCookie)
	if token == "" {
		return nil, "", signInExpired(c)
	}
	u, err := h.db.PendingSignIn(token)
	if err != nil {
		return nil, "", refuse(c, err)
	}
	if u == nil {
		return nil, "", signInExpired(c)
	}
	// They gave the password, so it shows in their own activity
	c.Locals("principal", &middleware.Principal{User: u})
	return u, token, nil
}

// refuse answers a request that failed: 400 or 409 when what was sent, or
// what there is, is why.
func refuse(c *fiber.Ctx, err error) error {
	var refused *codeRefused
	switch {
	case errors.As(err, &refused) && refused.blocked:
		return c.Status(429).JSON(fiber.Map{"error": refused.message})
	case errors.As(err, &refused):
		return c.Status(400).JSON(fiber.Map{"error": refused.message})
	case errors.Is(err, database.ErrNoTOTPSetup):
		return c.Status(400).JSON(fiber.Map{"error": setupExpired})
	case errors.Is(err, database.ErrNoSecondFactor):
		return c.Status(400).JSON(fiber.Map{"error": "Set up a second factor first"})
	case errors.Is(err, database.ErrPasskeyName):
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	case errors.Is(err, database.ErrSignInEnded):
		return signInExpired(c)
	case errors.Is(err, database.ErrFactorRequired), errors.Is(err, database.ErrPasskeyExists),
		errors.Is(err, database.ErrPasskeyLimit), errors.Is(err, database.ErrPasskeyChanged):
		return c.Status(409).JSON(fiber.Map{"error": err.Error()})
	}
	logger.Error(err, "Failed to check or change a second factor")
	return c.Status(500).JSON(fiber.Map{"error": err.Error()})
}

// codeRefused is why a code didn't count.
type codeRefused struct {
	message string
	// Too many tries, so it wasn't looked at
	blocked bool
}

func (e *codeRefused) Error() string { return e.message }

// useCode checks a code from someone's authenticator app, or one of their
// recovery codes, and uses it up. The error is a *codeRefused when the
// code is what's wrong.
func (h *Handler) useCode(c *fiber.Ctx, u *database.User, code string) (recovery bool, err error) {
	code, recovery = database.NormalizeCode(code)
	// Recovery codes can't be guessed, so they don't count towards the few
	// tries an account gets: they're the way in when someone who has the
	// password uses those up
	take := logins.takeCode
	if recovery {
		take = logins.take
	}
	undo, ok := take(middleware.ClientIP(c), strings.ToLower(u.Username))
	if !ok {
		return recovery, &codeRefused{"Too many wrong codes; try again in 15 minutes", true}
	}
	if recovery {
		ok, err := h.db.UseRecoveryCode(u.ID, code)
		if err != nil {
			return true, err
		}
		if !ok {
			return true, &codeRefused{message: "That recovery code is wrong or was already used"}
		}
		undo()
		return true, nil
	}
	encrypted, err := h.db.TOTPSecret(u.ID)
	if err != nil {
		return false, err
	}
	if encrypted == nil {
		return false, &codeRefused{message: "You have no authenticator app set up here; use a passkey or a recovery code"}
	}
	secret, err := h.box.Decrypt(encrypted)
	if err != nil {
		return false, fmt.Errorf("reading the authenticator's secret, so only a recovery code works: %w", err)
	}
	step, ok, err := totp.Match(secret, code, time.Now())
	if err != nil {
		return false, err
	}
	if !ok {
		return false, &codeRefused{message: "Wrong code. If it keeps happening, check that your phone sets its clock by itself"}
	}
	if ok, err = h.db.UseTOTPStep(u.ID, encrypted, step); err != nil {
		return false, err
	}
	if !ok {
		return false, &codeRefused{message: "That code was already used; wait for the next one"}
	}
	undo()
	return false, nil
}

type codeRequest struct {
	// From the authenticator app, or a recovery code
	Code string `json:"code"`
}

// FinishLogin godoc
// @Summary Finish signing in with a code
// @Description The second step, after /auth/login or an invite answered 202: a code from the person's authenticator app, or one of their recovery codes. Each works once.
// @Tags auth
// @Accept json
// @Produce json
// @Param body body codeRequest true "Code"
// @Success 200 {object} database.User
// @Failure 401 {object} interface{}
// @Failure 410 {object} interface{} "The sign-in expired: start with the password again"
// @Failure 429 {object} interface{}
// @Router /auth/code [post]
func (h *Handler) FinishLogin(c *fiber.Ctx) error {
	var body codeRequest
	if err := c.BodyParser(&body); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid request body"})
	}
	u, token, err := h.pendingUser(c)
	if u == nil {
		return err
	}
	middleware.Audit(c, "auth.login", "user:"+u.Username)
	middleware.AuditDetail(c, "second_step", true)
	recovery, err := h.useCode(c, u, body.Code)
	if recovery {
		middleware.AuditDetail(c, "recovery_code", true)
	}
	var refused *codeRefused
	if errors.As(err, &refused) {
		if refused.blocked {
			middleware.AuditAction(c, "auth.login_blocked")
			return c.Status(429).JSON(fiber.Map{"error": refused.message})
		}
		middleware.AuditAction(c, "auth.login_failed")
		return c.Status(401).JSON(fiber.Map{"error": refused.message})
	}
	if err != nil {
		logger.Error(err, "Failed to check a sign-in code")
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	session, err := h.db.FinishSignIn(token, u.ID, c.Get(fiber.HeaderUserAgent))
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if session == "" {
		return signInExpired(c)
	}
	logger.Info(fmt.Sprintf("%s signed in from %s", u.Username, middleware.ClientIP(c)))
	clearPendingCookie(c)
	setSessionCookie(c, session)
	return c.JSON(u)
}

// CancelLogin godoc
// @Summary Cancel a sign-in that waits for a code
// @Tags auth
// @Success 204
// @Router /auth/code [delete]
func (h *Handler) CancelLogin(c *fiber.Ctx) error {
	if token := c.Cookies(pendingCookie); token != "" {
		if err := h.db.CancelSignIn(token); err != nil {
			return c.Status(500).JSON(fiber.Map{"error": err.Error()})
		}
	}
	clearPendingCookie(c)
	return c.SendStatus(204)
}

type confirmRequest struct {
	Password string `json:"password"`
	// Needed when there's a second factor: from the authenticator app, or a
	// recovery code
	Code string `json:"code"`
	// Instead of both: what a passkey answered to /me/passkeys/options
	Passkey json.RawMessage `json:"passkey" swaggertype:"object"`
}

type confirmation struct {
	// Until when sensitive actions don't ask again
	ConfirmedUntil time.Time `json:"confirmed_until"`
}

// ConfirmMe godoc
// @Summary Confirm that it's you
// @Description Sensitive actions answer 403 with "confirm": true in a browser session whose person didn't sign in or confirm in the last 5 minutes. After this they work again: repeat the request. Takes the password, with a code when there's a second factor, or a passkey. API keys aren't asked.
// @Tags auth
// @Accept json
// @Produce json
// @Param body body confirmRequest true "Password and code, or a passkey"
// @Success 200 {object} confirmation
// @Failure 400 {object} interface{}
// @Failure 429 {object} interface{}
// @Router /me/confirm [post]
func (h *Handler) ConfirmMe(c *fiber.Ctx) error {
	p, ok, err := browserSession(c)
	if !ok {
		return err
	}
	var body confirmRequest
	if err := c.BodyParser(&body); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid request body"})
	}
	if err := h.confirmPerson(c, p.User, body); err != nil {
		var refused *codeRefused
		if errors.As(err, &refused) {
			// Counts for the alert about failed sign-ins: it may be someone
			// guessing at a browser that isn't theirs
			middleware.AuditAction(c, "auth.confirm_failed")
		}
		return refuse(c, err)
	}
	until := time.Now().UTC().Add(database.ConfirmationLifetime)
	if err := h.db.ConfirmSession(p.SessionID); err != nil {
		return refuse(c, err)
	}
	return c.JSON(confirmation{until})
}

// confirmPerson checks that whoever is at a session's browser is its person:
// their password, and a code when they have a second factor; or one of their
// passkeys. The error is a *codeRefused when what they gave is wrong.
func (h *Handler) confirmPerson(c *fiber.Ctx, u *database.User, body confirmRequest) error {
	if len(body.Passkey) > 0 && string(body.Passkey) != "null" {
		used, err := h.checkPasskey(c, toConfirm, body.Passkey, u.ID)
		if err != nil {
			return err
		}
		if err := h.db.UsePasskey(used.passkey, used.after, used.challenge); err != nil {
			return err
		}
		middleware.AuditDetail(c, "passkey", used.passkey.Name)
		clearCeremonyCookie(c)
		return nil
	}
	undo, ok := logins.take(middleware.ClientIP(c), strings.ToLower(u.Username))
	if !ok {
		return &codeRefused{"Too many attempts; try again in 15 minutes", true}
	}
	u, err := h.db.CheckPassword(u.Username, body.Password)
	if err != nil {
		return err
	}
	if u == nil {
		// 400 like the rest, not 401: the session is fine
		return &codeRefused{message: "Wrong password"}
	}
	undo()
	if u.SecondFactor {
		recovery, err := h.useCode(c, u, body.Code)
		if recovery {
			middleware.AuditDetail(c, "recovery_code", true)
		}
		return err
	}
	return nil
}

// BrowserOnly is browserSession for a route that asks to confirm: a key is
// told that it can't, rather than to wait for an approval that won't help.
func BrowserOnly(c *fiber.Ctx) error {
	if _, ok, err := browserSession(c); !ok {
		return err
	}
	return c.Next()
}

// browserSession refuses API keys: one that leaked must not be able to
// change how its owner signs in.
func browserSession(c *fiber.Ctx) (*middleware.Principal, bool, error) {
	p := middleware.GetPrincipal(c)
	if p.User == nil || p.Key != nil {
		return nil, false, c.Status(400).JSON(fiber.Map{"error": "Sign in to the web UI with your password to change this; an API key can't"})
	}
	return p, true, nil
}

type totpSetup struct {
	// To type into an app that can't scan
	Secret string `json:"secret"`
	// What the QR code holds
	URI       string    `json:"uri"`
	ExpiresAt time.Time `json:"expires_at"`
}

type recoveryCodes struct {
	// Shown once: only their hashes are kept
	RecoveryCodes []string `json:"recovery_codes"`
}

// StartTOTP godoc
// @Summary Set up authenticator codes
// @Description Returns a new secret for an authenticator app. It counts once /me/totp/confirm gets a code from it; until then nothing changes. Needs a browser session, and asks to confirm (/me/confirm).
// @Tags auth
// @Accept json
// @Produce json
// @Success 200 {object} totpSetup
// @Failure 400 {object} interface{}
// @Failure 403 {object} interface{} "Confirm first"
// @Router /me/totp [post]
func (h *Handler) StartTOTP(c *fiber.Ctx) error {
	p, ok, err := browserSession(c)
	if !ok {
		return err
	}
	return h.startTOTP(c, p.User)
}

func (h *Handler) startTOTP(c *fiber.Ctx, u *database.User) error {
	secret, err := totp.NewSecret()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	encrypted, err := h.box.Encrypt(secret)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	expires, err := h.db.StartTOTP(u.ID, encrypted)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	// Someone with several installs sees which one a code is for
	account := u.Username + "@" + c.Hostname()
	return c.JSON(totpSetup{Secret: secret, URI: totp.URI("Docktrine", account, secret), ExpiresAt: expires})
}

// ConfirmTOTP godoc
// @Summary Turn on authenticator codes
// @Description Takes a code from the app that was just set up, and returns new recovery codes, shown once. Signs out the person's other sessions.
// @Tags auth
// @Accept json
// @Produce json
// @Param body body codeRequest true "Code"
// @Success 200 {object} recoveryCodes
// @Failure 400 {object} interface{}
// @Failure 429 {object} interface{}
// @Router /me/totp/confirm [post]
func (h *Handler) ConfirmTOTP(c *fiber.Ctx) error {
	p, ok, err := browserSession(c)
	if !ok {
		return err
	}
	encrypted, step, err := h.checkNewTOTP(c, p.User)
	if err != nil {
		return refuse(c, err)
	}
	codes, err := h.db.EnableTOTP(p.User.ID, encrypted, step, p.SessionID)
	if err != nil {
		return refuse(c, err)
	}
	logger.Info(p.User.Username + " turned on authenticator codes")
	return c.JSON(recoveryCodes{codes})
}

// checkNewTOTP checks a code from the app someone is setting up, and
// returns its encrypted secret and the code's step.
func (h *Handler) checkNewTOTP(c *fiber.Ctx, u *database.User) (encrypted []byte, step int64, err error) {
	var body codeRequest
	if err := c.BodyParser(&body); err != nil {
		return nil, 0, &codeRefused{message: "invalid request body"}
	}
	if encrypted, err = h.db.PendingTOTP(u.ID); err != nil {
		return nil, 0, err
	}
	if encrypted == nil {
		return nil, 0, database.ErrNoTOTPSetup
	}
	// Someone else in this session could guess, and get the recovery codes
	undo, ok := logins.takeCode(middleware.ClientIP(c), strings.ToLower(u.Username))
	if !ok {
		return nil, 0, &codeRefused{"Too many wrong codes; try again in 15 minutes", true}
	}
	secret, err := h.box.Decrypt(encrypted)
	if err != nil {
		return nil, 0, err
	}
	code, _ := database.NormalizeCode(body.Code)
	step, ok, err = totp.Match(secret, code, time.Now())
	if err != nil {
		return nil, 0, err
	}
	if !ok {
		return nil, 0, &codeRefused{message: "Wrong code. Enter the one the app shows for this account now; if it keeps happening, check that your phone sets its clock by itself"}
	}
	undo()
	return encrypted, step, nil
}

// DisableTOTP godoc
// @Summary Turn off authenticator codes
// @Description Without a passkey, the password is enough again: refused while a second factor is required. Needs a browser session, and asks to confirm (/me/confirm); signs out the person's other sessions, and sends an alert.
// @Tags auth
// @Accept json
// @Success 204
// @Failure 400 {object} interface{}
// @Failure 409 {object} interface{}
// @Failure 403 {object} interface{} "Confirm first"
// @Router /me/totp/off [post]
func (h *Handler) DisableTOTP(c *fiber.Ctx) error {
	p, ok, err := browserSession(c)
	if !ok {
		return err
	}
	if _, err := h.db.RemoveTOTP(p.User.ID, p.SessionID, p.User.Username); err != nil {
		return refuse(c, err)
	}
	logger.Info(p.User.Username + " turned off authenticator codes")
	return c.SendStatus(204)
}

// RenewRecoveryCodes godoc
// @Summary Make new recovery codes
// @Description Ten new ones, shown once; the old ones stop working. Needs a browser session, and asks to confirm (/me/confirm). Signs out the person's other sessions.
// @Tags auth
// @Accept json
// @Produce json
// @Success 200 {object} recoveryCodes
// @Failure 400 {object} interface{}
// @Failure 403 {object} interface{} "Confirm first"
// @Router /me/recovery-codes [post]
func (h *Handler) RenewRecoveryCodes(c *fiber.Ctx) error {
	p, ok, err := browserSession(c)
	if !ok {
		return err
	}
	codes, err := h.db.RenewRecoveryCodes(p.User.ID, p.SessionID)
	if err != nil {
		return refuse(c, err)
	}
	return c.JSON(recoveryCodes{codes})
}
