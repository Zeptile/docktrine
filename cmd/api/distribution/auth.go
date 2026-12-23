package distribution

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/Zeptile/docktrine/internal/registry"
	"github.com/gofiber/fiber/v2"
)

// Docker logs in with the token flow: a request without credentials gets a
// 401 naming the token endpoint (the realm); Docker sends the username and
// password there with basic auth and gets a short-lived token for what it
// wants to do, which it sends with the requests that follow. The password
// is a Docktrine API key. Basic auth straight on /v2 works too, for tools
// that don't do the token flow.

// How long a token from the token endpoint lasts. Docker asks for a new one
// when it runs out.
const tokenTTL = 15 * time.Minute

// identity is who a request comes from: a token's claims, or a principal
// that sent an API key with basic auth.
type identity struct {
	claims *registry.Claims
	// With basic auth
	user   *database.User
	key    *database.APIKey
	access *access.Set
}

func (id *identity) name() string {
	if id.claims != nil {
		return id.claims.Subject
	}
	p := &middleware.Principal{User: id.user, Key: id.key}
	return p.Name()
}

var permissionFor = map[string]access.Permission{
	registry.Pull:   access.RegistryPull,
	registry.Push:   access.RegistryPush,
	registry.Delete: access.RegistryDelete,
}

// can reports whether the identity may do the action to the repository.
// The catalog is the repository "_catalog", and needs pull everywhere.
func (id *identity) can(repo, action string) bool {
	if id == nil {
		return false
	}
	if id.claims != nil {
		return id.claims.Allows(repo, action)
	}
	perm := permissionFor[action]
	if repo == catalogRepo {
		return id.access.CanGlobally(perm)
	}
	return id.access.Can(perm, access.Resource{App: registry.AppOf(repo)})
}

const catalogRepo = "_catalog"

// basicCredentials reads an Authorization: Basic header.
func basicCredentials(c *fiber.Ctx) (user, password string, ok bool) {
	scheme, value, found := strings.Cut(c.Get(fiber.HeaderAuthorization), " ")
	if !found || !strings.EqualFold(scheme, "basic") {
		return "", "", false
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(value))
	if err != nil {
		return "", "", false
	}
	user, password, ok = strings.Cut(string(raw), ":")
	return user, password, ok
}

// errLogin is why credentials were refused, for the person logging in.
type errLogin string

func (e errLogin) Error() string { return string(e) }

// login checks basic credentials: an API key, or one of Docktrine's own
// tokens (what nodes pull with). Passwords aren't accepted: Docker keeps
// what it's given on disk, and a key can be revoked on its own.
func (s *Server) login(c *fiber.Ctx, user, password string) (*identity, error) {
	if registry.IsToken(password) {
		return s.verify(c, password)
	}
	if !strings.HasPrefix(password, "dkt_") {
		return nil, errLogin("log in with a Docktrine API key as the password; create one under Account or with `docktrine keys create`")
	}
	p, err := middleware.CheckKey(s.db, c, password)
	if err != nil {
		return nil, s.refused(c, err, user)
	}
	return &identity{user: p.User, key: p.Key, access: p.Access}, nil
}

// refused records why a key was refused, and returns it for the person
// logging in; other errors come back as they are.
func (s *Server) refused(c *fiber.Ctx, err error, user string) error {
	var refused *middleware.KeyRefused
	if !errors.As(err, &refused) {
		return err
	}
	if refused.Principal == nil {
		var detail map[string]any
		if user != "" {
			detail = map[string]any{"username": user}
		}
		s.audit(c, nil, refused.Action, refused.Target, 401, detail)
		return errLogin("that API key doesn't exist or was revoked")
	}
	id := &identity{user: refused.Principal.User, key: refused.Principal.Key}
	s.audit(c, id, refused.Action, refused.Target, 401, nil)
	return errLogin(refused.Message)
}

// verify reads one of Docktrine's tokens. One issued to an API key only
// works while the key does, and from where it does.
func (s *Server) verify(c *fiber.Ctx, token string) (*identity, error) {
	claims, err := s.signer.Verify(token)
	if err != nil {
		return nil, errLogin(err.Error())
	}
	if claims.KeyID != 0 {
		if _, err := middleware.CheckKeyID(s.db, c, claims.KeyID); err != nil {
			return nil, s.refused(c, err, "")
		}
	}
	return &identity{claims: claims}, nil
}

