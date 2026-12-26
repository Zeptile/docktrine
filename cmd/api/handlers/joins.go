package handlers

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/docker"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/Zeptile/docktrine/internal/wgnet"
	"github.com/Zeptile/docktrine/scripts"
	"github.com/docker/docker/api/types/system"
	"github.com/gofiber/fiber/v2"
)

// Joining a node: someone with servers.manage creates a join, which gives
// them a one-line command. Run on the new machine, it fetches the install
// script (JoinScript), which reads the join (JoinInfo), prepares Docker and
// an SSH user that accepts Docktrine's key, then posts the machine's SSH
// host keys and addresses (Join). Docktrine trusts those host keys, finds
// an address it reaches the node at, records the server and starts its
// ingress, streaming its progress back to the script.

// JoinSSHUser is the user the install script creates on nodes.
const JoinSSHUser = "docktrine"

const defaultIngressPort = 8880

var (
	serverNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`)
	joinTokenPattern  = regexp.MustCompile(`^dkj_[0-9a-f]{64}$`)
	// The base URL is pasted into a shell script, so only plain URLs
	baseURLPattern = regexp.MustCompile(`^https?://[A-Za-z0-9.\-]+(:[0-9]{1,5})?(/[A-Za-z0-9._~/\-]*)?$`)
)

type createJoinRequest struct {
	Name        string `json:"name"`
	IngressPort int    `json:"ingress_port"`
	Address     string `json:"address"`
	// Where nodes reach Docktrine: the UI sends its own origin
	BaseURL string `json:"base_url"`
	// Join over the WireGuard network (no inbound port on the node); the
	// default while the network is on
	Network *bool `json:"network"`
}

type joinResponse struct {
	database.NodeJoin
	Token   string `json:"token,omitempty"`
	Command string `json:"command,omitempty"`
}

// PublicURL is where people and nodes reach Docktrine, from DOCKTRINE_URL;
// empty when unset.
func PublicURL() string {
	return strings.TrimRight(strings.TrimSpace(os.Getenv("DOCKTRINE_URL")), "/")
}

// ValidPublicURL reports whether a URL can go into the install command.
func ValidPublicURL(u string) bool {
	return baseURLPattern.MatchString(u)
}

// inContainer is true when Docktrine runs in Docker or Podman, where its
// own addresses mean nothing to other machines.
func inContainer() bool {
	for _, f := range []string{"/.dockerenv", "/run/.containerenv"} {
		if _, err := os.Stat(f); err == nil {
			return true
		}
	}
	return false
}

// listenURLs are URLs on this machine's own addresses, for when Docktrine
// runs directly on a host (not in a container) and has no DOCKTRINE_URL.
func listenURLs() []string {
	if inContainer() {
		return nil
	}
	port := os.Getenv("PORT")
	if port == "" {
		port = "3000"
	}
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var v4, v6 []string
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 || bridgeInterface(iface.Name) {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipnet, ok := a.(*net.IPNet)
			if !ok || ipnet.IP.IsLoopback() || ipnet.IP.IsLinkLocalUnicast() {
				continue
			}
			if ipnet.IP.To4() != nil {
				v4 = append(v4, "http://"+net.JoinHostPort(ipnet.IP.String(), port))
			} else {
				v6 = append(v6, "http://"+net.JoinHostPort(ipnet.IP.String(), port))
			}
		}
	}
	// IPv6 addresses are long and rarely what's wanted next to IPv4 ones
	if len(v4) > 0 {
		return v4
	}
	return v6
}

