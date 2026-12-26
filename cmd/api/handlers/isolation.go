package handlers

import (
	"context"
	"strconv"
	"time"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/isolation"
	"github.com/Zeptile/docktrine/internal/links"
	"github.com/Zeptile/docktrine/internal/wgnet"
	"github.com/Zeptile/docktrine/internal/wgnet/hub"
	"github.com/gofiber/fiber/v2"
)

// IsolationRequest turns a node's isolation on or off.
type IsolationRequest struct {
	On *bool `json:"on"`
}

// IsolationResult is what turning isolation on or off did.
type IsolationResult struct {
	Node     string `json:"node"`
	Isolated bool   `json:"isolated"`
	deploy.IsolationChange
	// Nodes whose rules were pushed (the node itself, for apps' old
	// private routes)
	Pushed []string `json:"pushed"`
}

// IsolationReport godoc
// @Summary Who talks to whom on a node, before isolation
// @Description Samples the node's connections for a few seconds (through
// @Description its WireGuard agent) and lists the apps that talk to each
// @Description other outside declared links, over the network all apps on
// @Description the node share or an app's old private route, with the
// @Description private: and uses: lines that would declare them; and the
// @Description environments to deploy again before isolation goes on.
// @Tags nodes
// @Produce json
// @Param name path string true "Node name"
// @Param seconds query int false "How long to sample, 1 to 60 (10)"
// @Success 200 {object} isolation.Report
// @Router /nodes/{name}/isolation [get]
func (h *Handler) IsolationReport(c *fiber.Ctx) error {
	server, err := h.db.GetServerByName(c.Params("name"))
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if server == nil {
		return c.Status(404).JSON(fiber.Map{"error": "node not found"})
	}
	seconds := 10
	if s := c.Query("seconds"); s != "" {
		if seconds, err = strconv.Atoi(s); err != nil || seconds < 1 || seconds > 60 {
			return c.Status(400).JSON(fiber.Map{"error": "seconds must be 1 to 60"})
		}
	}
	ctx, cancel := context.WithTimeout(c.UserContext(), time.Minute)
	containers, err := deploy.NodeContainers(ctx, server)
	cancel()
	if err != nil {
		return c.Status(502).JSON(fiber.Map{"error": "listing the node's containers: " + err.Error()})
	}
	in := isolation.Input{Node: server.Name, Isolated: server.Isolated, Containers: containers}
	var sampleErr error
	if h.network != nil {
		var sample *wgnet.Sample
		sample, sampleErr = h.network.Sample(c.UserContext(), server, seconds)
		if sampleErr == nil {
			in.Flows, in.Seconds = sample.Flows, seconds
		}
	}
	if in.Links, err = h.db.ListLinks(); err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if in.Gateway, in.Routes, err = h.privateAppRoutes(); err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	report := isolation.Build(in)
	if sampleErr != nil && sampleErr != hub.ErrNotMember {
		report.Warnings = append(report.Warnings, "sampling: "+sampleErr.Error())
	}
	return c.JSON(report)
}

// privateAppRoutes are the gateway's address on the network and the apps'
// old private routes there, with the environment each routes to.
func (h *Handler) privateAppRoutes() (string, []isolation.Route, error) {
	n, err := h.db.GetNetwork()
	if err != nil || n == nil {
		return "", []isolation.Route{}, err
	}
	p, err := wgnet.ParseCIDR(n.CIDR)
	if err != nil {
		return "", nil, err
	}
	routes, err := hub.PrivateAppRoutes(h.db)
	if err != nil {
		return "", nil, err
	}
	envs, err := h.db.ListEnvironments()
	if err != nil {
		return "", nil, err
	}
	byID := map[int64]*database.Environment{}
	for i := range envs {
		byID[envs[i].ID] = &envs[i]
	}
	out := []isolation.Route{}
	for _, r := range routes {
		if r.EnvironmentID == nil || byID[*r.EnvironmentID] == nil {
			continue
		}
		e := byID[*r.EnvironmentID]
		out = append(out, isolation.Route{Name: r.Name, Protocol: r.Kind, Port: r.ListenPort,
			Ref: links.Ref{App: e.App, Environment: e.Name}})
	}
	return wgnet.At(p, wgnet.GatewayOffset).String(), out, nil
}

// SetIsolation godoc
// @Summary Turn a node's isolation on or off
// @Description On: the node's apps leave the network they all share, with
// @Description no restart, so they reach other apps only by declared links
// @Description (private: and uses:), and its containers may no longer open
// @Description apps' old private routes. Off puts them back. Environments
// @Description deployed before networks per environment stay on the
// @Description shared network and are listed to deploy again. New nodes
// @Description start with it on.
// @Tags nodes
// @Accept json
// @Produce json
// @Param name path string true "Node name"
// @Param body body IsolationRequest true "{\"on\": true}"
// @Success 200 {object} IsolationResult
// @Router /nodes/{name}/isolation [put]
func (h *Handler) SetIsolation(c *fiber.Ctx) error {
	server, err := h.db.GetServerByName(c.Params("name"))
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if server == nil {
		return c.Status(404).JSON(fiber.Map{"error": "node not found"})
	}
	var req IsolationRequest
	if err := c.BodyParser(&req); err != nil || req.On == nil {
		return c.Status(400).JSON(fiber.Map{"error": `body must be {"on": true} or {"on": false}`})
	}
	on := *req.On
	middleware.AuditDetail(c, "before", onOff(server.Isolated))
	middleware.AuditDetail(c, "after", onOff(on))
	// The switch first: deploys from now on follow it
	if err := h.db.SetServerIsolated(server.Name, on); err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	server.Isolated = on
	ctx, cancel := context.WithTimeout(c.UserContext(), time.Minute)
	change, err := deploy.SetIsolation(ctx, server, on)
	cancel()
	if err != nil {
		return c.Status(502).JSON(fiber.Map{"error": "isolation is " + onOff(on) + " but the node's containers weren't moved: " + err.Error()})
	}
	out := IsolationResult{Node: server.Name, Isolated: on, IsolationChange: *change, Pushed: []string{}}
	if h.network != nil {
		ctx, cancel := context.WithTimeout(c.UserContext(), linkSync)
		pushed, err := h.network.SyncServices(ctx)
		cancel()
		out.Pushed = append(out.Pushed, pushed...)
		if err != nil {
			out.Warnings = append(out.Warnings, "the rules weren't pushed everywhere ("+err.Error()+"); they're pushed again shortly")
		}
	}
	return c.JSON(out)
}

func onOff(on bool) string {
	if on {
		return "on"
	}
	return "off"
}
