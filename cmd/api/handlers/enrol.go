package handlers

import (
	"fmt"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/gofiber/fiber/v2"
)

// Setting up a second factor to finish signing in, where everyone needs
// one. Whoever is here has only given a password, so it's refused to
// people who already have a factor.

type signInSettings struct {
	SecondFactorRequired *bool `json:"second_factor_required"`
}

// GetSignInSettings godoc
// @Summary Whether everyone needs a second factor
// @Tags users
// @Produce json
// @Success 200 {object} signInSettings
// @Failure 403 {object} interface{}
// @Router /users/settings [get]
func (h *Handler) GetSignInSettings(c *fiber.Ctx) error {
	required, err := h.db.SecondFactorRequired()
	if err != nil {
		return refuse(c, err)
	}
	return c.JSON(signInSettings{&required})
}

// UpdateSignInSettings godoc
// @Summary Change whether everyone needs a second factor
// @Description Who has none sets one up at their next sign-in; sessions they have go on, and API keys aren't affected. Not requiring it any more sends an alert. Needs a browser session: an API key can't change how people sign in.
// @Tags users
// @Accept json
// @Produce json
// @Param body body signInSettings true "The setting"
// @Success 200 {object} signInSettings
// @Failure 400 {object} interface{}
// @Failure 403 {object} interface{}
// @Router /users/settings [patch]
func (h *Handler) UpdateSignInSettings(c *fiber.Ctx) error {
	p, ok, err := browserSession(c)
	if !ok {
		return err
	}
	var body signInSettings
	if err := c.BodyParser(&body); err != nil || body.SecondFactorRequired == nil {
		return c.Status(400).JSON(fiber.Map{"error": "give what to change: {\"second_factor_required\": true}"})
	}
	if err := h.db.SetSecondFactorRequired(*body.SecondFactorRequired, p.User.Username); err != nil {
		return refuse(c, err)
	}
	middleware.AuditDetail(c, "second_factor_required", *body.SecondFactorRequired)
	return c.JSON(body)
}

// enrolling is pendingUser for someone who has no second factor yet.
func (h *Handler) enrolling(c *fiber.Ctx) (*database.User, string, error) {
	u, token, err := h.pendingUser(c)
	if u == nil {
		return nil, "", err
	}
	if u.SecondFactor {
		return nil, "", c.Status(409).JSON(fiber.Map{"error": "You have a second factor: use it to sign in"})
	}
	return u, token, nil
}

// EnrolStartTOTP godoc
// @Summary Set up authenticator codes to sign in
// @Description After /auth/login or an invite answered 202 with second_factor false. As /me/totp.
// @Tags auth
// @Produce json
// @Success 200 {object} totpSetup
// @Failure 409 {object} interface{} "They have a second factor"
// @Failure 410 {object} interface{} "The sign-in expired: start with the password again"
// @Router /auth/enrol/totp [post]
func (h *Handler) EnrolStartTOTP(c *fiber.Ctx) error {
	u, _, err := h.enrolling(c)
	if u == nil {
		return err
	}
	return h.startTOTP(c, u)
}

// EnrolConfirmTOTP godoc
// @Summary Turn on authenticator codes and sign in
// @Description Takes a code from the new app, starts the browser session, and returns recovery codes, shown once.
// @Tags auth
// @Accept json
// @Produce json
// @Param body body codeRequest true "Code"
// @Success 200 {object} recoveryCodes
// @Failure 400 {object} interface{}
// @Failure 409 {object} interface{}
// @Failure 410 {object} interface{}
// @Failure 429 {object} interface{}
// @Router /auth/enrol/totp/confirm [post]
func (h *Handler) EnrolConfirmTOTP(c *fiber.Ctx) error {
	u, token, err := h.enrolling(c)
	if u == nil {
		return err
	}
	middleware.Audit(c, "auth.enrol", "user:"+u.Username)
	middleware.AuditDetail(c, "enrolled", "authenticator codes")
	encrypted, step, err := h.checkNewTOTP(c, u)
	if err != nil {
		return refuse(c, err)
	}
	session, codes, err := h.db.EnrolTOTP(token, u.ID, encrypted, step, c.Get(fiber.HeaderUserAgent))
	return enrolled(c, u, session, codes, err)
}

// EnrolStartPasskey godoc
// @Summary Add a passkey to sign in
// @Description After /auth/login or an invite answered 202 with second_factor false. As /me/passkeys.
// @Tags auth
// @Produce json
// @Success 200 {object} interface{}
// @Failure 400 {object} interface{} "Not opened at a hostname"
// @Failure 409 {object} interface{}
// @Failure 410 {object} interface{}
// @Router /auth/enrol/passkey [post]
func (h *Handler) EnrolStartPasskey(c *fiber.Ctx) error {
	u, _, err := h.enrolling(c)
	if u == nil {
		return err
	}
	return h.startPasskey(c, toEnrol, u)
}

// EnrolConfirmPasskey godoc
// @Summary Finish adding a passkey and sign in
// @Description Starts the browser session, and returns recovery codes, shown once.
// @Tags auth
// @Accept json
// @Produce json
// @Param body body newPasskeyRequest true "Its name, and the browser's answer"
// @Success 200 {object} recoveryCodes
// @Failure 400 {object} interface{}
// @Failure 409 {object} interface{}
// @Failure 410 {object} interface{}
// @Router /auth/enrol/passkey/confirm [post]
func (h *Handler) EnrolConfirmPasskey(c *fiber.Ctx) error {
	u, token, err := h.enrolling(c)
	if u == nil {
		return err
	}
	middleware.Audit(c, "auth.enrol", "user:"+u.Username)
	middleware.AuditDetail(c, "enrolled", "passkey")
	passkey, challenge, err := h.newPasskey(c, toEnrol, u)
	if err != nil {
		return refuse(c, err)
	}
	session, codes, err := h.db.EnrolPasskey(token, passkey, challenge, c.Get(fiber.HeaderUserAgent))
	return enrolled(c, u, session, codes, err)
}

func enrolled(c *fiber.Ctx, u *database.User, session string, codes []string, err error) error {
	if err != nil {
		return refuse(c, err)
	}
	middleware.AuditAction(c, "auth.login")
	logger.Info(fmt.Sprintf("%s set up a second factor and signed in from %s", u.Username, middleware.ClientIP(c)))
	clearCeremonyCookie(c)
	clearPendingCookie(c)
	setSessionCookie(c, session)
	return c.JSON(recoveryCodes{codes})
}
