package handlers

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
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
// @Description network. With the ports closed (closed), it lists what was
// @Description refused too, and open says why a connection isn't cut off.
// @Description Making the report blocks nothing.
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
	if err := h.nodeStaysOpen(c.UserContext(), server, &in); err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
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
		warning = "connections weren't sampled: the node's agent is older than this report. Docktrine upgrades it the next time it sends the node its config, as docktrine nodes host-ports " + server.Name + " open does, which changes nothing else"
	default:
		in.Seconds, in.Flows, in.Refused = seconds, sample.Node, sample.Refused
		in.Bridged, in.Resolvers = sample.Flows, sample.Resolvers
		// Again: a deploy may have replaced some meanwhile
		if in.After, err = runningContainers(c.UserContext(), server); err != nil {
			return c.Status(502).JSON(fiber.Map{"error": "listing the node's containers: " + err.Error()})
		}
	}
	report := nodeports.Build(in)
	if warning != "" {
		report.Warnings = append(report.Warnings, warning)
	}
	if server.PortsClosed {
		// What it should be isn't what it is
		state, err := h.network.NodePortsState(c.UserContext(), server)
		switch {
		case err != nil:
			report.Warnings = append(report.Warnings, "the ports are to be closed, but whether they are isn't known: "+err.Error())
		case state != "closed":
			report.Warnings = append(report.Warnings, "the ports are to be closed, but the node has them open: Docktrine closes them the next time it reaches the node's agent")
		}
	}
	return c.JSON(report)
}

// nodeStaysOpen fills in what closing the node's ports leaves open.
func (h *Handler) nodeStaysOpen(ctx context.Context, server *database.Server, in *nodeports.Input) error {
	in.Closed = server.PortsClosed
	if h.network == nil {
		return nil
	}
	var err error
	if in.Declared, err = h.network.HostPorts(); err != nil {
		return err
	}
	if !hub.IsGateway(server) {
		return nil
	}
	in.Public = h.network.PublicPorts()
	own, err := h.network.OwnNetworks(ctx)
	if err != nil {
		return err
	}
	for _, o := range own {
		in.LeftOut = append(in.LeftOut, nodeports.LeftOut{Network: o.Name, Containers: append([]string{}, o.Others...)})
	}
	return nil
}

// NodePortsRequest closes a node's own ports to its containers, or opens
// them.
type NodePortsRequest struct {
	Closed *bool `json:"closed"`
}

// NodePortsResult is what closing or opening them did.
type NodePortsResult struct {
	Node string `json:"node"`
	hub.NodePortsChange
}

// SetNodePorts godoc
// @Summary Close a node's own ports to its containers, or open them
// @Description Closed: containers can't connect to what listens on the node
// @Description itself, nor to a cloud's metadata addresses, but for the
// @Description ports their app declares (host_ports: in docktrine.yaml).
// @Description Connections they have open are cut, and nothing restarts.
// @Description Read the report first: it lists what would be cut off. The
// @Description node must be on the WireGuard network. They close on trial:
// @Description if Docktrine or the load balancer no longer reaches the node,
// @Description they're opened again and the answer is 409; if Docktrine
// @Description can't do that, the node does it by itself within 90 seconds.
// @Tags nodes
// @Accept json
// @Produce json
// @Param name path string true "Node name"
// @Param body body NodePortsRequest true "{\"closed\": true}"
// @Success 200 {object} NodePortsResult
// @Failure 409 {object} interface{}
// @Router /nodes/{name}/host-ports [put]
func (h *Handler) SetNodePorts(c *fiber.Ctx) error {
	server, err := h.db.GetServerByName(c.Params("name"))
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if server == nil {
		return c.Status(404).JSON(fiber.Map{"error": "node not found"})
	}
	var req NodePortsRequest
	if err := c.BodyParser(&req); err != nil || req.Closed == nil {
		return c.Status(400).JSON(fiber.Map{"error": `body must be {"closed": true} or {"closed": false}`})
	}
	middleware.AuditDetail(c, "before", openClosed(server.PortsClosed))
	middleware.AuditDetail(c, "after", openClosed(*req.Closed))
	if h.network == nil {
		return c.Status(409).JSON(fiber.Map{"error": hub.ErrNotMember.Error()})
	}
	ctx, cancel := context.WithTimeout(c.UserContext(), 5*time.Minute)
	defer cancel()
	change, err := h.network.SetNodePorts(ctx, server, *req.Closed)
	switch {
	case errors.Is(err, hub.ErrNotMember):
		return c.Status(409).JSON(fiber.Map{"error": "the node's agent closes its ports, and the node isn't on the WireGuard network: move it there first"})
	case errors.Is(err, hub.ErrCutOff):
		return c.Status(409).JSON(fiber.Map{"error": err.Error()})
	case err != nil:
		return c.Status(502).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(NodePortsResult{Node: server.Name, NodePortsChange: *change})
}

func openClosed(closed bool) string {
	if closed {
		return "closed"
	}
	return "open"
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

// closeNewNode closes the ports of a node that just joined, as nothing there
// can depend on them yet, unless containers were running on it already.
func (h *Handler) closeNewNode(ctx context.Context, server *database.Server) (string, error) {
	running, err := runningContainers(ctx, server)
	if err != nil {
		return "", err
	}
	names := []string{}
	for _, c := range running {
		if !c.Own {
			names = append(names, c.Name)
		}
	}
	if len(names) > 0 {
		return "", fmt.Errorf("containers were running here before it joined (%s), which may connect to them", strings.Join(names, ", "))
	}
	change, err := h.network.SetNodePorts(ctx, server, true)
	if err != nil {
		return "", err
	}
	server.PortsClosed = true
	if len(change.Warnings) > 0 {
		return "", errors.New(strings.Join(change.Warnings, "; "))
	}
	return "The node's own ports are closed to its containers, but for what apps declare (host_ports:)", nil
}