// bridgeInterface is a virtual network only this machine reaches.
func bridgeInterface(name string) bool {
	for _, prefix := range []string{"docker", "br-", "veth", "virbr", "cni", "flannel", "cali", "podman", "lxc", "lxd"} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

// JoinDefaults godoc
// @Summary Defaults for a node join
// @Description The address install commands use (DOCKTRINE_URL), and this machine's own addresses when Docktrine runs outside a container
// @Tags servers
// @Produce json
// @Success 200 {object} interface{}
// @Router /joins/defaults [get]
func (h *Handler) JoinDefaults(c *fiber.Ctx) error {
	public := PublicURL()
	if public != "" && !ValidPublicURL(public) {
		public = ""
	}
	return c.JSON(fiber.Map{
		"public_url":   public,
		"suggestions":  listenURLs(),
		"in_container": inContainer(),
	})
}

func joinCommand(baseURL, token string) string {
	return fmt.Sprintf("curl -fsSL %s/join/%s | sudo bash", baseURL, token)
}

// CreateNodeJoin godoc
// @Summary Create a node join command
// @Description A one-time command, valid for an hour, that turns a machine into a node
// @Tags servers
// @Accept json
// @Produce json
// @Param join body createJoinRequest true "Join settings"
// @Success 201 {object} joinResponse
// @Router /joins [post]
func (h *Handler) CreateNodeJoin(c *fiber.Ctx) error {
	var req createJoinRequest
	if err := c.BodyParser(&req); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid request body"})
	}
	req.Name = strings.TrimSpace(req.Name)
	req.Address = strings.TrimSpace(req.Address)
	req.BaseURL = strings.TrimRight(strings.TrimSpace(req.BaseURL), "/")
	if req.BaseURL == "" {
		req.BaseURL = PublicURL()
	}
	if req.IngressPort == 0 {
		req.IngressPort = defaultIngressPort
	}

	if req.Name != "" {
		if !serverNamePattern.MatchString(req.Name) {
			return c.Status(400).JSON(fiber.Map{"error": "a name has letters, digits, dots, dashes and underscores, and starts with a letter or digit"})
		}
		existing, err := h.db.GetServerByName(req.Name)
		if err != nil {
			return c.Status(500).JSON(fiber.Map{"error": err.Error()})
		}
		if existing != nil {
			return c.Status(400).JSON(fiber.Map{"error": fmt.Sprintf("there's already a node named %s", req.Name)})
		}
	}
	if req.IngressPort < 1 || req.IngressPort > 65535 {
		return c.Status(400).JSON(fiber.Map{"error": "the ingress port must be between 1 and 65535"})
	}
	if req.Address != "" && !validAddress(req.Address) {
		return c.Status(400).JSON(fiber.Map{"error": "the address must be an IP address or a host name"})
	}
	if req.BaseURL == "" {
		return c.Status(400).JSON(fiber.Map{"error": "give the address nodes reach Docktrine at (base_url), or set DOCKTRINE_URL on the node"})
	}
	if !ValidPublicURL(req.BaseURL) {
		return c.Status(400).JSON(fiber.Map{"error": "the Docktrine address must be a plain http(s) URL, like https://docktrine.example.com"})
	}
	if _, err := docker.GatewayPublicKey(); err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	network := false
	if h.network != nil {
		_, err := h.network.Ready()
		switch {
		case req.Network == nil:
			network = err == nil
		case *req.Network && err != nil:
			return c.Status(409).JSON(fiber.Map{"error": "nodes can't join over the network: " + err.Error()})
		default:
			network = *req.Network
		}
	} else if req.Network != nil && *req.Network {
		return c.Status(409).JSON(fiber.Map{"error": "the network is off"})
	}

	join := &database.NodeJoin{
		Network:     network,
		Name:        req.Name,
		IngressPort: req.IngressPort,
		Address:     req.Address,
		BaseURL:     req.BaseURL,
		CreatedBy:   principalName(c),
	}
	token, err := h.db.CreateNodeJoin(join)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	middleware.AuditTarget(c, fmt.Sprintf("join:%d", join.ID))
	if join.Name != "" {
		middleware.AuditDetail(c, "name", join.Name)
	}
	return c.Status(201).JSON(joinResponse{NodeJoin: *join, Token: token, Command: joinCommand(join.BaseURL, token)})
}

// ListNodeJoins godoc
// @Summary List node joins
// @Description Joins still waiting for their node, and those that ended in the last day
// @Tags servers
// @Produce json
// @Success 200 {array} database.NodeJoin
// @Router /joins [get]
func (h *Handler) ListNodeJoins(c *fiber.Ctx) error {
	joins, err := h.db.ListNodeJoins()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(joins)
}

// GetNodeJoin godoc
// @Summary Get a node join
// @Tags servers
// @Produce json
// @Param id path int true "Join ID"
// @Success 200 {object} database.NodeJoin
// @Router /joins/{id} [get]
func (h *Handler) GetNodeJoin(c *fiber.Ctx) error {
	id, err := strconv.ParseInt(c.Params("id"), 10, 64)
	if err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid id"})
	}
	join, err := h.db.GetNodeJoin(id)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if join == nil {
		return c.Status(404).JSON(fiber.Map{"error": "join not found"})
	}
	return c.JSON(join)
}