// authenticate finds who a /v2 request comes from; nil without
// credentials. A refusal is answered here, and returned as the error.
func (s *Server) authenticate(c *fiber.Ctx) (*identity, error) {
	header := c.Get(fiber.HeaderAuthorization)
	if scheme, token, ok := strings.Cut(header, " "); ok && strings.EqualFold(scheme, "bearer") {
		id, err := s.verify(c, strings.TrimSpace(token))
		if msg, refused := err.(errLogin); refused {
			return nil, s.challenge(c, "", "", "invalid_token", string(msg))
		}
		return id, err
	}
	if user, password, ok := basicCredentials(c); ok {
		id, err := s.login(c, user, password)
		if msg, refused := err.(errLogin); refused {
			return nil, s.challenge(c, "", "", "", string(msg))
		}
		return id, err
	}
	return nil, nil
}

// challenge answers 401, telling Docker where to get a token.
func (s *Server) challenge(c *fiber.Ctx, repo, actions, errCode, message string) error {
	base, host := s.baseURL(c)
	value := fmt.Sprintf(`Bearer realm="%s/v2/token",service="%s"`, base, host)
	if repo == catalogRepo {
		value += `,scope="registry:catalog:*"`
	} else if repo != "" {
		value += fmt.Sprintf(`,scope="repository:%s:%s"`, repo, actions)
	}
	if errCode != "" {
		value += fmt.Sprintf(`,error="%s"`, errCode)
	}
	c.Set(fiber.HeaderWWWAuthenticate, value)
	if message == "" {
		message = "log in first: docker login " + host
	}
	return replyError(c, &registry.Error{Status: 401, Code: "UNAUTHORIZED", Message: message})
}

// baseURL is how the client reached Docktrine, such as
// https://docktrine.example.com, and the host alone. Behind a reverse proxy
// on the same machine or network, the proxy's X-Forwarded-* headers say;
// DOCKTRINE_URL decides the scheme of its own host.
func (s *Server) baseURL(c *fiber.Ctx) (string, string) {
	return BaseURL(c, s.publicURL)
}

// BaseURL is how the client reached Docktrine, such as
// https://docktrine.example.com, and the host alone; see baseURL.
func BaseURL(c *fiber.Ctx, publicURL string) (string, string) {
	host := string(c.Request().Host())
	proto := "http"
	if c.Context().IsTLS() {
		proto = "https"
	}
	if trustedPeer(c) {
		if fwd := firstValue(c.Get("X-Forwarded-Host")); fwd != "" {
			host = fwd
		}
		if fwd := strings.ToLower(firstValue(c.Get("X-Forwarded-Proto"))); fwd == "http" || fwd == "https" {
			proto = fwd
		}
	}
	if u, err := url.Parse(publicURL); err == nil && u.Host != "" && strings.EqualFold(u.Host, host) {
		proto = u.Scheme
	}
	return proto + "://" + host, host
}

func firstValue(header string) string {
	first, _, _ := strings.Cut(header, ",")
	return strings.TrimSpace(first)
}

// trustedPeer is a reverse proxy on this machine or a private network,
// whose forwarding headers count; anyone else can send them.
func trustedPeer(c *fiber.Ctx) bool {
	ip := net.ParseIP(c.Context().RemoteIP().String())
	return ip == nil || ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified()
}

