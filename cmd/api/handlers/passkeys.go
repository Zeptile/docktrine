package handlers

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/gofiber/fiber/v2"
)

// ceremonyCookie holds the challenge a passkey has to sign, encrypted. The
// server keeps nothing until an answer is right, so asking for challenges
// fills nothing up; an answered one is remembered, so it works once.
const (
	ceremonyCookie     = "docktrine_passkey"
	ceremonyCookiePath = "/api"
	ceremonyLifetime   = 5 * time.Minute
)

// What a challenge is for; an answer to one doesn't count for another.
const (
	toSignIn  = "sign-in"
	toConfirm = "confirm"
	toAdd     = "add"
	toEnrol   = "enrol"
)

type ceremony struct {
	Purpose   string    `json:"purpose"`
	Challenge string    `json:"challenge"`
	Hostname  string    `json:"hostname"`
	Expires   time.Time `json:"expires"`
	// Whose passkey it must be; 0 when signing in without a username
	UserID int64 `json:"user_id"`
}

func (cer *ceremony) challenge() database.Challenge {
	return database.Challenge{Value: cer.Challenge, Expires: cer.Expires}
}

func setCeremonyCookie(c *fiber.Ctx, value string, expires time.Time) {
	c.Cookie(&fiber.Cookie{
		Name:     ceremonyCookie,
		Value:    value,
		Path:     ceremonyCookiePath,
		Expires:  expires,
		HTTPOnly: true,
		Secure:   c.Protocol() == "https",
		SameSite: fiber.CookieSameSiteStrictMode,
	})
}

func clearCeremonyCookie(c *fiber.Ctx) { setCeremonyCookie(c, "", time.Unix(1, 0)) }

// passkeyHost is the hostname this request was made to, which passkeys are
// bound to. An address can't have any.
func passkeyHost(c *fiber.Ctx) (string, error) {
	host := c.Hostname()
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if host == "" || net.ParseIP(strings.Trim(host, "[]")) != nil || protocol.ValidateRPID(host) != nil {
		return "", &codeRefused{message: "Passkeys need HTTPS and a hostname, and this is an address. Use authenticator codes here"}
	}
	return host, nil
}

// relyingParty is Docktrine at a hostname. Passkeys must check who holds
// them (user verification): that's what makes them two factors in one.
func relyingParty(host string, origins ...string) (*webauthn.WebAuthn, error) {
	if len(origins) == 0 {
		origins = []string{"https://" + host}
	}
	return webauthn.New(&webauthn.Config{
		RPID:                  host,
		RPDisplayName:         "Docktrine",
		RPOrigins:             origins,
		AttestationPreference: protocol.PreferNoAttestation,
		AuthenticatorSelection: protocol.AuthenticatorSelection{
			ResidentKey:        protocol.ResidentKeyRequirementRequired,
			RequireResidentKey: protocol.ResidentKeyRequired(),
			UserVerification:   protocol.VerificationRequired,
		},
		// Password managers add some that nobody asked for; none are used
		ExtensionsUnsolicitedOutputPolicy: protocol.UnsolicitedOutputPolicyIgnore,
	})
}

// checkOrigin says whether a browser's page was Docktrine's at host. The
// port may differ, since proxies don't all pass it on; a subdomain, which
// browsers let use its parent's passkeys, may not.
func checkOrigin(origin, host string) bool {
	u, err := url.Parse(origin)
	if err != nil || strings.ToLower(u.Hostname()) != host {
		return false
	}
	// Browsers treat this machine as secure without HTTPS
	return u.Scheme == "https" || u.Scheme == "http" && (host == "localhost" || strings.HasSuffix(host, ".localhost"))
}

// passkeyUser is a person as the library wants them.
type passkeyUser struct {
	*database.User
	credentials []webauthn.Credential
}

func (u passkeyUser) WebAuthnID() []byte                         { return []byte(strconv.FormatInt(u.ID, 10)) }
func (u passkeyUser) WebAuthnName() string                       { return u.Username }
func (u passkeyUser) WebAuthnDisplayName() string                { return u.Name() }
func (u passkeyUser) WebAuthnCredentials() []webauthn.Credential { return u.credentials }

