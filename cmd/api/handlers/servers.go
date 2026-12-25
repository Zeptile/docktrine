package handlers

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/docker"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/docker/docker/api/types/filters"
	"github.com/gofiber/fiber/v2"
)

// ListServers godoc
// @Summary List all nodes
// @Description Get a list of all nodes, the compute machines apps run on
// @Tags nodes
// @Accept json
// @Produce json
// @Success 200 {array} database.Server
// @Failure 500 {object} interface{}
// @Router /nodes [get]
func (h *Handler) ListServers(c *fiber.Ctx) error {
	servers, err := h.db.GetServers()
	if err != nil {
		logger.Error(err, "Failed to list nodes")
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	p := middleware.GetPrincipal(c)
	visible := []database.Server{}
	for _, s := range servers {
		if canSeeServer(p, s.Name) {
			visible = append(visible, s)
		}
	}
	return c.JSON(visible)
}

// GetServer godoc
// @Summary Get node details
// @Description Get details of a specific node by name
// @Tags nodes
// @Accept json
// @Produce json
// @Param name path string true "Node name"
// @Success 200 {object} database.Server
// @Failure 404 {object} interface{}
// @Failure 500 {object} interface{}
// @Router /nodes/{name} [get]
func (h *Handler) GetServer(c *fiber.Ctx) error {
	name := c.Params("name")
	server, err := h.db.GetServerByName(name)
	if err != nil {
		logger.Error(err, "Failed to get node")
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if server == nil {
		return c.Status(404).JSON(fiber.Map{"error": "node not found"})
	}
	return c.JSON(server)
}

// CreateServer godoc
// @Summary Create a new node
// @Description Create a new Docker node configuration
// @Tags nodes
// @Accept json
// @Produce json
// @Param node body database.Server true "Node configuration"
// @Success 201 {object} database.Server
// @Failure 400 {object} interface{}
// @Failure 500 {object} interface{}
// @Router /nodes [post]
func (h *Handler) CreateServer(c *fiber.Ctx) error {
	var server database.Server
	if err := c.BodyParser(&server); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid request body"})
	}

	if server.Name == "" || server.Host == "" {
		return c.Status(400).JSON(fiber.Map{"error": "name and host are required"})
	}

	if err := docker.CheckHost(server.Host); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	}

	// Check if server already exists
	existing, err := h.db.GetServerByName(server.Name)
	if err != nil {
		logger.Error(err, "Failed to check node existence")
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if existing != nil {
		return c.Status(400).JSON(fiber.Map{"error": "node with this name already exists"})
	}

	if err := h.db.CreateServer(&server); err != nil {
		logger.Error(err, "Failed to create node")
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}

	return c.Status(201).JSON(server)
}

// DeleteServer godoc
// @Summary Delete a node
// @Description Delete a node configuration by name
// @Tags nodes
// @Accept json
// @Produce json
// @Param name path string true "Node name"
// @Success 200 {object} interface{}
// @Failure 404 {object} interface{}
// @Failure 500 {object} interface{}
// @Router /nodes/{name} [delete]
func (h *Handler) DeleteServer(c *fiber.Ctx) error {
	name := c.Params("name")

	exists, err := h.db.GetServerByName(name)
	if err != nil {
		logger.Error(err, "Failed to check node existence")
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if exists == nil {
		return c.Status(404).JSON(fiber.Map{"error": "node not found"})
	}

	// A node on the WireGuard network leaves it first: its agent stops and
	// its peer goes from the gateway (no Docker call for other nodes)
	if h.network != nil {
		if err := h.network.DropNode(c.UserContext(), exists); err != nil {
			logger.Warn("WireGuard: " + err.Error())
		}
	}
	if err := h.db.DeleteServer(name); err != nil {
		logger.Error(err, "Failed to delete node")
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}

	return c.JSON(fiber.Map{"message": "node deleted successfully"})
}

// UpdateServer godoc
// @Summary Update a node
// @Description Update host, description, default flag and ingress settings
// @Tags nodes
// @Accept json
// @Produce json
// @Param name path string true "Node name"
// @Param node body database.Server true "Node configuration"
// @Success 200 {object} database.Server
// @Router /nodes/{name} [put]
func (h *Handler) UpdateServer(c *fiber.Ctx) error {
	name := c.Params("name")
	server, err := h.db.GetServerByName(name)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if server == nil {
		return c.Status(404).JSON(fiber.Map{"error": "node not found"})
	}

	before := *server
	if err := c.BodyParser(server); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid request body"})
	}
	server.Name = name
	if server.Host == "" {
		return c.Status(400).JSON(fiber.Map{"error": "host is required"})
	}
	if server.Host != before.Host {
		if err := docker.CheckHost(server.Host); err != nil {
			return c.Status(400).JSON(fiber.Map{"error": err.Error()})
		}
	}
	// Whoever manages one node would manage another by pointing this one at
	// it, the gateway included
	moved := server.Host != before.Host || server.IngressHost != before.IngressHost ||
		server.IngressPort != before.IngressPort || server.IsDefault != before.IsDefault
	if p := middleware.GetPrincipal(c); moved && (p == nil || !p.Access.CanGlobally(access.ServersManage)) {
		return c.Status(403).JSON(fiber.Map{
			"error":      fmt.Sprintf("Changing where a node is, or which one is the default, needs the %q permission everywhere", access.ServersManage),
			"permission": access.ServersManage,
		})
	}

	if err := h.db.UpdateServer(server); err != nil {
		logger.Error(err, "Failed to update node")
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	// On the WireGuard network, the node's firewall lets the gateway in on
	// the ingress port it knows, and Docktrine on SSH's: it has to hear of
	// new ones. Nothing happens for other nodes
	if h.network != nil && (server.Host != before.Host || server.IngressHost != before.IngressHost || server.IngressPort != before.IngressPort) {
		if err := h.network.ApplyNodeAccess(c.UserContext(), server); err != nil {
			if e := h.db.UpdateServer(&before); e != nil {
				logger.Error(e, "Failed to put a node back")
			}
			return c.Status(502).JSON(fiber.Map{"error": fmt.Sprintf("nothing was changed: %s's firewall on the network couldn't be updated: %v", name, err)})
		}
	}
	updated, err := h.db.GetServerByName(name)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(updated)
}

type labelsRequest struct {
	// Replaces every label when given
	Labels map[string]string `json:"labels"`
	// Otherwise these are added or changed, and these removed
	Set    map[string]string `json:"set"`
	Remove []string          `json:"remove"`
}

// SetServerLabels godoc
// @Summary Set a node's labels
// @Description Labels place replicas: an environment's placement.labels only schedules onto nodes that have them. Give labels to replace them all, or set and remove to change some. With dry_run, nothing changes.
// @Tags nodes
// @Accept json
// @Produce json
// @Param name path string true "Node name"
// @Param dry_run query bool false "Only say what would change"
// @Param body body labelsRequest true "Labels"
// @Success 200 {object} interface{}
// @Router /nodes/{name}/labels [put]
func (h *Handler) SetServerLabels(c *fiber.Ctx) error {
	server, err := h.db.GetServerByName(c.Params("name"))
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if server == nil {
		return c.Status(404).JSON(fiber.Map{"error": "node not found"})
	}
	var req labelsRequest
	if err := c.BodyParser(&req); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid request body"})
	}
	labels := map[string]string{}
	if req.Labels != nil {
		labels = req.Labels
	} else {
		for k, v := range server.Labels {
			labels[k] = v
		}
		for _, k := range req.Remove {
			delete(labels, k)
		}
		for k, v := range req.Set {
			labels[k] = v
		}
	}
	if err := manifest.ValidateLabels(labels); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	}
	result := fiber.Map{"node": server.Name, "before": server.Labels, "labels": labels}
	if c.QueryBool("dry_run") {
		result["dry_run"] = true
		return c.JSON(result)
	}
	if err := h.db.SetServerLabels(server.Name, labels); err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(result)
}