// Token godoc
// @Summary Get a registry token
// @Description Docker's token endpoint for the built-in registry. Send basic auth with any username and a Docktrine API key as the password; scope is like repository:shop:pull,push. The token grants what the key's owner may do.
// @Tags registry
// @Produce json
// @Param scope query string false "What the token is for, repeated or space-separated"
// @Success 200 {object} interface{}
// @Failure 401 {object} interface{}
// @Router /v2/token [get]
// @Router /v2/token [post]
func (s *Server) Token(c *fiber.Ctx) error {
	setVersionHeader(c)
	user, password, ok := basicCredentials(c)
	scopes := []string{}
	for _, v := range c.Context().QueryArgs().PeekMulti("scope") {
		scopes = append(scopes, strings.Fields(string(v))...)
	}
	// containerd and buildkit try OAuth2's password grant first
	if c.Method() == fiber.MethodPost {
		if c.FormValue("grant_type") != "password" {
			return c.Status(400).JSON(fiber.Map{"error": "unsupported_grant_type"})
		}
		user, password = c.FormValue("username"), c.FormValue("password")
		ok = password != ""
		scopes = strings.Fields(c.FormValue("scope"))
	}
	if !ok {
		_, host := s.baseURL(c)
		return replyError(c, &registry.Error{Status: 401, Code: "UNAUTHORIZED",
			Message: "log in first: docker login " + host})
	}
	id, err := s.login(c, user, password)
	if msg, refused := err.(errLogin); refused {
		return replyError(c, &registry.Error{Status: 401, Code: "UNAUTHORIZED", Message: string(msg)})
	}
	if err != nil {
		logger.Error(err, "Failed to check registry credentials")
		return replyError(c, &registry.Error{Status: 500, Code: "UNKNOWN", Message: "couldn't check the credentials"})
	}

	claims := registry.Claims{Subject: id.name()}
	if id.claims != nil {
		claims = *id.claims
		claims.Access = nil
	} else {
		if id.user != nil {
			claims.UserID, claims.Username = id.user.ID, id.user.Username
		}
		if id.key != nil {
			claims.KeyID, claims.KeyName = id.key.ID, id.key.Name
		}
	}

	for _, scope := range scopes {
		kind, rest, _ := strings.Cut(scope, ":")
		i := strings.LastIndex(rest, ":")
		if i < 0 {
			continue
		}
		name, actions := rest[:i], strings.Split(rest[i+1:], ",")
		switch {
		case kind == "registry" && name == "catalog":
			name = catalogRepo
			actions = []string{registry.Pull}
		case kind == "repository" && registry.ValidRepo(name):
		default:
			continue
		}
		grant := registry.Grant{Repo: name, Actions: []string{}}
		for _, action := range actions {
			if action == "*" {
				for _, a := range []string{registry.Pull, registry.Push, registry.Delete} {
					if id.can(name, a) {
						grant.Actions = append(grant.Actions, a)
					}
				}
			} else if permissionFor[action] != "" && id.can(name, action) {
				grant.Actions = append(grant.Actions, action)
			}
		}
		if len(grant.Actions) > 0 {
			claims.Access = append(claims.Access, grant)
		}
	}

	// `docker login` asks for a token for nothing in particular
	if len(scopes) == 0 && id.claims == nil {
		s.audit(c, id, "auth.registry_login", "", 200, nil)
	}

	ttl := tokenTTL
	if id.claims != nil {
		// A token can't outlive the credential it came from
		if left := time.Until(time.Unix(id.claims.Expires, 0)); left < ttl {
			ttl = left
		}
	}
	token := s.signer.Issue(claims, ttl)
	return c.JSON(fiber.Map{
		"token":        token,
		"access_token": token,
		"expires_in":   int(ttl.Seconds()),
		"issued_at":    time.Now().UTC().Format(time.RFC3339),
	})
}

// audit records a registry event, as the API's audit middleware would.
func (s *Server) audit(c *fiber.Ctx, id *identity, action, target string, status int, detail map[string]any) {
	e := &database.AuditEvent{
		Action:    action,
		Target:    target,
		Via:       "registry",
		IP:        middleware.ClientIP(c),
		UserAgent: c.Get(fiber.HeaderUserAgent),
		Status:    status,
		Detail:    detail,
	}
	switch {
	case status == 401 || status == 403:
		e.Outcome = database.AuditDenied
	case status >= 400:
		e.Outcome = database.AuditFailed
	default:
		e.Outcome = database.AuditOK
	}
	if id != nil {
		switch {
		case id.claims != nil:
			if id.claims.UserID != 0 {
				uid := id.claims.UserID
				e.ActorID = &uid
			}
			e.Actor = id.claims.Username
			e.KeyName = id.claims.KeyName
			if e.Actor == "" {
				e.Actor = id.claims.Subject
			}
		default:
			if id.user != nil {
				e.ActorID, e.Actor = &id.user.ID, id.user.Username
			}
			if id.key != nil {
				e.KeyName = id.key.Name
				if id.user == nil {
					e.Actor = id.key.Name
				}
			}
		}
	}
	if err := s.db.RecordAudit(e); err != nil {
		logger.Error(err, "Failed to write the audit log")
	}
}