// passkeysAt are those of someone's passkeys that work at a hostname.
func (h *Handler) passkeysAt(userID int64, host string) ([]protocol.CredentialDescriptor, error) {
	list, err := h.db.Passkeys(userID)
	if err != nil {
		return nil, err
	}
	at := []protocol.CredentialDescriptor{}
	for _, p := range list {
		if p.Hostname != host {
			continue
		}
		var cred webauthn.Credential
		if err := json.Unmarshal(p.Credential, &cred); err != nil {
			return nil, fmt.Errorf("reading passkey %d: %w", p.ID, err)
		}
		at = append(at, cred.Descriptor())
	}
	return at, nil
}

func (h *Handler) startCeremony(c *fiber.Ctx, cer ceremony) error {
	cer.Expires = time.Now().UTC().Add(ceremonyLifetime)
	plain, err := json.Marshal(cer)
	if err != nil {
		return err
	}
	sealed, err := h.box.Encrypt(string(plain))
	if err != nil {
		return err
	}
	setCeremonyCookie(c, base64.RawURLEncoding.EncodeToString(sealed), cer.Expires)
	return nil
}

// openCeremony reads the challenge this browser was given for a purpose;
// nil when there is none, or it's for something or someone else.
func (h *Handler) openCeremony(c *fiber.Ctx, purpose string, userID int64) *ceremony {
	sealed, err := base64.RawURLEncoding.DecodeString(c.Cookies(ceremonyCookie))
	if err != nil {
		return nil
	}
	plain, err := h.box.Decrypt(sealed)
	if err != nil {
		return nil
	}
	var cer ceremony
	if json.Unmarshal([]byte(plain), &cer) != nil || cer.Purpose != purpose || cer.Challenge == "" || !time.Now().Before(cer.Expires) {
		return nil
	}
	if userID != 0 && cer.UserID != userID {
		return nil
	}
	return &cer
}

// askPasskey answers with the options for navigator.credentials.get: any
// passkey for this hostname, or one of u's.
func (h *Handler) askPasskey(c *fiber.Ctx, purpose string, u *database.User) error {
	host, err := passkeyHost(c)
	if err != nil {
		return refuse(c, err)
	}
	rp, err := relyingParty(host)
	if err != nil {
		return refuse(c, err)
	}
	cer := ceremony{Purpose: purpose, Hostname: host}
	options := []webauthn.LoginOption{}
	if u != nil {
		cer.UserID = u.ID
		at, err := h.passkeysAt(u.ID, host)
		if err != nil {
			return refuse(c, err)
		}
		if len(at) == 0 {
			return refuse(c, &codeRefused{message: "You have no passkey for " + host})
		}
		options = append(options, webauthn.WithAllowedCredentials(at))
	}
	assertion, session, err := rp.BeginDiscoverableLogin(options...)
	if err != nil {
		return refuse(c, err)
	}
	cer.Challenge = session.Challenge
	if err := h.startCeremony(c, cer); err != nil {
		return refuse(c, err)
	}
	return c.JSON(assertion)
}

// passkeyAnswer is a passkey that signed the challenge it was given.
type passkeyAnswer struct {
	passkey   *database.Passkey
	user      *database.User
	after     []byte
	challenge database.Challenge
}

const (
	passkeyTooLate = "That took too long, or was already used; try again"
	passkeyWrong   = "This passkey's answer wasn't accepted"
)