// InstallIngress godoc
// @Summary Install the node ingress
// @Description (Re)create the Traefik container that routes gateway traffic to apps by hostname, and docktrine-socket, the filter it reaches Docker through. If the filter doesn't come up, the ingress stays as it was.
// @Tags nodes
// @Accept json
// @Produce json
// @Param name path string true "Node name"
// @Success 200 {object} interface{}
// @Router /nodes/{name}/ingress [post]
func (h *Handler) InstallIngress(c *fiber.Ctx) error {
	server, err := h.db.ResolveServer(c.Params("name"))
	if err != nil {
		return c.Status(404).JSON(fiber.Map{"error": err.Error()})
	}

	var opts deploy.IngressOptions
	if err := c.BodyParser(&opts); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid request body"})
	}

	if err := h.deployer.InstallIngress(server, opts); err != nil {
		logger.Error(err, "Failed to install ingress")
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(fiber.Map{
		"message": fmt.Sprintf("ingress running on %s, port %d", server.Name, opts.Port),
	})
}

// ServerHealth godoc
// @Summary Node health
// @Description Docker daemon info and ingress status for a node. ingress_socket is how the ingress reaches Docker: filtered (through docktrine-socket, which only answers what it needs), direct (Docker's own socket, until the ingress is installed again), stopped (the filter isn't running, so new containers get no routes) or unknown; empty without an ingress. ingress_port and ingress_bind are how it's published, to install it again the same way.
// @Tags nodes
// @Produce json
// @Param name path string true "Node name"
// @Success 200 {object} interface{}
// @Router /nodes/{name}/health [get]
func (h *Handler) ServerHealth(c *fiber.Ctx) error {
	server, err := h.db.ResolveServer(c.Params("name"))
	if err != nil {
		return c.Status(404).JSON(fiber.Map{"error": err.Error()})
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	cli, err := docker.Connect(server)
	if err != nil {
		return c.JSON(fiber.Map{"reachable": false, "error": err.Error()})
	}
	defer cli.Close()

	info, err := cli.Info(ctx)
	if err != nil {
		return c.JSON(fiber.Map{"reachable": false, "error": err.Error()})
	}

	ingress := deploy.InspectIngress(ctx, cli)

	return c.JSON(fiber.Map{
		"reachable":          true,
		"server_version":     info.ServerVersion,
		"os":                 info.OperatingSystem,
		"platform":           dockerPlatform(info.OSType, info.Architecture),
		"cpus":               info.NCPU,
		"memory_bytes":       info.MemTotal,
		"containers":         info.Containers,
		"containers_running": info.ContainersRunning,
		"images":             info.Images,
		"ingress":            ingress.Status,
		"ingress_socket":     ingress.Socket,
		"ingress_port":       ingress.Binding.Port,
		"ingress_bind":       ingress.Binding.Bind(),
		"warnings":           exposureWarnings(info.Warnings),
	})
}

// exposureWarnings are the ones Docker gives about its API being open to the
// network: whoever reaches it is root on the node.
func exposureWarnings(warnings []string) []string {
	out := []string{}
	for _, w := range warnings {
		if strings.Contains(strings.ToLower(w), "api is accessible on") {
			out = append(out, strings.TrimSpace(strings.TrimPrefix(w, "WARNING:")))
		}
	}
	return out
}

// PruneServer godoc
// @Summary Prune unused images
// @Description Remove dangling images, and with all=true every image not used by a container
// @Tags nodes
// @Produce json
// @Param name path string true "Node name"
// @Param all query bool false "Remove all unused images, not just dangling ones"
// @Success 200 {object} interface{}
// @Router /nodes/{name}/prune [post]
func (h *Handler) PruneServer(c *fiber.Ctx) error {
	server, err := h.db.ResolveServer(c.Params("name"))
	if err != nil {
		return c.Status(404).JSON(fiber.Map{"error": err.Error()})
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	cli, err := docker.Connect(server)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	defer cli.Close()

	args := filters.NewArgs()
	if c.QueryBool("all", false) {
		args.Add("dangling", "false")
	}
	report, err := cli.ImagesPrune(ctx, args)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(fiber.Map{
		"images_deleted":  len(report.ImagesDeleted),
		"space_reclaimed": report.SpaceReclaimed,
	})
}

// dockerPlatform turns Docker's OS and architecture (x86_64, aarch64) into
// a build platform such as linux/amd64.
func dockerPlatform(os, arch string) string {
	switch arch {
	case "x86_64", "amd64":
		arch = "amd64"
	case "aarch64", "arm64":
		arch = "arm64"
	case "armv7l":
		arch = "arm/v7"
	}
	if os == "" {
		os = "linux"
	}
	return os + "/" + arch
}
