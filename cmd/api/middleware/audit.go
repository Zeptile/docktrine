package middleware

import (
	"encoding/json"
	"net"
	"strings"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/gofiber/fiber/v2"
)

// Every request that changes something is written to the audit log, along
// with sign-ins, refused requests and shells. Routes name their action with
// Act; others are recorded by method and path. Request bodies are never
// recorded (they carry passwords and secret values): handlers add safe
// details with AuditDetail.

const (
	localAction = "audit_action"
	localTarget = "audit_target"
	localDetail = "audit_detail"
	localActor  = "audit_actor"
	localForce  = "audit_force"
	localSkip   = "audit_skip"
	// Instead of what the status says
	localOutcome = "audit_outcome"
)

// Act names the action of a route for the audit log. The target is built
// from the route's parameters: kind + ":" + app/env, name or id.
func Act(action, kind string) fiber.Handler {
	return func(c *fiber.Ctx) error {
		c.Locals(localAction, action)
		if target := paramTarget(c, kind); target != "" {
			c.Locals(localTarget, target)
		}
		return c.Next()
	}
}

func paramTarget(c *fiber.Ctx, kind string) string {
	value := ""
	switch {
	case c.Params("app") != "" && c.Params("env") != "":
		value = c.Params("app") + "/" + c.Params("env")
	case c.Params("name") != "":
		value = c.Params("name")
	case c.Params("id") != "":
		value = c.Params("id")
		if s := c.Query("server"); s != "" && kind == "container" {
			value += "@" + s
		}
	}
	if value == "" || kind == "" {
		return value
	}
	return kind + ":" + value
}

// Audit records this request under the action even if it only reads (or
// is refused before reaching a route).
func Audit(c *fiber.Ctx, action, target string) {
	c.Locals(localAction, action)
	if target != "" {
		c.Locals(localTarget, target)
	}
	c.Locals(localForce, true)
}

// AuditTarget sets what the request acted on, like "user:alex".
func AuditTarget(c *fiber.Ctx, target string) {
	c.Locals(localTarget, target)
}

// AuditAction renames the request's action, e.g. on failure.
func AuditAction(c *fiber.Ctx, action string) {
	c.Locals(localAction, action)
}

// AuditDetail adds a detail to the request's audit entry. Never pass
// secret values.
func AuditDetail(c *fiber.Ctx, key string, value any) {
	d, _ := c.Locals(localDetail).(map[string]any)
	if d == nil {
		d = map[string]any{}
		c.Locals(localDetail, d)
	}
	d[key] = value
}

// AuditActor names who a request without a principal claimed to be (the
// username of a sign-in attempt).
func AuditActor(c *fiber.Ctx, name string) {
	c.Locals(localActor, name)
}

// AuditSkip leaves this request out of the log.
func AuditSkip(c *fiber.Ctx) {
	c.Locals(localSkip, true)
}

// ClientIP is the peer address, or the address a reverse proxy on the
// same host or private network forwarded for. Forwarding headers from
// public peers are ignored: anyone can send them. Each proxy adds the
// address it saw to the end of X-Forwarded-For, so it is read from there:
// what comes before the first public address is the client's own claim.
func ClientIP(c *fiber.Ctx) string {
	peer := c.IP()
	if !privatePeer(net.ParseIP(peer)) {
		return peer
	}
	if fwd := c.Get("X-Forwarded-For"); fwd != "" {
		client := peer
		hops := strings.Split(fwd, ",")
		for i := len(hops) - 1; i >= 0; i-- {
			ip := net.ParseIP(strings.TrimSpace(hops[i]))
			if ip == nil {
				break
			}
			client = ip.String()
			if !privatePeer(ip) {
				break
			}
		}
		return client
	}
	if ip := net.ParseIP(strings.TrimSpace(c.Get("X-Real-IP"))); ip != nil {
		return ip.String()
	}
	return peer
}

func privatePeer(ip net.IP) bool {
	return ip == nil || ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified()
}