// checkPasskey checks a browser's answer to askPasskey. It counts once the
// database took it: SignInWithPasskey or UsePasskey. The error is a
// *codeRefused when the answer is what's wrong; the passkey is still
// returned if it's known whose it is.
func (h *Handler) checkPasskey(c *fiber.Ctx, purpose string, answer json.RawMessage, userID int64) (*passkeyAnswer, error) {
	cer := h.openCeremony(c, purpose, userID)
	if cer == nil {
		return nil, &codeRefused{message: passkeyTooLate}
	}
	// Signatures can't be guessed, so tries only count for the address:
	// nobody can lock a passkey's owner out
	ip := middleware.ClientIP(c)
	undo, ok := logins.count(ip, "passkey:"+limitedAddress(ip), accountAttempts)
	if !ok {
		return nil, &codeRefused{"Too many attempts; try again in 15 minutes", true}
	}
	parsed, err := protocol.ParseCredentialRequestResponseBytes(answer)
	if err != nil {
		return nil, passkeyRefused(err)
	}
	p, err := h.db.PasskeyByCredential(parsed.RawID)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, &codeRefused{message: "This passkey isn't known here: it was removed from Docktrine. You can delete it from the device or password manager that holds it"}
	}
	u, err := h.db.GetUser(p.UserID)
	if err != nil {
		return nil, err
	}
	if u == nil {
		return nil, &codeRefused{message: passkeyWrong}
	}
	used := &passkeyAnswer{passkey: p, user: u, challenge: cer.challenge()}
	origin := parsed.Response.CollectedClientData.Origin
	if cer.UserID != 0 && cer.UserID != p.UserID || p.Hostname != cer.Hostname || !checkOrigin(origin, p.Hostname) {
		return used, &codeRefused{message: passkeyWrong}
	}
	var before webauthn.Credential
	if err := json.Unmarshal(p.Credential, &before); err != nil {
		return used, fmt.Errorf("reading passkey %d: %w", p.ID, err)
	}
	rp, err := relyingParty(p.Hostname, origin)
	if err != nil {
		return used, err
	}
	owner := passkeyUser{u, []webauthn.Credential{before}}
	after, err := rp.ValidateLogin(owner, webauthn.SessionData{
		Challenge: cer.Challenge, RelyingPartyID: p.Hostname, UserID: owner.WebAuthnID(),
		Expires: cer.Expires, UserVerification: protocol.VerificationRequired,
	}, parsed)
	if err != nil {
		return used, passkeyRefused(err)
	}
	if after.Authenticator.CloneWarning {
		return used, &codeRefused{message: "This passkey's counter went backwards, as a copy's would. Sign in another way, then remove it and add it again"}
	}
	if used.after, err = json.Marshal(after); err != nil {
		return used, err
	}
	undo()
	return used, nil
}

// passkeyRefused logs what the library found wrong, which only helps
// whoever runs the server.
func passkeyRefused(err error) error {
	detail := err.Error()
	var e *protocol.Error
	if errors.As(err, &e) {
		detail += ": " + e.DevInfo
	}
	logger.Warn("A passkey's answer was refused: " + detail)
	return &codeRefused{message: passkeyWrong}
}

// startPasskey answers with the options for navigator.credentials.create.
func (h *Handler) startPasskey(c *fiber.Ctx, purpose string, u *database.User) error {
	host, err := passkeyHost(c)
	if err != nil {
		return refuse(c, err)
	}
	rp, err := relyingParty(host)
	if err != nil {
		return refuse(c, err)
	}
	// One device holds one passkey per person
	have, err := h.passkeysAt(u.ID, host)
	if err != nil {
		return refuse(c, err)
	}
	creation, session, err := rp.BeginRegistration(passkeyUser{User: u},
		webauthn.WithExclusions(have), webauthn.WithCredentialParameters(webauthn.CredentialParametersDefault()))
	if err != nil {
		return refuse(c, err)
	}
	if err := h.startCeremony(c, ceremony{Purpose: purpose, Hostname: host, UserID: u.ID, Challenge: session.Challenge}); err != nil {
		return refuse(c, err)
	}
	return c.JSON(creation)
}

type newPasskeyRequest struct {
	// What to call it, like "Laptop"
	Name string `json:"name"`
	// What navigator.credentials.create returned, as JSON
	Credential json.RawMessage `json:"credential" swaggertype:"object"`
}

