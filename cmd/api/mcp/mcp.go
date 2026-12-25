// Package mcp serves Docktrine to MCP clients (Claude Code, Claude Desktop,
// editors) over the Streamable HTTP transport, at /mcp.
//
// Security model:
//   - Only API keys authenticate, as "Authorization: Bearer <key>" or
//     X-API-Key. Session cookies are ignored, so a web page can't drive the
//     endpoint with a signed-in browser's credentials (no CSRF), and requests
//     carrying a foreign Origin are refused (DNS rebinding).
//   - A tool call is replayed in-process against the REST API's own routes,
//     with the same key. The REST auth middleware and role checks decide
//     every call, so MCP can never do more than the key could do with curl,
//     and actions are recorded under the key's name like any other.
//   - Tools take typed arguments and names are checked against a strict
//     pattern before they go into a path, so an argument can't reach a route
//     other than the tool's own.
//   - What would let an agent escalate or persist (shells, users, API keys,
//     adding servers with SSH credentials, raw container creation) is left
//     out entirely.
package mcp

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/gofiber/fiber/v2"
	"github.com/valyala/fasthttp"
	"github.com/valyala/fasthttp/fasthttputil"
)

// Newest first; the first is offered to clients asking for one we don't know
var protocolVersions = []string{"2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"}

const instructions = `Docktrine deploys apps and compose stacks to Docker nodes.
Apps are addressed as app + environment (e.g. "shop" / "production").
Deploys, rollbacks, updates and backups run in the background: they return a
deployment or backup with an ID; poll get_deployment or list_backups for the
outcome. Managed PostgreSQL databases are apart from apps, with a name of their
own: they change in the background too, and get_database shows the outcome.
Secrets are write-only: their values are never returned, and changes
apply on the next deploy. What you may do depends on the API key owner's access:
roles (viewer, deployer, admin or custom) granted everywhere or only on some
servers, apps or environments; whoami tells you which.
Something sensitive, such as a deploy that reaches the node itself, may need
the key's owner to approve it: the tool then does nothing and returns a link.
Show the user the link, wait until they say they approved it, and call the
tool again with exactly the same arguments.`

// Server answers MCP requests. Tool calls go through the app's own HTTP
// server, in process, so they pass through exactly the same middleware as
// REST requests.
type Server struct {
	db      *database.DB
	client  *fasthttp.HostClient
	version string
}

