package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/console"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/docker"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/Zeptile/docktrine/internal/managed"
	"github.com/gofiber/contrib/websocket"
	"github.com/gofiber/fiber/v2"
)

// canOpenShell decides who gets a shell in a container, and says why not.
// host is what the container can reach beyond itself (ContainerHostAccess):
// a shell in one of those is a shell on the node, so it takes the
// permission to deploy such a container too. Checked inside the socket
// handler, so a route wired without its permission middleware still can't
// hand out a shell.
func canOpenShell(p *middleware.Principal, r access.Resource, host []string) error {
	if p == nil || !p.Can(access.ContainersShell, r) {
		return fmt.Errorf("This needs the %q permission", access.ContainersShell)
	}
	if p.Unconfirmed {
		return errors.New("Confirm that it's you first")
	}
	if len(host) > 0 && !p.Can(access.AppsDeployHost, r) {
		return fmt.Errorf("This container reaches the node itself (%s), so a shell in it needs the %q permission too",
			strings.Join(host, "; "), access.AppsDeployHost)
	}
	return nil
}

// canOpenDatabase: a shell in a managed database's container is its
// superuser's, which takes a permission of its own on top of the shell's.
func canOpenDatabase(p *middleware.Principal, server, name string) error {
	if !p.Can(access.DatabasesConsole, access.Resource{Server: server, Database: name}) {
		return fmt.Errorf("This is the managed database %s, so a shell in it needs the %q permission too", name, access.DatabasesConsole)
	}
	return nil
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
// @Description WebSocket. Binary messages are terminal bytes both ways; text messages are JSON, {"type":"resize","cols":N,"rows":N} from the client and ready, exit, closed or error to it. Needs containers.shell on the container, apps.deploy_host when it reaches the node itself, and databases.console when it is a managed database's. In a browser session it asks to confirm first (/me/confirm).
// @Tags containers
// @Param id path string true "Container ID or name"
// @Param server query string false "Node name"
// @Param cols query int false "Terminal columns"
// @Param rows query int false "Terminal rows"
// @Success 101
// @Failure 403 {object} interface{}
// @Router /containers/{id}/shell [get]
func (h *Handler) ContainerShell() fiber.Handler {
	return websocket.New(func(conn *websocket.Conn) {
		h.serveShell(conn, conn.Query("server"), conn.Params("id"))
	}, shellSocket)
}

func (h *Handler) serveShell(conn *websocket.Conn, serverName, containerID string) {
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

	// Without knowing what the container is there's no telling who may
	// open a shell in it
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	info, err := cli.ContainerInspect(ctx, containerID)
	if err != nil || info.ContainerJSONBase == nil || info.Config == nil {
		shellError(conn, fmt.Sprintf("Container %s couldn't be inspected on %s", containerID, server.Name))
		return
	}
	resource := containerOwner(server.Name, info.ID, info.Config.Labels, h.adoptedOn(server.Name))
	record := h.socketAudit(conn, "container:"+containerID+"@"+server.Name)

	err = canOpenShell(p, resource, append(deploy.ContainerHostAccess(info), h.hostPortsAccess(info.Config.Labels)...))
	if err == nil && info.Config.Labels[deploy.LabelRole] == managed.Role {
		err = canOpenDatabase(p, server.Name, info.Config.Labels[managed.LabelDatabase])
	}
	if err != nil {
		record("shell.container_open", database.AuditDenied, map[string]any{"error": err.Error()})
		shellError(conn, err.Error())
		return
	}

	cols, rows := console.ParseSize(conn.Query("cols"), conn.Query("rows"))
	// By the ID just checked: a name could have moved to another container
	sh, name, err := console.OpenContainer(ctx, cli, info.ID, cols, rows)
	target := fmt.Sprintf("in container %s on %s", firstNonEmpty(name, containerID), server.Name)
	if err != nil {
		logger.Warn(fmt.Sprintf("Shell for %s %s failed to open: %v", who, target, err))
		record("shell.container_open", database.AuditFailed, map[string]any{"error": err.Error()})
		shellError(conn, err.Error())
		return
	}

	opened := time.Now()
	logger.Info(fmt.Sprintf("Shell opened by %s %s [IP: %s]", who, target, conn.IP()))
	record("shell.container_open", database.AuditOK, nil)
	res := console.Bridge(conn, sh, console.Options{})
	duration := time.Since(opened).Round(time.Second)
	logger.Info(fmt.Sprintf("Shell closed for %s %s after %s: %s", who, target, duration, res))
	record("shell.container_close", database.AuditOK, map[string]any{
		"duration_seconds": int(duration.Seconds()), "result": fmt.Sprint(res),
	})
}

// socketAudit writes audit entries about target for what happens in a
// WebSocket, which is after its request's own entry.
func (h *Handler) socketAudit(conn *websocket.Conn, target string) func(action, outcome string, detail map[string]any) {
	return func(action, outcome string, detail map[string]any) {
		tmpl, _ := conn.Locals("shell_audit").(*database.AuditEvent)
		if tmpl == nil {
			return
		}
		e := *tmpl
		e.Action, e.Target, e.Outcome, e.Detail = action, target, outcome, detail
		if err := h.db.RecordAudit(&e); err != nil {
			logger.Error(err, "Failed to write the audit log")
		}
	}
}

// shellError tells the terminal why there's no shell, then hangs up.
func shellError(conn *websocket.Conn, msg string) {
	data, _ := json.Marshal(console.Message{Type: console.TypeError, Message: msg})
	conn.WriteMessage(websocket.TextMessage, data)
	conn.WriteControl(websocket.CloseMessage,
		websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
	conn.Close()
}

// RemoveNodeShells clears away, once at startup, privileged helpers left by
// a release that could open a root shell on a node.
func (h *Handler) RemoveNodeShells() {
	instance := ""
	if h.box != nil {
		instance = h.box.Fingerprint("node shells")
	}
	servers, err := h.db.GetServers()
	if err != nil {
		logger.Error(err, "Failed to list nodes for the shell sweep")
		return
	}
	for i := range servers {
		server := &servers[i]
		cli, err := docker.Connect(server)
		if err != nil {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		if n, err := console.SweepNodeShells(ctx, cli, instance); err == nil && n > 0 {
			logger.Info(fmt.Sprintf("Removed %d leftover root shell helpers on %s", n, server.Name))
		}
		cancel()
		cli.Close()
	}
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// hostPortsAccess says that a container reaches the node's own ports, as its
// environment declares: a shell in it does too.
func (h *Handler) hostPortsAccess(labels map[string]string) []string {
	app, env := labels[deploy.LabelApp], labels[deploy.LabelEnv]
	if app == "" || env == "" {
		return nil
	}
	envs, err := h.db.ListLinkEnvironments()
	if err != nil {
		return []string{"its docktrine.yaml couldn't be read"}
	}
	for _, e := range envs {
		if e.App == app && e.Environment == env && len(e.HostPorts) > 0 {
			return []string{"it connects to the node's own ports " + strings.Join(e.HostPorts, ", ")}
		}
	}
	return nil
}