// Via says how a principal authenticated.
func Via(c *fiber.Ctx, p *Principal) string {
	switch {
	case p == nil:
		return "anonymous"
	case p.Key != nil && c.Get(fiber.HeaderUserAgent) == "docktrine-mcp":
		return "mcp"
	case p.Key != nil:
		return "key"
	}
	return "session"
}

// NewAuditEvent fills in who, how and from where for the request.
func NewAuditEvent(c *fiber.Ctx, action, target string) *database.AuditEvent {
	p := GetPrincipal(c)
	if p != nil && p.ViewAs != nil {
		// The admin did it, not who they're looking as
		p = p.ViewAs.admin
	}
	e := &database.AuditEvent{
		Action:    action,
		Target:    target,
		Via:       Via(c, p),
		IP:        ClientIP(c),
		UserAgent: c.Get(fiber.HeaderUserAgent),
	}
	if p != nil {
		if p.User != nil {
			e.ActorID = &p.User.ID
			e.Actor = p.User.Username
		}
		if p.Key != nil {
			e.KeyName = p.Key.Name
			if p.User == nil {
				e.Actor = p.Key.Name
			}
		}
	} else if name, _ := c.Locals(localActor).(string); name != "" {
		e.Actor = name
	}
	return e
}

// Auditor records requests after they're handled.
func Auditor(db *database.DB) fiber.Handler {
	return func(c *fiber.Ctx) error {
		err := c.Next()

		if skip, _ := c.Locals(localSkip).(bool); skip {
			return err
		}
		status := c.Response().StatusCode()
		if err != nil {
			if fe, ok := err.(*fiber.Error); ok {
				status = fe.Code
			} else {
				status = 500
			}
		}
		action, _ := c.Locals(localAction).(string)
		forced, _ := c.Locals(localForce).(bool)
		method := c.Method()
		writes := method != fiber.MethodGet && method != fiber.MethodHead && method != fiber.MethodOptions

		switch {
		case forced, status == 403:
		case !writes:
			return err
		case GetPrincipal(c) == nil:
			// Requests that never authenticated are noise (scanners)
			return err
		case action == "" && status == 404:
			return err
		}
		target, _ := c.Locals(localTarget).(string)
		if action == "" && !writes {
			// A refused read (writes all name their action)
			action = "read"
			if target == "" {
				target = "path:" + c.Path()
			}
		} else if action == "" {
			action = strings.ToLower(method) + " " + c.Path()
		}

		e := NewAuditEvent(c, action, target)
		e.Status = status
		switch {
		case status == 401 || status == 403 || status == 429:
			e.Outcome = database.AuditDenied
		case status >= 400:
			e.Outcome = database.AuditFailed
		default:
			e.Outcome = database.AuditOK
		}
		if outcome, _ := c.Locals(localOutcome).(string); outcome != "" {
			e.Outcome = outcome
		}
		if d, ok := c.Locals(localDetail).(map[string]any); ok {
			e.Detail = d
		}
		if perm, _ := c.Locals("audit_permission").(string); perm != "" {
			if e.Detail == nil {
				e.Detail = map[string]any{}
			}
			e.Detail["missing_permission"] = perm
		}
		if e.Outcome == database.AuditFailed && e.Detail["error"] == nil {
			if msg := errorMessage(c); msg != "" {
				if e.Detail == nil {
					e.Detail = map[string]any{}
				}
				e.Detail["error"] = msg
			}
		}
		if rerr := db.RecordAudit(e); rerr != nil {
			logger.Error(rerr, "Failed to write the audit log")
		}
		return err
	}
}

// errorMessage pulls {"error": "..."} out of a JSON response.
func errorMessage(c *fiber.Ctx) string {
	body := c.Response().Body()
	if len(body) == 0 || len(body) > 4096 || body[0] != '{' {
		return ""
	}
	var parsed struct {
		Error string `json:"error"`
	}
	if jsonUnmarshal(body, &parsed) != nil {
		return ""
	}
	if len(parsed.Error) > 300 {
		return parsed.Error[:300]
	}
	return parsed.Error
}

var jsonUnmarshal = json.Unmarshal