// New returns a server whose tool calls are dispatched into app. Call it
// after the app is created; routes may be added later.
func New(db *database.DB, app *fiber.App, version string) *Server {
	server := app.Server()
	return &Server{
		db:      db,
		version: version,
		client: &fasthttp.HostClient{
			Addr: "docktrine.internal",
			Dial: func(string) (net.Conn, error) {
				pipe := fasthttputil.NewPipeConns()
				go func() {
					server.ServeConn(pipe.Conn2())
					pipe.Conn2().Close()
				}()
				return pipe.Conn1(), nil
			},
		},
	}
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

const (
	errParse          = -32700
	errInvalidRequest = -32600
	errMethodNotFound = -32601
	errInvalidParams  = -32602
)

// caller is who an MCP request comes from.
type caller struct {
	key    string
	access *access.Set
	name   string
	// For logs on the requests a tool call makes
	realIP string
	// The address the client uses, for links
	host, scheme string
}

// Handler serves POST /mcp. Other methods get 405: the server never opens
// a stream of its own, and has no sessions to delete.
func (s *Server) Handler() fiber.Handler {
	return func(c *fiber.Ctx) error {
		if c.Method() != fiber.MethodPost {
			c.Set(fiber.HeaderAllow, fiber.MethodPost)
			return c.Status(fiber.StatusMethodNotAllowed).JSON(fiber.Map{"error": "MCP clients POST to this endpoint"})
		}
		if !sameOrigin(c) {
			return c.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": "Cross-origin requests are not allowed"})
		}

		who, status, msg := s.authenticate(c)
		if who == nil {
			if status == fiber.StatusUnauthorized {
				c.Set(fiber.HeaderWWWAuthenticate, `Bearer realm="docktrine"`)
			}
			return c.Status(status).JSON(fiber.Map{"error": msg})
		}

		if v := c.Get("MCP-Protocol-Version"); v != "" && !supported(v) {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Unsupported MCP-Protocol-Version " + v})
		}

		body := bytes.TrimSpace(c.Body())
		if len(body) > 0 && body[0] == '[' {
			return reply(c, nil, nil, &rpcError{errInvalidRequest, "JSON-RPC batches are not supported"})
		}
		var req rpcRequest
		if err := json.Unmarshal(body, &req); err != nil {
			return reply(c, nil, nil, &rpcError{errParse, "Invalid JSON"})
		}
		if req.JSONRPC != "2.0" {
			return reply(c, req.ID, nil, &rpcError{errInvalidRequest, `jsonrpc must be "2.0"`})
		}
		// Notifications, and responses to requests we never send, need no answer
		if req.Method == "" || len(req.ID) == 0 || string(req.ID) == "null" {
			return c.SendStatus(fiber.StatusAccepted)
		}

		result, rerr := s.handle(who, &req)
		return reply(c, req.ID, result, rerr)
	}
}

func reply(c *fiber.Ctx, id json.RawMessage, result any, rerr *rpcError) error {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	msg := fiber.Map{"jsonrpc": "2.0", "id": id}
	if rerr != nil {
		msg["error"] = rerr
	} else {
		msg["result"] = result
	}
	return c.JSON(msg)
}

func supported(version string) bool {
	for _, v := range protocolVersions {
		if v == version {
			return true
		}
	}
	return false
}

// sameOrigin allows requests without an Origin (every non-browser client)
// and browser requests from Docktrine's own host.
func sameOrigin(c *fiber.Ctx) bool {
	origin := c.Get(fiber.HeaderOrigin)
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	for _, host := range []string{string(c.Request().Host()), c.Get("X-Forwarded-Host")} {
		if host != "" && strings.EqualFold(u.Host, host) {
			return true
		}
	}
	return false
}

// authenticate checks the request's API key. It returns the caller, or a
// status and message to refuse with.
func (s *Server) authenticate(c *fiber.Ctx) (*caller, int, string) {
	key := c.Get("X-API-Key")
	if auth := c.Get(fiber.HeaderAuthorization); key == "" && auth != "" {
		scheme, token, ok := strings.Cut(auth, " ")
		if !ok || !strings.EqualFold(scheme, "Bearer") || strings.TrimSpace(token) == "" {
			return nil, fiber.StatusUnauthorized, "Authorization must be: Bearer <API key>"
		}
		key = strings.TrimSpace(token)
	}
	if key == "" {
		return nil, fiber.StatusUnauthorized, "Send an API key as: Authorization: Bearer <key>"
	}

	p, err := middleware.CheckKey(s.db, c, key)
	var refused *middleware.KeyRefused
	if errors.As(err, &refused) {
		s.auditRefused(c, refused)
		return nil, fiber.StatusUnauthorized, refused.Message
	}
	if err != nil {
		logger.Error(err, "Failed to check API key")
		return nil, fiber.StatusInternalServerError, "Failed to check API key"
	}
	return &caller{key: key, access: p.Access, name: p.Name(), realIP: middleware.ClientIP(c),
		host: strings.Clone(c.Hostname()), scheme: strings.Clone(c.Protocol())}, 0, ""
}

// auditRefused records a refused key, as the API's audit middleware would:
// it doesn't cover /mcp, whose tool calls are recorded by their own routes.
func (s *Server) auditRefused(c *fiber.Ctx, refused *middleware.KeyRefused) {
	if refused.Principal != nil {
		c.Locals("principal", refused.Principal)
	}
	e := middleware.NewAuditEvent(c, refused.Action, refused.Target)
	e.Via, e.Status, e.Outcome = "mcp", fiber.StatusUnauthorized, database.AuditDenied
	if err := s.db.RecordAudit(e); err != nil {
		logger.Error(err, "Failed to write the audit log")
	}
}

func (s *Server) handle(who *caller, req *rpcRequest) (any, *rpcError) {
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		json.Unmarshal(req.Params, &p)
		version := protocolVersions[0]
		if supported(p.ProtocolVersion) {
			version = p.ProtocolVersion
		}
		logger.Info(fmt.Sprintf("MCP client connected as %s (%s)", who.name, who.access.Summary()))
		return fiber.Map{
			"protocolVersion": version,
			"capabilities":    fiber.Map{"tools": fiber.Map{"listChanged": false}},
			"serverInfo":      fiber.Map{"name": "docktrine", "title": "Docktrine", "version": s.version},
			"instructions":    instructions,
		}, nil

	case "ping":
		return fiber.Map{}, nil

	case "tools/list":
		list := []fiber.Map{}
		for _, t := range tools {
			if t.Permission == "" || who.access.CanAnywhere(t.Permission) {
				list = append(list, t.describe())
			}
		}
		return fiber.Map{"tools": list}, nil

	case "tools/call":
		var p struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, &rpcError{errInvalidParams, "params must be {name, arguments}"}
		}
		t := findTool(p.Name)
		if t == nil {
			return nil, &rpcError{errInvalidParams, "Unknown tool " + p.Name}
		}
		return s.call(who, t, p.Arguments), nil
	}
	return nil, &rpcError{errMethodNotFound, "Method not found: " + req.Method}
}