// newPasskey checks a browser's answer to startPasskey.
func (h *Handler) newPasskey(c *fiber.Ctx, purpose string, u *database.User) (*database.Passkey, database.Challenge, error) {
	none := database.Challenge{}
	var body newPasskeyRequest
	if err := c.BodyParser(&body); err != nil {
		return nil, none, &codeRefused{message: "invalid request body"}
	}
	cer := h.openCeremony(c, purpose, u.ID)
	if cer == nil {
		return nil, none, &codeRefused{message: passkeyTooLate}
	}
	parsed, err := protocol.ParseCredentialCreationResponseBytes(body.Credential)
	if err != nil {
		return nil, none, passkeyRefused(err)
	}
	origin := parsed.Response.CollectedClientData.Origin
	if !checkOrigin(origin, cer.Hostname) {
		return nil, none, &codeRefused{message: passkeyWrong}
	}
	rp, err := relyingParty(cer.Hostname, origin)
	if err != nil {
		return nil, none, err
	}
	owner := passkeyUser{User: u}
	credential, err := rp.CreateCredential(owner, webauthn.SessionData{
		Challenge: cer.Challenge, RelyingPartyID: cer.Hostname, UserID: owner.WebAuthnID(),
		Expires: cer.Expires, UserVerification: protocol.VerificationRequired,
		CredParams: webauthn.CredentialParametersDefault(),
	}, parsed)
	if err != nil {
		return nil, none, passkeyRefused(err)
	}
	record, err := json.Marshal(credential)
	if err != nil {
		return nil, none, err
	}
	return &database.Passkey{UserID: u.ID, Name: body.Name, Hostname: cer.Hostname, CredentialID: credential.ID, Credential: record}, cer.challenge(), nil
}

type passkeyOptionsRequest struct {
	// After the password: only passkeys of who is signing in
	Pending bool `json:"pending"`
}

// PasskeyOptions godoc
// @Summary Start signing in with a passkey
// @Description Returns the options for navigator.credentials.get, and a cookie with the challenge. No username or password is needed. With pending it's the second step after a password, and only takes that person's passkeys.
// @Tags auth
// @Accept json
// @Produce json
// @Param body body passkeyOptionsRequest false "Options"
// @Success 200 {object} interface{}
// @Failure 400 {object} interface{} "Not opened at a hostname"
// @Failure 410 {object} interface{} "The sign-in expired: start with the password again"
// @Router /auth/passkey/options [post]
func (h *Handler) PasskeyOptions(c *fiber.Ctx) error {
	var body passkeyOptionsRequest
	if len(c.Body()) > 0 {
		if err := c.BodyParser(&body); err != nil {
			return c.Status(400).JSON(fiber.Map{"error": "invalid request body"})
		}
	}
	if !body.Pending {
		return h.askPasskey(c, toSignIn, nil)
	}
	u, _, err := h.pendingUser(c)
	if u == nil {
		return err
	}
	return h.askPasskey(c, toSignIn, u)
}

type passkeyLoginRequest struct {
	// What navigator.credentials.get returned, as JSON
	Credential json.RawMessage `json:"credential" swaggertype:"object"`
}

// PasskeyLogin godoc
// @Summary Sign in with a passkey
// @Description Starts a browser session. The passkey checked its owner's fingerprint, face or PIN, so it's both factors: no password or code is asked for.
// @Tags auth
// @Accept json
// @Produce json
// @Param body body passkeyLoginRequest true "The browser's answer to /auth/passkey/options"
// @Success 200 {object} database.User
// @Failure 401 {object} interface{}
// @Failure 403 {object} interface{}
// @Failure 429 {object} interface{}
// @Router /auth/passkey [post]
func (h *Handler) PasskeyLogin(c *fiber.Ctx) error {
	var body passkeyLoginRequest
	if err := c.BodyParser(&body); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid request body"})
	}
	middleware.Audit(c, "auth.login", "")
	used, err := h.checkPasskey(c, toSignIn, body.Credential, 0)
	if used != nil {
		middleware.AuditActor(c, used.user.Username)
		middleware.AuditTarget(c, "user:"+used.user.Username)
		middleware.AuditDetail(c, "passkey", used.passkey.Name)
	}
	var session string
	if err == nil {
		switch u := used.user; {
		case u.SuspendedAt != nil:
			middleware.AuditAction(c, "auth.suspended_refused")
			return c.Status(403).JSON(fiber.Map{"error": "Your account is suspended. Ask an admin to reinstate it."})
		case u.Invited:
			// Their password was reset: only the link gets them in
			middleware.AuditAction(c, "auth.login_failed")
			return c.Status(403).JSON(fiber.Map{"error": "Your password was reset. Open the link an admin gave you to choose a new one first."})
		}
		session, err = h.db.SignInWithPasskey(used.passkey, used.after, used.challenge, c.Cookies(pendingCookie), c.Get(fiber.HeaderUserAgent))
		if errors.Is(err, database.ErrPasskeyChanged) {
			err = &codeRefused{message: passkeyTooLate}
		}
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
		return refuse(c, err)
	}
	c.Locals("principal", &middleware.Principal{User: used.user})
	logger.Info(fmt.Sprintf("%s signed in with a passkey from %s", used.user.Username, middleware.ClientIP(c)))
	clearCeremonyCookie(c)
	clearPendingCookie(c)
	setSessionCookie(c, session)
	return c.JSON(used.user)
}