// DeleteNodeJoin godoc
// @Summary Revoke a node join
// @Description The join's command stops working; a node that already joined stays
// @Tags servers
// @Param id path int true "Join ID"
// @Success 200 {object} interface{}
// @Router /joins/{id} [delete]
func (h *Handler) DeleteNodeJoin(c *fiber.Ctx) error {
	id, err := strconv.ParseInt(c.Params("id"), 10, 64)
	if err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid id"})
	}
	join, err := h.db.GetNodeJoin(id)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if join == nil {
		return c.Status(404).JSON(fiber.Map{"error": "join not found"})
	}
	if join.Status == database.JoinRunning {
		return c.Status(409).JSON(fiber.Map{"error": "a node is joining with this command right now"})
	}
	if err := h.db.DeleteNodeJoin(id); err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(fiber.Map{"message": "join revoked"})
}

// lookupJoin finds a usable join for a token. On failure it returns the
// HTTP status and a message for the person running the script.
func (h *Handler) lookupJoin(token string) (*database.NodeJoin, int, string) {
	if !joinTokenPattern.MatchString(token) {
		return nil, 404, "This join command isn't valid. Copy it again from Docktrine."
	}
	join, err := h.db.GetNodeJoinByToken(token)
	if err != nil {
		logger.Error(err, "Failed to look up a node join")
		return nil, 500, "Docktrine couldn't read its database. Try again in a moment."
	}
	switch {
	case join == nil:
		return nil, 404, "This join command isn't valid, or was revoked."
	case join.Status == database.JoinJoined:
		return join, 409, fmt.Sprintf("This join command was already used: %s joined %s.",
			join.ServerName, join.UpdatedAt.Local().Format("Jan 2 at 15:04"))
	case join.Expired():
		return join, 410, "This join command expired (they last an hour)."
	}
	return join, 200, ""
}

// JoinScript serves the install script with the server and token filled
// in. It always answers with a script, even for a bad token: whatever it
// sends is piped straight into bash.
func (h *Handler) JoinScript(c *fiber.Ctx) error {
	token := c.Params("token")
	c.Set(fiber.HeaderContentType, "text/x-shellscript; charset=utf-8")
	c.Set(fiber.HeaderCacheControl, "no-store")

	// A used command still gets the script, which says so when it runs on
	// the node that joined
	join, status, message := h.lookupJoin(token)
	if status != 200 && status != 409 {
		return c.SendString(fmt.Sprintf(`#!/bin/sh
if [ -t 2 ]; then red=$(printf '\033[31;1m'); reset=$(printf '\033[0m'); else red=""; reset=""; fi
printf '\n%%s✗ %%s%%s\n  %%s\n\n' "$red" %s "$reset" %s >&2
exit 1
`, shellQuote(message), shellQuote("Get a new command in Docktrine: Nodes > Add node.")))
	}
	script := strings.Replace(scripts.InstallNode, `DOCKTRINE_URL=""`, `DOCKTRINE_URL=`+shellQuote(join.BaseURL), 1)
	script = strings.Replace(script, `JOIN_TOKEN=""`, `JOIN_TOKEN=`+shellQuote(token), 1)
	return c.SendString(script)
}

// JoinInfo tells the install script what to set up, as key=value lines.
func (h *Handler) JoinInfo(c *fiber.Ctx) error {
	c.Set(fiber.HeaderContentType, "text/plain; charset=utf-8")
	c.Set(fiber.HeaderCacheControl, "no-store")
	key, err := docker.GatewayPublicKey()
	if err != nil {
		return c.Status(500).SendString("error=" + err.Error() + "\n")
	}

	join, status, message := h.lookupJoin(c.Params("token"))
	if status != 200 {
		out := "error=" + message + "\n"
		if status == 409 {
			// Lets the script tell a re-run on the same machine apart
			out += "joined=" + join.ServerName + "\npublic_key=" + key + "\n"
		}
		return c.Status(status).SendString(out)
	}
	out := fmt.Sprintf("name=%s\nssh_user=%s\ningress_port=%d\npublic_key=%s\n",
		join.Name, JoinSSHUser, join.IngressPort, key)
	if join.Network {
		// The script starts the node's agent and checks the CIDR against
		// its routes before it calls back
		n, err := h.network.Ready()
		if err != nil {
			return c.Status(409).SendString("error=This command joins over Docktrine's WireGuard network, which isn't ready: " + err.Error() + "\n")
		}
		out += fmt.Sprintf("network=1\nnetwork_cidr=%s\nwg_image=%s\nwg_endpoint=%s:%d\n",
			n.CIDR, h.network.Image(), n.Endpoint, n.ListenPort)
	}
	return c.SendString(out)
}