// Tool output beyond this is cut, to keep a log dump from flooding the
// model's context
const maxResultBytes = 100_000

func (s *Server) call(who *caller, t *tool, arguments map[string]any) fiber.Map {
	// The REST API checks this too; this just explains it better
	if t.Permission != "" && !who.access.CanAnywhere(t.Permission) {
		return toolError(fmt.Sprintf("%s needs the %q permission, which this API key's owner doesn't have anywhere", t.Name, t.Permission))
	}

	// "server" is the old name of the node argument
	if v, ok := arguments["server"]; ok && arguments["node"] == nil {
		arguments["node"] = v
		delete(arguments, "server")
	}
	// A misspelt option (say, purge_volumes) fails rather than being ignored
	for name := range arguments {
		if _, ok := t.Properties[name]; !ok {
			return toolError(fmt.Sprintf("Invalid arguments: %s takes no argument %q", t.Name, name))
		}
	}

	a := &args{m: arguments}
	r := t.Build(a)
	if a.err != nil {
		return toolError("Invalid arguments: " + a.err.Error())
	}

	status, body, err := s.dispatch(who, r)
	if err != nil {
		logger.Error(err, "MCP tool "+t.Name+" failed")
		return toolError("Request failed: " + err.Error())
	}
	if status >= 400 {
		var e struct {
			Error    string               `json:"error"`
			Approval *middleware.Approval `json:"approval"`
		}
		if json.Unmarshal(body, &e) == nil && e.Error != "" {
			if e.Approval != nil && e.Approval.URL != "" {
				return toolError(fmt.Sprintf("Nothing was done yet: %s\nApprove it here: %s\nGive the user this link. Once they approved it, before %s, call %s again with exactly the same arguments. It works once.",
					e.Approval.Why, e.Approval.URL, e.Approval.ExpiresAt.UTC().Format("15:04 UTC"), t.Name))
			}
			return toolError(fmt.Sprintf("%s (HTTP %d)", e.Error, status))
		}
		return toolError(fmt.Sprintf("HTTP %d: %s", status, truncate(body)))
	}

	text := truncate(body)
	var pretty bytes.Buffer
	if json.Indent(&pretty, body, "", "  ") == nil && pretty.Len() <= maxResultBytes {
		text = pretty.String()
	}
	return fiber.Map{"content": []fiber.Map{{"type": "text", "text": text}}, "isError": false}
}

func toolError(msg string) fiber.Map {
	return fiber.Map{"content": []fiber.Map{{"type": "text", "text": msg}}, "isError": true}
}

func truncate(body []byte) string {
	if len(body) <= maxResultBytes {
		return string(body)
	}
	return string(body[:maxResultBytes]) + fmt.Sprintf("\n… cut: %d more bytes", len(body)-maxResultBytes)
}

// dispatch sends a tool's request through the app's HTTP server with the
// caller's own key, so the REST middleware authenticates and authorizes it.
func (s *Server) dispatch(who *caller, r request) (int, []byte, error) {
	req := fasthttp.AcquireRequest()
	resp := fasthttp.AcquireResponse()
	defer fasthttp.ReleaseRequest(req)
	defer fasthttp.ReleaseResponse(resp)

	uri := r.path
	if len(r.query) > 0 {
		uri += "?" + r.query.Encode()
	}
	req.SetRequestURI("http://docktrine.internal" + uri)
	req.Header.SetMethod(r.method)
	req.Header.Set("X-API-Key", who.key)
	req.Header.Set("X-Real-IP", who.realIP)
	req.Header.Set("X-Forwarded-Host", who.host)
	req.Header.Set("X-Forwarded-Proto", who.scheme)
	req.Header.Set("User-Agent", "docktrine-mcp")
	if r.body != nil {
		data, err := json.Marshal(r.body)
		if err != nil {
			return 0, nil, err
		}
		req.Header.SetContentType(fiber.MIMEApplicationJSON)
		req.SetBody(data)
	}

	if err := s.client.Do(req, resp); err != nil {
		return 0, nil, err
	}
	return resp.StatusCode(), append([]byte(nil), resp.Body()...), nil
}