// AskConfirmPasskey godoc
// @Summary Start confirming a change with a passkey
// @Description Returns the options for navigator.credentials.get. What it returns goes in passkey, instead of a password and code, in the request to confirm.
// @Tags auth
// @Produce json
// @Success 200 {object} interface{}
// @Failure 400 {object} interface{}
// @Router /me/passkeys/options [post]
func (h *Handler) AskConfirmPasskey(c *fiber.Ctx) error {
	p, ok, err := browserSession(c)
	if !ok {
		return err
	}
	// Nothing happens until the answer comes
	middleware.AuditSkip(c)
	return h.askPasskey(c, toConfirm, p.User)
}

// StartPasskey godoc
// @Summary Add a passkey
// @Description Returns the options for navigator.credentials.create; /me/passkeys/confirm takes what it returns. Needs a browser session, and the password with a code if there's a second factor, or another passkey.
// @Tags auth
// @Accept json
// @Produce json
// @Param body body factorRequest true "Password and code, or a passkey"
// @Success 200 {object} interface{}
// @Failure 400 {object} interface{}
// @Failure 429 {object} interface{}
// @Router /me/passkeys [post]
func (h *Handler) StartPasskey(c *fiber.Ctx) error {
	p, ok, err := h.confirmPerson(c)
	if !ok {
		return err
	}
	return h.startPasskey(c, toAdd, p.User)
}

// ConfirmPasskey godoc
// @Summary Finish adding a passkey
// @Description Signs out the person's other sessions. The first second factor someone adds comes with recovery codes, shown once; otherwise the list is empty.
// @Tags auth
// @Accept json
// @Produce json
// @Param body body newPasskeyRequest true "Its name, and the browser's answer"
// @Success 200 {object} recoveryCodes
// @Failure 400 {object} interface{}
// @Router /me/passkeys/confirm [post]
func (h *Handler) ConfirmPasskey(c *fiber.Ctx) error {
	p, ok, err := browserSession(c)
	if !ok {
		return err
	}
	passkey, challenge, err := h.newPasskey(c, toAdd, p.User)
	if err != nil {
		return refuse(c, err)
	}
	codes, err := h.db.AddPasskey(passkey, challenge, p.SessionID)
	if err != nil {
		return refuse(c, err)
	}
	middleware.AuditDetail(c, "passkey", passkey.Name)
	clearCeremonyCookie(c)
	logger.Info(p.User.Username + " added a passkey")
	return c.JSON(recoveryCodes{codes})
}

// RemovePasskey godoc
// @Summary Remove a passkey
// @Description Signs out the person's other sessions, and sends an alert. Refused for the last second factor while one is required.
// @Tags auth
// @Accept json
// @Param id path int true "Passkey id"
// @Param body body factorRequest true "Password and code, or a passkey"
// @Success 204
// @Failure 400 {object} interface{}
// @Failure 404 {object} interface{}
// @Failure 409 {object} interface{}
// @Failure 429 {object} interface{}
// @Router /me/passkeys/{id}/remove [post]
func (h *Handler) RemovePasskey(c *fiber.Ctx) error {
	p, ok, err := h.confirmPerson(c)
	if !ok {
		return err
	}
	list, err := h.db.Passkeys(p.User.ID)
	if err != nil {
		return refuse(c, err)
	}
	for _, passkey := range list {
		if strconv.FormatInt(passkey.ID, 10) != c.Params("id") {
			continue
		}
		middleware.AuditDetail(c, "passkey", passkey.Name)
		removed, err := h.db.RemovePasskey(&passkey, p.SessionID, p.User.Username)
		if err != nil {
			return refuse(c, err)
		}
		if !removed {
			break
		}
		logger.Info(p.User.Username + " removed a passkey")
		return c.SendStatus(204)
	}
	return c.Status(404).JSON(fiber.Map{"error": "You have no such passkey"})
}
