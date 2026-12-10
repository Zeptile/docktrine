package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/console"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/docker"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/gofiber/contrib/websocket"
	"github.com/gofiber/fiber/v2"
)

// Shell kinds and the permission each needs. A container shell can do what
// a deployer can already do by redeploying; a node shell is root on the host.
const (
	shellContainer = "container"
	shellNode      = "node"
)

var shellPermissions = map[string]access.Permission{
	shellContainer: access.ContainersShell,
	shellNode:      access.ServersShell,
}

// canOpenShell is checked again inside the socket handler, so a route
// wired without its permission middleware still can't hand out a root shell.
func canOpenShell(p *middleware.Principal, kind string, r access.Resource) bool {
	perm, ok := shellPermissions[kind]
	return ok && p != nil && p.Can(perm, r)
}

// ShellUpgrade checks a shell request before the WebSocket handshake: it
// must be a handshake, and from this site.
func (h *Handler) ShellUpgrade(c *fiber.Ctx) error {
	if !websocket.IsWebSocketUpgrade(c) {
		return c.Status(fiber.StatusUpgradeRequired).JSON(fiber.Map{"error": "Open this with a WebSocket"})
	}
	// Who and from where, for the audit entries the socket writes later
	c.Locals("shell_audit", middleware.NewAuditEvent(c, "", ""))
	return middleware.SameOrigin()(c)
}

var shellSocket = websocket.Config{
	HandshakeTimeout: 10 * time.Second,
	Subprotocols:     []string{middleware.WebSocketProtocol},
	ReadBufferSize:   4 * 1024,
	WriteBufferSize:  32 * 1024,
}

// ContainerShell godoc
// @Summary Open a shell in a container
// @Description WebSocket. Binary messages are terminal bytes both ways; text messages are JSON, {"type":"resize","cols":N,"rows":N} from the client and ready, exit, closed or error to it. Needs containers.shell on the container.
// @Tags containers
// @Param id path string true "Container ID or name"
// @Param server query string false "Server name"
// @Param cols query int false "Terminal columns"
// @Param rows query int false "Terminal rows"
// @Success 101
// @Failure 403 {object} interface{}
// @Router /containers/{id}/shell [get]
func (h *Handler) ContainerShell() fiber.Handler {
	return websocket.New(func(conn *websocket.Conn) {
		h.serveShell(conn, shellContainer, conn.Query("server"), conn.Params("id"))
	}, shellSocket)
}

// NodeShell godoc
// @Summary Open a root shell on a server
// @Description WebSocket, with the same messages as a container shell. Runs in a privileged helper container that enters the host's namespaces, removed when the socket closes. Needs servers.shell on the server.
// @Tags servers
// @Param name path string true "Server name"
// @Param cols query int false "Terminal columns"
// @Param rows query int false "Terminal rows"
// @Success 101
// @Failure 403 {object} interface{}
// @Router /servers/{name}/shell [get]
func (h *Handler) NodeShell() fiber.Handler {
	return websocket.New(func(conn *websocket.Conn) {
		h.serveShell(conn, shellNode, conn.Params("name"), "")
	}, shellSocket)
}