// nodeReport is what the install script posts about the machine.
type nodeReport struct {
	hostname  string
	os        string
	sshPort   int
	preferred string
	addresses []string
	hostKeys  []string
	clientIP  string
	// Addresses where port 22 isn't the node's sshd: Tailscale SSH
	// answers there instead
	skip []string
	// The node's WireGuard public key, joining over the network
	wgKey string
}

// tailscaleSSHHint explains skipped addresses.
const tailscaleSSHHint = "Tailscale SSH is on for this machine, so its Tailscale addresses can't be used: SSH there reaches Tailscale, not this machine's SSH server." +
	" To join over Tailscale, turn it off with: sudo tailscale set --ssh=false, then run the command again."

func readNodeReport(c *fiber.Ctx) (*nodeReport, error) {
	args := c.Request().PostArgs()
	multi := func(key string) []string {
		var out []string
		for _, v := range args.PeekMulti(key) {
			if s := strings.TrimSpace(string(v)); s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	// Strings are copied: fasthttp reuses the request's buffers
	r := &nodeReport{
		hostname:  strings.TrimSpace(string(args.Peek("hostname"))),
		os:        strings.TrimSpace(string(args.Peek("os"))),
		preferred: strings.TrimSpace(string(args.Peek("preferred_address"))),
		addresses: multi("address"),
		hostKeys:  multi("host_key"),
		skip:      multi("skip_address"),
		clientIP:  middleware.ClientIP(c),
		sshPort:   22,
	}
	if p := strings.TrimSpace(string(args.Peek("ssh_port"))); p != "" {
		port, err := strconv.Atoi(p)
		if err != nil || port < 1 || port > 65535 {
			return nil, fmt.Errorf("invalid SSH port %q", p)
		}
		r.sshPort = port
	}
	if len(r.hostKeys) == 0 {
		return nil, fmt.Errorf("the node sent no SSH host keys (is openssh-server installed?)")
	}
	if len(r.hostKeys) > 10 || len(r.addresses) > 50 || len(r.skip) > 50 || len(r.hostname) > 253 || len(r.os) > 200 {
		return nil, fmt.Errorf("the node's report is too large")
	}
	if r.preferred != "" && !validAddress(r.preferred) {
		return nil, fmt.Errorf("--address must be an IP address or a host name")
	}
	return r, nil
}

// candidates are the addresses to try, best first. An address someone
// chose is the only one tried.
func (r *nodeReport) candidates(chosen string) []string {
	if chosen != "" {
		return []string{chosen}
	}
	if r.preferred != "" {
		return []string{r.preferred}
	}
	seen := map[string]bool{}
	for _, a := range r.skip {
		seen[a] = true
	}
	var out, last []string
	for _, a := range append([]string{r.clientIP}, r.addresses...) {
		if a == "" || seen[a] || !validAddress(a) {
			continue
		}
		seen[a] = true
		if ip := net.ParseIP(a); ip != nil && (ip.IsLoopback() || ip.IsLinkLocalUnicast()) {
			last = append(last, a)
			continue
		}
		out = append(out, a)
	}
	return append(out, last...)
}

// joinStream writes progress lines for the install script: "<kind> <text>".
type joinStream struct {
	mu sync.Mutex
	w  *bufio.Writer
}

func (s *joinStream) send(kind, format string, args ...any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	text := strings.ReplaceAll(fmt.Sprintf(format, args...), "\n", " ")
	fmt.Fprintf(s.w, "%s %s\n", kind, text)
	// A client that went away doesn't stop the join
	_ = s.w.Flush()
}

// Join godoc
// @Summary Join a node
// @Description Called by the install script on a new node. Streams progress as text lines.
// @Tags servers
// @Accept x-www-form-urlencoded
// @Produce plain
// @Param token path string true "Join token"
// @Router /join/{token} [post]
func (h *Handler) Join(c *fiber.Ctx) error {
	return h.join(c, false)
}

// JoinOverNetwork godoc
// @Summary Join a node over the WireGuard network
// @Description Called by the install script on a new node whose agent
// @Description (docktrine-wg) is running: public_key is its WireGuard key.
// @Description Streams progress as text lines, and the node's config as a
// @Description "config <base64 JSON>" line for the script to apply.
// @Tags servers
// @Accept x-www-form-urlencoded
// @Produce plain
// @Param token path string true "Join token"
// @Router /join/{token}/network [post]
func (h *Handler) JoinOverNetwork(c *fiber.Ctx) error {
	return h.join(c, true)
}

func (h *Handler) join(c *fiber.Ctx, overNetwork bool) error {
	// Recorded below, once the outcome is known
	middleware.AuditSkip(c)
	c.Set(fiber.HeaderContentType, "text/plain; charset=utf-8")
	c.Set(fiber.HeaderCacheControl, "no-store")
	c.Set("X-Accel-Buffering", "no")

	join, status, message := h.lookupJoin(c.Params("token"))
	if status != 200 {
		return c.Status(status).SendString("error " + message + "\n")
	}
	if join.Network != overNetwork {
		if join.Network {
			return c.Status(400).SendString("error This command joins over Docktrine's WireGuard network, and this script doesn't: run the command again to get the current script.\n")
		}
		return c.Status(400).SendString("error This join command isn't for the WireGuard network.\n")
	}
	report, err := readNodeReport(c)
	if err != nil {
		return c.Status(400).SendString("error " + err.Error() + "\n")
	}
	if overNetwork {
		report.wgKey = strings.TrimSpace(string(c.Request().PostArgs().Peek("public_key")))
		if err := wgnet.CheckKey(report.wgKey); err != nil {
			return c.Status(400).SendString("error The node's WireGuard key: " + err.Error() + "\n")
		}
	}
	if err := h.db.ClaimNodeJoin(join.ID); err != nil {
		if errors.Is(err, database.ErrJoinBusy) {
			return c.Status(409).SendString("error Another machine is joining with this command right now. Wait for it to finish, or get a new command.\n")
		}
		return c.Status(500).SendString("error " + err.Error() + "\n")
	}
	userAgent := c.Get(fiber.HeaderUserAgent)

	c.Context().SetBodyStreamWriter(func(w *bufio.Writer) {
		out := &joinStream{w: w}
		// Proxies close quiet connections; pulling the ingress image can
		// take a while
		done := make(chan struct{})
		go func() {
			t := time.NewTicker(10 * time.Second)
			defer t.Stop()
			for {
				select {
				case <-done:
					return
				case <-t.C:
					out.send("wait", "")
				}
			}
		}()

		var (
			server   *database.Server
			warnings []string
			err      error
		)
		if overNetwork {
			server, warnings, err = h.joinOverNetwork(join, report, out)
		} else {
			server, warnings, err = h.joinNode(join, report, out)
		}
		close(done)

		event := &database.AuditEvent{
			Actor:     "join by " + join.CreatedBy,
			Via:       "join",
			Action:    "server.join",
			Target:    "server:" + join.Name,
			IP:        report.clientIP,
			UserAgent: userAgent,
			Outcome:   database.AuditOK,
			Status:    200,
			Detail:    map[string]any{"join": join.ID, "hostname": report.hostname},
		}
		if server != nil {
			event.Target = "server:" + server.Name
			event.Detail["host"] = server.Host
		}
		if len(warnings) > 0 {
			event.Detail["warnings"] = warnings
		}
		if err != nil {
			event.Outcome = database.AuditFailed
			event.Status = 500
			event.Detail["error"] = err.Error()
			if ferr := h.db.FinishNodeJoin(join.ID, "", err.Error()); ferr != nil {
				logger.Error(ferr, "Failed to record a node join")
			}
			out.send("error", "%s", err.Error())
		} else {
			if ferr := h.db.FinishNodeJoin(join.ID, server.Name, ""); ferr != nil {
				logger.Error(ferr, "Failed to record a node join")
			}
			out.send("joined", "%s", server.Name)
		}
		if aerr := h.db.RecordAudit(event); aerr != nil {
			logger.Error(aerr, "Failed to write the audit log")
		}
	})
	return nil
}

// joinNode connects to the node, records it and starts its ingress. It
// returns warnings for problems that don't stop the node from working.
func (h *Handler) joinNode(join *database.NodeJoin, r *nodeReport, out *joinStream) (*database.Server, []string, error) {
	name, err := h.joinName(join, r)
	if err != nil {
		return nil, nil, err
	}

	candidates := r.candidates(join.Address)
	if len(candidates) == 0 {
		if len(r.skip) > 0 {
			return nil, nil, errors.New(tailscaleSSHHint)
		}
		return nil, nil, fmt.Errorf("the node sent no addresses Docktrine could try; run the script with --address <ip or hostname>")
	}
	if len(r.skip) > 0 && join.Address == "" && r.preferred == "" {
		out.send("info", "Skipping %s: Tailscale SSH answers there, not this machine's SSH server", strings.Join(r.skip, ", "))
	}

	out.send("step", "Connecting to the node over SSH")
	var (
		chosen   string
		server   *database.Server
		failures []string
	)
	for _, addr := range candidates {
		s := &database.Server{
			Name: name,
			Host: docker.SSHURL(JoinSSHUser, addr, r.sshPort),
		}
		if err := h.probeNode(s, addr, r); err != nil {
			out.send("info", "%s: %s", addr, err.Error())
			failures = append(failures, addr+": "+err.Error())
			continue
		}
		chosen, server = addr, s
		break
	}
	if server == nil {
		hint := "Make sure the gateway can reach this machine's SSH port " + strconv.Itoa(r.sshPort) +
			" (firewall, security group), or run the script with --address <the address the gateway should use>." +
			" If the firewall rules were made for the wrong address, run it with --firewall-from <the gateway's IP>."
		if len(r.skip) > 0 {
			hint += " " + tailscaleSSHHint
		}
		if len(candidates) == 1 {
			return nil, nil, fmt.Errorf("Docktrine couldn't connect to %s. %s", candidates[0], hint)
		}
		return nil, nil, fmt.Errorf("Docktrine couldn't connect to any of the node's addresses. %s", hint)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	cli, err := docker.Connect(server)
	if err == nil {
		info, ierr := cli.Info(ctx)
		cli.Close()
		if ierr == nil {
			out.send("ok", "Connected to %s@%s: Docker %s, %d CPUs, %s of memory",
				JoinSSHUser, chosen, info.ServerVersion, info.NCPU, humanBytes(info.MemTotal))
			server.Description = strings.TrimSpace(info.OperatingSystem)
		}
	}
	cancel()
	if r.hostname != "" && !strings.EqualFold(r.hostname, name) {
		if server.Description != "" {
			server.Description = r.hostname + ", " + server.Description
		} else {
			server.Description = r.hostname
		}
	}

	server.IngressHost = chosen
	server.IngressPort = join.IngressPort
	existing, err := h.db.GetServerByName(name)
	if err != nil {
		return nil, nil, err
	}
	if existing != nil && existing.Host != server.Host && !sameNode(existing, r) {
		return nil, nil, fmt.Errorf("there's already a node named %s at %s; remove it in Docktrine or get a command with another name", name, existing.Host)
	}
	if existing != nil {
		// Running the same command again after an earlier attempt added
		// the node, or rejoining a reinstalled node, updates it
		existing.Host = server.Host
		existing.IngressHost = server.IngressHost
		existing.IngressPort = server.IngressPort
		if existing.Description == "" {
			existing.Description = server.Description
		}
		if err := h.db.UpdateServer(existing); err != nil {
			return nil, nil, err
		}
		server = existing
		out.send("ok", "Updated the node %s in Docktrine", name)
	} else {
		if err := h.db.CreateServer(server); err != nil {
			return nil, nil, err
		}
		out.send("ok", "Added the node %s to Docktrine", name)
	}

	var warnings []string
	out.send("step", "Starting the ingress on port %d (Docktrine pulls Traefik the first time)", join.IngressPort)
	if err := h.deployer.InstallIngress(server, deploy.IngressOptions{Port: join.IngressPort}); err != nil {
		fix := fmt.Sprintf("Fix it, then install it again under Nodes > %s > Ingress.", name)
		if text := err.Error(); strings.Contains(text, "port is already allocated") || strings.Contains(text, "address already in use") {
			fix = fmt.Sprintf("Something else uses port %d: pick another under Nodes > %s > Ingress.", join.IngressPort, name)
		}
		msg := fmt.Sprintf("The ingress didn't start: %v. %s", err, fix)
		out.send("warn", "%s", msg)
		warnings = append(warnings, msg)
		return server, warnings, nil
	}
	out.send("ok", "The ingress is running on port %d", join.IngressPort)

	// Traefik takes a moment to listen after its container starts
	target := net.JoinHostPort(chosen, strconv.Itoa(join.IngressPort))
	var conn net.Conn
	for deadline := time.Now().Add(15 * time.Second); ; {
		if conn, err = net.DialTimeout("tcp", target, 3*time.Second); err == nil || time.Now().After(deadline) {
			break
		}
		time.Sleep(time.Second)
	}
	if err != nil {
		msg := fmt.Sprintf("Docktrine can't reach %s, so app hostnames won't work yet. Allow the gateway through this node's firewall on port %d (rerun the script with --firewall-from <the gateway's IP>), or through its cloud security group.", target, join.IngressPort)
		out.send("warn", "%s", msg)
		warnings = append(warnings, msg)
	} else {
		conn.Close()
		out.send("ok", "The gateway reaches the ingress at %s", target)
	}
	return server, warnings, nil
}

// joinName is the join's name, or one made from the node's hostname.
func (h *Handler) joinName(join *database.NodeJoin, r *nodeReport) (string, error) {
	if join.Name != "" {
		return join.Name, nil
	}
	base := strings.ToLower(r.hostname)
	base, _, _ = strings.Cut(base, ".")
	base = regexp.MustCompile(`[^a-z0-9-]+`).ReplaceAllString(base, "-")
	base = strings.Trim(base, "-")
	if len(base) > 50 {
		base = base[:50]
	}
	if base == "" || base == "localhost" {
		base = "node"
	}
	for i := 1; i < 100; i++ {
		name := base
		if i > 1 {
			name = fmt.Sprintf("%s-%d", base, i)
		}
		existing, err := h.db.GetServerByName(name)
		if err != nil {
			return "", err
		}
		// A server at one of this node's addresses is this node joining
		// again
		if existing == nil || sameNode(existing, r) {
			return name, nil
		}
	}
	return "", fmt.Errorf("couldn't find a free name for %s; give the node a name in Docktrine", base)
}

func sameNode(s *database.Server, r *nodeReport) bool {
	for _, a := range append([]string{r.preferred, r.clientIP}, r.addresses...) {
		if a != "" && s.Host == docker.SSHURL(JoinSSHUser, a, r.sshPort) {
			return true
		}
	}
	return false
}

// probeNode trusts the node's host keys for addr and checks Docktrine can
// sign in and use Docker there. On failure it forgets the keys again.
func (h *Handler) probeNode(s *database.Server, addr string, r *nodeReport) error {
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(addr, strconv.Itoa(r.sshPort)), 4*time.Second)
	if err != nil {
		return fmt.Errorf("port %d doesn't answer", r.sshPort)
	}
	conn.Close()

	if err := docker.TrustHostKeys(addr, r.sshPort, r.hostKeys); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cli, err := docker.Connect(s)
	if err == nil {
		_, err = cli.Ping(ctx)
		cli.Close()
	}
	if err != nil {
		docker.TrustHostKeys(addr, r.sshPort, nil)
		return explainSSHError(err)
	}
	return nil
}

// explainSSHError turns what ssh printed into what to do about it.
func explainSSHError(err error) error {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "Host key verification failed"), strings.Contains(msg, "REMOTE HOST IDENTIFICATION HAS CHANGED"):
		return fmt.Errorf("a different machine answered there (its SSH host key doesn't match)")
	case strings.Contains(msg, "Permission denied"):
		return fmt.Errorf("SSH refused Docktrine's key for %s (check AllowUsers/AllowGroups in sshd_config)", JoinSSHUser)
	case strings.Contains(msg, "permission denied while trying to connect to the Docker daemon"):
		return fmt.Errorf("%s can't use Docker (not in the docker group?)", JoinSSHUser)
	case strings.Contains(msg, "docker: command not found"), strings.Contains(msg, "docker: not found"):
		return fmt.Errorf("Docker isn't on %s's PATH", JoinSSHUser)
	case strings.Contains(msg, "timed out"), strings.Contains(msg, "deadline exceeded"):
		return fmt.Errorf("SSH timed out")
	}
	if len(msg) > 200 {
		msg = msg[:200] + "…"
	}
	return errors.New(msg)
}

