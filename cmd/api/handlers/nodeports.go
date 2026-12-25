package handlers

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/nodeports"
	"github.com/Zeptile/docktrine/internal/wgnet"
	"github.com/Zeptile/docktrine/internal/wgnet/hub"
	"github.com/gofiber/fiber/v2"
)

// NodePortsReport godoc
// @Summary Who connects to a node's own ports
// @Description Samples the node's connections for a few seconds (through
// @Description its WireGuard agent) and lists which app, or other
// @Description container, opened which of the node's own ports, with the
// @Description host_ports: lines that would declare them. Ports that
// @Description containers publish count only when Docker passes them
// @Description through the node, as for a client on the container's own
// @Description network. Nothing is blocked.
// @Tags nodes
// @Produce json
// @Param name path string true "Node name"
// @Param seconds query int false "How long to sample, 1 to 60 (10)"
// @Success 200 {object} nodeports.Report
// @Router /nodes/{name}/host-ports [get]
func (h *Handler) NodePortsReport(c *fiber.Ctx) error {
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
	in := nodeports.Input{Node: server.Name}
	if err := h.nodeAddresses(server, &in); err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if in.Before, err = runningContainers(c.UserContext(), server); err != nil {
		return c.Status(502).JSON(fiber.Map{"error": "listing the node's containers: " + err.Error()})
	}
	var sample *wgnet.Sample
	sampleErr := error(hub.ErrNotMember)
	if h.network != nil {
		sample, sampleErr = h.network.Sample(c.UserContext(), server, seconds)
	}
	warning := ""
	switch {
	case errors.Is(sampleErr, hub.ErrNotMember):
		warning = "connections weren't sampled: it takes the node's agent, and the node isn't on the WireGuard network"
	case sampleErr != nil:
		warning = "connections weren't sampled: " + sampleErr.Error()
	case sample.NodeError != "":
		warning = "connections weren't sampled: the node can't do it (" + sample.NodeError + ")"
	case sample.Node == nil:
		warning = "connections weren't sampled: the node's agent is older than this report. Docktrine upgrades it the next time it sends the node its config"
	default:
		in.Seconds, in.Flows = seconds, sample.Node
		// Again: a deploy may have replaced some meanwhile
		if in.After, err = runningContainers(c.UserContext(), server); err != nil {
			return c.Status(502).JSON(fiber.Map{"error": "listing the node's containers: " + err.Error()})
		}
	}
	report := nodeports.Build(in)
	if warning != "" {
		report.Warnings = append(report.Warnings, warning)
	}
	return c.JSON(report)
}

func runningContainers(ctx context.Context, server *database.Server) ([]nodeports.Container, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	return deploy.RunningContainers(ctx, server)
}

// nodeAddresses fills in the network and the machines' addresses on it, to
// tell them from private services'.
func (h *Handler) nodeAddresses(server *database.Server, in *nodeports.Input) error {
	n, err := h.db.GetNetwork()
	if err != nil || n == nil {
		return err
	}
	if in.Network, err = wgnet.ParseCIDR(n.CIDR); err != nil {
		return err
	}
	in.Machines = []string{wgnet.At(in.Network, wgnet.GatewayOffset).String()}
	member, err := h.db.GetNetworkMemberByServer(server.ID)
	if err != nil || member == nil {
		return err
	}
	in.Machines = append(in.Machines, member.Address)
	return nil
}