func (h *Handler) serveShell(conn *websocket.Conn, kind, serverName, containerID string) {
	p, _ := conn.Locals("principal").(*middleware.Principal)
	if p == nil {
		shellError(conn, "Sign in first")
		return
	}
	who := p.Name()

	server, err := h.db.ResolveServer(serverName)
	if err != nil {
		shellError(conn, err.Error())
		return
	}
	cli, err := docker.Connect(server)
	if err != nil {
		shellError(conn, err.Error())
		return
	}
	defer cli.Close()

	resource := access.Resource{Server: server.Name}
	auditTarget := "server:" + server.Name
	if kind == shellContainer {
		if info, err := cli.ContainerInspect(context.Background(), containerID); err == nil && info.Config != nil {
			resource = containerOwner(server.Name, info.ID, info.Config.Labels, h.adoptedOn(server.Name))
		}
		auditTarget = "container:" + containerID + "@" + server.Name
	}
	if !canOpenShell(p, kind, resource) {
		shellError(conn, fmt.Sprintf("This needs the %q permission", shellPermissions[kind]))
		return
	}
	record := func(action, outcome string, detail map[string]any) {
		tmpl, _ := conn.Locals("shell_audit").(*database.AuditEvent)
		if tmpl == nil {
			return
		}
		e := *tmpl
		e.Action, e.Target, e.Outcome, e.Detail = action, auditTarget, outcome, detail
		if err := h.db.RecordAudit(&e); err != nil {
			logger.Error(err, "Failed to write the audit log")
		}
	}

	cols, rows := console.ParseSize(conn.Query("cols"), conn.Query("rows"))
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	var sh console.Shell
	var target string
	if kind == shellNode {
		target = "on " + server.Name
		// Leftovers from an API that died mid-session
		if n, err := console.Sweep(ctx, cli, h.shellOwner()); err == nil && n > 0 {
			logger.Info(fmt.Sprintf("Removed %d leftover shell helpers on %s", n, server.Name))
		}
		sh, err = console.OpenNode(ctx, cli, cols, rows, map[string]string{
			console.LabelConsoleUser:     who,
			console.LabelConsoleInstance: h.shellOwner().Instance,
		})
	} else {
		var name string
		sh, name, err = console.OpenContainer(ctx, cli, containerID, cols, rows)
		target = fmt.Sprintf("in container %s on %s", firstNonEmpty(name, containerID), server.Name)
	}
	cancel()
	if err != nil {
		logger.Warn(fmt.Sprintf("Shell for %s %s failed to open: %v", who, target, err))
		record("shell."+kind+"_open", database.AuditFailed, map[string]any{"error": err.Error()})
		shellError(conn, err.Error())
		return
	}

	opened := time.Now()
	logger.Info(fmt.Sprintf("Shell opened by %s %s [IP: %s]", who, target, conn.IP()))
	record("shell."+kind+"_open", database.AuditOK, nil)
	res := console.Bridge(conn, sh, console.Options{})
	duration := time.Since(opened).Round(time.Second)
	logger.Info(fmt.Sprintf("Shell closed for %s %s after %s: %s", who, target, duration, res))
	record("shell."+kind+"_close", database.AuditOK, map[string]any{
		"duration_seconds": int(duration.Seconds()), "result": fmt.Sprint(res),
	})
}

// shellError tells the terminal why there's no shell, then hangs up.
func shellError(conn *websocket.Conn, msg string) {
	data, _ := json.Marshal(console.Message{Type: console.TypeError, Message: msg})
	conn.WriteMessage(websocket.TextMessage, data)
	conn.WriteControl(websocket.CloseMessage,
		websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
	conn.Close()
}

// StartShellJanitor removes node shell helpers left behind on any server,
// at startup and then hourly. Helpers end with their session, and with
// their stdin if the API dies; this catches whatever is left.
func (h *Handler) StartShellJanitor(ctx context.Context) {
	h.shellStarted = time.Now()
	go func() {
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for {
			h.sweepShells()
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

func (h *Handler) sweepShells() {
	servers, err := h.db.GetServers()
	if err != nil {
		logger.Error(err, "Failed to list servers for the shell sweep")
		return
	}
	for i := range servers {
		server := &servers[i]
		cli, err := docker.Connect(server)
		if err != nil {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		if n, err := console.Sweep(ctx, cli, h.shellOwner()); err == nil && n > 0 {
			logger.Info(fmt.Sprintf("Removed %d leftover shell helpers on %s", n, server.Name))
		}
		cancel()
		cli.Close()
	}
}

// shellOwner identifies this API's node shell helpers. Without a key (in
// tests) it claims none, and only age decides.
func (h *Handler) shellOwner() console.Owner {
	if h.box == nil {
		return console.Owner{}
	}
	return console.Owner{Instance: h.box.Fingerprint("node shells"), Started: h.shellStarted}
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