func validAddress(a string) bool {
	if net.ParseIP(a) != nil {
		return true
	}
	return len(a) <= 253 && regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]*[A-Za-z0-9])?$`).MatchString(a)
}

func principalName(c *fiber.Ctx) string {
	p := middleware.GetPrincipal(c)
	switch {
	case p == nil:
		return ""
	case p.User != nil:
		return p.User.Username
	case p.Key != nil:
		return p.Key.Name
	}
	return ""
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func humanBytes(n int64) string {
	const gb = 1 << 30
	if n >= gb {
		return fmt.Sprintf("%.1f GB", float64(n)/gb)
	}
	return fmt.Sprintf("%d MB", n>>20)
}

// joinOverNetwork adds a node whose agent dials out to the gateway: it
// gets an address, its config goes back to the script to apply, and
// Docktrine reaches its SSH and Docker over the tunnel. The node opens no
// port. On failure the node is removed again.
func (h *Handler) joinOverNetwork(join *database.NodeJoin, r *nodeReport, out *joinStream) (*database.Server, []string, error) {
	ctx := context.Background()
	if _, err := h.network.Ready(); err != nil {
		return nil, nil, fmt.Errorf("Docktrine's WireGuard network isn't ready: %w", err)
	}
	name, err := h.joinName(join, r)
	if err != nil {
		return nil, nil, err
	}
	if existing, err := h.db.GetServerByName(name); err != nil {
		return nil, nil, err
	} else if existing != nil {
		return nil, nil, fmt.Errorf("there's already a node named %s; remove it in Docktrine or get a command with another name", name)
	}

	// The host points at the node's address once it has one (AddNode)
	server := &database.Server{
		Name:        name,
		Host:        docker.SSHURL(JoinSSHUser, "joining.invalid", r.sshPort),
		IngressPort: join.IngressPort,
	}
	if r.hostname != "" && !strings.EqualFold(r.hostname, name) {
		server.Description = r.hostname
	}
	if err := h.db.CreateServer(server); err != nil {
		return nil, nil, err
	}
	fail := func(err error) (*database.Server, []string, error) {
		if e := h.network.DropNode(ctx, server); e != nil {
			logger.Warn("WireGuard: " + e.Error())
		}
		if e := h.db.DeleteServer(server.Name); e != nil {
			logger.Error(e, "Failed to remove a node whose join failed")
		}
		return nil, nil, err
	}

	member, config, err := h.network.AddNode(ctx, server, r.wgKey, "", r.hostKeys)
	if err != nil {
		return fail(err)
	}
	out.send("ok", "This node is %s on Docktrine's WireGuard network", member.Address)
	b, err := json.Marshal(config)
	if err != nil {
		return fail(err)
	}
	out.send("config", "%s", base64.StdEncoding.EncodeToString(b))

	out.send("step", "Waiting for the tunnel to the gateway")
	if err := h.network.WaitForNode(ctx, member, r.sshPort); err != nil {
		return fail(err)
	}
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	cli, err := docker.Connect(server)
	if err == nil {
		var info system.Info
		info, err = cli.Info(cctx)
		cli.Close()
		if err == nil {
			out.send("ok", "Connected to %s@%s over WireGuard: Docker %s, %d CPUs, %s of memory",
				JoinSSHUser, member.Address, info.ServerVersion, info.NCPU, humanBytes(info.MemTotal))
			if osName := strings.TrimSpace(info.OperatingSystem); osName != "" {
				if server.Description != "" {
					server.Description += ", " + osName
				} else {
					server.Description = osName
				}
			}
		}
	}
	cancel()
	if err != nil {
		return fail(fmt.Errorf("Docker over the network: %w", explainSSHError(err)))
	}
	if err := h.db.UpdateServer(server); err != nil {
		return fail(err)
	}
	out.send("ok", "Added the node %s to Docktrine", name)

	var warnings []string
	if msg, err := h.closeNewNode(ctx, server); err != nil {
		msg := fmt.Sprintf("The node's own ports stay open to its containers: %v. Close them later: docktrine nodes host-ports %s close", err, name)
		out.send("warn", "%s", msg)
		warnings = append(warnings, msg)
	} else {
		out.send("ok", "%s", msg)
	}
	out.send("step", "Starting the ingress on port %d (Docktrine pulls Traefik the first time)", join.IngressPort)
	if err := h.deployer.InstallIngress(server, deploy.IngressOptions{Port: join.IngressPort}); err != nil {
		msg := fmt.Sprintf("The ingress didn't start: %v. Fix it, then install it again under Nodes > %s > Ingress.", err, name)
		out.send("warn", "%s", msg)
		warnings = append(warnings, msg)
		return server, warnings, nil
	}
	out.send("ok", "The ingress is running on port %d; the gateway reaches it at %s over WireGuard", join.IngressPort, member.Address)
	return server, warnings, nil
}
